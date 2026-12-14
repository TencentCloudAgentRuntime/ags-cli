package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/testchannel"
)

func checkMCPReadOnlySet(t *testing.T, schemas []CommandSchema) {
	t.Helper()
	want := strings.Fields(`
 apikey.list config.path config.show credential.provider.get credential.provider.list credential.secret.list
 deployment.get deployment.list doctor event.list gpu.group.list gpu.resource.list gpu.spec.list
 identity.get identity.list instance.get instance.list instance.lookup instance.mobile.list instance.snapshot.list
 pre-cache-image-cleanup-policy.list pre-cache-image-task.get pre-cache-image-task.list
 registry.audit-log.list registry.get registry.list registry.record.get registry.record.list
 registry.record.preview registry.record.version.list registry.skill-package.download-url
 session.event.list session.get session.list session.space.get session.space.list status tool.get tool.list version`)
	if apimeta.ActiveChannel() == apimeta.Preview {
		want = append(want, strings.Fields(`
  harness.engine.list harness.get harness.list harness.revision.diff harness.revision.get harness.revision.list
  harness.status harness.tool.get harness.tool.list model-provider.get model-provider.list
  model-provider.revision.get model-provider.revision.list volume-template.list volume.list`)...)
	}
	var got []string
	for _, s := range schemas {
		if mcpReadOnlyAllowed(s) {
			got = append(got, s.Name)
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("audit read-only command changes\ngot  %v\nwant %v", got, want)
	}
}

func TestMCPReadOnlySet(t *testing.T) {
	testchannel.Both(t, func(t *testing.T) {
		registry, err := commands.Registry()
		if err != nil {
			t.Fatal(err)
		}
		var schemas []CommandSchema
		for def := range registry.All() {
			if !def.Spec.Hidden {
				schemas = append(schemas, schemaFromDef(def))
			}
		}
		for _, def := range builtinSchemaDefs {
			schemas = append(schemas, schemaFromDef(def))
		}
		checkMCPReadOnlySet(t, schemas)
	})
}

func connectMCP(t *testing.T, catalog schemaCatalog, readOnly bool) *mcp.ClientSession {
	t.Helper()
	return connectMCPServer(t, newMCPServer(catalog, readOnly))
}

func connectMCPServer(t *testing.T, server *mcp.Server) *mcp.ClientSession {
	t.Helper()
	a, b := mcp.NewInMemoryTransports()
	ss, err := server.Connect(t.Context(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), b, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func TestMCPToolList(t *testing.T) {
	for _, ro := range []bool{false, true} {
		cs := connectMCP(t, schemaCatalog{}, ro)
		info := cs.InitializeResult()
		if info.ServerInfo.Name != "agr" || !strings.Contains(info.Instructions, string(apimeta.ActiveChannel())) || strings.Contains(info.Instructions, "--read-only") != ro {
			t.Fatal(info)
		}
		list, err := cs.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(list)
		if err != nil || len(raw) >= 8192 {
			t.Fatalf("tools/list: %v, %d bytes", err, len(raw))
		}
		t.Logf("read-only=%t tools/list result: %d bytes", ro, len(raw))
		var names []string
		for _, tool := range list.Tools {
			names = append(names, tool.Name)
			a := tool.Annotations
			if tool.OutputSchema != nil || a == nil || a.OpenWorldHint == nil {
				t.Fatal(tool)
			}
			if tool.Name == "agr_run" {
				if a.ReadOnlyHint != ro || !*a.OpenWorldHint || a.DestructiveHint == nil || *a.DestructiveHint == ro {
					t.Fatal(a)
				}
			} else if !a.ReadOnlyHint || !a.IdempotentHint || *a.OpenWorldHint {
				t.Fatal(a)
			}
		}
		slices.Sort(names)
		if strings.Join(names, " ") != "agr_discover agr_explain agr_run agr_schema" {
			t.Fatal(names)
		}
	}
}

type mcpArgs = map[string]any

func callMCP(t *testing.T, cs *mcp.ClientSession, name string, args mcpArgs, code string) mcpArgs {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil || len(res.Content) != 1 || res.IsError != (code != "") {
		t.Fatalf("%s %v: error=%v result=%+v", name, args, err, res)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	var data mcpArgs
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	if err := dec.Decode(&data); err != nil || !reflect.DeepEqual(data, res.StructuredContent) {
		t.Fatalf("%s %v: text %s structured %+v", name, args, text, res.StructuredContent)
	}
	if name != "agr_discover" && data["SchemaVersion"] != "agr.v1" {
		t.Fatal(text)
	}
	if code != "" && (data["Status"] != "failed" || data["Failure"].(mcpArgs)["Code"] != code) {
		t.Fatalf("want %s: %s", code, text)
	}
	if apimeta.ActiveChannel() == apimeta.Preview {
		if data["Meta"].(mcpArgs)["Channel"] != "preview" || !slices.Contains(data["Warnings"].([]any), any(output.PreviewNotice)) {
			t.Fatal(text)
		}
	} else if strings.Contains(text, "AGR_UNSTABLE_PREVIEW") || strings.Contains(text, output.PreviewNotice) || strings.Contains(text, `"Channel":"preview"`) {
		t.Fatalf("stable leak: %s", text)
	}
	return data
}

func TestMCPTools(t *testing.T) {
	testchannel.Isolated(t, func(t *testing.T) {
		registry, err := commands.Registry()
		if err != nil {
			t.Fatal(err)
		}
		if err := AttachCommandRegistry(registry); err != nil {
			t.Fatal(err)
		}
		if err := MaterializeAll(); err != nil {
			t.Fatal(err)
		}
		catalog := buildSchemaCatalog(rootCmd)
		checkMCPReadOnlySet(t, catalog.Ordered)
		installRegistrySpinnerGlobals(t)
		t.Setenv("HOME", t.TempDir())
		t.Setenv("USERPROFILE", t.TempDir())
		installMCPCloud(t)
		cs := connectMCP(t, catalog, false)
		ro := connectMCP(t, catalog, true)
		t.Run("discover", func(t *testing.T) { testMCPDiscover(t, cs, ro) })
		t.Run("metadata", func(t *testing.T) { testMCPMetadata(t, cs) })
		t.Run("run", func(t *testing.T) { testMCPRun(t, cs) })
		t.Run("blocked", func(t *testing.T) { testMCPBlocked(t, cs, ro) })
		t.Run("deletes", func(t *testing.T) { testMCPDeletes(t, cs) })
		t.Run("array flags", func(t *testing.T) { testMCPArrayFlags(t, cs) })
		t.Run("secret scope", func(t *testing.T) { testMCPSecretScope(t, cs) })
		t.Run("wire", func(t *testing.T) { testMCPWire(t, cs) })
		t.Run("cancellation", func(t *testing.T) { testMCPCancellation(t, catalog) })
		t.Run("read-only tunnels", func(t *testing.T) { testMCPReadOnlyTunnels(t, ro) })
		if apimeta.ActiveChannel() == apimeta.Preview {
			t.Run("concurrent preview", func(t *testing.T) { testMCPConcurrentPreview(t, cs) })
		}
		t.Run("concurrent", func(t *testing.T) {
			var wg sync.WaitGroup
			for i := range 16 {
				wg.Go(func() {
					for _, call := range []mcp.CallToolParams{
						{Name: "agr_run", Arguments: mcpArgs{"command": "i.ls", "flags": mcpArgs{"limit": i + 1}}},
						{Name: "agr_schema", Arguments: mcpArgs{"command": "i.ls"}},
						{Name: "agr_discover", Arguments: mcpArgs{"limit": 1}},
						{Name: "agr_explain", Arguments: mcpArgs{"code": "INVALID_USAGE"}},
						{Name: "agr_run", Arguments: mcpArgs{"command": "instance.list", "flags": mcpArgs{"limit": -1}}},
					} {
						result, err := cs.CallTool(t.Context(), &call)
						if err != nil || result.StructuredContent == nil {
							t.Errorf("%s result=%v error=%v", call.Name, result, err)
							return
						}
						data := result.StructuredContent.(mcpArgs)
						if result.IsError {
							if call.Name != "agr_run" || data["Failure"].(mcpArgs)["Code"] != "INVALID_PAGINATION" {
								t.Errorf("unexpected failure %v", data)
							}
						} else if call.Name == "agr_run" && fmt.Sprint(data["Data"].(mcpArgs)["Pagination"].(mcpArgs)["Limit"]) != fmt.Sprint(i+1) {
							t.Errorf("shared flag state: %v", data)
						}
					}
				})
			}
			wg.Wait()
		})
	})
}

func installMCPCloud(t *testing.T) {
	t.Helper()
	installMCPHandler(t, func(w http.ResponseWriter, r *http.Request) {
		var body mcpArgs
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		switch action := r.Header.Get("X-TC-Action"); action {
		case "DescribeSandboxInstanceList":
			if body["NextToken"] != nil && (body["NextToken"] != "-abc" || body["NeedTotalCount"] != false || body["MaxResults"] != float64(2) || !reflect.DeepEqual(body["InstanceIds"], []any{"i1", "i2"})) {
				t.Errorf("flags: %v", body)
			}
			fmt.Fprint(w, `{"Response":{"InstanceSet":[{"InstanceId":"ins-list"}],"TotalCount":1}}`)
		case "StartSandboxInstance":
			if body["ToolId"] != "sdt-test" || !reflect.DeepEqual(body["CustomConfiguration"], mcpArgs{"Image": "test"}) {
				t.Errorf("create: %v", body)
			}
			fmt.Fprint(w, `{"Response":{"Instance":{"InstanceId":"ins-new","AuthMode":"NONE"}}}`)
		case "DescribeHarnessEngineList":
			fmt.Fprint(w, `{"Response":{"HarnessEngineSet":[]}}`)
		default:
			t.Errorf("unexpected action %s", action)
		}
	})
}

func installMCPHandler(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	endpoint := config.GetCloudEndpointRaw()
	t.Cleanup(func() { config.SetCloudEndpoint(endpoint) })
	t.Cleanup(server.Close)
	old := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = old })
	config.SetCloudEndpoint(strings.TrimPrefix(server.URL, "https://"))
	config.SetSecretID("mock-id")
	config.SetSecretKey("mock-key")
	config.SetToken("")
}

func testMCPDiscover(t *testing.T, cs, ro *mcp.ClientSession) {
	d := callMCP(t, cs, "agr_discover", mcpArgs{"group": "instance", "query": "LIST", "limit": 1}, "")
	if d["Returned"] != json.Number("1") || d["TotalMatched"] == json.Number("1") || d["ReadOnlyMode"] != false || d["Channel"] != string(apimeta.ActiveChannel()) {
		t.Fatal(d)
	}
	for _, session := range []*mcp.ClientSession{cs, ro} {
		data := callMCP(t, session, "agr_discover", mcpArgs{"limit": 999, "read_only": session == cs}, "")
		if data["ReadOnlyMode"] != (session == ro) {
			t.Fatal(data)
		}
		var names []string
		for _, item := range data["Commands"].([]any) {
			c := item.(mcpArgs)
			if c["ReadOnlyAllowed"] != true || c["Mutation"] != false {
				t.Fatal(c)
			}
			names = append(names, c["Name"].(string))
		}
		if !slices.Contains(names, "instance.list") || slices.Contains(names, "harness.engine.list") != (apimeta.ActiveChannel() == apimeta.Preview) {
			t.Fatal(names)
		}
	}
	d = callMCP(t, cs, "agr_discover", mcpArgs{"limit": -1}, "")
	if d["Returned"] != json.Number("50") {
		t.Fatal(d)
	}
	d = callMCP(t, cs, "agr_discover", mcpArgs{"limit": 200}, "")
	for _, item := range d["Commands"].([]any) {
		switch item.(mcpArgs)["Name"] {
		case "instance", "help", "completion", "config.set", "instance.mobile.tunnel", "mcp", "schema", "explain", "init", "update":
			t.Fatal(item)
		}
	}
	d = callMCP(t, cs, "agr_discover", mcpArgs{"group": "instance", "query": "ls"}, "")
	if !slices.ContainsFunc(d["Commands"].([]any), func(c any) bool { return c.(mcpArgs)["Name"] == "instance.list" }) {
		t.Fatal(d)
	}
}

func testMCPMetadata(t *testing.T, cs *mcp.ClientSession) {
	for _, name := range []string{"agr instance list", " i  ls ", "instance.list"} {
		d := callMCP(t, cs, "agr_schema", mcpArgs{"command": name}, "")
		extra := d["Meta"].(mcpArgs)["Extra"].(mcpArgs)
		if extra["McpRunnable"] != true || extra["McpReadOnlyAllowed"] != true || d["Data"].(mcpArgs)["Name"] != "instance.list" {
			t.Fatal(d)
		}
	}
	for _, tool := range []string{"agr_schema", "agr_run"} {
		for _, id := range []string{"unknown.command", "instance.mobile.tunnel", "harness.engine.list"} {
			if id == "harness.engine.list" && apimeta.ActiveChannel() == apimeta.Preview {
				callMCP(t, cs, tool, mcpArgs{"command": id}, "")
				continue
			}
			d := callMCP(t, cs, tool, mcpArgs{"command": id}, "INVALID_USAGE")
			if d["Failure"].(mcpArgs)["Message"] != "unknown command: "+id {
				t.Fatal(d)
			}
		}
	}
	for _, code := range []string{"MCP_COMMAND_BLOCKED", "exit-codes", "NO_SUCH_CODE"} {
		d := callMCP(t, cs, "agr_explain", mcpArgs{"code": code}, "")
		data := d["Data"].(mcpArgs)
		if code == "exit-codes" && len(data) == 0 || code == "MCP_COMMAND_BLOCKED" && data["ExitCode"] != json.Number("2") || code == "NO_SUCH_CODE" && !strings.Contains(data["Meaning"].(string), "Unknown error code") {
			t.Fatal(data)
		}
	}
}

func testMCPRun(t *testing.T, cs *mcp.ClientSession) {
	for _, name := range []string{"version", "status", "doctor", "config.path", "config.show"} {
		callMCP(t, cs, "agr_run", mcpArgs{"command": name}, "")
		callMCP(t, cs, "agr_run", mcpArgs{"command": name, "flags": mcpArgs{"unused": nil}}, "INVALID_USAGE")
		callMCP(t, cs, "agr_run", mcpArgs{"command": name, "request": mcpArgs{}}, "INVALID_USAGE")
		callMCP(t, cs, "agr_run", mcpArgs{"command": name, "stdin": "x"}, "INVALID_USAGE")
	}
	callMCP(t, cs, "agr_run", mcpArgs{"command": "instance.list", "flags": mcpArgs{"instance-ids": []any{"i1", nil}}}, "INVALID_USAGE")
	callMCP(t, cs, "agr_run", mcpArgs{"command": "instance.list", "flags": mcpArgs{"limit": nil}}, "INVALID_USAGE")
	d := callMCP(t, cs, "agr_run", mcpArgs{"command": "agr i ls", "flags": mcpArgs{"instance-ids": []string{"i1", "i2"}, "max-results": 2, "need-total-count": false, "next-token": "-abc"}}, "")
	if d["Command"] != "instance.list" || !strings.Contains(fmt.Sprint(d["Data"]), "ins-list") {
		t.Fatal(d)
	}
	for _, args := range []mcpArgs{
		{"command": "instance.create", "request": mcpArgs{"ToolId": "sdt-test", "CustomConfiguration": mcpArgs{"Image": "test"}}},
		{"command": "instance.create", "flags": mcpArgs{"tool-id": "sdt-test", "custom-configuration": mcpArgs{"Image": "test"}}},
		{"command": "instance.create", "flags": mcpArgs{"request": "-"}, "stdin": `{"ToolId":"sdt-test","CustomConfiguration":{"Image":"test"}}`},
	} {
		d := callMCP(t, cs, "agr_run", args, "")
		if !strings.Contains(fmt.Sprint(d["Meta"]), "ins-new") {
			t.Fatal(d)
		}
	}
	for _, tc := range []struct {
		args   mcpArgs
		want   string
		failed bool
	}{
		{mcpArgs{"command": "instance.list", "jq": ".Data.Items[0].InstanceId"}, "ins-list\n", false},
		{mcpArgs{"command": "instance.list", "flags": mcpArgs{"limit": -1}, "jq": ".Failure.Code"}, "INVALID_PAGINATION\n", true},
	} {
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "agr_run", Arguments: tc.args})
		if err != nil || res.IsError != tc.failed || res.StructuredContent != nil || res.Content[0].(*mcp.TextContent).Text != tc.want {
			t.Fatalf("%+v %v", res, err)
		}
	}
	callMCP(t, cs, "agr_run", mcpArgs{"command": "version", "jq": "["}, "INVALID_JQ_EXPRESSION")
	callMCP(t, cs, "agr_run", mcpArgs{"command": "instance.exec", "args": []string{"--", "-remote"}}, "MISSING_INSTANCE")
	callMCP(t, cs, "agr_run", mcpArgs{"command": "instance.list", "flags": mcpArgs{"limit": -1}}, "INVALID_PAGINATION")
}

