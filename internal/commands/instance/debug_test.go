package instance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/testchannel"
)

type fakeDebugControlPlane struct {
	sourceTool        any
	pendingTool       bool
	debugTool         apivalue.Object
	instance          apivalue.Object
	getIDs            []string
	actions           []string
	requests          []map[string]any
	deletes           []string
	createResp        any
	startResp         any
	err               error
	toolReadyErr      error
	instanceReadyErr  error
	deleteToolErr     error
	deleteInstanceErr error
}

func (f *fakeDebugControlPlane) GetTool(_ context.Context, toolID string) (apivalue.Object, error) {
	f.getIDs = append(f.getIDs, "tool:"+toolID)
	if f.err != nil {
		return nil, f.err
	}
	if toolID == "sdt-source" {
		return apivalue.Decode(f.sourceTool)
	}
	if f.toolReadyErr != nil {
		return nil, f.toolReadyErr
	}
	if f.pendingTool {
		f.pendingTool = false
		return apivalue.Object{"Status": "CREATING"}, nil
	}
	if f.debugTool != nil {
		return f.debugTool, nil
	}
	active := "ACTIVE"
	return apivalue.Object{"ToolId": toolID, "ToolName": "source-debug", "Status": active}, nil
}

func (f *fakeDebugControlPlane) Call(_ context.Context, action string, request map[string]any) (apivalue.Object, error) {
	f.actions = append(f.actions, action)
	f.requests = append(f.requests, request)
	if f.err != nil {
		return nil, f.err
	}
	switch action {
	case "CreateSandboxTool":
		if f.createResp != nil {
			return apivalue.Decode(f.createResp)
		}
		id := "sdt-debug"
		return apivalue.Object{"ToolId": id}, nil
	case "StartSandboxInstance":
		if f.startResp != nil {
			return apivalue.Decode(f.startResp)
		}
		id := "ins-debug"
		status := "STARTING"
		return apivalue.Object{"Instance": map[string]any{"InstanceId": id, "Status": status}}, nil
	default:
		return nil, errors.New("unexpected action: " + action)
	}
}

func (f *fakeDebugControlPlane) GetInstance(_ context.Context, instanceID string) (apivalue.Object, error) {
	f.getIDs = append(f.getIDs, "instance:"+instanceID)
	if f.instanceReadyErr != nil {
		return nil, f.instanceReadyErr
	}
	if f.instance != nil {
		return f.instance, nil
	}
	running := "RUNNING"
	return apivalue.Object{"InstanceId": instanceID, "ToolId": "sdt-debug", "ToolName": "source-debug", "Status": running}, nil
}

func (f *fakeDebugControlPlane) DeleteTool(_ context.Context, toolID string) error {
	f.deletes = append(f.deletes, "tool:"+toolID)
	return f.deleteToolErr
}

func (f *fakeDebugControlPlane) DeleteInstance(_ context.Context, instanceID string) error {
	f.deletes = append(f.deletes, "instance:"+instanceID)
	return f.deleteInstanceErr
}

func debugDeps(cp *fakeDebugControlPlane) command.Deps {
	return command.Deps{
		ControlPlane: cp, Instances: cp, Tools: cp,
		InstanceDeletion: cp, ToolDeletion: cp,
	}
}

