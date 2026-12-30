package integ_test

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/adbtunnel"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/tunnelstore"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// The parent helper runs the real CLI wrapper/root, and starts an actual child
// process. The child runs the tunnel handler and a real rejected WS handshake.
func TestDaemonParent(t *testing.T) {
	if os.Getenv("AGR_TEST_DAEMON_PARENT") != "1" {
		return
	}
	mode := os.Getenv("AGR_TEST_DAEMON_MODE")
	ch, err := cli.ResolveChannel(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	apimeta.UseChannel(t, ch)
	module := registeredDef(t, "instance.mobile.connect")
	module.Build = func(deps command.Deps) (command.Runtime, error) {
		rt := instance.MobileConnectDeps{
			RequireADB:     func() (string, error) { return "unused-adb", nil },
			ValidateConfig: func() error { return nil },
			NewStore:       func() (instance.MobileConnectStore, error) { return tunnelstore.NewStore() },
			StartTunnel: func(ctx context.Context, id string, port int) (instance.TunnelReady, error) {
				if want := os.Getenv("AGR_TEST_EXPECT_ENDPOINT"); want != "" && config.GetCloudEndpoint() != want {
					t.Fatalf("parent endpoint = %q, want %q", config.GetCloudEndpoint(), want)
				}
				cmd := instance.NewTunnelCommand(os.Args[0], deps, id, port)
				cmd.Args = append([]string{cmd.Path, "-test.run=^TestDaemonChild$", "--"}, cmd.Args[1:]...)
				cmd.Env = append(cmd.Env, "AGR_TEST_DAEMON_CHILD=1")
				logID := id
				if mode == "log-failure" {
					logID = "missing/directory"
				}
				logPath, logFile := instance.OpenTunnelLog(logID)
				if mode == "start" {
					cmd.Path = filepath.Join(t.TempDir(), "missing-program")
				}
				timeout := 5 * time.Second
				if mode == "timeout" {
					timeout = 200 * time.Millisecond
				}
				if mode == "deadline" {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, 200*time.Millisecond)
					defer cancel()
				}
				if mode == "cancel" {
					var cancel context.CancelFunc
					ctx, cancel = context.WithCancel(ctx)
					defer cancel()
					timer := time.AfterFunc(200*time.Millisecond, cancel)
					defer timer.Stop()
				}
				ready, err := instance.StartTunnelProcess(ctx, deps, cmd, logPath, logFile, timeout)
				if err != nil && cmd.Process != nil && cmd.ProcessState == nil {
					t.Fatal("child was not reaped")
				}
				return ready, err
			},
			ConnectADB: func(string, string, int, io.Writer) error { return nil },
		}
		return instance.MobileConnectWithRuntime(rt).Build(deps)
	}
	registry := command.NewRegistry()
	registry.MustRegister(module)
	if err := cli.AttachCommandRegistry(registry); err != nil {
		t.Fatal(err)
	}
	os.Args = []string{os.Args[0], "instance", "mobile", "connect", "ins-test", "-o", os.Getenv("AGR_TEST_DAEMON_OUTPUT"), "--secret-id", "test-secret-id", "--secret-key", "test-secret-key", "--token", "test-session-token"}
	if endpoint := os.Getenv("AGR_TEST_ENDPOINT_FLAG"); endpoint != "" || os.Getenv("AGR_TEST_ENDPOINT_FLAG_SET") == "1" {
		os.Args = append(os.Args, "--cloud-endpoint="+endpoint)
	}
	switch os.Getenv("AGR_TEST_DAEMON_DEBUG") {
	case "1":
		os.Args = append(os.Args, "--debug")
	case "env-off":
		os.Args = append(os.Args, "--debug=false")
	}
	cli.Execute()
}

