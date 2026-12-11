package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

const (
	waaComputerFull        = `{"WAAConfiguration":{"ImageId":"img-wire","Resolution":{"Width":1920,"Height":1080},"InitScript":{"Type":"python","Content":"print(\"ok\")","TimeoutSeconds":30}}}`
	waaComputerMin         = `{"WAAConfiguration":{"ImageId":"img-only"}}`
	waaComputerEmptyScript = `{"WAAConfiguration":{"InitScript":{"Content":""}}}`
	waaComputerFullJSON    = `{"ImageId":"img-wire","Resolution":{"Width":1920,"Height":1080},"InitScript":{"Type":"python","Content":"print(\"ok\")","TimeoutSeconds":30}}`
)

func TestInstanceCreateWAAComputerConfigurationWireJSON(t *testing.T) {
	const response = `{"Instance":{"InstanceId":"ins-test","Status":"RUNNING","AuthMode":"NONE"},"RequestId":"req-test"}`
	cases := []struct {
		name, request string
		args          []string
	}{
		{"inline full", `{"ToolId":"sdt-test","ComputerConfiguration":` + waaComputerFull + `}`, []string{"--tool-id", "sdt-test", "--computer-configuration", waaComputerFull}},
		{"inline empty script", `{"ToolId":"sdt-test","ComputerConfiguration":` + waaComputerEmptyScript + `}`, []string{"--tool-id", "sdt-test", "--computer-configuration", waaComputerEmptyScript}},
		{"inline image only", `{"ToolId":"sdt-test","ComputerConfiguration":` + waaComputerMin + `}`, []string{"--tool-id", "sdt-test", "--computer-configuration", waaComputerMin}},
		{"boundary resolution", `{"ToolId":"sdt-test","ComputerConfiguration":{"WAAConfiguration":{"Resolution":{"Width":640,"Height":480}}}}`, []string{"--tool-id", "sdt-test", "--computer-configuration", `{"WAAConfiguration":{"Resolution":{"Width":640,"Height":480}}}`}},
		{"boundary timeout", `{"ToolId":"sdt-test","ComputerConfiguration":{"WAAConfiguration":{"InitScript":{"TimeoutSeconds":300}}}}`, []string{"--tool-id", "sdt-test", "--computer-configuration", `{"WAAConfiguration":{"InitScript":{"TimeoutSeconds":300}}}`}},
		{"omitted", `{"ToolId":"sdt-test"}`, []string{"--tool-id", "sdt-test"}},
		{"request JSON", `{"ToolId":"sdt-test","ComputerConfiguration":` + waaComputerFull + `}`, []string{"--request", `{"ToolId":"sdt-test","ComputerConfiguration":` + waaComputerFull + `}`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"instance", "create"}, tc.args...)
			runAGSContractFixture(t, "StartSandboxInstance", tc.request, response, "json", args...)
		})
	}
}