func TestDebugRunsFullDebugWorkflow(t *testing.T) {
	tool := sourceTool()
	tool["StorageMounts"] = append(tool.Objects("StorageMounts"),
		apivalue.Object{"Name": "data", "MountPath": "/data", "ReadOnly": false},
		apivalue.Object{"Name": "cache", "MountPath": "/cache"},
	)
	cp := &fakeDebugControlPlane{sourceTool: tool}
	runtime, err := debugDef().Build(command.Deps{
		ControlPlane: cp, Instances: cp, Tools: cp, InstanceDeletion: cp, ToolDeletion: cp,
		Now: func() time.Time { return time.Date(2026, 6, 1, 10, 11, 12, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}

	result, err := runtime.Handler.Run(t.Context(), command.Request{
		Flags: map[string]command.FlagValue{
			"tool-id":      {Name: "tool-id", Type: command.FlagString, String: "sdt-source", Changed: true},
			"client-token": {Name: "client-token", Type: command.FlagString, String: "token-1", Changed: true},
		},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if got, want := strings.Join(cp.getIDs, ","), "tool:sdt-source,tool:sdt-debug,instance:ins-debug"; got != want {
		t.Fatalf("lookups = %q, want %q", got, want)
	}
	if got, want := strings.Join(cp.actions, ","), "CreateSandboxTool,StartSandboxInstance"; got != want {
		t.Fatalf("actions = %q, want %q", got, want)
	}
	createReq := cp.requests[0]
	if createReq["ToolName"] != "source-debug-20260601101112" {
		t.Fatalf("ToolName = %#v", createReq["ToolName"])
	}
	if createReq["ToolType"] != "custom" || createReq["DefaultTimeout"] != "300s" || createReq["ClientToken"] != "token-1" {
		t.Fatalf("request = %#v", createReq)
	}
	custom := createReq["CustomConfiguration"].(map[string]any)
	if _, ok := custom["ImageDigest"]; ok {
		t.Fatalf("CustomConfiguration leaked ImageDigest: %#v", custom)
	}
	if got := stringSlice(custom["Command"]); len(got) != 1 || got[0] != "/envd" {
		t.Fatalf("Command = %#v", custom["Command"])
	}
	if got := stringSlice(custom["Args"]); len(got) != 0 {
		t.Fatalf("Args = %#v, want empty", custom["Args"])
	}
	ports := custom["Ports"].([]map[string]any)
	if len(ports) != 1 || ports[0]["Name"] != debugPortName || ports[0]["Port"] != debugPort || ports[0]["Protocol"] != debugPortProtocol {
		t.Fatalf("Ports = %#v", ports)
	}
	probe := custom["Probe"].(map[string]any)
	httpGet := probe["HttpGet"].(map[string]any)
	if httpGet["Scheme"] != debugProbeScheme || httpGet["Port"] != debugPort || httpGet["Path"] != debugHealthPath {
		t.Fatalf("Probe.HttpGet = %#v", httpGet)
	}
	if probe["ReadyTimeoutMs"] != 30000 ||
		probe["ProbeTimeoutMs"] != 2000 ||
		probe["ProbePeriodMs"] != 1000 ||
		probe["SuccessThreshold"] != 1 ||
		probe["FailureThreshold"] != 30 {
		t.Fatalf("Probe = %#v", probe)
	}

	mounts := createReq["StorageMounts"].([]map[string]any)
	if len(mounts) != 4 {
		t.Fatalf("StorageMounts len = %d, want 4: %#v", len(mounts), mounts)
	}
	for i, original := range tool.Objects("StorageMounts") {
		got, present := mounts[i]["ReadOnly"]
		want, specified := original["ReadOnly"]
		if mounts[i]["Name"] != original["Name"] || mounts[i]["MountPath"] != original["MountPath"] || present != specified || got != want {
			t.Fatalf("copied mount = %#v, source = %#v", mounts[i], original)
		}
	}
	added := mounts[3]
	if added["Name"] != envdMountName || added["MountPath"] != envdMountPath || added["ReadOnly"] != true {
		t.Fatalf("added mount = %#v", added)
	}
	image := added["StorageSource"].(map[string]any)["Image"].(map[string]any)
	const pinnedImage = "ccr.ccs.tencentyun.com/ags-image/envd:0.5.14-oci@sha256:43c08fd82898943f93f551d9ccb0cd1792d45d5ae4e315f9146e69efe216f27d"
	if image["Reference"] != pinnedImage || image["ImageRegistryType"] != "personal" || image["SubPath"] != "/usr/bin/envd" {
		t.Fatalf("image mount = %#v", image)
	}
	startReq := cp.requests[1]
	if startReq["ToolId"] != "sdt-debug" || startReq["Timeout"] != defaultTimeout {
		t.Fatalf("start request = %#v", startReq)
	}

	data := result.Data.(map[string]any)
	if data["ToolId"] != "sdt-debug" || data["SourceToolId"] != "sdt-source" || data["SourceToolName"] != "source" ||
		data["InstanceId"] != "ins-debug" || data["Status"] != "RUNNING" {
		t.Fatalf("data = %#v", data)
	}
	if data["Connection"].(map[string]string)["Login"] != "agr instance login ins-debug --user \"YOUR_USER\"" {
		t.Fatalf("connection = %#v", data["Connection"])
	}
	if len(result.Effects) != 2 || result.Effects[0].Resource != "tool" || result.Effects[1].Resource != "instance" {
		t.Fatalf("effects = %#v", result.Effects)
	}
	var text bytes.Buffer
	result.Text(&text)
	wire := renderDebugEnvelope(t, output.NewSuccessEnvelope("instance.debug", result.Data, "", 0)).Object("Data")
	source := tool.Object("CustomConfiguration")
	for _, field := range []string{"Command", "Args", "Probe"} {
		key := "Source" + field
		want := source.Display(field)
		if wire.Display(key) != want || !strings.Contains(text.String(), key+":") || !strings.Contains(text.String(), want) {
			t.Fatalf("%s = %s, want %s, text = %q", key, wire.Display(key), want, text.String())
		}
	}
	const exec = "agr instance exec ins-debug -- '/bin/app' '--serve'"
	cleanup := []string{"agr instance delete ins-debug --yes --wait", "agr tool delete sdt-debug --yes --wait"}
	if wire.Object("Connection").String("Exec") != exec || !slices.Equal(stringSlice(wire["CleanupCommands"]), cleanup) {
		t.Fatalf("unexpected debug commands: %#v", wire)
	}
	if wire.Object("AddedMount").Object("StorageSource").Object("Image").String("Reference") != pinnedImage {
		t.Fatalf("AddedMount = %#v", wire["AddedMount"])
	}
	for _, want := range []string{"Debug instance ready: ins-debug", "agr instance login ins-debug --user", pinnedImage, exec, "CleanupCommands:\n  " + strings.Join(cleanup, "\n  ")} {
		if !strings.Contains(text.String(), want) {
			t.Fatalf("text missing %q: %q", want, text.String())
		}
	}
}

func renderDebugEnvelope(t *testing.T, env *output.Envelope) apivalue.Object {
	t.Helper()
	var buf bytes.Buffer
	if err := output.RenderEnvelope(&buf, env, ""); err != nil {
		t.Fatal(err)
	}
	var wire apivalue.Object
	if err := json.Unmarshal(buf.Bytes(), &wire); err != nil {
		t.Fatal(err)
	}
	return wire
}

func TestDebugExecUsesSourceArguments(t *testing.T) {
	const inspect = "agr instance exec ins-debug -- /bin/sh -c 'pwd && ls -la'"
	for _, tc := range []struct {
		name   string
		source apivalue.Object
		exec   string
	}{
		{"no configuration", nil, inspect},
		{"image entrypoint", apivalue.Object{"Args": []string{"--serve"}, "Probe": nil}, inspect},
		{"empty command", apivalue.Object{"Command": []string{}, "Args": []string{}}, inspect},
		{"blank command", apivalue.Object{"Command": []string{" \t "}}, inspect},
		{"padded command", apivalue.Object{"Command": []string{"  my app ", " arg "}}, "agr instance exec ins-debug -- 'my app' ' arg '"},
		{"command alone", apivalue.Object{"Command": []string{"my app"}}, "agr instance exec ins-debug -- 'my app'"},
		{"quoted arguments", apivalue.Object{
			"Command": []any{"/bin/sh", "-c"},
			"Args":    []any{"echo '$HOME' && echo $(id)", ""},
		}, `agr instance exec ins-debug -- '/bin/sh' '-c' 'echo '"'"'$HOME'"'"' && echo $(id)' ''`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool := sourceTool()
			tool["CustomConfiguration"] = tc.source
			cp := &fakeDebugControlPlane{sourceTool: tool}
			runtime, err := debugDef().Build(debugDeps(cp))
			if err != nil {
				t.Fatal(err)
			}
			result, err := runtime.Handler.Run(t.Context(), command.Request{Flags: map[string]command.FlagValue{
				"tool-id": {String: "sdt-source"},
			}})
			if err != nil {
				t.Fatal(err)
			}
			wire := renderDebugEnvelope(t, output.NewSuccessEnvelope("instance.debug", result.Data, "", 0)).Object("Data")
			var text bytes.Buffer
			result.Text(&text)
			if got := wire.Object("Connection").String("Exec"); got != tc.exec || !strings.Contains(text.String(), tc.exec) {
				t.Fatalf("Exec = %q, want %q, text = %q", got, tc.exec, text.String())
			}
			for _, field := range []string{"Command", "Args", "Probe"} {
				key := "Source" + field
				_, present := wire[key]
				want := tc.source[field] != nil
				if present != want || strings.Contains(text.String(), key+":") != want || wire.Display(key) != tc.source.Display(field) {
					t.Fatalf("%s from %v: JSON = %v, text = %q", key, tc.source, wire, text.String())
				}
			}
		})
	}
}

func TestDebugStripsInheritedLivenessRestartFields(t *testing.T) {
	testchannel.Both(t, testDebugStripsInheritedLivenessRestartFields)
}

func testDebugStripsInheritedLivenessRestartFields(t *testing.T) {
	t.Helper()
	tool := sourceTool()
	custom, _ := tool["CustomConfiguration"].(apivalue.Object)
	custom["LivenessProbe"] = apivalue.Object{
		"HttpGet": apivalue.Object{"Path": "/app-health", "Port": 8080},
	}
	custom["RestartPolicy"] = "Always"
	custom["RestartConfig"] = apivalue.Object{"MaxRestarts": 0}

	cp := &fakeDebugControlPlane{sourceTool: tool}
	runtime, err := debugDef().Build(debugDeps(cp))
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		Flags: map[string]command.FlagValue{
			"tool-id": {Name: "tool-id", Type: command.FlagString, String: "sdt-source", Changed: true},
		},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	createCustom := cp.requests[0]["CustomConfiguration"].(map[string]any)
	for _, name := range []string{"LivenessProbe", "RestartPolicy", "RestartConfig"} {
		if _, ok := createCustom[name]; ok {
			t.Fatalf("debug tool CustomConfiguration must not inherit %s: %#v", name, createCustom)
		}
	}
	if got := stringSlice(createCustom["Command"]); len(got) != 1 || got[0] != "/envd" {
		t.Fatalf("Command = %#v", createCustom["Command"])
	}
	ports := createCustom["Ports"].([]map[string]any)
	if len(ports) != 1 || ports[0]["Port"] != debugPort {
		t.Fatalf("Ports = %#v", ports)
	}
	probe := createCustom["Probe"].(map[string]any)
	httpGet := probe["HttpGet"].(map[string]any)
	if httpGet["Port"] != debugPort || httpGet["Path"] != debugHealthPath {
		t.Fatalf("Probe.HttpGet = %#v", httpGet)
	}

	userCustom := `{"LivenessProbe":{"HttpGet":{"Path":"/user","Port":9090}},"RestartPolicy":"Never","RestartConfig":{"MaxRestarts":0}}`
	cp = &fakeDebugControlPlane{sourceTool: sourceTool()}
	runtime, err = debugDef().Build(debugDeps(cp))
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		Flags: map[string]command.FlagValue{
			"tool-id":              {Name: "tool-id", Type: command.FlagString, String: "sdt-source", Changed: true},
			"custom-configuration": {Name: "custom-configuration", Type: command.FlagString, String: userCustom, Changed: true},
		},
	})
	if err != nil {
		t.Fatalf("Run with instance custom-configuration returned error: %v", err)
	}
	startCustom, ok := cp.requests[1]["CustomConfiguration"].(map[string]any)
	if !ok {
		t.Fatalf("start CustomConfiguration = %#v", cp.requests[1]["CustomConfiguration"])
	}
	if startCustom["RestartPolicy"] != "Never" {
		t.Fatalf("RestartPolicy = %#v, want Never", startCustom["RestartPolicy"])
	}
	liveness, _ := startCustom["LivenessProbe"].(map[string]any)
	httpGet, _ = liveness["HttpGet"].(map[string]any)
	if httpGet["Path"] != "/user" || httpGet["Port"] != float64(9090) {
		t.Fatalf("user LivenessProbe = %#v", startCustom["LivenessProbe"])
	}
	restartConfig, _ := startCustom["RestartConfig"].(map[string]any)
	if restartConfig["MaxRestarts"] != float64(0) {
		t.Fatalf("RestartConfig = %#v", startCustom["RestartConfig"])
	}
}

func TestDebugPassesInstanceTimeout(t *testing.T) {
	cp := &fakeDebugControlPlane{sourceTool: sourceTool()}
	runtime, err := debugDef().Build(debugDeps(cp))
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		Flags: map[string]command.FlagValue{
			"tool-id": {Name: "tool-id", Type: command.FlagString, String: "sdt-source", Changed: true},
			"timeout": {Name: "timeout", Type: command.FlagString, String: "30m", Changed: true},
		},
	})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if got := cp.requests[1]["Timeout"]; got != "30m" {
		t.Fatalf("Timeout = %#v, want 30m", got)
	}
}