func testMCPBlocked(t *testing.T, cs, ro *mcp.ClientSession) {
	for _, name := range strings.Fields("instance mcp help init update completion config.set schema explain instance.login") {
		callMCP(t, cs, "agr_run", mcpArgs{"command": name}, "MCP_COMMAND_BLOCKED")
	}
	for _, flag := range strings.Fields("o output config region domain cloud-endpoint secret-id secret-key token jq non-interactive no-color debug debug-log help h version v t bogus") {
		d := callMCP(t, cs, "agr_run", mcpArgs{"command": "instance.list", "flags": mcpArgs{flag: "x"}}, "INVALID_USAGE")
		if flag == "jq" && !strings.Contains(d["Failure"].(mcpArgs)["Hint"].(string), "top-level") {
			t.Fatal(d)
		}
	}
	for _, args := range []mcpArgs{
		{"args": []string{"--limit=1"}}, {"flags": mcpArgs{"limit": 1.5}}, {"flags": mcpArgs{"--request": "{}"}, "request": mcpArgs{}},
	} {
		args["command"] = "instance.list"
		callMCP(t, cs, "agr_run", args, "INVALID_USAGE")
	}
	callMCP(t, ro, "agr_run", mcpArgs{"command": "instance.list"}, "")
	for _, name := range strings.Fields("instance.create api.call instance.code.run instance.exec instance.file.download instance.mobile.adb instance.mobile.connect instance.mobile.disconnect credential.oauth2.acquire credential.oauth2.complete credential.secret.get instance.browser.vnc harness.endpoint") {
		if name == "harness.endpoint" && apimeta.ActiveChannel() != apimeta.Preview {
			continue
		}
		d := callMCP(t, ro, "agr_run", mcpArgs{"command": name}, "MCP_COMMAND_BLOCKED")
		if !strings.Contains(d["Failure"].(mcpArgs)["Message"].(string), "--read-only") {
			t.Fatal(d)
		}
	}
	for _, flag := range []string{"--request", "filters"} {
		callMCP(t, ro, "agr_run", mcpArgs{"command": "instance.list", "flags": mcpArgs{flag: "@missing"}}, "MCP_COMMAND_BLOCKED")
	}
	callMCP(t, ro, "agr_run", mcpArgs{"command": "instance.mobile.list", "flags": mcpArgs{"prune": true}}, "MCP_COMMAND_BLOCKED")
}