func TestToolCommandsWAAComputerConfigurationWireJSON(t *testing.T) {
	const waaToolComputer = `{"WAAConfiguration":{"ImageId":"img-wire","Resolution":{"Width":1280,"Height":720},"InitScript":{"Type":"powershell","Content":"ok","TimeoutSeconds":60}}}`
	cases := []struct {
		name, action, request, response, sourceListBody string
		args                                            []string
	}{
		{
			name: "tool create", action: "CreateSandboxTool",
			request:  `{"ToolName":"waa-tool","ToolType":"waa","NetworkConfiguration":{"NetworkMode":"PUBLIC"},"ComputerConfiguration":` + waaToolComputer + `}`,
			response: `{"ToolId":"sdt-test","RequestId":"req-test"}`,
			args:     []string{"tool", "create", "-n", "waa-tool", "-t", "waa", "--network-configuration", `{"NetworkMode":"PUBLIC"}`, "--computer-configuration", waaToolComputer},
		},
		{
			name: "tool update", action: "UpdateSandboxTool",
			request:  `{"ToolId":"sdt-test","ComputerConfiguration":` + waaToolComputer + `}`,
			response: `{"RequestId":"req-test"}`,
			args:     []string{"tool", "update", "sdt-test", "--computer-configuration", waaToolComputer},
		},
		{
			name: "tool fork override", action: "CreateSandboxTool",
			request:  `{"ToolName":"forked","ToolType":"waa","NetworkConfiguration":{"NetworkMode":"PUBLIC"},"ComputerConfiguration":` + waaToolComputer + `}`,
			response: `{"ToolId":"sdt-fork","RequestId":"req-test"}`,
			args:     []string{"tool", "fork", "sdt-source", "-n", "forked", "--computer-configuration", waaToolComputer},
		},
		{
			name: "tool fork inherit full", action: "CreateSandboxTool",
			sourceListBody: `{"SandboxToolSet":[{"ToolId":"sdt-source","ToolName":"source","ToolType":"waa","Status":"ACTIVE","NetworkConfiguration":{"NetworkMode":"PUBLIC"},"ComputerConfiguration":{"WAAConfiguration":` + waaComputerFullJSON + `}}],"TotalCount":1,"RequestId":"req-src"}`,
			request:        `{"ToolName":"forked","ToolType":"waa","NetworkConfiguration":{"NetworkMode":"PUBLIC"},"ComputerConfiguration":` + waaComputerFull + `}`,
			response:       `{"ToolId":"sdt-fork","RequestId":"req-test"}`,
			args:           []string{"tool", "fork", "sdt-source", "-n", "forked"},
		},
		{
			name: "tool fork inherit empty script content", action: "CreateSandboxTool",
			sourceListBody: `{"SandboxToolSet":[{"ToolId":"sdt-source","ToolName":"source","ToolType":"waa","Status":"ACTIVE","NetworkConfiguration":{"NetworkMode":"PUBLIC"},"ComputerConfiguration":` + waaComputerEmptyScript + `}],"TotalCount":1,"RequestId":"req-src"}`,
			request:        `{"ToolName":"forked-empty","ToolType":"waa","NetworkConfiguration":{"NetworkMode":"PUBLIC"},"ComputerConfiguration":` + waaComputerEmptyScript + `}`,
			response:       `{"ToolId":"sdt-fork-empty","RequestId":"req-test"}`,
			args:           []string{"tool", "fork", "sdt-source", "-n", "forked-empty"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runWAACommandFixture(t, tc.action, tc.request, tc.response, tc.sourceListBody, tc.args...)
		})
	}
}

func TestToolGetListPreserveWAAComputerConfiguration(t *testing.T) {
	const listBody = `{"SandboxToolSet":[{"ToolId":"sdt-test","ToolName":"waa-tool","ToolType":"waa","Status":"ACTIVE","Description":"fixture","CreateTime":"2026-01-01T00:00:00Z","NetworkConfiguration":{"NetworkMode":"PUBLIC"},"ComputerConfiguration":{"WAAConfiguration":{"ImageId":"img-wire","Resolution":{"Width":1920,"Height":1080},"InitScript":{"Type":"python","Content":"print(\"ok\")","TimeoutSeconds":30}}}}],"TotalCount":1,"RequestId":"req-test"}`

	t.Run("tool list", func(t *testing.T) {
		out := runAGSContractFixture(t, "DescribeSandboxToolList", `{"ToolIds":["sdt-test"]}`, listBody, "json", "tool", "list", "--tool-ids", "sdt-test")
		data := syncedContractData(t, out)
		var items []map[string]any
		if err := json.Unmarshal(data["Items"], &items); err != nil || len(items) != 1 {
			t.Fatalf("items decode failed: %v", err)
		}
		assertWAAComputerConfiguration(t, items[0]["ComputerConfiguration"], waaComputerFull)
	})

	t.Run("tool get", func(t *testing.T) {
		out := runAGSContractFixture(t, "DescribeSandboxToolList", `{"ToolIds":["sdt-test"]}`, listBody, "json", "tool", "get", "sdt-test")
		data := syncedContractData(t, out)
		assertWAAComputerConfiguration(t, data["ComputerConfiguration"], waaComputerFull)
	})

	t.Run("empty init script content", func(t *testing.T) {
		const emptyBody = `{"SandboxToolSet":[{"ToolId":"sdt-test","ToolName":"waa-tool","ToolType":"waa","Status":"ACTIVE","NetworkConfiguration":{"NetworkMode":"PUBLIC"},"ComputerConfiguration":` + waaComputerEmptyScript + `}],"TotalCount":1,"RequestId":"req-test"}`
		out := runAGSContractFixture(t, "DescribeSandboxToolList", `{"ToolIds":["sdt-test"]}`, emptyBody, "json", "tool", "get", "sdt-test")
		data := syncedContractData(t, out)
		assertWAAComputerConfiguration(t, data["ComputerConfiguration"], waaComputerEmptyScript)
	})
}