func TestDebugCleansUpOnToolReadyFailure(t *testing.T) {
	for _, reason := range []string{"", "FailedOperation.ImagePrepare: " + strings.Repeat("layer unavailable\n", 80) + "permission denied"} {
		synctest.Test(t, func(t *testing.T) {
			cp := &fakeDebugControlPlane{
				sourceTool: sourceTool(), pendingTool: true,
				debugTool: apivalue.Object{"ToolId": "sdt-debug", "Status": "FAILED"},
			}
			if reason != "" {
				cp.debugTool["StatusReason"] = "  " + reason + "\n"
			}
			deps := debugDeps(cp)
			runtime, err := debugDef().Build(deps)
			if err != nil {
				t.Fatal(err)
			}
			_, err = runtime.Handler.Run(t.Context(), command.Request{Flags: map[string]command.FlagValue{
				"tool-id": {String: "sdt-source"},
			}})
			if err == nil || !strings.Contains(err.Error(), "debug tool sdt-debug failed") || !strings.Contains(err.Error(), reason) {
				t.Fatalf("unexpected tool failure: %v", err)
			}
			assertDebugCleanupHint(t, err)
			failure := deps.Redactor().SanitizeFailure(output.ClassifyError(err).Failure)
			wire := renderDebugEnvelope(t, output.NewFailedEnvelope("instance.debug", failure, "", 0)).Object("Failure")
			details := wire.Object("Details")
			_, hasReason := details["StatusReason"]
			if wire.String("Code") != "WAIT_FAILED" || wire.String("Message") != err.Error() ||
				details.String("ResourceType") != "tool" || details.String("ResourceId") != "sdt-debug" ||
				details.String("Operation") != "create" || details.String("LastStatus") != "FAILED" ||
				details.Int64("Attempts") != 2 || hasReason != (reason != "") || details.String("StatusReason") != reason {
				t.Fatalf("unexpected JSON failure: %#v", wire)
			}
			if !slices.Equal(cp.actions, []string{"CreateSandboxTool"}) || !slices.Equal(cp.deletes, []string{"tool:sdt-debug"}) {
				t.Fatalf("actions = %v, deletes = %v", cp.actions, cp.deletes)
			}
		})
	}
}