func TestDaemonChild(t *testing.T) {
	if os.Getenv("AGR_TEST_DAEMON_CHILD") != "1" {
		return
	}
	mode := os.Getenv("AGR_TEST_DAEMON_MODE")
	switch mode {
	case "ready":
		_ = json.NewEncoder(os.Stdout).Encode(adbtunnel.ReadyMessage{Status: "ready", Port: 5555, PID: os.Getpid()})
		os.Exit(0)
	case "invalid-kind":
		fmt.Println(`{"status":"error","failure":{"Code":"BOGUS","Kind":"unknown-kind","Message":"invalid"},"exit_code":1}`)
		time.Sleep(time.Minute)
		os.Exit(0)
	case "exit":
		os.Exit(23)
	case "empty":
		os.Exit(0)
	case "timeout", "cancel", "deadline":
		time.Sleep(time.Minute)
		os.Exit(0)
	case "malformed":
		fmt.Println("not-json")
		time.Sleep(time.Minute)
		os.Exit(0)
	case "invalid":
		fmt.Println(`{"status":"error","failure":{"Code":"BOGUS"}}`)
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	separator := slices.Index(os.Args, "--")
	if separator < 0 {
		t.Fatal("missing child arguments")
	}
	args := append([]string{os.Args[0]}, os.Args[separator+1:]...)
	ch, err := cli.ResolveChannel(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	if want := os.Getenv("AGR_TEST_DAEMON_CHANNEL"); want != "" && string(ch) != want {
		t.Fatalf("child channel = %s, want %s", ch, want)
	}
	apimeta.UseChannel(t, ch)
	if want := fmt.Sprintf("--debug=%t", os.Getenv("AGR_TEST_DAEMON_DEBUG") == "1"); !slices.Contains(args, want) {
		t.Fatalf("debug flag not forwarded: want %s in %q", want, args)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-TC-RequestId", "ws-request-test")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, "private-response-body")
	}))
	defer server.Close()
	module := registeredDef(t, "instance.mobile.tunnel")
	module.Build = func(deps command.Deps) (command.Runtime, error) {
		rt := instance.MobileTunnelDeps{
			ValidateConfig: func() error { return nil },
			AcquireToken: func(context.Context, string) (string, error) {
				if want := os.Getenv("AGR_TEST_EXPECT_ENDPOINT"); want != "" && config.GetCloudEndpoint() != want {
					return "", fmt.Errorf("child endpoint = %q, want %q", config.GetCloudEndpoint(), want)
				}
				if mode == "classified" {
					err := output.NewCLIError(&output.Failure{Code: "CUSTOM_CHILD", Kind: output.KindConflict, Message: "child classified failure", Hint: "child hint"})
					err.ExitCode = 7
					err.Failure.Details = map[string]any{"RequestId": "req-child", "access_token": "child-private-token", "URL": "https://user:proxy-password@example.test/?Signature=signed-value"}
					return "", err
				}
				return "sandbox-token", nil
			},
			NewTunnel: func(opts adbtunnel.TunnelOptions) (instance.Tunnel, error) {
				if config.GetSecretID() != "test-secret-id" || config.GetSecretKey() != "test-secret-key" || config.GetToken() != "test-session-token" {
					t.Fatal("credentials not forwarded")
				}
				logger := opts.Logger
				if logger == nil {
					logger = log.Default()
				}
				logger.Printf("child-context test-secret-id test-secret-key test-session-token https://user:proxy-password@example.test/?Signature=signed-value")
				// Log every credential the child holds, in common header renderings,
				// after the real tunnel obtained its token through the command wrapper.
				acquire := opts.TokenProvider
				opts.TokenProvider = func() (string, error) {
					token, err := acquire()
					if err == nil {
						headers, _ := json.Marshal(http.Header{"Authorization": {"Bearer " + token}, "X-Tc-Token": {config.GetToken()}})
						logger.Printf("dial headers: Authorization: Bearer %s %v %s", token, http.Header{"Authorization": {"Bearer " + token}}, headers)
					}
					return token, err
				}
				opts.Endpoint = strings.TrimPrefix(server.URL, "https://")
				opts.Insecure = true // test-only loopback TLS endpoint
				return adbtunnel.New(opts)
			},
		}
		return instance.MobileTunnelWithRuntime(rt).Build(deps)
	}
	registry := command.NewRegistry()
	registry.MustRegister(module)
	if err := cli.AttachCommandRegistry(registry); err != nil {
		t.Fatal(err)
	}
	os.Args = args
	cli.Execute()
}

