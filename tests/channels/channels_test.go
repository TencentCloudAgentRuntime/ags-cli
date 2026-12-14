// Package channels exercises real generated binaries with nonempty overlays.
// All HTTP calls are signed with fake credentials and terminate on loopback.
package channels

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestRuntimeChannels(t *testing.T) {
	if testing.Short() {
		t.Skip("builds an isolated CLI fixture")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	for _, name := range []string{"go.mod", "go.sum", "api", "cmd", "internal", "tests/integ"} {
		err := filepath.WalkDir(filepath.Join(root, name), func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			dest := filepath.Join(work, rel)
			if entry.IsDir() {
				return os.MkdirAll(dest, 0755)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			return os.WriteFile(dest, data, 0644)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	write := func(name string, value any) {
		t.Helper()
		data, err := json.MarshalIndent(value, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(work, "api/ags/v20250920", name), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	// Fixture operations extend the real overlays: handwritten preview wrappers
	// depend on the generated descriptors of the checked-in preview contract.
	extend := func(name string, fixture any) {
		t.Helper()
		existing, err := os.ReadFile(filepath.Join(work, "api/ags/v20250920", name))
		if err != nil {
			t.Fatal(err)
		}
		var ops []any
		if err := json.Unmarshal(existing, &ops); err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(fixture)
		if err != nil {
			t.Fatal(err)
		}
		var added []any
		if err := json.Unmarshal(encoded, &added); err != nil {
			t.Fatal(err)
		}
		write(name, append(ops, added...))
	}
	member := func(name, kind, typ string) map[string]any {
		return map[string]any{"name": name, "type": kind, "member": typ, "required": false}
	}
	add := func(path string, value any) map[string]any {
		return map[string]any{"op": "add", "path": path, "value": value}
	}
	patch := []map[string]any{
		add("/objects/StartSandboxInstanceResponse/members/-", member("PreviewReceipt", "string", "string")),
		add("/objects/CreateSandboxToolRequest/members/-", member("PreviewObject", "object", "NetworkConfiguration")),
		add("/objects/CreateSandboxToolRequest/members/-", member("PreviewArray", "list", "NetworkConfiguration")),
		add("/objects/StartSandboxInstanceRequest/members/-", member("PreviewProbe", "string", "string")),
		add("/objects/StartSandboxInstanceRequest/members/-", member("PreviewNumber", "int", "int")),
		add("/objects/SandboxInstance/members/-", member("PreviewResult", "string", "string")),
		add("/objects/CustomConfiguration/members/-", member("PreviewNested", "string", "string")),
		add("/objects/CustomConfigurationDetail/members/-", member("PreviewNested", "string", "string")),
		add("/objects/CreateSandboxToolRequest/members/-", member("PreviewSetting", "string", "string")),
		add("/objects/SandboxTool/members/-", member("PreviewSetting", "string", "string")),
		add("/actions/PreviewProbe", map[string]any{"name": "Preview probe", "input": "PreviewProbeRequest", "output": "PreviewProbeResponse", "status": "online"}),
		add("/objects/PreviewProbeRequest", map[string]any{"type": "object", "members": []any{member("Value", "string", "string")}}),
		add("/objects/PreviewProbeResponse", map[string]any{"type": "object", "members": []any{member("Echo", "string", "string")}}),
	}
	// Change an existing field's parser and exclude an unrelated dedicated flag.
	// Stable keeps its original contract; preview must update all wrapper layers.
	baseData, err := os.ReadFile(filepath.Join(work, "api/ags/v20250920/api.json"))
	if err != nil {
		t.Fatal(err)
	}
	var originalBase map[string]any
	if err := json.Unmarshal(baseData, &originalBase); err != nil {
		t.Fatal(err)
	}
	members := originalBase["objects"].(map[string]any)["CreateSandboxToolRequest"].(map[string]any)["members"].([]any)
	descriptionIndex := -1
	for i, value := range members {
		if value.(map[string]any)["name"] == "Description" {
			descriptionIndex = i
			break
		}
	}
	if descriptionIndex < 0 {
		t.Fatal("Description fixture missing")
	}
	descriptionPath := "/objects/CreateSandboxToolRequest/members/" + strconv.Itoa(descriptionIndex)
	patch = append(patch,
		map[string]any{"op": "test", "path": descriptionPath, "value": members[descriptionIndex]},
		map[string]any{"op": "replace", "path": descriptionPath, "value": member("Description", "object", "NetworkConfiguration")},
	)

	extend("api.patch.json", patch)
	extend("mapping.patch.json", []any{map[string]any{"op": "test", "path": "/actions/CreateSandboxTool/fields/Description/inputs/0/type", "value": "string"}, map[string]any{"op": "replace", "path": "/actions/CreateSandboxTool/fields/Description/inputs/0/type", "value": "json"}, add("/actions/StartSandboxInstance/fields/ClientToken", map[string]any{"excluded": true}), add("/actions/PreviewProbe", map[string]any{"command": "workspace.probe", "request": "PreviewProbeRequest", "response": "PreviewProbeResponse", "status": "mapped"}), add("/actions/StartSandboxInstance/fields/PreviewProbe", map[string]any{"flag": "preview-probe-alias"})})
	extend("help.patch.json", []any{map[string]any{"op": "test", "path": "/commands/instance.create/fields/ClientToken/inputs", "value": map[string]any{"client-token": map[string]any{"usage": "Client token for duplicate creation protection"}}}, map[string]any{"op": "remove", "path": "/commands/instance.create/fields/ClientToken/inputs"}, add("/commands/workspace.probe", map[string]any{"short": "Preview module fixture"}), add("/commands/instance.create/fields/PreviewProbe", map[string]any{"description": "Preview input fixture"})})
	goRun := func(args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "go", args...)
		cmd.Dir = work
		cmd.Env = append(os.Environ(), "GOFLAGS=", "GOWORK=off")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go %v: %v\n%s", args, err, out)
		}
		return out
	}
	// Register a hand-written preview-only workflow alongside a generated module.
	handwritten := filepath.Join(work, "internal/commands/workspace")
	if err := os.MkdirAll(handwritten, 0755); err != nil {
		t.Fatal(err)
	}
	// A domain may contain both stable helpers and preview-only workflows.
	if err := os.WriteFile(filepath.Join(handwritten, "shared.go"), []byte("package workspace\nconst summary = \"Handwritten preview fixture\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	source := `package workspace
import (
 "context"
 "github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)
func PreviewDefs() []command.Def {
 return []command.Def{{
  Spec:command.Spec{ID:"workspace.local",Path:[]string{"workspace","local"},Use:"local",Short:summary,SupportsJSON:true},Source:command.SourceWorkflow,
  Build:func(deps command.Deps)(command.Runtime,error){return command.Runtime{Handler:command.HandlerFunc(func(ctx context.Context,req command.Request)(*command.Result,error){return &command.Result{Data:map[string]any{"Handwritten":true}},nil})},nil},
 }}
}
`
	if err := os.WriteFile(filepath.Join(handwritten, "command_preview.go"), []byte(source), 0644); err != nil {
		t.Fatal(err)
	}
	registry := filepath.Join(work, "internal/commands/registry.go")
	sourceBytes, err := os.ReadFile(registry)
	if err != nil {
		t.Fatal(err)
	}
	originalRegistry := sourceBytes
	sourceBytes = bytes.Replace(sourceBytes, []byte("import ("), []byte("import (\n \"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/workspace\""), 1)
	marker := []byte("return slices.Concat(")
	if !bytes.Contains(sourceBytes, marker) {
		t.Fatal("missing preview registration")
	}
	sourceBytes = bytes.Replace(sourceBytes, marker, []byte("return slices.Concat(workspace.PreviewDefs(), "), 1)
	if err := os.WriteFile(registry, sourceBytes, 0644); err != nil {
		t.Fatal(err)
	}
	goRun("run", "./cmd/internal/cobragen")
	goRun("run", "./cmd/internal/cobragen", "check")
	for _, channel := range []string{"stable", "preview"} {
		report := goRun("run", "./cmd/internal/apigen", "--channel", channel, "list-actions", "--json")
		if bytes.Contains(report, []byte("PreviewProbe")) != (channel == "preview") {
			t.Fatalf("maintenance report mixes channels: %s", report)
		}
	}
	// The fixture intentionally changes a stable parser and excludes a flag
	// in preview, so exercise contract-derived checks on both surfaces.
	goRun("test", "./internal/commands", "./cmd/agr", "-run", "TestRegistryIncludesAllKnownCommandModules|TestContract_")
	goRun("test", "./tests/integ", "-run", "TestSchema_RegistryInvariants")
	const stable, preview = "0", "1"
	executable := filepath.Join(work, "agr")
	if os.PathSeparator == '\\' {
		executable += ".exe"
	}
	goRun("build", "-buildvcs=false", "-o", executable, "./cmd/agr")
	var mu sync.Mutex
	var requests []map[string]any
	var invalidList bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") == "" || r.Header.Get("X-TC-Token") != "test-session" {
			t.Error("missing signature/session token")
		}
		var payload map[string]any
		decoder := json.NewDecoder(r.Body)
		decoder.UseNumber()
		if err := decoder.Decode(&payload); err != nil {
			t.Error(err)
		}
		action := r.Header.Get("X-TC-Action")
		payload["_action"] = action
		requests = append(requests, payload)
		instance := map[string]any{"InstanceId": "ssi-test", "Status": "RUNNING", "AuthMode": "NONE", "PreviewResult": "preserved", "ComputerConfiguration": map[string]any{"Future": json.Number("9007199254740993")}}
		tool := map[string]any{"ToolId": "sdt-source", "ToolType": "custom", "Status": "ACTIVE", "PreviewSetting": "inherited", "CustomConfiguration": map[string]any{"Image": "example/image", "PreviewNested": "nested", "ImageDigest": "response-only"}, "NetworkConfiguration": map[string]any{"NetworkMode": "PUBLIC"}}
		response := map[string]any{"RequestId": "request-test"}
		switch action {
		case "StartSandboxInstance":
			response["Instance"] = instance
			response["PreviewReceipt"] = "receipt-preserved"
		case "DescribeSandboxInstanceList":
			response["InstanceSet"] = []any{instance}
			if invalidList {
				response["InstanceSet"] = instance
			}
			response["TotalCount"] = 1
		case "DescribeSandboxToolList":
			response["SandboxToolSet"] = []any{tool}
			response["TotalCount"] = 1
		case "CreateSandboxTool":
			response["ToolId"] = "sdt-new"
		case "PreviewProbe":
			response["Echo"] = payload["Value"]
		default:
			t.Errorf("unexpected action %s", action)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"Response": response})
	}))
	defer server.Close()
	home := t.TempDir()
	run := func(channel string, wantOK bool, args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), executable, args...)
		cmd.Dir = work
		cmd.Env = []string{"AGR_PREVIEW=" + channel, "HOME=" + home, "USERPROFILE=" + home, "PATH=" + os.Getenv("PATH"), "TENCENTCLOUD_SECRET_ID=fake", "TENCENTCLOUD_SECRET_KEY=fake", "TENCENTCLOUD_TOKEN=test-session", "AGR_REGION=ap-guangzhou", "AGR_CLOUD_ENDPOINT=" + strings.TrimPrefix(server.URL, "https://"), "AGR_INSECURE_SKIP_VERIFY=1"}
		out, err := cmd.CombinedOutput()
		if (err == nil) != wantOK {
			t.Fatalf("%s %v: err=%v\n%s", channel, args, err, out)
		}
		return out
	}
	// Compare whole trees so new handwritten modules cannot silently disappear.
	commandNames := func(channel string) map[string]bool {
		t.Helper()
		var envelope struct {
			Data struct{ Commands []struct{ Name string } }
		}
		if err := json.Unmarshal(run(channel, true, "schema", "-o", "json"), &envelope); err != nil {
			t.Fatal(err)
		}
		names := map[string]bool{}
		for _, command := range envelope.Data.Commands {
			names[command.Name] = true
		}
		return names
	}
	var schema struct {
		Data struct{ Flags []struct{ Name, Type string } }
	}
	if err := json.Unmarshal(run(preview, true, "schema", "tool.fork", "-o", "json"), &schema); err != nil {
		t.Fatal(err)
	}
	for _, flag := range schema.Data.Flags {
		if (flag.Name == "preview-object" || flag.Name == "preview-array" || flag.Name == "description") && flag.Type != "json" {
			t.Errorf("%s uses JSON parser but schema Flag.Type=%s", flag.Name, flag.Type)
		}
	}
	for _, channel := range []string{stable, preview} {
		var result struct {
			Data struct {
				Flags         []struct{ Name string }
				RequestSchema struct {
					Properties map[string]struct {
						Type    string
						CliFlag *string
					}
				}
			}
		}
		if err := json.Unmarshal(run(channel, true, "schema", "instance.create", "-o", "json"), &result); err != nil {
			t.Fatal(err)
		}
		property, ok := result.Data.RequestSchema.Properties["ClientToken"]
		if !ok || property.Type != "string" || (property.CliFlag != nil) != (channel == stable) {
			t.Fatalf("request-only contract mismatch: %+v", result)
		}
		found := false
		for _, flag := range result.Data.Flags {
			if flag.Name == "client-token" {
				found = true
			}
		}
		if found != (channel == stable) {
			t.Fatal("excluded flag leaked into schema")
		}
		help := run(channel, true, "instance", "create", "--help")
		if bytes.Contains(help, []byte("--client-token")) != (channel == stable) {
			t.Fatal("excluded flag leaked into help")
		}
	}

	stableNames, previewNames := commandNames(stable), commandNames(preview)
	for name := range stableNames {
		if !previewNames[name] {
			t.Errorf("preview removed stable command %s", name)
		}
	}
	if stableNames["workspace.probe"] || stableNames["workspace.local"] {
		t.Fatal("preview schema leaked into stable")
	}
	if stableNames["harness.web"] || !previewNames["harness.web"] {
		t.Fatal("harness.web must be available only in preview")
	}
	for _, channel := range []string{stable, preview} {
		completion := run(channel, true, "__complete", "")
		if bytes.Contains(completion, []byte("workspace")) != (channel == preview) {
			t.Fatalf("completion channel mismatch: %s", completion)
		}
	}
	if completion := run(stable, true, "__complete", "--preview", ""); !bytes.Contains(completion, []byte("workspace")) {
		t.Fatalf("--preview completion missing preview command: %s", completion)
	}
	if completion := run(stable, true, "__complete", "--preview", "harness", "l"); !bytes.Contains(completion, []byte("list")) {
		t.Fatalf("--preview subcommand completion failed: %s", completion)
	}
	if completion := run(stable, true, "__completeNoDesc", "--preview", "instance", "update", "ins-1", "--keep"); !bytes.Contains(completion, []byte("--keepalive-configuration")) {
		t.Fatalf("--preview flag completion failed: %s", completion)
	}
	if completion := run(preview, true, "__complete", "--preview=false", ""); bytes.Contains(completion, []byte("workspace")) {
		t.Fatalf("--preview=false completion leaked preview command: %s", completion)
	}
	for _, tc := range []struct{ env, channel string }{{stable, "stable"}, {preview, "preview"}} {
		out := run(tc.env, true, "version", "-o", "json")
		if !bytes.Contains(out, []byte(`"Channel":"`+tc.channel+`"`)) {
			t.Fatalf("channel missing: %s", out)
		}
		for _, args := range [][]string{{"instance", "create", "--help"}, {"schema", "instance.create", "-o", "json"}} {
			out := run(tc.env, true, args...)
			if bytes.Contains(out, []byte("PreviewProbe")) || bytes.Contains(out, []byte("preview-probe-alias")) {
				if tc.channel == "stable" {
					t.Fatalf("preview leaked: %s", out)
				}
			} else if tc.channel == "preview" {
				t.Fatalf("preview field absent: %s", out)
			}
		}
	}
	for _, tc := range []struct{ env, flag, want string }{
		{"0", "--preview", "preview"}, {"1", "--preview=false", "stable"}, {"bogus", "--preview=true", "preview"}, {"bogus", "--preview=false", "stable"},
	} {
		if out := run(tc.env, true, tc.flag, "version", "-o", "json"); !bytes.Contains(out, []byte(`"Channel":"`+tc.want+`"`)) {
			t.Fatalf("override: %s", out)
		}
	}
	run(stable, true, "--preview", "workspace", "local", "-o", "json")
	run(preview, false, "--preview=false", "workspace", "local", "-o", "json")
	if out := run("bogus", false, "version", "-o", "json"); !bytes.Contains(out, []byte(`"Code":"INVALID_CONFIG"`)) {
		t.Fatalf("invalid env: %s", out)
	}
	for _, args := range [][]string{
		{"workspace", "local"}, {"workspace", "probe"}, {"volume", "list"}, {"harness", "list"},
		{"instance", "create", "--preview-probe-alias", "x"},
		{"instance", "update", "ins-1", "--keepalive-configuration", "{}"},
		{"instance", "create", "--request", `{"ToolId":"sdt-source","PreviewProbe":"x"}`},
		{"tool", "create", "--request", `{"ToolName":"x","ToolType":"custom","NetworkConfiguration":{},"CustomConfiguration":{"PreviewNested":"x"}}`},
		{"help", "workspace", "local"}, {"schema", "workspace.local"}, {"schema", "workspace.probe"},
	} {
		out := run(stable, false, append(args, "-o", "json")...)
		var env struct{ Failure struct{ Hint string } }
		if err := json.Unmarshal(out, &env); err != nil || !strings.Contains(env.Failure.Hint, "--preview") {
			t.Fatalf("missing preview hint for %v: %s", args, out)
		}
	}
	run(preview, true, "workspace", "local", "-o", "json")
	for _, channel := range []string{stable, preview} {
		schema := run(channel, true, "schema", "tool.fork", "-o", "json")
		if bytes.Contains(schema, []byte("PreviewSetting")) != (channel == preview) {
			t.Fatalf("fork schema channel mismatch: %s", schema)
		}
	}
	run(stable, false, "workspace", "probe", "--value", "x", "-o", "json")
	run(stable, false, "instance", "create", "--request", `{"ToolId":"sdt-source","PreviewProbe":"x"}`, "-o", "json")
	run(stable, false, "tool", "create", "--request", `{"CustomConfiguration":{"PreviewNested":"x"}}`, "-o", "json")
	mu.Lock()
	count := len(requests)
	mu.Unlock()
	if count != 0 {
		t.Fatalf("stable rejected payload sent %d requests", count)
	}
	out := run(preview, true, "workspace", "probe", "--value", "echoed", "-o", "json")
	if !bytes.Contains(out, []byte("echoed")) {
		t.Fatalf("new module response lost: %s", out)
	}
	for _, args := range [][]string{
		{"instance", "create", "--request", `{"ToolId":"sdt-source","PreviewProbe":"x","PreviewNumber":9007199254740993,"ClientToken":"unchanged"}`, "-o", "json"},
		{"instance", "create", "--tool-id", "sdt-source", "--preview-probe-alias", "x", "--wait", "-o", "json"},
		{"instance", "get", "ssi-test", "--wait", "-o", "json"},
		{"instance", "list", "-o", "json"},
	} {
		out := run(preview, true, args...)
		if args[0] == "instance" && args[1] == "create" && args[2] == "--request" && !bytes.Contains(out, []byte("receipt-preserved")) {
			t.Errorf("create dropped response-level PreviewReceipt")
		}
		if !bytes.Contains(out, []byte("preserved")) || !bytes.Contains(out, []byte("9007199254740993")) {
			t.Fatalf("resource response truncated: %s", out)
		}
	}
	run(preview, true, "tool", "fork", "sdt-source", "--tool-name", "copy", "--description", `{"NetworkMode":"PUBLIC"}`, "-o", "json")
	mu.Lock()
	last := requests[len(requests)-1]
	custom, _ := last["CustomConfiguration"].(map[string]any)
	description, _ := last["Description"].(map[string]any)
	if description["NetworkMode"] != "PUBLIC" {
		t.Errorf("fork retained old Description parser: %#v", last)
	}
	if last["PreviewSetting"] != "inherited" || custom["PreviewNested"] != "nested" || custom["ImageDigest"] != nil {
		t.Errorf("fork lost/crossed fields: %#v", last)
	}
	if requests[1]["ClientToken"] != "unchanged" || requests[1]["PreviewNumber"] != json.Number("9007199254740993") {
		t.Errorf("client token changed: %#v", requests[1])
	}
	mu.Unlock()
	mu.Lock()
	invalidList = true
	mu.Unlock()
	for _, args := range [][]string{{"instance", "list", "-o", "json"}, {"instance", "list", "--all", "-o", "json"}} {
		out := run(preview, false, args...)
		var result struct {
			Status  string
			Data    any
			Failure struct{ Code string }
		}
		if err := json.Unmarshal(out, &result); err != nil {
			t.Fatal(err)
		}
		if result.Status != "failed" || result.Data != nil || result.Failure.Code != "INTERNAL_ERROR" {
			t.Fatalf("list parse failure lost: %s", out)
		}
	}
	mu.Lock()
	invalidList = false
	mu.Unlock()
	// Promotion is a base-contract change, independent of SDK publication.
	// Render with only the fixture operations so checked-in preview features
	// are withdrawn together with their preview-only handwritten wrappers.
	for _, name := range []string{"api.patch.json", "mapping.patch.json", "help.patch.json"} {
		var fixtureOps []any
		switch name {
		case "api.patch.json":
			for _, op := range patch {
				fixtureOps = append(fixtureOps, op)
			}
		default:
			fixtureOps = []any{}
		}
		write(name, fixtureOps)
	}
	// Withdraw only preview registrations. Do not remove domain packages or
	// their shared files when withdrawing the corresponding contract overlays.
	// Simulate deleting the handwritten registrations while retaining their source.
	withdrawn := bytes.Replace(originalRegistry, []byte("return slices.Concat(harness.Defs(), modelprovider.Defs())"), []byte("return nil"), 1)
	for _, domain := range []string{"harness", "modelprovider"} {
		withdrawn = bytes.Replace(withdrawn, []byte(`"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/`+domain+`"`), nil, 1)
	}
	if err := os.WriteFile(registry, withdrawn, 0644); err != nil {
		t.Fatal(err)
	}
	promoted := goRun("run", "./cmd/internal/apipatch", "render")
	// Promote only field additions; withdraw the fixture-only command.
	var base map[string]any
	if err := json.Unmarshal(promoted, &base); err != nil {
		t.Fatal(err)
	}
	delete(base["actions"].(map[string]any), "PreviewProbe")
	delete(base["objects"].(map[string]any), "PreviewProbeRequest")
	delete(base["objects"].(map[string]any), "PreviewProbeResponse")
	// Restore the type-change fixture before promoting only additions.
	base["objects"].(map[string]any)["CreateSandboxToolRequest"].(map[string]any)["members"].([]any)[descriptionIndex] = members[descriptionIndex]
	write("api.json", base)
	for _, name := range []string{"api.patch.json", "mapping.patch.json", "help.patch.json"} {
		write(name, []any{})
	}
	goRun("run", "./cmd/internal/cobragen")
	goRun("run", "./cmd/internal/cobragen", "check")
	if _, err := os.Stat(filepath.Join(work, "internal/apimeta/generated_model_preview.go")); err != nil {
		t.Fatalf("missing preview index: %v", err)
	}
	goRun("build", "-buildvcs=false", "-o", executable, "./cmd/agr")
	for _, channel := range []string{stable, preview} {
		names := commandNames(channel)
		if names["workspace.local"] || names["workspace.probe"] || names["harness.web"] || !names["instance.create"] {
			t.Fatal("withdrawn commands retained or stable command lost")
		}
		if out := run(channel, false, "workspace", "probe", "--value", "x"); bytes.Contains(out, []byte("AGR_PREVIEW=1")) {
			t.Fatalf("withdrawn command still hinted: %s", out)
		}
		out = run(channel, true, "instance", "create", "--request", `{"ToolId":"sdt-source","PreviewProbe":"promoted"}`, "-o", "json")
		if !bytes.Contains(out, []byte("preserved")) {
			t.Fatalf("promoted field lost: %s", out)
		}
	}
	t.Log("stable/preview isolation, signed requests, create/get/wait/list/fork and promotion verified")
}