func TestDebugCleansUpInstanceThenToolOnInstanceFailure(t *testing.T) {
	failed := "STARTING_FAILED"
	cp := &fakeDebugControlPlane{
		sourceTool: sourceTool(),
		instance:   apivalue.Object{"InstanceId": "ins-debug", "Status": failed},
	}
	runtime, err := debugDef().Build(command.Deps{
		ControlPlane: cp, Instances: cp, Tools: cp, InstanceDeletion: cp, ToolDeletion: cp,
		Wait: &resourcewait.Options{
			Interval: time.Millisecond,
			Timeout:  50 * time.Millisecond,
		},
	})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{Flags: map[string]command.FlagValue{"tool-id": {Name: "tool-id", Type: command.FlagString, String: "sdt-source", Changed: true}}})
	assertDebugWaitError(t, err, "WAIT_FAILED", failed)
	assertDebugCleanupHint(t, err)
	if got, want := strings.Join(cp.deletes, ","), "instance:ins-debug,tool:sdt-debug"; got != want {
		t.Fatalf("deletes = %q, want %q", got, want)
	}
}

func TestWaitForInstanceRunningReturnsStructuredErrorWhenPreempted(t *testing.T) {
	stopped := "STOPPED"
	cp := &fakeDebugControlPlane{instance: apivalue.Object{"InstanceId": "ins-debug", "Status": stopped}}
	_, err := waitForInstanceRunning(context.Background(), cp, "ins-debug", resourcewait.Options{
		Interval: time.Millisecond,
		Timeout:  50 * time.Millisecond,
	})
	assertDebugWaitError(t, err, "WAIT_PREEMPTED", stopped)
}