func TestInstanceCreateHelpAndSchemaExposeWAAComputerConfiguration(t *testing.T) {
	root := contractRoot()
	cmd, ok := findCobraCommand(root, "instance.create")
	if !ok {
		t.Fatal("instance.create not found")
	}
	help := commandHelp(t, cmd)
	for _, want := range []string{"--computer-configuration string", "WAAConfiguration.Resolution.Width", "InitScript", "disable the init script for this start"} {
		if !strings.Contains(help, want) {
			t.Fatalf("help missing %q\n%s", want, help)
		}
	}
	schema := schemaForCommand(t, "instance.create")
	requirePropertyType(t, schema, "ComputerConfiguration", "object")
	flag := schema.Flags["computer-configuration"]
	for _, want := range []string{"Resolution", "InitScript", "TimeoutSeconds", "Width", "Height"} {
		found := false
		for _, field := range flag.Fields {
			if strings.Contains(field, want) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("schema computer-configuration fields missing %q: %v", want, flag.Fields)
		}
	}
}

func TestInvalidWAAComputerConfigurationRejectedWithoutHTTP(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"unknown nested field", []string{"instance", "create", "--tool-id", "sdt-test", "--computer-configuration", `{"WAAConfiguration":{"Unknown":true}}`}},
		{"width string", []string{"instance", "create", "--tool-id", "sdt-test", "--computer-configuration", `{"WAAConfiguration":{"Resolution":{"Width":"1920"}}}`}},
		{"tool create unknown", []string{"tool", "create", "-n", "waa", "-t", "waa", "--network-configuration", `{"NetworkMode":"PUBLIC"}`, "--computer-configuration", `{"WAAConfiguration":{"InitScript":{"Unknown":true}}}`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer server.Close()
			out, stderr, err := runSnapshotCLI(t, server, "", tc.args...)
			if calls.Load() != 0 {
				t.Fatalf("invalid payload sent %d HTTP requests", calls.Load())
			}
			var envelope output.Envelope
			if err == nil || json.Unmarshal(out, &envelope) != nil || envelope.Failure == nil {
				t.Fatalf("expected failure envelope: err=%v stdout=%s stderr=%s", err, out, stderr)
			}
		})
	}
}

func TestWAAComputerConfigurationHelpExamplesShellParse(t *testing.T) {
	verifyWAAComputerConfigurationHelpExamples(t)
}

func TestWAAComputerConfigurationHelpExamplesWithoutShInPATH(t *testing.T) {
	t.Setenv("PATH", "")
	verifyWAAComputerConfigurationHelpExamples(t)
}

func verifyWAAComputerConfigurationHelpExamples(t *testing.T) {
	t.Helper()
	root := contractRoot()
	for _, commandID := range []string{"instance.create", "tool.create", "tool.update", "tool.fork"} {
		schema := schemaForCommand(t, commandID)
		command, ok := findCobraCommand(root, commandID)
		if !ok {
			t.Fatalf("command %s not found", commandID)
		}
		help := commandHelp(t, command)
		flag := schema.Flags["computer-configuration"]
		checkedInlineExample := false
		for _, example := range flag.Examples {
			if strings.Contains(example, "@") {
				continue
			}
			checkedInlineExample = true
			if !strings.Contains(help, example) {
				t.Fatalf("%s: computer-configuration example not in help: %q", commandID, example)
			}
			if shPath, err := exec.LookPath("sh"); err == nil {
				if err := checkShExampleParses(shPath, example); err != nil {
					t.Fatalf("%s: shell cannot parse example %q: %v", commandID, example, err)
				}
			} else {
				t.Logf("%s: skipping external sh syntax check for %q: %v", commandID, example, err)
			}
			args := waaShellArgs(t, example)
			jsonValue, ok := waaFlagValue(args, "--computer-configuration")
			if !ok {
				t.Fatalf("%s: example missing --computer-configuration: %v", commandID, args)
			}
			var computer map[string]any
			if err := json.Unmarshal([]byte(jsonValue), &computer); err != nil {
				t.Fatalf("%s: computer-configuration JSON invalid: %v", commandID, err)
			}
			wantContent := waaInitScriptContentFromComputer(computer)
			if wantContent == nil {
				continue
			}
			got := runWAAHelpExampleFixture(t, commandID, args)
			if got == nil {
				t.Fatalf("%s: request missing InitScript for example %q", commandID, example)
			}
			if *got != *wantContent {
				t.Fatalf("%s: InitScript.Content = %q, want %q (example %q)", commandID, *got, *wantContent, example)
			}
		}
		if !checkedInlineExample {
			t.Fatalf("%s: no inline computer-configuration examples", commandID)
		}
	}
}