func TestDaemonFailureProcess(t *testing.T) {
	for _, tc := range []struct {
		mode, code, stage string
		exit              int
	}{
		{"classified", "CUSTOM_CHILD", "", 7},
		{"deadline", "TIMEOUT", "readiness_wait", 1},
		{"handshake", "TUNNEL_AUTH_FAILED", "websocket_handshake", 4},
		{"log-failure", "TUNNEL_AUTH_FAILED", "websocket_handshake", 4},
		{"start", "TUNNEL_START_FAILED", "start", 1},
		{"exit", "TUNNEL_EXITED", "exit", 1},
		{"empty", "TUNNEL_EXITED", "exit", 1},
		{"malformed", "TUNNEL_PROTOCOL_ERROR", "readiness_protocol", 1},
		{"invalid", "TUNNEL_PROTOCOL_ERROR", "readiness_protocol", 1},
		{"invalid-kind", "TUNNEL_PROTOCOL_ERROR", "readiness_protocol", 1},
		{"timeout", "TUNNEL_READY_TIMEOUT", "readiness_wait", 1},
		{"cancel", "CANCELED", "readiness_wait", 1},
	} {
		// env-off: AGR_DEBUG=1 is inherited, but the parent passes --debug=false.
		for _, debugValue := range []string{"0", "1", "env-off"} {
			debug := debugValue == "1"
			t.Run(fmt.Sprintf("%s/debug=%s", tc.mode, debugValue), func(t *testing.T) {
				home := t.TempDir()
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDaemonParent$")
				cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "AGR_TEST_DAEMON_PARENT=1", "AGR_TEST_DAEMON_MODE="+tc.mode, "AGR_TEST_DAEMON_DEBUG="+debugValue, "AGR_TEST_DAEMON_OUTPUT=json", "AGR_DEBUG=")
				if debugValue == "env-off" {
					cmd.Env = append(cmd.Env, "AGR_DEBUG=1", "AGR_UNSTABLE_PREVIEW=1", "AGR_TEST_DAEMON_CHANNEL=preview")
				} else {
					cmd.Env = append(cmd.Env, "AGR_UNSTABLE_PREVIEW=0", "AGR_TEST_DAEMON_CHANNEL=stable")
				}
				var stdout, stderr bytes.Buffer
				cmd.Stdout, cmd.Stderr = &stdout, &stderr
				var exit *exec.ExitError
				if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != tc.exit {
					t.Fatalf("exit=%v stdout=%s stderr=%s", err, &stdout, &stderr)
				}
				var envelope output.Envelope
				if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
					t.Fatalf("invalid envelope: %s (%v)", stdout.String(), err)
				}
				if (envelope.Meta.Channel == "preview") != (debugValue == "env-off") {
					t.Fatalf("unexpected parent channel %q", envelope.Meta.Channel)
				}
				if envelope.Failure.Code != tc.code || (tc.stage != "" && envelope.Failure.Details["Stage"] != tc.stage) {
					t.Fatalf("failure=%#v", envelope.Failure)
				}
				if tc.code == "TUNNEL_AUTH_FAILED" && (envelope.Failure.Kind != output.KindAuthOrPermission || envelope.Failure.Details["HTTPStatus"] != float64(403)) {
					t.Fatalf("lost child failure: %#v", envelope.Failure)
				}
				if tc.code == "TUNNEL_AUTH_FAILED" {
					endpoint, _ := envelope.Failure.Details["Endpoint"].(string)
					if !strings.HasPrefix(endpoint, "wss://127.0.0.1:") || envelope.Failure.Details["TimeoutMs"] != float64(10000) || envelope.Failure.Details["RequestId"] != "ws-request-test" {
						t.Fatalf("lost handshake context: %#v", envelope.Failure.Details)
					}
				}
				if tc.mode == "classified" && (envelope.Failure.Kind != output.KindConflict || envelope.Failure.Hint != "child hint" || envelope.Failure.Details["RequestId"] != "req-child") {
					t.Fatalf("lost child contract: %#v", envelope.Failure)
				}
				if tc.mode == "exit" && envelope.Failure.Details["ExitCode"] != float64(23) {
					t.Fatal("lost observed exit code")
				}
				logPath, hasLog := envelope.Failure.Details["LogPath"].(string)
				if hasLog != (tc.mode != "log-failure") {
					t.Fatalf("LogPath presence=%t", hasLog)
				}
				var logData []byte
				if hasLog {
					var err error
					logData, err = os.ReadFile(logPath)
					if err != nil {
						t.Fatal(err)
					}
				}
				all := stdout.String() + stderr.String() + string(logData)
				for _, secret := range []string{"test-secret-id", "test-secret-key", "test-session-token", "proxy-password", "signed-value", "sandbox-token", "private-response-body", "child-private-token"} {
					if strings.Contains(all, secret) {
						t.Fatalf("secret %q leaked", secret)
					}
				}
				// Child debug lines in the separately labeled tail are not parent duplicates.
				parent := parentDiagnostics(t, stderr.String())
				want := 0
				if debug {
					want = 1
				}
				if strings.Count(parent, "Debug: error=") != want {
					t.Fatalf("parent diagnostics=%s", parent)
				}
				if strings.Contains(stderr.String(), "tunnel log tail:") != (debug && hasLog) {
					t.Fatalf("tail=%s", stderr.String())
				}
				if tc.mode == "handshake" && (!strings.Contains(string(logData), "child-context [REDACTED] [REDACTED] [REDACTED] https://user:REDACTED@example.test/?Signature=REDACTED\n") || strings.Contains(string(logData), "Debug: error=") != debug || strings.Contains(string(logData), "Debug log:") != debug) {
					t.Fatalf("child log=%s", logData)
				}
				if tc.mode == "handshake" && !strings.Contains(string(logData), `dial headers: Authorization: Bearer [REDACTED] map[Authorization:[Bearer [REDACTED]]] {"Authorization":["Bearer [REDACTED]"],"X-Tc-Token":["[REDACTED]"]}`+"\n") {
					t.Fatalf("child log=%s", logData)
				}
			})
		}
	}
}