func TestDebugInstanceWaitTimeoutIncludesLastStatus(t *testing.T) {
	starting := "STARTING"
	cp := &fakeDebugControlPlane{
		sourceTool: sourceTool(),
		instance:   apivalue.Object{"InstanceId": "ins-debug", "Status": starting},
	}
	runtime, err := debugDef().Build(command.Deps{
		ControlPlane: cp, Instances: cp, Tools: cp, InstanceDeletion: cp, ToolDeletion: cp,
		Wait: &resourcewait.Options{
			Interval: time.Millisecond,
			Timeout:  5 * time.Millisecond,
		},
	})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(t.Context(), command.Request{Flags: map[string]command.FlagValue{"tool-id": {Name: "tool-id", Type: command.FlagString, String: "sdt-source", Changed: true}}})
	assertDebugWaitError(t, err, "WAIT_TIMEOUT", starting)
	assertDebugCleanupHint(t, err)
	if got, want := strings.Join(cp.deletes, ","), "instance:ins-debug,tool:sdt-debug"; got != want {
		t.Fatalf("deletes = %q, want %q", got, want)
	}
}

func TestDebugReturnsCleanupWarnings(t *testing.T) {
	ios, _, _, stderr := iostreams.Test()
	failed := "FAILED"
	cp := &fakeDebugControlPlane{
		sourceTool:        sourceTool(),
		instance:          apivalue.Object{"InstanceId": "ins-debug", "Status": failed},
		deleteInstanceErr: errors.New("delete instance boom fixed-key"),
		deleteToolErr:     errors.New("delete tool boom runtime-key"),
	}
	var scope redact.SecretScope
	defer scope.Close()
	ctx := redact.WithScope(t.Context(), &scope)
	redact.Register(ctx, "runtime-key")
	deps := debugDeps(cp)
	deps.IO, deps.RedactScope, deps.Globals.SecretKey = ios, &scope, "fixed-key"
	runtime, err := debugDef().Build(deps)
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(ctx, command.Request{Flags: map[string]command.FlagValue{"tool-id": {Name: "tool-id", Type: command.FlagString, String: "sdt-source", Changed: true}}})
	assertDebugWaitError(t, err, "WAIT_FAILED", failed)
	warnings := stderr.String()
	if !strings.Contains(warnings, "Warning: failed to cleanup debug instance ins-debug: delete instance boom [REDACTED]") ||
		!strings.Contains(warnings, "Warning: failed to cleanup debug tool sdt-debug: delete tool boom [REDACTED]") {
		t.Fatalf("stderr = %q", warnings)
	}
}

