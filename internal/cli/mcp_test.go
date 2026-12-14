package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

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
	a, b := mcp.NewInMemoryTransports()
	ss, err := newMCPServer(catalog, readOnly).Connect(t.Context(), a, nil)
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
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	}))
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
		callMCP(t, cs, "agr_run", mcpArgs{"command": name, "flags": mcpArgs{"unused": nil}}, "")
		callMCP(t, cs, "agr_run", mcpArgs{"command": name, "request": mcpArgs{}}, "INVALID_USAGE")
		callMCP(t, cs, "agr_run", mcpArgs{"command": name, "stdin": "x"}, "INVALID_USAGE")
	}
	callMCP(t, cs, "agr_run", mcpArgs{"command": "instance.list", "flags": mcpArgs{"instance-ids": []any{"i1", nil}}}, "INVALID_USAGE")
	d := callMCP(t, cs, "agr_run", mcpArgs{"command": "agr i ls", "flags": mcpArgs{"instance-ids": []string{"i1", "i2"}, "max-results": 2, "need-total-count": false, "next-token": "-abc", "limit": nil}}, "")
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