// parentDiagnostics removes the quoted tunnel log tail, which holds the child's
// own diagnostics, and fails if the tail is not closed.
func parentDiagnostics(t *testing.T, stderr string) string {
	t.Helper()
	before, tail, found := strings.Cut(stderr, "tunnel log tail:\n")
	if !found {
		return stderr
	}
	_, after, closed := strings.Cut(tail, "end of tunnel log tail\n")
	if !closed {
		t.Fatalf("unclosed tunnel log tail: %s", stderr)
	}
	return before + after
}

func TestDaemonTextAndSuccessProcess(t *testing.T) {
	for _, tc := range []struct {
		mode string
		exit int
	}{{"handshake", 4}, {"ready", 0}} {
		t.Run(tc.mode, func(t *testing.T) {
			home := t.TempDir()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDaemonParent$")
			cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "AGR_TEST_DAEMON_PARENT=1", "AGR_TEST_DAEMON_MODE="+tc.mode, "AGR_TEST_DAEMON_OUTPUT=text", "AGR_TEST_DAEMON_DEBUG=1")
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err := cmd.Run()
			if tc.exit == 0 {
				if err != nil || !strings.Contains(stderr.String(), "connected to ins-test") {
					t.Fatalf("result=%v %s", err, stderr.String())
				}
				return
			}
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != tc.exit || stdout.Len() != 0 {
				t.Fatalf("exit=%v stdout=%s stderr=%s", err, &stdout, &stderr)
			}
			parent := parentDiagnostics(t, stderr.String())
			if strings.Count(parent, "Debug: error=") != 1 || strings.Count("\n"+parent, "\nError: ") != 1 || !strings.Contains(parent, "Code: TUNNEL_AUTH_FAILED") || !strings.Contains(parent, "LogPath:") {
				t.Fatalf("stderr=%s", stderr.String())
			}
		})
	}
}