func TestDebugFiltersInheritedQcsTags(t *testing.T) {
	tool := sourceTool()
	tool["Tags"] = []apivalue.Object{
		{"Key": "env", "Value": "unit"},
		{"Key": "qcs:project-123", "Value": "internal"},
		{"Key": "qcs-region-gz", "Value": "internal"},
	}
	cp := &fakeDebugControlPlane{sourceTool: tool}
	runtime, err := debugDef().Build(debugDeps(cp))
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{Flags: map[string]command.FlagValue{"tool-id": {Name: "tool-id", Type: command.FlagString, String: "sdt-source", Changed: true}}})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	tags := cp.requests[0]["Tags"].([]map[string]any)
	if len(tags) != 1 || tags[0]["Key"] != "env" {
		t.Fatalf("Tags = %#v, want only env tag", tags)
	}
}

func TestDebugOmitsTagsWhenOnlyInheritedQcsTagsRemain(t *testing.T) {
	tool := sourceTool()
	tool["Tags"] = []apivalue.Object{{"Key": "qcs:project-123", "Value": "internal"}}
	cp := &fakeDebugControlPlane{sourceTool: tool}
	runtime, err := debugDef().Build(debugDeps(cp))
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{Flags: map[string]command.FlagValue{"tool-id": {Name: "tool-id", Type: command.FlagString, String: "sdt-source", Changed: true}}})
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	if _, ok := cp.requests[0]["Tags"]; ok {
		t.Fatalf("Tags should be omitted when only qcs tags remain: %#v", cp.requests[0]["Tags"])
	}
}

