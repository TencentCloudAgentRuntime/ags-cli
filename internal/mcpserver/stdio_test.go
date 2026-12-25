//go:build unix && cgo

package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/TencentCloudAgentRuntime/ags-go-sdk/pb/process"
	"github.com/TencentCloudAgentRuntime/ags-go-sdk/pb/process/processconnect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/mcpserver/fsguard"
)

type object = map[string]any
type processMock struct {
	processconnect.UnimplementedProcessHandler
	t *testing.T
}

func (m processMock) Start(_ context.Context, r *connect.Request[process.StartRequest], stream *connect.ServerStream[process.StartResponse]) error {
	stdout := []byte("ok sandbox-secret")
	p := r.Msg.GetProcess()
	switch {
	case slices.Equal(p.Args, []string{"-l", "-c", "'fallback'"}):
		return connect.NewError(connect.CodeInvalidArgument, errors.New("fork/exec /bin/bash: no such file or directory"))
	case p.Cmd == "/bin/sh" && slices.Equal(p.Args, []string{"-c", "'fallback'"}):
		stdout = []byte("ran via /bin/sh")
	case len(p.Args) != 3:
		m.t.Errorf("unexpected argv %q", p.Args)
	case p.Args[2] == "'huge'":
		stdout = bytes.Repeat([]byte("A"), outputLimit)
	case p.Args[2] != "'echo' '-' '@literal' '--yes'" && p.Args[2] != "'echo' '-' '@literal'":
		m.t.Errorf("unexpected argv %q", p.Args)
	}
	for _, event := range []*process.ProcessEvent{
		{Event: &process.ProcessEvent_Start{Start: &process.ProcessEvent_StartEvent{Pid: 7}}},
		{Event: &process.ProcessEvent_Data{Data: &process.ProcessEvent_DataEvent{Output: &process.ProcessEvent_DataEvent_Stdout{Stdout: stdout}}}},
		{Event: &process.ProcessEvent_End{End: &process.ProcessEvent_EndEvent{}}},
	} {
		if err := stream.Send(&process.StartResponse{Event: event}); err != nil {
			return err
		}
	}
	return nil
}

// Terminate real SDK TLS requests in a loopback mock. Only the child trusts
// this ephemeral certificate. No test hooks or TLS bypasses in the binary.
func mockProxy(t *testing.T, home string, handler http.Handler) string {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"cloud.example.test", "*.ap-guangzhou.example.test"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(home, "ca.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	cloud := httptest.NewUnstartedServer(handler)
	cloud.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	cloud.StartTLS()
	t.Cleanup(cloud.Close)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || !strings.HasSuffix(r.Host, ".example.test:443") {
			t.Errorf("unexpected proxy request %s", r.Host)
			w.WriteHeader(403)
			return
		}
		dst, err := net.DialTimeout("tcp", cloud.Listener.Addr().String(), time.Second)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = dst.Close() }()
		src, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = src.Close() }()
		fmt.Fprint(src, "HTTP/1.1 200 Connection Established\r\n\r\n")
		go func() { _, _ = io.Copy(dst, src); _ = dst.Close() }()
		if _, err := io.Copy(src, dst); errors.Is(err, syscall.ECONNRESET) {
			// Relay a server reset through CONNECT instead of sending EOF.
			_ = src.(*net.TCPConn).SetLinger(0)
		}
	}))
	t.Cleanup(proxy.Close)
	return proxy.URL
}

type host struct {
	t                *testing.T
	cmd              *exec.Cmd
	in               io.WriteCloser
	scan             *bufio.Scanner
	stderr           bytes.Buffer
	id               int
	onProgress       func(int)
	rejectLateFrames bool
}

func (h *host) send(method string, params object, notify bool) {
	h.t.Helper()
	msg := object{"jsonrpc": "2.0", "method": method, "params": params}
	if !notify {
		h.id++
		msg["id"] = h.id
	}
	if err := json.NewEncoder(h.in).Encode(msg); err != nil {
		h.t.Fatal(err)
	}
}
func (h *host) frame() object {
	h.t.Helper()
	if !h.scan.Scan() {
		h.t.Fatalf("unexpected EOF: %v", h.scan.Err())
	}
	var m object
	dec := json.NewDecoder(bytes.NewReader(h.scan.Bytes()))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil || m["jsonrpc"] != "2.0" || !json.Valid(h.scan.Bytes()) {
		h.t.Fatalf("invalid frame %.200s", h.scan.Bytes())
	}
	return m
}
func (h *host) response(token any) (object, int) {
	h.t.Helper()
	n := 0
	for {
		f := h.frame()
		if f["method"] == "notifications/progress" {
			p := f["params"].(object)
			n++
			if token == nil || p["progressToken"] != token || p["progress"] != json.Number(fmt.Sprint(n)) || p["total"] != nil || p["message"] == nil {
				h.t.Fatalf("progress %v, want token %v and count %d", p, token, n)
			}
			if h.onProgress != nil {
				h.onProgress(n)
			}
			continue
		}
		if f["id"] != json.Number(fmt.Sprint(h.id)) || f["result"] == nil {
			h.t.Fatalf("unexpected response %v", f)
		}
		return f["result"].(object), n
	}
}

func (h *host) call(name string, args object, token any, code string) object {
	h.t.Helper()
	params := object{"name": "agr_" + name, "arguments": args}
	if token != nil {
		params["_meta"] = object{"progressToken": token}
	}
	h.send("tools/call", params, false)
	res, n := h.response(token)
	if token != nil && n < 1 {
		h.t.Fatalf("only %d progress events", n)
	}
	env := res["structuredContent"].(object)
	text := res["content"].([]any)[0].(object)["text"].(string)
	var decoded object
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	if !json.Valid([]byte(text)) || dec.Decode(&decoded) != nil || !reflect.DeepEqual(decoded, env) || env["SchemaVersion"] != "agr.v1" || (name != "instance_file_download" && strings.Contains(text, "sandbox-secret")) {
		h.t.Fatalf("bad envelope %.400s", text)
	}
	if code != "" {
		if res["isError"] != true || env["Failure"].(object)["Code"] != code {
			h.t.Fatalf("want %s got %.600s", code, text)
		}
		return env
	}
	if res["isError"] == true || env["Status"] != "succeeded" {
		h.t.Fatalf("unexpected failure %.800s", text)
	}
	return env["Data"].(object)
}