func testMCPWire(t *testing.T, cs *mcp.ClientSession) {
	var calls atomic.Int32
	var body atomic.Value
	var actionName atomic.Value
	installMCPHandler(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var fields map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&fields); err != nil {
			t.Error(err)
		}
		body.Store(fields)
		actionName.Store(r.Header.Get("X-TC-Action"))
		switch action := r.Header.Get("X-TC-Action"); action {
		case "DeleteManagedSecret":
			fmt.Fprint(w, `{"Response":{}}`)
		case "DescribeSandboxSnapshotList":
			fmt.Fprint(w, `{"Response":{"SnapshotSet":[],"TotalCount":9007199254740993}}`)
		case "StartSandboxInstance":
			fmt.Fprint(w, `{"Response":{"Instance":{"InstanceId":"ins-jq","AuthMode":"NONE"}}}`)
		default:
			t.Errorf("unexpected action %s", action)
		}
	})
	for _, tc := range []struct {
		name       string
		value      any
		code, want string
	}{
		{"omitted", nil, "", ""}, {"null", nil, "INVALID_USAGE", ""}, {"empty", "", "INVALID_REQUEST_INPUT", ""}, {"valid", "valid", "", `"valid"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flags := mcpArgs{"credential-provider-id": "agc-1", "user-id": "user-1"}
			if tc.name != "omitted" {
				flags["scope"] = tc.value
			}
			calls.Store(0)
			callMCP(t, cs, "agr_run", mcpArgs{"command": "credential.secret.delete", "flags": flags}, tc.code)
			if tc.code != "" {
				if calls.Load() != 0 {
					t.Fatal("invalid scope reached cloud")
				}
			} else if calls.Load() != 1 || actionName.Load() != "DeleteManagedSecret" || string(body.Load().(map[string]json.RawMessage)["Scope"]) != tc.want {
				t.Fatalf("calls=%d body=%s", calls.Load(), body.Load())
			}
		})
	}
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "agr_run", Arguments: mcpArgs{"command": "instance.snapshot.list", "jq": ".Data.TotalCount"}})
	if err != nil || res.IsError || res.Content[0].(*mcp.TextContent).Text != "9007199254740993\n" {
		t.Errorf("snapshot count: %+v %v", res, err)
	}
	const offset = 9007199254740993
	for _, args := range []mcpArgs{{"flags": mcpArgs{"offset": int64(offset)}}, {"request": mcpArgs{"Offset": int64(offset)}}} {
		calls.Store(0)
		args["command"] = "instance.snapshot.list"
		callMCP(t, cs, "agr_run", args, "")
		if calls.Load() != 1 || actionName.Load() != "DescribeSandboxSnapshotList" || string(body.Load().(map[string]json.RawMessage)["Offset"]) != "9007199254740993" {
			t.Errorf("calls=%d body=%s", calls.Load(), body.Load())
		}
	}
	calls.Store(0)
	callMCP(t, cs, "agr_run", mcpArgs{"command": "instance.snapshot.list", "flags": mcpArgs{"offset": json.Number("1e21")}}, "INVALID_USAGE")
	if calls.Load() != 0 {
		t.Fatal("out-of-range offset reached cloud")
	}
	for _, expr := range []string{"[", "missing_function", ".Data + 1"} {
		d := callMCP(t, cs, "agr_run", mcpArgs{"command": "instance.create", "flags": mcpArgs{"tool-id": "sdt-test"}, "jq": expr}, "INVALID_JQ_EXPRESSION")
		if expr != ".Data + 1" {
			if calls.Load() != 0 {
				t.Errorf("jq %s caused %d writes", expr, calls.Load())
			}
			continue
		}
		if calls.Load() != 1 || d["Data"] == nil || d["Data"].(mcpArgs)["InstanceId"] != "ins-jq" || d["Meta"].(mcpArgs)["Effects"].([]any)[0].(mcpArgs)["Id"] != "ins-jq" || d["Failure"].(mcpArgs)["Details"].(mcpArgs)["OriginalStatus"] != "succeeded" {
			t.Fatalf("calls=%d envelope=%v", calls.Load(), d)
		}
	}
}

func testMCPCancellation(t *testing.T, catalog schemaCatalog) {
	for _, name := range []string{"instance.exec", "instance.code.run"} {
		for _, policy := range []string{"default", "never", "cancel-stop-failure", "token-stop-failure"} {
			t.Run(name+"/"+policy, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				var starts, tokens, stops atomic.Int32
				installMCPHandler(t, func(w http.ResponseWriter, r *http.Request) {
					var body struct{ InstanceId string }
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					switch a := r.Header.Get("X-TC-Action"); a {
					case "StartSandboxInstance":
						starts.Add(1)
						fmt.Fprint(w, `{"Response":{"Instance":{"InstanceId":"ins-temp"}}}`)
					case "AcquireSandboxInstanceToken":
						tokens.Add(1)
						if policy == "token-stop-failure" {
							fmt.Fprint(w, `{"Response":{"Error":{"Code":"UnauthorizedOperation","Message":"token denied"},"RequestId":"request-token"}}`)
							return
						}
						cancel() // Client cancellation sends notifications/cancelled.
						select {
						case <-r.Context().Done():
						case <-time.After(5 * time.Second):
							t.Error("token request not cancelled")
						}
					case "StopSandboxInstance":
						if body.InstanceId != "ins-temp" {
							t.Errorf("stopped wrong instance %q", body.InstanceId)
						}
						stops.Add(1)
						if strings.HasSuffix(policy, "stop-failure") {
							fmt.Fprint(w, `{"Response":{"Error":{"Code":"UnauthorizedOperation","Message":"cleanup denied mock-key https://example.com/?token=private"}}}`)
							return
						}
						fmt.Fprint(w, `{"Response":{}}`)
					default:
						t.Errorf("unexpected action %s", a)
					}
				})
				server := newMCPServer(catalog, false)
				done := make(chan mcp.Result, 1)
				server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
					return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
						res, err := next(ctx, method, req)
						if method == "tools/call" {
							done <- res
						}
						return res, err
					}
				})
				cs := connectMCPServer(t, server)
				flags := mcpArgs{"create-temp-instance": true, "tool-id": "sdt-test"}
				args := mcpArgs{"command": name, "flags": flags}
				if name == "instance.exec" {
					args["args"] = []string{"--", "true"}
				} else {
					flags["code"] = "pass"
				}
				wantStops := int32(1)
				if policy == "never" {
					flags["cleanup"] = policy
					wantStops = 0
				}
				_, _ = cs.CallTool(ctx, &mcp.CallToolParams{Name: "agr_run", Arguments: args})
				// The client can return before the server has finished cleanup.
				select {
				case got := <-done:
					if strings.HasSuffix(policy, "stop-failure") {
						res, ok := got.(*mcp.CallToolResult)
						if !ok || !res.IsError {
							t.Fatalf("expected tool failure: %+v", got)
						}
						env := res.StructuredContent.(mcpArgs)
						want := "CANCELED"
						if policy == "token-stop-failure" {
							want = "UnauthorizedOperation"
						}
						f := env["Failure"].(mcpArgs)
						if env["Status"] != "failed" || f["Code"] != want || f["Details"].(mcpArgs)["InstanceId"] != "ins-temp" || (want == "UnauthorizedOperation" && (f["Message"] != "token denied" || f["Fix"] != "agr init / agr doctor")) {
							t.Fatalf("lost original failure: %v", env)
						}
						warnings := fmt.Sprint(env["Warnings"])
						if !strings.Contains(warnings, "ins-temp") || !strings.Contains(warnings, "cleanup failed") || !strings.Contains(warnings, "cleanup denied [REDACTED]") || strings.Contains(fmt.Sprint(env), "mock-key") || strings.Contains(fmt.Sprint(env), "private") {
							t.Fatalf("bad cleanup diagnostics: %v", env)
						}
						cleanup := env["Data"].(mcpArgs)["ExecutionContext"].(mcpArgs)["Cleanup"].(mcpArgs)
						if cleanup["Status"] != "failed" || !strings.Contains(fmt.Sprint(cleanup["Reason"]), "cleanup denied [REDACTED]") {
							t.Fatalf("cleanup: %v", cleanup)
						}
					}
				case <-time.After(6 * time.Second):
					t.Fatal("server did not finish")
				}
				if starts.Load() != 1 || tokens.Load() != 1 || stops.Load() != wantStops {
					t.Fatalf("starts=%d tokens=%d stops=%d", starts.Load(), tokens.Load(), stops.Load())
				}
			})
		}
	}
}

func testMCPConcurrentPreview(t *testing.T, cs *mcp.ClientSession) {
	var wg sync.WaitGroup
	for _, args := range []mcpArgs{
		{"command": "harness.create", "flags": mcpArgs{"dry-run": true, "name": "a", "engine": "pi", "engine-version": "1.3.0", "model": "mp-a:hy3", "role-arn": "r", "subnet-id": "subnet-1", "security-group-id": "sg-1"}},
		{"command": "harness.update", "args": []string{"hns-test"}, "flags": mcpArgs{"dry-run": true, "skill": ""}},
		{"command": "model-provider.update", "args": []string{"mp-test"}, "flags": mcpArgs{"dry-run": true, "model": "hy3"}},
	} {
		for range 32 {
			wg.Go(func() {
				res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "agr_run", Arguments: args})
				if err != nil || res.IsError || res.StructuredContent == nil || res.StructuredContent.(mcpArgs)["Data"].(mcpArgs)["DryRun"] != true {
					t.Errorf("%s: %v %+v", args["command"], err, res)
				}
			})
		}
	}
	wg.Wait()
}

func testMCPReadOnlyTunnels(t *testing.T, ro *mcp.ClientSession) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := filepath.Join(home, ".agr")
	path := filepath.Join(dir, "tunnels.json")
	args := mcpArgs{"command": "instance.mobile.list"}
	for _, name := range []string{"version", "instance.mobile.list", "doctor"} {
		callMCP(t, ro, "agr_run", mcpArgs{"command": name}, "")
		if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
			t.Fatalf("%s changed home: %v %v", name, entries, err)
		}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ data, code string }{{`{"dead":{"pid":99999999}}`, ""}, {"{", "INTERNAL_ERROR"}} {
		if err := os.WriteFile(path, []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		before, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		d := callMCP(t, ro, "agr_run", args, tc.code)
		if tc.code == "" && d["Data"].(mcpArgs)["Total"] != json.Number("0") {
			t.Fatal(d)
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != tc.data {
			t.Fatalf("contents changed: %s %v", data, err)
		}
		after, err := os.Stat(path)
		if err != nil || !before.ModTime().Equal(after.ModTime()) || !os.SameFile(before, after) {
			t.Fatal("file replaced or modified")
		}
		files, err := os.ReadDir(dir)
		if err != nil || len(files) != 1 || files[0].Name() != "tunnels.json" {
			t.Fatalf("store directory changed: %v %v", files, err)
		}
	}
}

func TestMCPIntegerFlags(t *testing.T) {
	for _, tc := range []struct{ kind, value, want string }{
		{"int", "1e6", "1000000"}, {"int64", "1000000.0", "1000000"},
		{"int64", "1e21", ""}, {"uint", "-1", ""}, {"uint64", "1.5", ""},
		{"uint64", "18446744073709551615", "18446744073709551615"},
		{"uint64", "18446744073709551616", ""},
	} {
		got, err := mcpFlagValue(tc.kind, json.Number(tc.value))
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("%s %s: %q %v", tc.kind, tc.value, got, err)
		}
	}
}

func testMCPDeletes(t *testing.T, cs *mcp.ClientSession) {
	installMCPHandler(t, func(w http.ResponseWriter, r *http.Request) {
		var body struct{ InstanceId, ToolId string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if strings.Contains(body.InstanceId+body.ToolId, "bad") {
			fmt.Fprint(w, `{"Response":{"Error":{"Code":"UnauthorizedOperation","Message":"denied"}}}`)
			return
		}
		fmt.Fprint(w, `{"Response":{}}`)
	})
	for _, cmd := range []string{"instance.delete", "tool.delete"} {
		for _, tc := range []struct {
			ids     string
			deleted int
			failed  []any
		}{
			{"ok ok2", 2, nil}, {"bad", 0, []any{"bad"}}, {"bad bad2", 0, []any{"bad", "bad2"}}, {"ok bad", 1, []any{"bad"}},
		} {
			for _, jq := range []string{"", ".Data.Deleted"} {
				args := mcpArgs{"command": cmd, "args": strings.Fields(tc.ids), "jq": jq}
				res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "agr_run", Arguments: args})
				if err != nil || res.IsError != (tc.failed != nil) {
					t.Errorf("%v: result=%+v error=%v", args, res, err)
					continue
				}
				text := res.Content[0].(*mcp.TextContent).Text
				if jq != "" {
					if text != fmt.Sprintln(tc.deleted) || res.StructuredContent != nil {
						t.Errorf("%v: %q", args, text)
					}
					continue
				}
				env := res.StructuredContent.(mcpArgs)
				data := env["Data"].(mcpArgs)
				if fmt.Sprint(data["Deleted"]) != fmt.Sprint(tc.deleted) || (tc.failed == nil && env["Status"] != "succeeded") ||
					(tc.failed != nil && (env["Status"] != "partial" || env["Failure"].(mcpArgs)["Code"] != "PARTIAL_DELETE_FAILED" || !reflect.DeepEqual(data["FailedIds"], tc.failed))) {
					t.Errorf("%v: %s", args, text)
				}
			}
		}
	}
}

func testMCPArrayFlags(t *testing.T, cs *mcp.ClientSession) {
	var calls atomic.Int32
	installMCPHandler(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body mcpArgs
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if r.Header.Get("X-TC-Action") != "UpdateWorkloadIdentity" || body["Name"] != "rename" || !reflect.DeepEqual(body["AllowedOAuth2ReturnUrls"], []any{"https://example.com/cb"}) || !reflect.DeepEqual(body["Tags"], []any{mcpArgs{"Key": "k", "Value": "v"}}) {
			t.Errorf("unexpected update: %v", body)
		}
		fmt.Fprint(w, `{"Response":{}}`)
	})
	flags := mcpArgs{"name": "rename", "allowed-oauth2-return-urls": []string{}, "tags": []string{}}
	args := mcpArgs{"command": "identity.update", "args": []string{"wi-1"}, "flags": flags}
	for _, key := range []string{"allowed-oauth2-return-urls", "tags"} {
		env := callMCP(t, cs, "agr_run", args, "INVALID_USAGE")
		f := env["Failure"].(mcpArgs)
		if f["Message"] != "flag --"+key+" cannot be an empty array" || fmt.Sprint(f["Hint"]) != "Omit the flag to leave it unchanged." || calls.Load() != 0 {
			t.Fatalf("calls=%d %v", calls.Load(), env)
		}
		flags["allowed-oauth2-return-urls"] = []string{"https://example.com/cb"}
	}
	if reqEnv := callMCP(t, cs, "agr_run", mcpArgs{"command": "instance.list", "flags": mcpArgs{"instance-ids": []string{}}}, "INVALID_USAGE"); !strings.Contains(fmt.Sprint(reqEnv["Failure"].(mcpArgs)["Hint"]), "via 'request'") {
		t.Fatalf("expected request hint for SupportsRequest command: %v", reqEnv)
	}
	flags["tags"] = []string{"k=v"}
	callMCP(t, cs, "agr_run", args, "")
	if calls.Load() != 1 {
		t.Fatalf("calls=%d", calls.Load())
	}
}

func testMCPSecretScope(t *testing.T, cs *mcp.ClientSession) {
	args := mcpArgs{"command": "credential.secret.get", "flags": mcpArgs{"credential-provider-id": "agc-1", "workload-identity-token": "limit", "scope": "read"}}
	check := func(t *testing.T) {
		t.Helper()
		env := callMCP(t, cs, "agr_run", mcpArgs{"command": "instance.list", "flags": mcpArgs{"limit": -1}}, "INVALID_PAGINATION")
		if !strings.Contains(fmt.Sprint(env["Failure"].(mcpArgs)["Message"]), "--limit must be >= 0") {
			t.Errorf("unrelated request redacted: %v", env)
		}
	}
	t.Run("missing credentials", func(t *testing.T) {
		cfg := config.Get()
		original := cfg.Auth
		t.Cleanup(func() { cfg.Auth = original })
		cfg.Auth.SecretID, cfg.Auth.SecretKey = "", ""
		callMCP(t, cs, "agr_run", args, "MISSING_CLOUD_CREDENTIALS")
		check(t)
	})
	started, release := make(chan struct{}), make(chan struct{})
	installMCPHandler(t, func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		fmt.Fprint(w, `{"Response":{"Error":{"Code":"UnauthorizedOperation","Message":"invalid limit"}}}`)
	})
	var once sync.Once
	resume := func() { once.Do(func() { close(release) }) }
	defer resume()
	done := make(chan struct{})
	go func() {
		defer close(done)
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "agr_run", Arguments: args})
		if err != nil || !res.IsError || res.StructuredContent.(mcpArgs)["Failure"].(mcpArgs)["Message"] != "invalid [REDACTED]" {
			t.Errorf("secret response: %+v %v", res, err)
		}
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("secret request did not start")
	}

	check(t)
	resume()
	<-done
	check(t)
}