func TestDebugRejectsMissingToolID(t *testing.T) {
	cp := &fakeDebugControlPlane{sourceTool: sourceTool()}
	runtime, err := debugDef().Build(debugDeps(cp))
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{})
	if cliErr, ok := err.(*output.CLIError); !ok || cliErr.Failure.Code != "MISSING_REQUIRED_FLAG" {
		t.Fatalf("error = %#v, want MISSING_REQUIRED_FLAG", err)
	}
}

func TestDebugRejectsDebugMountConflict(t *testing.T) {
	for _, tc := range []struct {
		name  string
		mount apivalue.Object
	}{
		{name: "name", mount: apivalue.Object{"Name": envdMountName, "MountPath": "/other"}},
		{name: "path", mount: apivalue.Object{"Name": "other", "MountPath": envdMountPath}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool := sourceTool()
			tool["StorageMounts"] = []apivalue.Object{tc.mount}
			cp := &fakeDebugControlPlane{sourceTool: tool}
			runtime, err := debugDef().Build(debugDeps(cp))
			if err != nil {
				t.Fatalf("Build returned error: %v", err)
			}
			_, err = runtime.Handler.Run(context.Background(), command.Request{Flags: map[string]command.FlagValue{"tool-id": {Name: "tool-id", Type: command.FlagString, String: "sdt-source", Changed: true}}})
			if cliErr, ok := err.(*output.CLIError); !ok || cliErr.Failure.Code != "DEBUG_MOUNT_CONFLICT" {
				t.Fatalf("error = %#v, want DEBUG_MOUNT_CONFLICT", err)
			}
			if len(cp.actions) != 0 {
				t.Fatalf("Call executed despite conflict")
			}
		})
	}
}

func TestDebugRejectsSourceWithoutRoleArn(t *testing.T) {
	tool := sourceTool()
	tool["RoleArn"] = nil
	cp := &fakeDebugControlPlane{sourceTool: tool}
	runtime, err := debugDef().Build(debugDeps(cp))
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{Flags: map[string]command.FlagValue{"tool-id": {Name: "tool-id", Type: command.FlagString, String: "sdt-source", Changed: true}}})
	if cliErr, ok := err.(*output.CLIError); !ok || cliErr.Failure.Code != "DEBUG_ROLE_ARN_REQUIRED" {
		t.Fatalf("error = %#v, want DEBUG_ROLE_ARN_REQUIRED", err)
	}
	if len(cp.actions) != 0 {
		t.Fatalf("Call executed despite missing RoleArn")
	}
}

func TestDebugReturnsControlPlaneErrors(t *testing.T) {
	cp := &fakeDebugControlPlane{sourceTool: sourceTool(), err: errors.New("boom")}
	runtime, err := debugDef().Build(debugDeps(cp))
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{Flags: map[string]command.FlagValue{"tool-id": {Name: "tool-id", Type: command.FlagString, String: "sdt-source", Changed: true}}})
	if err == nil || err.Error() != "boom" {
		t.Fatalf("error = %v, want boom", err)
	}
}