func assertWAAComputerConfiguration(t *testing.T, computerRaw any, expectJSON string) {
	t.Helper()
	var expect map[string]any
	if err := json.Unmarshal([]byte(expectJSON), &expect); err != nil {
		t.Fatal(err)
	}
	var computer map[string]any
	switch raw := computerRaw.(type) {
	case map[string]any:
		computer = raw
	case json.RawMessage:
		if err := json.Unmarshal(raw, &computer); err != nil {
			t.Fatal(err)
		}
	default:
		data, err := json.Marshal(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &computer); err != nil {
			t.Fatalf("ComputerConfiguration = %#v", computerRaw)
		}
	}
	waa, ok := computer["WAAConfiguration"].(map[string]any)
	if !ok {
		t.Fatalf("WAAConfiguration = %#v", computer)
	}
	expectWAA := expect["WAAConfiguration"].(map[string]any)
	if waa["ImageId"] != expectWAA["ImageId"] {
		t.Fatalf("ImageId = %#v, want %#v", waa["ImageId"], expectWAA["ImageId"])
	}
	if res, ok := expectWAA["Resolution"].(map[string]any); ok {
		gotRes := waa["Resolution"].(map[string]any)
		if fmt.Sprint(gotRes["Width"]) != fmt.Sprint(res["Width"]) || fmt.Sprint(gotRes["Height"]) != fmt.Sprint(res["Height"]) {
			t.Fatalf("Resolution = %#v, want %#v", gotRes, res)
		}
	}
	if script, ok := expectWAA["InitScript"].(map[string]any); ok {
		gotScript, ok := waa["InitScript"].(map[string]any)
		if !ok {
			t.Fatalf("InitScript = %#v", waa["InitScript"])
		}
		for _, key := range []string{"Type", "Content", "TimeoutSeconds"} {
			if want, exists := script[key]; exists && fmt.Sprint(gotScript[key]) != fmt.Sprint(want) {
				t.Fatalf("InitScript.%s = %#v, want %#v", key, gotScript[key], want)
			}
		}
	}
}

func waaInitScriptContentFromComputer(computer map[string]any) *string {
	waa, _ := computer["WAAConfiguration"].(map[string]any)
	if waa == nil {
		return nil
	}
	script, _ := waa["InitScript"].(map[string]any)
	if script == nil {
		return nil
	}
	content, ok := script["Content"].(string)
	if !ok {
		return nil
	}
	return &content
}

func runWAAHelpExampleFixture(t *testing.T, commandID string, args []string) *string {
	t.Helper()
	const defaultList = `{"SandboxToolSet":[{"ToolId":"sdt-source","ToolName":"source","ToolType":"waa","Status":"ACTIVE","NetworkConfiguration":{"NetworkMode":"PUBLIC"},"ComputerConfiguration":{"WAAConfiguration":{"ImageId":"img-source"}}}],"TotalCount":1,"RequestId":"req-src"}`
	var captured map[string]any
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("X-TC-Action") {
		case "DescribeSandboxToolList":
			_, _ = w.Write([]byte(`{"Response":` + defaultList + "}"))
		case "StartSandboxInstance":
			_ = json.NewDecoder(r.Body).Decode(&captured)
			_, _ = w.Write([]byte(`{"Response":{"Instance":{"InstanceId":"ins-test","Status":"RUNNING","AuthMode":"NONE"},"RequestId":"req-test"}}`))
		case "CreateSandboxTool":
			_ = json.NewDecoder(r.Body).Decode(&captured)
			_, _ = w.Write([]byte(`{"Response":{"ToolId":"sdt-test","RequestId":"req-test"}}`))
		case "UpdateSandboxTool":
			_ = json.NewDecoder(r.Body).Decode(&captured)
			_, _ = w.Write([]byte(`{"Response":{"RequestId":"req-test"}}`))
		default:
			t.Errorf("unexpected action %s", r.Header.Get("X-TC-Action"))
		}
	}))
	defer server.Close()
	out, stderr, err := runSnapshotCLI(t, server, "", args[1:]...)
	if err != nil {
		t.Fatalf("%s example run failed: %v\nstdout=%s\nstderr=%s", commandID, err, out, stderr)
	}
	if captured == nil {
		t.Fatalf("%s: no request captured", commandID)
	}
	computer, ok := captured["ComputerConfiguration"].(map[string]any)
	if !ok {
		return nil
	}
	return waaInitScriptContentFromComputer(computer)
}