func TestStdio(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, "agr")
	// Give the test process the same isolated trust pool on every OS.
	overlay := filepath.Join(home, "overlay.json")
	if err := os.WriteFile(overlay, []byte(`{"Replace":{"../../cmd/agr/stdio_roots.go":"testdata/roots.go"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-overlay", overlay, "-race", "-tags", "agr_strict_failures", "-o", bin, "../../cmd/agr")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	dir := filepath.Join(home, ".agr")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	put := func(path, data string) {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put(filepath.Join(dir, "config.toml"), "output = \"json\"\n")
	put(filepath.Join(dir, "update-check.json"), fmt.Sprintf(`{"last_check":%d,"latest":"v99.0.0"}`, time.Now().Unix()))
	var requests, acquired, deleted, uploads, rejected atomic.Int32
	blockedDelete := make(chan struct{}, 1)
	var blockPoll, blockCreate, resetPost, resetControl atomic.Bool
	type controlPost struct{ action, token string }
	controlResets := make(chan controlPost, 8)
	createReceived := make(chan string, 1)
	timeouts := make(chan json.Number, 1)
	var resets atomic.Int32
	poll := make(chan struct{}, 1)
	firstProgress := make(chan struct{}, 1)
	mux := http.NewServeMux()
	mux.Handle(processconnect.NewProcessHandler(processMock{t: t}))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		resp := object{"RequestId": "request-1"}
		switch action := r.Header.Get("X-TC-Action"); action {
		case "DescribeSessions":
			resp["Sessions"] = []object{}
			resp["TotalCount"] = 0
		case "DeleteSandboxTool":
			var req struct{ ToolID string }
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ToolID != "sdt-1" {
				t.Errorf("unexpected tool delete: %v, %v", req, err)
			}
		case "StartSandboxInstance":
			if blockCreate.Load() {
				var req struct{ ClientToken string }
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
				}
				createReceived <- req.ClientToken
				select {
				case <-r.Context().Done():
				case <-time.After(15 * time.Second):
					t.Error("create not canceled")
				}
				return
			}
			var req struct {
				ComputerConfiguration struct {
					WAAConfiguration struct {
						InitScript struct{ TimeoutSeconds json.Number }
					}
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			if n := req.ComputerConfiguration.WAAConfiguration.InitScript.TimeoutSeconds; n != "" {
				timeouts <- n
			}
			resp["Instance"] = object{"InstanceId": "ins-1", "Status": "STARTING"}
		case "DescribeSandboxInstanceList":
			if blockPoll.Load() {
				_, _ = io.Copy(io.Discard, r.Body)
				poll <- struct{}{}
				select {
				case <-r.Context().Done():
				case <-time.After(15 * time.Second):
					t.Error("poll not canceled")
				}
				return
			}
			select {
			case <-firstProgress:
			case <-r.Context().Done():
				return
			}
			status := "RUNNING"
			if deleted.Load() > 0 {
				status = "STOPPED"
			}
			resp["InstanceSet"] = []object{{"InstanceId": "ins-1", "Status": status}}
		case "AcquireSandboxInstanceToken":
			acquired.Add(1)
			resp["Token"] = "sandbox-secret"
		case "StopSandboxInstance":
			var req struct {
				InstanceID string `json:"InstanceId"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			if req.InstanceID == "ins-blocked" {
				blockedDelete <- struct{}{}
				select {
				case <-r.Context().Done():
				case <-time.After(15 * time.Second):
					t.Error("second delete was not canceled")
				}
				return
			}
			deleted.Add(1)
		default:
			t.Errorf("unexpected action %q", action)
		}
		_ = json.NewEncoder(w).Encode(object{"Response": resp})
	})
	canceled := make(chan struct{}, 4)
	var binaryFile atomic.Value
	mux.HandleFunc("/files", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			file, _, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = file.Close() }()
			data, _ := io.ReadAll(file)
			want, ok := map[string]string{"/remote": "hello", "/empty": "", "/at": "@abc", "/dash": "-", "/binary": "\xff\x00a"}[r.URL.Query().Get("path")]
			if r.URL.Query().Get("path") == "/binary" {
				binaryFile.Store(data)
			}
			if !ok || string(data) != want {
				t.Errorf("bad upload %q", data)
			}
			uploads.Add(1)
			fmt.Fprint(w, `[{"path":"/remote","size":5}]`)
			return
		}
		switch r.URL.Query().Get("path") {
		case "/root-only":
			if r.URL.Query().Get("username") == "user" {
				http.Error(w, "invalid username: 'user'", http.StatusUnauthorized)
				return
			}
			fmt.Fprint(w, r.URL.Query().Get("username"))
			return
		case "/binary":
			data, _ := binaryFile.Load().([]byte)
			_, _ = w.Write(data)
			return
		case "/invalid-utf8":
			_, _ = w.Write([]byte{0xff})
			return
		case "/oversize":
			_, _ = w.Write(bytes.Repeat([]byte{'x'}, fsguard.InlineLimit+1))
			return
		case "/angle", "/nul":
			b := byte('<')
			if r.URL.Query().Get("path") == "/nul" {
				b = 0
			}
			_, _ = w.Write(bytes.Repeat([]byte{b}, 2<<20))
			return
		case "/broken":
			w.Header().Set("Content-Length", "5000")
			fmt.Fprint(w, "short")
			return
		case "/slow":
			select {
			case <-firstProgress:
			case <-r.Context().Done():
				return
			}
			fmt.Fprint(w, "pending")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			canceled <- struct{}{}
			return
		}
		fmt.Fprint(w, "sandbox-secret")
	})
	mux.HandleFunc("/execute", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if bytes.Contains(b, []byte("reject")) {
			rejected.Add(1)
			http.Error(w, "expired", http.StatusUnauthorized)
			return
		}
		if bytes.Contains(b, []byte("huge")) {
			fmt.Fprintf(w, "{\"type\":\"result\",\"png\":\"%s\"}\n", strings.Repeat("X", outputLimit))
			return
		}
		var req struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(b, &req); err != nil {
			t.Error(err)
			return
		}
		if req.Code == "oversized" || req.Code == "oversized-error" {
			chunk := strings.Repeat("<", 32<<10)
			for range 64 {
				fmt.Fprintf(w, `{"type":"stdout","text":"%s"}`+"\n", chunk)
			}
			if req.Code == "oversized-error" {
				fmt.Fprintln(w, `{"type":"error","name":"ValueError","value":"failed"}`)
			}
			return
		}
		if req.Code != "@echo off" {
			t.Errorf("unexpected code %q", req.Code)
		}
		fmt.Fprintln(w, `{"type":"stdout","text":"printed"}`)
		fmt.Fprintln(w, `{"type":"result","text":"rich"}`)
	})
	proxy := mockProxy(t, home, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/" && r.Header.Get("X-Access-Token") != "sandbox-secret" {
			t.Error("missing sandbox token")
		}
		if r.Method == http.MethodPost && (resetControl.Load() && r.URL.Path == "/" || resetPost.Load() && r.URL.Path != "/") {
			body, err := io.ReadAll(r.Body)
			if err != nil || len(body) == 0 {
				t.Errorf("incomplete POST: %d, %v", len(body), err)
			}
			if r.URL.Path == "/" {
				var req struct{ ClientToken string }
				if err := json.Unmarshal(body, &req); err != nil {
					t.Error(err)
				}
				controlResets <- controlPost{r.Header.Get("X-TC-Action"), req.ClientToken}
			}
			resets.Add(1)
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			tcp := conn.(*tls.Conn).NetConn().(*net.TCPConn)
			_ = tcp.SetLinger(0)
			_ = tcp.Close()
			return
		}
		mux.ServeHTTP(w, r)
	}))
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Second)
	defer cancel()
	command := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, bin, append([]string{"mcp", "serve"}, args...)...)
		cmd.Env = []string{"GORACE=atexit_sleep_ms=0", "GODEBUG=x509usefallbackroots=1", "HOME=" + home, "AGR_TEST_CA_FILE=" + filepath.Join(home, "ca.pem"), "HTTPS_PROXY=" + proxy, "AGR_CLOUD_ENDPOINT=cloud.example.test", "AGR_DOMAIN=example.test"}
		cmd.Env = append(cmd.Env, "TENCENTCLOUD_SECRET_ID=mock-id", "TENCENTCLOUD_SECRET_KEY=mock-key")
		if v := os.Getenv("GOMAXPROCS"); v != "" {
			cmd.Env = append(cmd.Env, "GOMAXPROCS="+v)
		}
		return cmd
	}
	for _, args := range [][]string{{"-o", "json"}, {"-o", "ndjson"}, {"--jq", "."}, {"--generate-skeleton"}, {"--unknown"}, {"--include="}, {"--allow-dir="}, {"--include", "api.call"}, {"--include", "unknown"}, {"--include", "instance.exec", "--read-only"}, {"--allow-dir", bin}} {
		c := command(args...)
		var stderr bytes.Buffer
		c.Stderr = &stderr
		if b, err := c.Output(); err == nil || len(b) != 0 || stderr.Len() == 0 {
			t.Fatalf("%q stdout=%s stderr=%s err=%v", args, b, stderr.String(), err)
		}
	}
	for _, args := range [][]string{
		{"--read-only", "--include", "instance.list", "mcp", "serve"},
		{"mcp", "--include", "instance.list", "--read-only", "serve"},
		{"--read-only", "--bogus", "value", "mcp", "serve"},
		{"--bogus", "value", "mcp", "serve"},
		{"mcp", "--bogus", "value", "serve"},
		{"--include", "instance.list", "--bogus", "value", "mcp", "serve"},
		{"--debug-log", filepath.Join(home, "startup.log"), "--bogus", "value", "mcp", "serve"},
	} {
		c := command()
		c.Args = append([]string{bin}, args...)
		c.Env = append(c.Env, "AGR_OUTPUT=json")
		var stderr bytes.Buffer
		c.Stderr = &stderr
		b, err := c.Output()
		if err == nil || c.ProcessState.ExitCode() != 2 || len(b) != 0 || stderr.Len() == 0 || json.Valid(stderr.Bytes()) {
			t.Errorf("%q stdout=%s stderr=%s err=%v", args, b, stderr.String(), err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "startup.log")); !os.IsNotExist(err) {
		t.Error("MCP startup error created a debug log")
	}
	// Normal CLI startup still honors JSON output and debug logging.
	for i, args := range [][]string{{"--", "mcp", "serve"}, {"--profile", "mcp", "serve"}, {"--config", "mcp", "serve"}, {"--bogus", "mcp", "serve"}, {"--read-only", "mcp", "instance", "list"}} {
		c := command()
		log := filepath.Join(home, fmt.Sprintf("cli-%d.log", i))
		c.Args = append([]string{bin, "--debug-log", log}, args...)
		c.Env = append(c.Env, "AGR_OUTPUT=json")
		b, err := c.Output()
		if (i == 0 && (err != nil || !json.Valid(b))) || (i != 0 && c.ProcessState.ExitCode() != 2) {
			t.Errorf("CLI control %q stdout=%.200s err=%v", args, b, err)
		}
		if _, err := os.Stat(log); err != nil {
			t.Errorf("%q bypassed CLI logging: %v", args, err)
		}
	}
	for _, args := range [][]string{{"--help", "-o", "json"}, {"--generate-skeleton", "--generate-skeleton=false"}, {"-o", "json", "-o", "text"}} {
		c := command(args...)
		b, err := c.CombinedOutput()
		if err != nil || (args[0] == "--help" && !json.Valid(b)) || (args[0] != "--help" && len(b) != 0) {
			t.Errorf("%q output=%.300s err=%v", args, b, err)
		}
	}
	preview := false
	spawn := func(args ...string) *host {
		h := &host{cmd: command(args...), t: t}
		if preview || len(args) > 0 && args[0] == "--include" {
			h.cmd.Env = append(h.cmd.Env, "AGR_UNSTABLE_PREVIEW=1")
		}
		var err error
		h.in, err = h.cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out, err := h.cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		h.scan = bufio.NewScanner(out)
		h.scan.Buffer(nil, mcp.DefaultMaxLineLength)
		h.cmd.Stderr = &h.stderr
		if err = h.cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if h.cmd.ProcessState == nil {
				_ = h.cmd.Process.Kill()
				_ = h.cmd.Wait()
				t.Log(h.stderr.String())
			}
		})
		return h
	}
	handshake := func(h *host, version string) *host {
		h.send("initialize", object{"protocolVersion": version, "capabilities": object{}, "clientInfo": object{"name": "test", "version": "1"}}, false)
		res, _ := h.response(nil)
		want := version
		if version == perRequestVersion {
			want = "2025-11-25"
		}
		if res["protocolVersion"] != want || res["capabilities"].(object)["logging"] != nil {
			t.Fatalf("initialize %s, want %s without logging: %v", version, want, res)
		}
		h.send("notifications/initialized", object{}, true)
		return h
	}
	start := func(args ...string) *host { return handshake(spawn(args...), "2025-11-25") }
	t.Run("RejectBatchAfterHandshake", func(t *testing.T) {
		client := start("--read-only")
		if _, err := fmt.Fprintln(client.in, `[{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}]`); err != nil {
			t.Fatal(err)
		}
		if client.scan.Scan() {
			t.Fatalf("SDK accepted batch: %.100s", client.scan.Bytes())
		}
		if err := client.cmd.Wait(); err == nil || client.cmd.ProcessState.ExitCode() != 1 || ctx.Err() != nil || client.scan.Err() != nil || strings.Contains(client.stderr.String(), "--debug") || !strings.Contains(client.stderr.String(), "Code: INTERNAL_ERROR") {
			t.Fatalf("batch rejection: exit=%v ctx=%v scan=%v stderr=%s", err, ctx.Err(), client.scan.Err(), client.stderr.String())
		}
	})
	malformed := command()
	malformed.Stdin = strings.NewReader("{bad\n")
	var diagnostic bytes.Buffer
	malformed.Stderr = &diagnostic
	if out, err := malformed.Output(); err == nil || malformed.ProcessState.ExitCode() != 1 || len(out) != 0 || strings.Contains(diagnostic.String(), "--debug") || !strings.Contains(diagnostic.String(), "Code: INTERNAL_ERROR") {
		t.Fatalf("malformed frame: exit=%v stdout=%q stderr=%s", err, out, diagnostic.String())
	}
	h := start("--allow-dir", home, "--debug-log", filepath.Join(home, "debug"))
	h.send("tools/list", object{}, false)
	list, _ := h.response(nil)
	if len(list["tools"].([]any)) != 11 {
		t.Fatal("wrong tool count")
	}
	h.send("tools/call", object{"name": "agr_search", "arguments": object{"query": "instance.exec"}}, false)
	search, _ := h.response(nil)
	matches := search["structuredContent"].(object)["Data"].([]any)
	if len(matches) != 1 || matches[0].(object)["ID"] != "instance.exec" {
		t.Fatalf("search %v", matches)
	}
	ids := []string{"ins-1"}
	h.call("instance_delete", object{"instance_id": ids}, nil, "CONFIRMATION_REQUIRED")
	if h.call("instance_delete", object{"instance_id": ids, "dry_run": true}, nil, "")["WouldDelete"] == nil {
		t.Fatal("no preview")
	}
	h.call("instance_list", object{"filters": "-"}, nil, "INVALID_USAGE")
	badPath := h.call("instance_file_upload", object{"instance_id": "ins-1", "local_path": "missing", "remote_path": "/remote"}, nil, "INVALID_LOCAL_PATH")
	if badPath["Command"] != "mcp.serve" || badPath["Meta"].(object)["Extra"].(object)["Tool"] != "agr_instance_file_upload" {
		t.Errorf("wrong failure attribution: %v", badPath)
	}
	h.call("instance_file_upload", object{"instance_id": "ins-1", "remote_path": "/remote", "content": strings.Repeat("x", 2<<20+1)}, nil, "OUTPUT_TOO_LARGE")
	for content, code := range map[string]string{"!!!": "INVALID_USAGE", base64.StdEncoding.EncodeToString(make([]byte, fsguard.InlineLimit+1)): "OUTPUT_TOO_LARGE"} {
		h.call("instance_file_upload", object{"instance_id": "ins-1", "remote_path": "/remote", "encoding": "base64", "content": content}, nil, code)
	}
	existing := filepath.Join(home, "existing")
	put(existing, "original")
	for _, path := range []string{existing, filepath.Join(home, "missing", "dest"), filepath.Join(existing, "dest")} {
		h.call("instance_file_download", object{"instance_id": "ins-1", "remote_path": "/remote", "local_path": path, "overwrite": false}, nil, "INVALID_LOCAL_PATH")
	}
	if b, err := os.ReadFile(existing); err != nil || string(b) != "original" {
		t.Fatal("existing file changed")
	}
	for _, n := range []json.Number{"1.5", "9223372036854775808"} {
		h.call("instance_list", object{"offset": n}, nil, "INVALID_USAGE")
	}
	if requests.Load() != 0 {
		t.Fatal("preflight touched cloud")
	}
	// Lose the response after the real control-plane SDK submitted the
	// complete POST. No sandbox token has been cached in this session yet.
	resetControl.Store(true)
	for _, tc := range []struct {
		name, token, hint string
		args              object
	}{
		{"instance_create", "", "agr_instance_list", object{"tool_id": "sdt-1"}},
		{"instance_create", "stable-token", "same client_token", object{"tool_id": "sdt-1", "client_token": "stable-token"}},
		{"instance_exec", "", "Check the connection", object{"instance_id": "ins-1", "command": []string{"echo"}}},
		{"instance_code_run", "", "Check the connection", object{"instance_id": "ins-1", "code": "print(1)"}},
		{"instance_file_upload", "", "Check the connection", object{"instance_id": "ins-1", "remote_path": "/remote", "content": "hello"}},
	} {
		before := resets.Load()
		f := h.call(tc.name, tc.args, nil, "ClientError.NetworkError")["Failure"].(object)
		action := "AcquireSandboxInstanceToken"
		if tc.name == "instance_create" {
			action = "StartSandboxInstance"
		} else if details, _ := f["Details"].(object); details["Stage"] != "http_request" || details["Operation"] != action {
			t.Errorf("%s: lost submission boundary: %v", tc.name, f)
		}
		// The handler records the complete POST before resetting the socket.
		// An empty channel here means a failure before the intended reset.
		select {
		case got := <-controlResets:
			if got != (controlPost{action, tc.token}) || resets.Load() != before+1 {
				t.Fatalf("%s: got POST %+v, resets=%d", tc.name, got, resets.Load()-before)
			}
		default:
			t.Fatalf("%s: missing %s POST before connection reset, requests=%d resets=%d failure=%v", tc.name, action, requests.Load(), resets.Load()-before, f)
		}
		retry := tc.name != "instance_create" || tc.token != ""
		if f["Retryable"] != retry || f["Fix"] != nil || !strings.Contains(fmt.Sprint(f["Hint"]), tc.hint) || strings.Contains(fmt.Sprint(f), "--timeout") {
			t.Errorf("%s: unexpected control-plane retry: %v", tc.name, f)
		}
	}
	resetControl.Store(false)
	blockCreate.Store(true)
	for _, token := range []string{"", "stable-token"} {
		args := object{"tool_id": "sdt-1"}
		want := "agr_instance_list"
		if token != "" {
			args["client_token"] = token
			want = "same client_token"
		}
		h.send("tools/call", object{"name": "agr_instance_create", "arguments": args}, false)
		if got := receive(t, createReceived); got != token {
			t.Fatalf("create token=%q, want %q", got, token)
		}
		h.send("notifications/cancelled", object{"requestId": h.id}, true)
		res, _ := h.response(nil)
		f := res["structuredContent"].(object)["Failure"].(object)
		if res["isError"] != true || f["Code"] != "CANCELED" || f["Retryable"] != (token != "") || !strings.Contains(fmt.Sprint(f["Hint"]), want) || strings.Contains(fmt.Sprint(f), "--client-token") {
			t.Errorf("unsafe create retry: %v", f)
		}
	}
	blockCreate.Store(false)
	acknowledgeStart := func(n int) {
		if n == 1 {
			firstProgress <- struct{}{}
		}
	}
	blockPoll.Store(true)
	h.send("tools/call", object{"name": "agr_instance_create", "arguments": object{"tool_id": "sdt-1", "wait": true}}, false)
	select {
	case <-poll:
	case <-time.After(15 * time.Second):
		t.Fatal("poll did not start")
	}
	h.send("notifications/cancelled", object{"requestId": h.id}, true)
	reply, _ := h.response(nil)
	created := reply["structuredContent"].(object)
	failure := created["Failure"].(object)
	if reply["isError"] != true || failure["Code"] != "CANCELED" || failure["Retryable"] != false ||
		!strings.Contains(fmt.Sprint(failure["Hint"]), "agr_instance_get") || created["Data"] == nil ||
		created["Data"].(object)["InstanceId"] != "ins-1" ||
		!reflect.DeepEqual(created["Meta"].(object)["Effects"], []any{object{"Kind": "create", "Resource": "instance", "Id": "ins-1"}}) {
		t.Errorf("lost creation: %v", created)
	}
	blockPoll.Store(false)
	h.onProgress = acknowledgeStart
	for _, n := range []json.Number{"1.0", "1e0", "1e2", "-0.0"} {
		h.call("instance_list", object{"offset": n}, "list", "")
	}
	data := h.call("instance_create", object{"tool_id": "sdt-1", "wait": true}, "create", "")
	if data["InstanceId"] != "ins-1" {
		t.Fatal(data)
	}
	for _, token := range []any{json.Number("0"), json.Number("42"), "progress-42"} {
		h.call("instance_list", object{}, token, "")
	}
	h.onProgress = nil
	data = h.call("instance_file_download", object{"instance_id": "ins-1", "remote_path": "/root-only", "inline": true}, nil, "")
	if data["Content"] != "root" {
		t.Fatalf("default user fallback: %v", data)
	}
	fileDenied := h.call("instance_file_download", object{"instance_id": "ins-1", "remote_path": "/root-only", "inline": true, "user": "user"}, nil, "FILE_AUTH_FAILED")
	if f := fileDenied["Failure"].(object); !strings.Contains(fmt.Sprint(f["Hint"]), "user parameter") || f["Fix"] != nil {
		t.Fatalf("explicit user failure: %v", f)
	}
	data = h.call("instance_exec", object{"instance_id": "ins-1", "command": []string{"fallback"}}, nil, "")
	if data["Stdout"] != "ran via /bin/sh" || acquired.Load() != 1 {
		t.Fatalf("shell fallback: %v, tokens=%d", data, acquired.Load())
	}
	h.call("instance_exec", object{"instance_id": "ins-1", "command": []string{"echo", "-", "@literal"}}, nil, "")
	data = h.call("instance_exec", object{"instance_id": "ins-1", "command": []string{"echo", "-", "@literal", "--yes"}}, nil, "")
	if !strings.Contains(fmt.Sprint(data), "ok ") {
		t.Fatal(data)
	}
	data = h.call("instance_code_run", object{"instance_id": "ins-1", "code": "@echo off"}, nil, "")
	if !strings.Contains(fmt.Sprint(data), "printed") || !strings.Contains(fmt.Sprint(data), "rich") {
		t.Fatal(data)
	}
	resetPost.Store(true)
	for name, args := range map[string]object{
		"instance_exec":        {"instance_id": "ins-1", "command": []string{"echo"}},
		"instance_code_run":    {"instance_id": "ins-1", "code": "print(1)"},
		"instance_file_upload": {"instance_id": "ins-1", "remote_path": "/remote", "content": "hello"},
	} {
		before := resets.Load()
		f := h.call(name, args, nil, "NETWORK_ERROR")["Failure"].(object)
		if resets.Load() != before+1 || f["Retryable"] != false || f["Fix"] != nil || f["Details"].(object)["Stage"] != "remote_execute" || !strings.Contains(fmt.Sprint(f["Hint"]), "Inspect the remote state") {
			t.Errorf("%s unsafe POST retry: %v", name, f)
		}
	}
	resetPost.Store(false)
	for _, tc := range []struct{ code, status, failure string }{
		{"oversized", "succeeded", ""},
		{"oversized-error", "failed", "REMOTE_CODE_FAILED"},
	} {
		env := h.call("instance_code_run", object{"instance_id": "ins-1", "code": tc.code}, nil, "OUTPUT_TOO_LARGE")
		want := object{"Tool": "agr_instance_code_run", "OriginalCommand": "instance.code.run", "OriginalStatus": tc.status}
		if tc.failure != "" {
			want["OriginalFailureCode"] = tc.failure
		}
		failure := env["Failure"].(object)
		if env["Command"] != "mcp.serve" || !reflect.DeepEqual(env["Meta"].(object)["Extra"], want) ||
			failure["Retryable"] != false || !strings.Contains(fmt.Sprint(failure["Hint"]), "operation completed") {
			t.Fatalf("%s lost execution outcome: %.600v", tc.code, env)
		}
		h.send("tools/list", object{}, false)
		if res, _ := h.response(nil); len(res["tools"].([]any)) != 11 {
			t.Fatalf("session broken after %s", tc.code)
		}
	}
	h.call("instance_code_run", object{"instance_id": "ins-1", "code": "huge"}, nil, "OUTPUT_TOO_LARGE")
	h.call("instance_exec", object{"instance_id": "ins-1", "command": []string{"huge"}}, nil, "OUTPUT_TOO_LARGE")
	h.send("tools/call", object{"name": "agr_instance_code_run", "arguments": object{"instance_id": "ins-1", "code": "reject"}}, false)
	denied, _ := h.response(nil)
	if denied["isError"] != true || rejected.Load() != 1 || acquired.Load() != 1 {
		t.Fatalf("401 must not replay: %v", denied)
	}
	h.call("instance_file_upload", object{"instance_id": "ins-1", "remote_path": "/empty", "content": ""}, nil, "")
	h.call("instance_file_upload", object{"instance_id": "ins-1", "remote_path": "/at", "content": "@abc"}, nil, "")
	h.call("instance_file_upload", object{"instance_id": "ins-1", "remote_path": "/dash", "content": "-"}, nil, "")
	encoded := base64.StdEncoding.EncodeToString([]byte{0xff, 0, 'a'})
	h.call("instance_file_upload", object{"instance_id": "ins-1", "remote_path": "/binary", "encoding": "base64", "content": encoded}, nil, "")
	binary := h.call("instance_file_download", object{"instance_id": "ins-1", "remote_path": "/binary", "encoding": "base64", "inline": true}, nil, "")
	if binary["Content"] != encoded || binary["Encoding"] != "base64" || binary["Size"] != json.Number("3") {
		t.Fatalf("binary round trip: %v", binary)
	}
	invalid := h.call("instance_file_download", object{"instance_id": "ins-1", "remote_path": "/invalid-utf8", "inline": true}, nil, "INVALID_USAGE")
	if !strings.Contains(fmt.Sprint(invalid["Failure"].(object)["Message"]), "invalid UTF-8, request base64 encoding") {
		t.Fatalf("invalid UTF-8: %v", invalid)
	}
	h.call("instance_file_download", object{"instance_id": "ins-1", "remote_path": "/oversize", "inline": true}, nil, "OUTPUT_TOO_LARGE")
	h.call("instance_file_download", object{"instance_id": "ins-1", "remote_path": "/remote", "local_path": existing, "overwrite": true}, nil, "")
	if b, err := os.ReadFile(existing); err != nil || string(b) != "sandbox-secret" {
		t.Fatal("overwrite did not replace existing file")
	}
	put(filepath.Join(home, "src"), "hello")
	h.call("instance_file_upload", object{"instance_id": "ins-1", "remote_path": "/remote", "content": "hello"}, nil, "")
	h.call("instance_file_upload", object{"instance_id": "ins-1", "remote_path": "/remote", "local_path": filepath.Join(home, "src")}, nil, "")
	data = h.call("instance_file_download", object{"instance_id": "ins-1", "remote_path": "/remote", "inline": true}, nil, "")
	for _, path := range []string{"/angle", "/nul"} {
		tooLarge := h.call("instance_file_download", object{"instance_id": "ins-1", "remote_path": path, "inline": true}, nil, "OUTPUT_TOO_LARGE")
		if tooLarge["Command"] != "mcp.serve" || tooLarge["Meta"].(object)["Extra"].(object)["Tool"] != "agr_instance_file_download" || !strings.Contains(fmt.Sprint(tooLarge["Failure"]), "base64") {
			t.Fatal(tooLarge)
		}
		h.send("tools/list", object{}, false)
		if res, _ := h.response(nil); len(res["tools"].([]any)) != 11 {
			t.Fatal("session broken after oversized result")
		}
	}
	if data["Content"] != "sandbox-secret" {
		t.Fatal("file bytes changed")
	}
	h.call("instance_file_download", object{"instance_id": "ins-1", "remote_path": "/remote", "local_path": filepath.Join(home, "dst")}, nil, "")
	if b, err := os.ReadFile(filepath.Join(home, "dst")); err != nil || string(b) != "sandbox-secret" {
		t.Fatal("local download")
	}
	h.call("instance_file_download", object{"instance_id": "ins-1", "remote_path": "/broken", "local_path": filepath.Join(home, "broken")}, nil, "NETWORK_ERROR")
	if paths, err := filepath.Glob(filepath.Join(home, ".agr-*")); err != nil || len(paths) != 0 {
		t.Fatalf("broken download left temp files %v: %v", paths, err)
	}
	if _, err := os.Stat(filepath.Join(home, "broken")); !os.IsNotExist(err) {
		t.Fatal("committed broken download")
	}
	// Hold the body until Started reaches the client. Wait for the actual
	// transfer notification before canceling, so it cannot race the response.
	slow := func(h *host, meta object) {
		meta["progressToken"] = "slow"
		h.send("tools/call", object{"name": "agr_instance_file_download", "arguments": object{"instance_id": "ins-1", "remote_path": "/slow", "local_path": filepath.Join(home, "cancel")}, "_meta": meta}, false)
		for i, phase := range []string{"Started", "TransferRead (7)"} {
			frame := h.frame()
			params, _ := frame["params"].(object)
			if frame["method"] != "notifications/progress" || params["progressToken"] != "slow" ||
				params["progress"] != json.Number(fmt.Sprint(i+1)) || params["message"] != phase {
				t.Fatalf("expected phase %q, got %v", phase, frame)
			}
			if i == 0 {
				firstProgress <- struct{}{}
			}
		}
	}
	cleanup := func() {
		select {
		case <-canceled:
		case <-time.After(3 * time.Second):
			t.Fatal("HTTP body leaked")
		}
		for end := time.Now().Add(time.Second); ; {
			paths, _ := filepath.Glob(filepath.Join(home, ".agr-*"))
			if len(paths) == 0 {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("leaked %v", paths)
			}
			time.Sleep(5 * time.Millisecond)
		}
		if _, err := os.Stat(filepath.Join(home, "cancel")); !os.IsNotExist(err) {
			t.Fatal("committed canceled download")
		}
	}
	slow(h, object{})
	h.send("notifications/cancelled", object{"requestId": h.id}, true)
	cleanup()
	// In the 2025 handshake protocol the SDK answers canceled requests.
	canceledResult, _ := h.response(nil)
	if canceledResult["structuredContent"].(object)["Failure"].(object)["Code"] != "CANCELED" {
		t.Fatal(canceledResult)
	}
	h.onProgress = acknowledgeStart
	h.call("instance_delete", object{"instance_id": ids, "confirm": true, "wait": true}, json.Number("0"), "")
	h.onProgress = nil
	if acquired.Load() != 2 || deleted.Load() != 1 || uploads.Load() != 6 {
		t.Fatalf("tokens=%d deletes=%d uploads=%d", acquired.Load(), deleted.Load(), uploads.Load())
	}
	h.send("tools/call", object{"name": "agr_instance_delete", "arguments": object{"instance_id": []string{"ins-ok", "ins-blocked"}, "confirm": true}}, false)
	select {
	case <-blockedDelete:
	case <-ctx.Done():
		t.Fatal("second delete never started")
	}
	h.send("notifications/cancelled", object{"requestId": h.id}, true)
	partial, _ := h.response(nil)
	env := partial["structuredContent"].(object)
	summary, _ := env["Data"].(object)
	if deleted.Load() != 2 || partial["isError"] != true || env["Status"] != "partial" || env["Failure"].(object)["Code"] != "PARTIAL_DELETE_FAILED" ||
		summary["Deleted"] != json.Number("1") || summary["Failed"] != json.Number("1") || !reflect.DeepEqual(summary["FailedIds"], []any{"ins-blocked"}) || len(env["Warnings"].([]any)) == 0 {
		t.Fatalf("canceled batch lost its outcome: %v", env)
	}
	stop := func(h *host, signal bool) {
		if signal {
			if err := h.cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
		} else {
			if err := h.in.Close(); err != nil {
				t.Fatal(err)
			}
		}
		for h.scan.Scan() {
			if h.rejectLateFrames {
				t.Fatalf("unexpected late frame after cancellation: %.200s", h.scan.Bytes())
			}
			var frame object
			if json.Unmarshal(h.scan.Bytes(), &frame) != nil || frame["jsonrpc"] != "2.0" {
				t.Fatalf("junk stdout %s", h.scan.Bytes())
			}
		}
		if err := h.scan.Err(); err != nil {
			t.Fatal(err)
		}
		if err := h.cmd.Wait(); err != nil || h.stderr.Len() != 0 {
			t.Fatalf("exit %v stderr %s", err, h.stderr.String())
		}
	}
	stop(h, false)
	for _, channel := range []bool{false, true} {
		preview = channel
		client := start()
		before := requests.Load()
		for _, n := range []json.Number{"1.00000000000000001", "1e-1000000"} {
			client.call("instance_create", object{"tool_id": "sdt-1", "computer_configuration": computerTimeout(n)}, nil, "INVALID_REQUEST_JSON")
		}
		client.call("instance_create", object{"tool_id": "sdt-1", "storage_mounts": []any{object{"Name": 123}}}, nil, "INVALID_REQUEST_JSON")
		client.call("instance_exec", object{"instance_id": "ins-abc", "command": []any{"echo", 42}}, nil, "INVALID_USAGE")
		client.call("instance_code_run", object{"instance_id": "ins-abc", "code": 42}, nil, "INVALID_USAGE")
		client.call("instance_file_upload", object{"instance_id": "ins-abc", "remote_path": "/remote", "content": 123}, nil, "INVALID_USAGE")
		if requests.Load() != before {
			t.Fatal("invalid numeric arguments reached the cloud")
		}
		client.send("tools/call", object{"name": "agr_search", "arguments": object{"query": "instance.exec"}}, false)
		res, _ := client.response(nil)
		if res["structuredContent"].(object)["Status"] != "succeeded" {
			t.Fatalf("session lost after numeric input: %v", res)
		}
		const exact = json.Number("9223372036854775809")
		client.call("instance_create", object{"tool_id": "sdt-1", "computer_configuration": computerTimeout(exact)}, nil, "")
		if got := receive(t, timeouts); got != exact {
			t.Fatalf("StartSandboxInstance TimeoutSeconds = %s, want %s", got, exact)
		}
		stop(client, false)
	}
	preview = false

	for _, readOnly := range []bool{false, true} {
		var flags []string
		if readOnly {
			flags = []string{"--read-only"}
		}
		client := start(flags...)
		for _, id := range []string{"session.list", "tool.fork"} {
			client.send("tools/call", object{"name": "agr_search", "arguments": object{"query": id}}, false)
			res, _ := client.response(nil)
			matches := res["structuredContent"].(object)["Data"].([]any)
			if readOnly && id == "tool.fork" {
				if len(matches) > 0 {
					t.Fatal(matches)
				}
			} else if len(matches) != 1 || matches[0].(object)["ID"] != id || matches[0].(object)["ReadOnly"] != (id == "session.list") {
				t.Fatalf("search %s: %v", id, matches)
			}
		}
		stop(client, false)
	}

	included := start("--include", "session.list", "--include", "tool.delete", "--include", "tool.create", "--include", "instance.list")
	included.call("session_list", object{"space_id": "space-1"}, nil, "")
	beforeDelete := requests.Load()
	included.call("tool_delete", object{"tool_id": []string{"sdt-1"}}, nil, "CONFIRMATION_REQUIRED")
	included.call("tool_delete", object{"tool_id": []string{"sdt-1"}, "dry_run": true}, nil, "")
	if requests.Load() != beforeDelete {
		t.Fatal("unconfirmed tool delete reached the cloud")
	}
	included.call("tool_delete", object{"tool_id": []string{"sdt-1"}, "confirm": true}, nil, "")
	if requests.Load() != beforeDelete+1 {
		t.Fatal("expected one tool delete")
	}
	resetControl.Store(true)
	for _, token := range []string{"", "stable-token"} {
		args := object{"tool_name": "test", "tool_type": "code-interpreter", "network_configuration": object{"NetworkMode": "SANDBOX"}}
		want := "Check the remote state"
		if token != "" {
			args["client_token"] = token
			want = "same client_token"
		}
		failure := included.call("tool_create", args, nil, "ClientError.NetworkError")["Failure"].(object)
		if got := receive(t, controlResets); got != (controlPost{"CreateSandboxTool", token}) || failure["Retryable"] != (token != "") || !strings.Contains(fmt.Sprint(failure["Hint"]), want) || strings.Contains(fmt.Sprint(failure["Hint"]), "agr_instance_list") {
			t.Fatalf("create POST %+v: %v", got, failure)
		}
	}
	resetControl.Store(false)
	stop(included, false)

	legacy := handshake(spawn(), perRequestVersion)
	legacy.send("tools/call", object{"name": "agr_search", "arguments": object{}}, false)
	legacyResult, _ := legacy.response(nil)
	if meta, _ := legacyResult["_meta"].(object); meta[mcp.MetaKeyServerInfo] != nil || legacyResult["structuredContent"] == nil {
		t.Fatalf("legacy result: %v", legacyResult)
	}
	stop(legacy, false)

	for _, version := range []string{"2025-11-25", perRequestVersion} {
		var client *host
		params := object{"name": "agr_search", "arguments": object{}}
		listParams := object{}
		if version == perRequestVersion {
			client = spawn()
			meta := object{"io.modelcontextprotocol/protocolVersion": version, "io.modelcontextprotocol/clientCapabilities": object{}}
			params["_meta"], listParams["_meta"] = meta, meta
		} else {
			client = start()
		}
		id := strings.Repeat("x", mcp.DefaultMaxLineLength-400)
		if err := json.NewEncoder(client.in).Encode(object{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": params}); err != nil {
			t.Fatal(err)
		}
		frame := client.frame()
		rpcErr, _ := frame["error"].(object)
		if len(client.scan.Bytes())+1 > mcp.DefaultMaxLineLength || frame["id"] != id || rpcErr["message"] != "response exceeds frame limit" {
			t.Fatalf("%s oversized fallback: length=%d error=%.200v", version, len(client.scan.Bytes())+1, rpcErr)
		}
		client.send("tools/list", listParams, false)
		if res, _ := client.response(nil); len(res["tools"].([]any)) == 0 {
			t.Fatalf("%s session broken after oversized fallback", version)
		}
		stop(client, false)
	}
	for _, signal := range []bool{true, false} {
		blocked := start()
		for range 32 {
			blocked.send("tools/list", object{}, false)
		}
		// Read only the first response to prove the server started writing, then
		// leave many tools/list responses queued behind the full pipe.
		if !blocked.scan.Scan() {
			t.Fatal("no tools/list response")
		}
		time.Sleep(150 * time.Millisecond)
		if signal {
			if err := blocked.cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
		} else if err := blocked.in.Close(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- blocked.cmd.Wait() }()
		select {
		case err := <-done:
			if err != nil || blocked.stderr.Len() != 0 {
				t.Fatalf("blocked stdout exit %v: %s", err, blocked.stderr.String())
			}
		case <-time.After(3 * time.Second):
			_ = blocked.cmd.Process.Kill()
			t.Fatalf("blocked stdout stalled shutdown (signal=%v), killed: %v", signal, <-done)
		}
	}
	h = start("--include", "instance.file.download")
	h.call("instance_file_download", object{"instance_id": "ins-1", "remote_path": "/remote", "local_path": filepath.Join(home, "dst")}, nil, "LOCAL_FILE_ACCESS_DISABLED")
	stop(h, false)
	if _, err := os.Stat(filepath.Join(home, "debug")); !os.IsNotExist(err) {
		t.Fatal("debug log created")
	}
	// In the per-request protocol a canceled call gets no response.
	h = spawn("--include", "instance.file.download", "--allow-dir", home)
	h.rejectLateFrames = true
	meta := object{"io.modelcontextprotocol/protocolVersion": "2026-07-28", "io.modelcontextprotocol/clientCapabilities": object{}}
	h.send("tools/list", object{"_meta": meta}, false)
	if res, _ := h.response(nil); len(res["tools"].([]any)) != 1 {
		t.Fatal("unexpected initial tool list")
	}
	slow(h, meta)
	h.send("notifications/cancelled", object{"requestId": h.id}, true)
	cleanup()
	delete(meta, "progressToken")
	h.send("tools/list", object{"_meta": meta}, false)
	res, _ := h.response(nil)
	if len(res["tools"].([]any)) != 1 {
		t.Fatal("unexpected tool list")
	}
	stop(h, false)
	for _, signal := range []bool{true, false} {
		h = start("--include", "instance.file.download", "--allow-dir", home)
		slow(h, object{})
		stop(h, signal)
		cleanup()
	}
}