func TestDaemonEndpointProcess(t *testing.T) {
	for _, tc := range []struct {
		name, file, env, flag, want string
		emptyFlag                   bool
	}{
		{"default", "", "", "", "ags.tencentcloudapi.com", false},
		{"file", "file.example.test", "", "", "file.example.test", false},
		{"env_over_file", "file.example.test", "env.example.test", "", "env.example.test", false},
		{"flag", "", "", "flag.example.test", "flag.example.test", false},
		{"flag_over_file", "file.example.test", "", "flag.example.test", "flag.example.test", false},
		{"flag_over_env_and_file", "file.example.test", "env.example.test", "flag.example.test", "flag.example.test", false},
		{"empty_flag_over_file", "file.example.test", "", "", "ags.tencentcloudapi.com", true},
		{"empty_flag_over_env", "", "env.example.test", "", "ags.tencentcloudapi.com", true},
		{"empty_flag_over_env_and_file", "file.example.test", "env.example.test", "", "ags.tencentcloudapi.com", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if err := os.MkdirAll(filepath.Join(home, ".agr"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, ".agr", "config.toml"), []byte(fmt.Sprintf("cloud_endpoint = %q\n", tc.file)), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDaemonParent$")
			cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "AGR_TEST_DAEMON_PARENT=1", "AGR_TEST_DAEMON_MODE=handshake", "AGR_TEST_DAEMON_OUTPUT=json", "AGR_TEST_DAEMON_DEBUG=1", "AGR_CLOUD_ENDPOINT="+tc.env, "AGR_TEST_ENDPOINT_FLAG="+tc.flag, "AGR_TEST_EXPECT_ENDPOINT="+tc.want)
			if tc.emptyFlag {
				cmd.Env = append(cmd.Env, "AGR_TEST_ENDPOINT_FLAG_SET=1")
			}
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			var exit *exec.ExitError
			if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 4 {
				t.Fatalf("exit=%v stdout=%s stderr=%s", err, &stdout, &stderr)
			}
			var envelope output.Envelope
			if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil || envelope.Failure == nil || envelope.Failure.Code != "TUNNEL_AUTH_FAILED" {
				t.Fatalf("unexpected result: %s (%v)", &stdout, err)
			}
		})
	}
}

func registeredDef(t *testing.T, id string) command.Def {
	t.Helper()
	registry, err := commands.Registry()
	if err != nil {
		t.Fatal(err)
	}
	def, ok := registry.Lookup(id)
	if !ok {
		t.Fatalf("missing command %s", id)
	}
	return def
}

// Use the strict agr binary for both sides of the private readiness protocol.
func TestMobileConnectSDKFailure(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		t.Skip("platform certificate store does not use SSL_CERT_FILE")
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ InstanceID string }
		if r.Header.Get("X-TC-Action") != "AcquireSandboxInstanceToken" || json.NewDecoder(r.Body).Decode(&req) != nil || req.InstanceID != "ins-unittest" {
			t.Errorf("unexpected token request: %s %+v", r.Header.Get("X-TC-Action"), req)
		}
		_, _ = io.WriteString(w, `{"Response":{"Error":{"Code":"AuthFailure.SignatureFailure","Message":"denied"},"RequestId":"req-token"}}`)
	}))
	defer server.Close()
	home := t.TempDir()
	cert := filepath.Join(home, "server.pem")
	if err := os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	adb := filepath.Join(home, "adb")
	if err := os.WriteFile(adb, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	env := append(credentialFreeEnv(home), "SSL_CERT_FILE="+cert, "ADB_PATH="+adb,
		"TENCENTCLOUD_SECRET_ID=fixture-id", "TENCENTCLOUD_SECRET_KEY=fixture-key",
		"AGR_NON_INTERACTIVE=1", "AGR_CLOUD_ENDPOINT="+strings.TrimPrefix(server.URL, "https://"))
	got := execAgr(t, env, "instance", "mobile", "connect", "ins-unittest", "-o", "json")
	logData, err := os.ReadFile(filepath.Join(home, ".agr", "tunnel-ins-unittest.log"))
	if err != nil || strings.Contains(got.stderr+string(logData), "panic:") || got.exitCode != 4 {
		t.Fatalf("connect: %+v child log=%s (%v)", got, logData, err)
	}
	var result envelope
	if json.Unmarshal([]byte(got.stdout), &result) != nil || result.Status != "failed" || result.Failure == nil ||
		result.Failure.Code != "AuthFailure.SignatureFailure" || strings.Contains(got.stdout, "sdk_code") || strings.Contains(got.stdout, "SDKCode") {
		t.Fatalf("unexpected public failure: %s", got.stdout)
	}
}