func checkShExampleParses(shPath, example string) error {
	cmd := exec.Command(shPath, "-c", "set -- "+example+"; :")
	return cmd.Run()
}

func waaShellArgs(t *testing.T, example string) []string {
	t.Helper()
	var (
		args    []string
		current strings.Builder
		quote   rune
		inWord  bool
	)
	flush := func() {
		if inWord {
			args = append(args, current.String())
			current.Reset()
			inWord = false
		}
	}
	runes := []rune(example)
	for i := 0; i < len(runes); i++ {
		switch r := runes[i]; {
		case r == '\\' && quote != '\'':
			i++
			if i == len(runes) {
				t.Fatalf("example %q ends with a dangling escape", example)
			}
			current.WriteRune(runes[i])
			inWord = true
		case quote != 0:
			if r == quote {
				quote = 0
				continue
			}
			current.WriteRune(r)
			inWord = true
		case r == '\'' || r == '"':
			quote = r
			inWord = true
		case r == ' ' || r == '\t':
			flush()
		default:
			current.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 {
		t.Fatalf("example %q has an unbalanced quote", example)
	}
	flush()
	return args
}

func waaFlagValue(args []string, flag string) (string, bool) {
	for i, arg := range args {
		if arg == flag {
			if i+1 >= len(args) {
				return "", false
			}
			return args[i+1], true
		}
		if value, ok := strings.CutPrefix(arg, flag+"="); ok {
			return value, true
		}
	}
	return "", false
}

func runWAACommandFixture(t *testing.T, action, request, response, sourceListBody string, args ...string) {
	t.Helper()
	if action == "CreateSandboxTool" && len(args) >= 2 && args[0] == "tool" && args[1] == "fork" {
		if sourceListBody == "" {
			sourceListBody = `{"SandboxToolSet":[{"ToolId":"sdt-source","ToolName":"source","ToolType":"waa","Status":"ACTIVE","NetworkConfiguration":{"NetworkMode":"PUBLIC"},"ComputerConfiguration":{"WAAConfiguration":{"ImageId":"img-source"}}}],"TotalCount":1,"RequestId":"req-src"}`
		}
		var calls atomic.Int32
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			switch r.Header.Get("X-TC-Action") {
			case "DescribeSandboxToolList":
				_, _ = w.Write([]byte(`{"Response":` + sourceListBody + "}"))
			case "CreateSandboxTool":
				var got map[string]any
				_ = json.NewDecoder(r.Body).Decode(&got)
				var want map[string]any
				if err := json.Unmarshal([]byte(request), &want); err != nil {
					t.Fatal(err)
				}
				if !jsonEqual(got, want) {
					t.Errorf("CreateSandboxTool request = %#v, want %#v", got, want)
				}
				_, _ = w.Write([]byte(`{"Response":` + response + "}"))
			default:
				t.Errorf("unexpected action %s", r.Header.Get("X-TC-Action"))
			}
		}))
		defer server.Close()
		out, stderr, err := runSnapshotCLI(t, server, "", args...)
		if err != nil {
			t.Fatalf("%v: %v\nstdout=%s\nstderr=%s", args, err, out, stderr)
		}
		return
	}
	runAGSContractFixture(t, action, request, response, "json", args...)
}

func jsonEqual(got, want map[string]any) bool {
	gb, _ := json.Marshal(got)
	wb, _ := json.Marshal(want)
	return string(gb) == string(wb)
}