func TestDefaultDebugToolNameTruncatesToAPILimit(t *testing.T) {
	got := defaultDebugToolName(strings.Repeat("a", 80), "sdt-source", time.Date(2026, 6, 1, 10, 11, 12, 0, time.UTC))
	if len(got) > defaultNameMaxLen {
		t.Fatalf("name len = %d, want <= %d: %s", len(got), defaultNameMaxLen, got)
	}
	if !strings.HasSuffix(got, "-debug-20260601101112") {
		t.Fatalf("name = %q", got)
	}
}

func sourceTool() apivalue.Object {
	timeout := uint64(300)
	network := "PUBLIC"
	persistent := true
	role := "qcs::role"
	return apivalue.Object{
		"ToolId":                "sdt-source",
		"ToolName":              "source",
		"ToolType":              "custom",
		"Description":           "source description",
		"Persistent":            persistent,
		"DefaultTimeoutSeconds": timeout,
		"RoleArn":               role,
		"NetworkConfiguration":  apivalue.Object{"NetworkMode": network},
		"Tags":                  []apivalue.Object{{"Key": "env", "Value": "unit"}},
		"StorageMounts": []apivalue.Object{{
			"Name":      "workspace",
			"MountPath": "/workspace",
			"ReadOnly":  true,
			"StorageSource": apivalue.Object{"Image": apivalue.Object{
				"Reference":         "example.com/workspace:latest",
				"ImageRegistryType": "personal",
				"SubPath":           "/data",
				"Digest":            "sha256:abc",
			}},
		}},
		"CustomConfiguration": apivalue.Object{
			"Image":             "example.com/source:latest",
			"ImageRegistryType": "personal",
			"ImageDigest":       "sha256:def",
			"Command":           []string{"/bin/app"},
			"Args":              []string{"--serve"},
			"Ports": []apivalue.Object{{
				"Name":     "app",
				"Port":     8080,
				"Protocol": "TCP",
			}},
			"Probe": apivalue.Object{
				"HttpGet": apivalue.Object{
					"Path":   "/ready",
					"Port":   8080,
					"Scheme": "HTTP",
				},
				"ReadyTimeoutMs":   10000,
				"ProbeTimeoutMs":   5000,
				"ProbePeriodMs":    10000,
				"SuccessThreshold": 1,
				"FailureThreshold": 3,
			},
		},
		"LogConfiguration": apivalue.Object{},
	}
}

func stringSlice(value any) []string {
	switch v := value.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			out = append(out, item.(string))
		}
		return out
	default:
		return nil
	}
}

func assertDebugWaitError(t *testing.T, err error, code, lastStatus string) {
	t.Helper()
	var cliErr *output.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("error = %T %v, want *output.CLIError", err, err)
	}
	if cliErr.Failure.Code != code {
		t.Fatalf("failure code = %q, want %q: %#v", cliErr.Failure.Code, code, cliErr.Failure)
	}
	details := cliErr.Failure.Details
	if details["ResourceType"] != "instance" || details["ResourceId"] != "ins-debug" ||
		details["Operation"] != string(resourcewait.OperationCreate) || details["LastStatus"] != lastStatus {
		t.Fatalf("failure details = %#v", details)
	}
}

func assertDebugCleanupHint(t *testing.T, err error) {
	t.Helper()
	cliErr := output.ClassifyError(err)
	if cliErr == nil || cliErr.Failure == nil {
		t.Fatalf("error = %T %v, want classified failure", err, err)
	}
	want := "Cleanup was attempted for the temporary debug resources. Re-run the same 'agr instance debug' command to retry."
	if cliErr.Failure.Hint != want {
		t.Fatalf("failure hint = %q, want %q", cliErr.Failure.Hint, want)
	}
}

var _ command.ControlPlane = (*fakeDebugControlPlane)(nil)
