package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/testchannel"
)

type fakeForkControlPlane struct {
	sourceTool any
	newStatus  string
	getErr     error
	callErr    error
	action     string
	request    map[string]any
	getIDs     []string
	callCount  int
}

var forkReplacementFields = map[string]string{
	"ToolName": "a fork must use the new name supplied by --tool-name",
}

var forkOverrideOnlyFields = map[string]string{
	"ClientToken": "an idempotency token must be newly supplied, never copied from the source tool",
}

func (f *fakeForkControlPlane) GetTool(_ context.Context, toolID string) (apivalue.Object, error) {
	f.getIDs = append(f.getIDs, toolID)
	if f.getErr != nil {
		return nil, f.getErr
	}
	if toolID == "sdt-new" {
		status := f.newStatus
		if status == "" {
			status = "ACTIVE"
		}
		return apivalue.Object{"ToolId": toolID, "Status": status}, nil
	}
	if f.sourceTool != nil {
		return apivalue.Decode(f.sourceTool)
	}
	return sourceTool(toolID), nil
}

func (f *fakeForkControlPlane) Call(_ context.Context, action string, request map[string]any) (apivalue.Object, error) {
	f.action = action
	f.request = request
	f.callCount++
	if f.callErr != nil {
		return nil, f.callErr
	}
	return map[string]any{"ToolId": "sdt-new"}, nil
}

func TestForkWaitsForForkedToolWithoutRepeatingCreate(t *testing.T) {
	cp := &fakeForkControlPlane{}
	runtime, err := forkDef().Build(command.Deps{ControlPlane: cp, Tools: cp, Wait: &resourcewait.Options{Interval: time.Millisecond, Timeout: 50 * time.Millisecond}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	result, err := runtime.Handler.Run(context.Background(), command.Request{
		Args: []string{"sdt-source"},
		Flags: map[string]command.FlagValue{
			"tool-name": {Name: "tool-name", Type: command.FlagString, String: "copy", Changed: true},
			"wait":      {Name: "wait", Type: command.FlagBool, Bool: true},
		},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if cp.callCount != 1 || len(cp.getIDs) != 2 || cp.getIDs[0] != "sdt-source" || cp.getIDs[1] != "sdt-new" {
		t.Fatalf("Call = %d, GetTool ids = %#v", cp.callCount, cp.getIDs)
	}
	if result.Data.(map[string]any)["Status"] != "ACTIVE" {
		t.Fatalf("result = %#v", result.Data)
	}
}

func TestForkWaitReportsForkedToolIsolatedAsUnavailable(t *testing.T) {
	cp := &fakeForkControlPlane{newStatus: "ISOLATED"}
	runtime, err := forkDef().Build(command.Deps{ControlPlane: cp, Tools: cp, Wait: &resourcewait.Options{Interval: time.Millisecond, Timeout: 50 * time.Millisecond}})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	_, err = runtime.Handler.Run(context.Background(), command.Request{
		Args: []string{"sdt-source"},
		Flags: map[string]command.FlagValue{
			"tool-name": {Name: "tool-name", Type: command.FlagString, String: "copy", Changed: true},
			"wait":      {Name: "wait", Type: command.FlagBool, Bool: true},
		},
	})
	var cliErr *output.CLIError
	if !errors.As(err, &cliErr) || cliErr.Failure.Code != "WAIT_PREEMPTED" {
		t.Fatalf("error = %#v, want WAIT_PREEMPTED", err)
	}
	if cp.callCount != 1 {
		t.Fatalf("Call = %d, want exactly one create mutation", cp.callCount)
	}
}

func TestForkCopiesCreateCapableFields(t *testing.T) {
	testchannel.Both(t, testForkCopiesCreateCapableFields)
}

func testForkCopiesCreateCapableFields(t *testing.T) {
	source := previewSourceTool("sdt-source")
	cp := &fakeForkControlPlane{sourceTool: source}
	runFork(t, cp, command.Request{
		Args: []string{"sdt-source"},
		Flags: map[string]command.FlagValue{
			"tool-name": {Name: "tool-name", Type: command.FlagString, String: "copy", Changed: true},
		},
	})
	if cp.action != "CreateSandboxTool" {
		t.Fatalf("action = %q", cp.action)
	}
	if cp.request["ToolName"] != "copy" {
		t.Fatalf("ToolName = %#v", cp.request["ToolName"])
	}
	module := forkDef()
	api := module.API
	if api == nil {
		t.Fatalf("tool.fork descriptor API = %T, want command.APIBinding", module.API)
	}
	contractFields := forkCreateContractFields(t)
	fixtureFields := map[string]bool{}
	decoded, err := apivalue.Decode(source)
	if err != nil {
		t.Fatalf("decode source fixture: %v", err)
	}
	for name := range decoded {
		fixtureFields[name] = true
	}
	inherited := forkInheritedCreateRequest()
	if problems := forkCopyPolicyProblems(contractFields, fixtureFields, inherited,
		forkReplacementFields, forkOverrideOnlyFields); len(problems) != 0 {
		t.Fatalf("source-copy policy problems: %v", problems)
	}
	var descriptorFields []string
	for _, field := range api.Fields {
		descriptorFields = append(descriptorFields, field.Name)
		if _, replaced := forkReplacementFields[field.Name]; replaced {
			continue
		}
		if _, overrideOnly := forkOverrideOnlyFields[field.Name]; overrideOnly {
			continue
		}
		for _, input := range field.Inputs {
			if input.SendDefault {
				t.Fatalf("inherited descriptor field %s uses SendDefault and can bypass source-copy coverage", field.Name)
			}
		}
		want, covered := inherited[field.Name]
		if !covered {
			t.Fatalf("source-copy policy missing inherited descriptor field %s", field.Name)
		}
		got, ok := cp.request[field.Name]
		if !ok {
			t.Fatalf("request missing copied descriptor field %s: %#v", field.Name, cp.request)
		}
		if !reflect.DeepEqual(forkNormalize(t, got), forkNormalize(t, want)) {
			t.Errorf("copied descriptor field %s = %#v, want the fixture value %#v", field.Name, got, want)
		}
	}
	slices.Sort(descriptorFields)
	if !slices.Equal(descriptorFields, contractFields) {
		t.Fatalf("fork descriptor fields = %v, want the create contract members %v", descriptorFields, contractFields)
	}
	for _, fieldName := range slices.Sorted(maps.Keys(forkReplacementFields)) {
		if _, ok := cp.request[fieldName]; !ok {
			t.Errorf("replacement field %s is missing from the create request", fieldName)
		}
	}
	for _, fieldName := range slices.Sorted(maps.Keys(forkOverrideOnlyFields)) {
		if _, ok := cp.request[fieldName]; ok {
			t.Errorf("override-only field %s was sent without an explicit override", fieldName)
		}
	}
	for _, key := range []string{"ToolId", "Status", "StatusReason", "CreateTime", "UpdateTime"} {
		if _, ok := cp.request[key]; ok {
			t.Fatalf("request copied excluded field %s: %#v", key, cp.request)
		}
	}
	if cp.request["DefaultTimeout"] != "300s" {
		t.Fatalf("DefaultTimeout = %#v", cp.request["DefaultTimeout"])
	}
	custom, _ := apivalue.Decode(cp.request["CustomConfiguration"])
	if custom.String("ImageRegistryType") != "enterprise" {
		t.Fatalf("custom = %#v", custom)
	}
	computer, _ := apivalue.Decode(cp.request["ComputerConfiguration"])
	if computer.Object("WAAConfiguration").String("ImageId") != "img-source" {
		t.Fatalf("computer = %#v", computer)
	}
	if computer.Object("OSWorldConfiguration").String("Version") != "osworld2" {
		t.Fatalf("computer = %#v", computer)
	}

}

func TestForkInheritsWAAComputerConfigurationNestedFields(t *testing.T) {
	source := previewSourceTool("sdt-source")
	imageID := "img-source"
	source["ComputerConfiguration"] = map[string]any{
		"WAAConfiguration": map[string]any{
			"ImageId":    imageID,
			"Resolution": map[string]any{"Width": json.Number("1600"), "Height": json.Number("900")},
			"InitScript": map[string]any{"Type": "python", "Content": "print('ok')", "TimeoutSeconds": json.Number("45")},
		},
	}
	cp := &fakeForkControlPlane{sourceTool: source}
	runFork(t, cp, command.Request{
		Args: []string{"sdt-source"},
		Flags: map[string]command.FlagValue{
			"tool-name": {Name: "tool-name", Type: command.FlagString, String: "copy", Changed: true},
		},
	})
	computer := cp.request["ComputerConfiguration"].(map[string]any)
	waa := computer["WAAConfiguration"].(map[string]any)
	if waa["ImageId"] != imageID {
		t.Fatalf("ImageId = %#v", waa["ImageId"])
	}
	resolution := waa["Resolution"].(map[string]any)
	if resolution["Width"] != json.Number("1600") || resolution["Height"] != json.Number("900") {
		t.Fatalf("Resolution = %#v", resolution)
	}
	script := waa["InitScript"].(map[string]any)
	if script["Type"] != "python" || script["Content"] != "print('ok')" || script["TimeoutSeconds"] != json.Number("45") {
		t.Fatalf("InitScript = %#v", script)
	}
}

func TestForkInheritsWAAComputerConfigurationEmptyInitScriptContent(t *testing.T) {
	source := previewSourceTool("sdt-source")
	source["ComputerConfiguration"] = map[string]any{
		"WAAConfiguration": map[string]any{
			"InitScript": map[string]any{"Content": ""},
		},
	}
	cp := &fakeForkControlPlane{sourceTool: source}
	runFork(t, cp, command.Request{
		Args: []string{"sdt-source"},
		Flags: map[string]command.FlagValue{
			"tool-name": {Name: "tool-name", Type: command.FlagString, String: "copy", Changed: true},
		},
	})
	script := cp.request["ComputerConfiguration"].(map[string]any)["WAAConfiguration"].(map[string]any)["InitScript"].(map[string]any)
	if script["Content"] != "" {
		t.Fatalf("Content = %#v, want empty string", script["Content"])
	}
}

func TestForkAppliesExplicitOverrides(t *testing.T) {
	cp := &fakeForkControlPlane{}
	runFork(t, cp, command.Request{
		Args: []string{"sdt-source"},
		Flags: map[string]command.FlagValue{
			"tool-name":              {Name: "tool-name", Type: command.FlagString, String: "copy", Changed: true},
			"tool-type":              {Name: "tool-type", Type: command.FlagString, String: "custom", Changed: true},
			"description":            {Name: "description", Type: command.FlagString, String: "", Changed: true},
			"default-timeout":        {Name: "default-timeout", Type: command.FlagString, String: "1h", Changed: true},
			"network-configuration":  {Name: "network-configuration", Type: command.FlagString, String: `{"NetworkMode":"PUBLIC"}`, Changed: true},
			"tags":                   {Name: "tags", Type: command.FlagString, String: `[{"Key":"team","Value":"qa"}]`, Changed: true},
			"computer-configuration": {Name: "computer-configuration", Type: command.FlagString, String: `{"WAAConfiguration":{"ImageId":"img-override"},"OSWorldConfiguration":{"Version":"osworld1"}}`, Changed: true},
			"role-arn":               {Name: "role-arn", Type: command.FlagString, String: "", Changed: true},
			"client-token":           {Name: "client-token", Type: command.FlagString, String: "tok", Changed: true},
			"persistent":             {Name: "persistent", Type: command.FlagBool, Bool: false, Changed: true},
		},
	})
	if cp.request["ToolType"] != "custom" {
		t.Fatalf("ToolType = %#v", cp.request["ToolType"])
	}
	if cp.request["Description"] != "" {
		t.Fatalf("Description = %#v, want explicit empty string", cp.request["Description"])
	}
	if cp.request["RoleArn"] != "" {
		t.Fatalf("RoleArn = %#v, want explicit empty string", cp.request["RoleArn"])
	}
	if cp.request["DefaultTimeout"] != "1h" || cp.request["ClientToken"] != "tok" {
		t.Fatalf("request = %#v", cp.request)
	}
	if cp.request["Persistent"] != false {
		t.Fatalf("Persistent = %#v, want false", cp.request["Persistent"])
	}
	network := cp.request["NetworkConfiguration"].(map[string]any)
	if network["NetworkMode"] != "PUBLIC" {
		t.Fatalf("NetworkConfiguration = %#v", network)
	}
	computer := cp.request["ComputerConfiguration"].(map[string]any)
	waa := computer["WAAConfiguration"].(map[string]any)
	if waa["ImageId"] != "img-override" {
		t.Fatalf("ComputerConfiguration = %#v", computer)
	}
	osWorld := computer["OSWorldConfiguration"].(map[string]any)
	if osWorld["Version"] != "osworld1" {
		t.Fatalf("ComputerConfiguration = %#v", computer)
	}
}

func TestForkOverridesWAAComputerConfigurationNestedFields(t *testing.T) {
	cp := &fakeForkControlPlane{}
	runFork(t, cp, command.Request{
		Args: []string{"sdt-source"},
		Flags: map[string]command.FlagValue{
			"tool-name": {Name: "tool-name", Type: command.FlagString, String: "copy", Changed: true},
			"computer-configuration": {
				Name: "computer-configuration", Type: command.FlagString, Changed: true,
				String: `{"WAAConfiguration":{"Resolution":{"Width":1600,"Height":900},"InitScript":{"Type":"python","Content":"print('ok')","TimeoutSeconds":45}}}`,
			},
		},
	})
	waa := cp.request["ComputerConfiguration"].(map[string]any)["WAAConfiguration"].(map[string]any)
	resolution := waa["Resolution"].(map[string]any)
	if resolution["Width"] != json.Number("1600") || resolution["Height"] != json.Number("900") {
		t.Fatalf("Resolution = %#v", resolution)
	}
	script := waa["InitScript"].(map[string]any)
	if script["Type"] != "python" || script["Content"] != "print('ok')" || script["TimeoutSeconds"] != json.Number("45") {
		t.Fatalf("InitScript = %#v", script)
	}
}

func TestForkKeepsSourcePersistentWhenFlagOmitted(t *testing.T) {
	source := sourceTool("sdt-source")
	cp := &fakeForkControlPlane{sourceTool: source}
	source["Persistent"] = true
	runFork(t, cp, command.Request{
		Args: []string{"sdt-source"},
		Flags: map[string]command.FlagValue{
			"tool-name": {Name: "tool-name", Type: command.FlagString, String: "copy", Changed: true},
		},
	})
	if cp.request["Persistent"] != true {
		t.Fatalf("Persistent = %#v, want source true", cp.request["Persistent"])
	}
}

func TestForkDoesNotCopyClientToken(t *testing.T) {
	cp := &fakeForkControlPlane{}
	runFork(t, cp, command.Request{
		Args: []string{"sdt-source"},
		Flags: map[string]command.FlagValue{
			"tool-name": {Name: "tool-name", Type: command.FlagString, String: "copy", Changed: true},
		},
	})
	if _, ok := cp.request["ClientToken"]; ok {
		t.Fatalf("ClientToken copied from source: %#v", cp.request)
	}
}

func TestForkFiltersInheritedQcsTags(t *testing.T) {
	source := sourceTool("sdt-source")
	source["Tags"] = []apivalue.Object{
		{"Key": "env", "Value": "unit"},
		{"Key": "qcs:project-123", "Value": "internal"},
		{"Key": "qcs-region-gz", "Value": "internal"},
	}
	cp := &fakeForkControlPlane{sourceTool: source}
	runFork(t, cp, command.Request{
		Args: []string{"sdt-source"},
		Flags: map[string]command.FlagValue{
			"tool-name": {Name: "tool-name", Type: command.FlagString, String: "copy", Changed: true},
		},
	})
	tags := cp.request["Tags"].([]map[string]any)
	if len(tags) != 1 || tags[0]["Key"] != "env" {
		t.Fatalf("Tags = %#v, want only env tag", tags)
	}
}

func TestForkOmitsTagsWhenOnlyInheritedQcsTagsRemain(t *testing.T) {
	source := sourceTool("sdt-source")
	source["Tags"] = []apivalue.Object{{"Key": "qcs:project-123", "Value": "internal"}}
	cp := &fakeForkControlPlane{sourceTool: source}
	runFork(t, cp, command.Request{
		Args: []string{"sdt-source"},
		Flags: map[string]command.FlagValue{
			"tool-name": {Name: "tool-name", Type: command.FlagString, String: "copy", Changed: true},
		},
	})
	if _, ok := cp.request["Tags"]; ok {
		t.Fatalf("Tags should be omitted when only qcs tags remain: %#v", cp.request["Tags"])
	}
}

func TestForkRejectsMissingSourceID(t *testing.T) {
	cp := &fakeForkControlPlane{}
	err := runForkErr(t, cp, command.Request{
		Flags: map[string]command.FlagValue{
			"tool-name": {Name: "tool-name", Type: command.FlagString, String: "copy", Changed: true},
		},
	})
	if cliErr, ok := err.(*output.CLIError); !ok || cliErr.Failure.Code != "MISSING_REQUIRED_ARG" {
		t.Fatalf("error = %#v, want MISSING_REQUIRED_ARG", err)
	}
}

func TestForkRejectsMissingToolName(t *testing.T) {
	cp := &fakeForkControlPlane{}
	err := runForkErr(t, cp, command.Request{Args: []string{"sdt-source"}})
	if cliErr, ok := err.(*output.CLIError); !ok || cliErr.Failure.Code != "MISSING_REQUIRED_FLAG" {
		t.Fatalf("error = %#v, want MISSING_REQUIRED_FLAG", err)
	}
}

func TestForkEmptyToolNameHint(t *testing.T) {
	cp := &fakeForkControlPlane{}
	err := runForkErr(t, cp, command.Request{
		Args: []string{"src"},
		Flags: map[string]command.FlagValue{
			"tool-name": {Name: "tool-name", Type: command.FlagString, Changed: true},
		},
	})
	if cliErr, ok := err.(*output.CLIError); !ok || cliErr.Failure.Code != "MISSING_REQUIRED_FLAG" || cliErr.Failure.Hint != "Provide --tool-name." {
		t.Fatalf("unexpected empty --tool-name error: %#v", err)
	}
}

func TestForkPropagatesLookupFailure(t *testing.T) {
	want := errors.New("lookup failed")
	cp := &fakeForkControlPlane{getErr: want}
	err := runForkErr(t, cp, command.Request{
		Args: []string{"sdt-source"},
		Flags: map[string]command.FlagValue{
			"tool-name": {Name: "tool-name", Type: command.FlagString, String: "copy", Changed: true},
		},
	})
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

func TestForkPropagatesCreateFailure(t *testing.T) {
	want := errors.New("create failed")
	cp := &fakeForkControlPlane{callErr: want}
	err := runForkErr(t, cp, command.Request{
		Args: []string{"sdt-source"},
		Flags: map[string]command.FlagValue{
			"tool-name": {Name: "tool-name", Type: command.FlagString, String: "copy", Changed: true},
		},
	})
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

func runFork(t *testing.T, cp *fakeForkControlPlane, req command.Request) *command.Result {
	t.Helper()
	result, err := runForkResult(t, cp, req)
	if err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
	return result
}

func runForkErr(t *testing.T, cp *fakeForkControlPlane, req command.Request) error {
	t.Helper()
	_, err := runForkResult(t, cp, req)
	if err == nil {
		t.Fatal("Run returned nil error")
	}
	return err
}

func runForkResult(t *testing.T, cp *fakeForkControlPlane, req command.Request) (*command.Result, error) {
	t.Helper()
	runtime, err := forkDef().Build(command.Deps{ControlPlane: cp, Tools: cp})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	return runtime.Handler.Run(context.Background(), req)
}

// previewSourceTool returns the same source as sourceTool plus the preview-only
// configuration members, so the derived source-copy policy test covers them in
// preview mode without changing the stable fixture.
func previewSourceTool(id string) map[string]any {
	value := sourceTool(id)
	value["KeepaliveConfiguration"] = map[string]any{"KeepaliveMode": "MIXED", "KeepaliveTimeout": "600s"}
	value["AutoPause"] = false
	value["AutoResume"] = true
	// Object() decodes a copy, so write the member back to the source map.
	if logConfiguration, err := apivalue.Decode(value["LogConfiguration"]); err == nil {
		logConfiguration["ContentFormat"] = "auto"
		value["LogConfiguration"] = map[string]any(logConfiguration)
	}
	return map[string]any(value)
}

func sourceTool(id string) apivalue.Object {
	toolType := "code-interpreter"
	description := "source description"
	networkMode := "SANDBOX"
	timeout := uint64(300)
	tagKey := "env"
	tagValue := "unit"
	roleArn := "qcs::cam::uin/100000:roleName/source-role"
	mountName := "data"
	mountPath := "/data"
	readOnly := true
	image := "repo/app:latest"
	registryType := "TCR"
	imageDigest := "sha256:read-only"
	commandValue := "serve"
	logFile := "/logs/app.log"
	waaImageID := "img-source"
	osWorldVersion := "osworld2"
	persistent := true
	status := "ACTIVE"
	statusReason := "ready"
	createTime := "2026-01-01T00:00:00Z"
	updateTime := "2026-01-02T00:00:00Z"
	return apivalue.Object{
		"ToolId":                id,
		"ToolName":              "source",
		"ToolType":              toolType,
		"Status":                status,
		"Description":           description,
		"Persistent":            persistent,
		"DefaultTimeoutSeconds": timeout,
		"NetworkConfiguration":  apivalue.Object{"NetworkMode": networkMode},
		"Tags":                  []apivalue.Object{{"Key": tagKey, "Value": tagValue}},
		"CreateTime":            createTime,
		"UpdateTime":            updateTime,
		"RoleArn":               roleArn,
		"StorageMounts":         []apivalue.Object{{"Name": mountName, "MountPath": mountPath, "ReadOnly": readOnly}},
		"CustomConfiguration": apivalue.Object{
			"Image": image, "ImageRegistryType": registryType, "ImageDigest": imageDigest, "Command": []string{commandValue},
			"LivenessProbe": apivalue.Object{"HttpGet": apivalue.Object{"Path": "/health", "Port": uint64(8080)}},
			"RestartPolicy": "Always",
			"RestartConfig": apivalue.Object{"MaxRestarts": uint64(0)},
		},
		"ComputerConfiguration": apivalue.Object{
			"WAAConfiguration":     apivalue.Object{"ImageId": waaImageID},
			"OSWorldConfiguration": apivalue.Object{"Version": osWorldVersion},
		},
		"LogConfiguration": apivalue.Object{"LogSources": apivalue.Object{"Files": []string{logFile}}},
		"StatusReason":     statusReason,
	}
}

var _ command.ControlPlane = (*fakeForkControlPlane)(nil)
var _ command.ToolGetter = (*fakeForkControlPlane)(nil)

// Mutate every existing field, not only a newly added fixture field. This catches
// wrappers that accidentally freeze any current parser or flag definition.
func TestForkInheritsCurrentCreateFields(t *testing.T) {
	base := apicli.BindingFor("tool.create")
	for index, original := range base.Fields {
		t.Run(original.Name, func(t *testing.T) {
			create := apicli.BindingFor("tool.create")
			field := &create.Fields[index]
			field.Parser = "common.default_json"
			field.Required = true
			field.Inputs = []apicli.InputSpec{{Name: "replacement", Flag: "replacement", Type: command.FlagString, Usage: "Changed contract", Default: `{"default":true}`, SendDefault: true}}
			fork := forkBindingFromCreate(create)
			inherited := fork.Fields[index]
			if inherited.Parser != field.Parser || inherited.Inputs[0].Flag != "replacement" || inherited.Inputs[0].Usage != "Changed contract" || inherited.Required != (original.Name == "ToolName") {
				t.Fatalf("stale fork field: %+v", inherited)
			}
			builder := apicli.NewRequestBuilder(command.APIBinding{Fields: []apicli.FieldSpec{inherited}})
			request, err := builder.Build(command.Request{Flags: map[string]command.FlagValue{"replacement": {String: `{"value":true}`, Changed: true, Type: command.FlagString}}})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(request[original.Name], map[string]any{"value": true}) {
				t.Fatalf("parser did not follow contract: %#v", request)
			}
			if inherited.Inputs[0].Default != nil || inherited.Inputs[0].SendDefault {
				t.Fatal("fork default would overwrite source values")
			}
			if create.Fields[index].Inputs[0].Default == nil {
				t.Fatal("fork mutated create descriptor")
			}
			create.Fields = slices.Delete(create.Fields, index, index+1)
			for _, retained := range forkBindingFromCreate(create).Fields {
				if retained.Name == original.Name {
					t.Fatal("fork resurrected excluded field")
				}
			}
		})
	}
}

func TestEmptyStringOverridesFollowCurrentParser(t *testing.T) {
	fields := []apicli.FieldSpec{
		{Name: "Description", Parser: "common.default_json", Inputs: []apicli.InputSpec{{Flag: "description"}}},
		{Name: "NewString", Parser: "common.default_string", Inputs: []apicli.InputSpec{{Flag: "renamed-string"}}},
	}
	overrides := map[string]any{}
	applyExplicitEmptyStringOverrides(overrides, command.Request{Flags: map[string]command.FlagValue{
		"description": {Changed: true}, "renamed-string": {Changed: true}, "role-arn": {Changed: true},
	}}, fields)
	if !reflect.DeepEqual(overrides, map[string]any{"NewString": ""}) {
		t.Fatalf("stale empty string overrides: %#v", overrides)
	}
}

// forkCreateContractFields returns the create-contract members the fork
// descriptor must cover. The contract, not the production copy policy, defines
// the full set.
func forkCreateContractFields(t *testing.T) []string {
	t.Helper()
	catalog := apimeta.Get()
	if !catalog.HasObject("CreateSandboxToolRequest") {
		t.Fatal("the contract has no CreateSandboxToolRequest")
	}
	var fields []string
	for member := range catalog.Members("CreateSandboxToolRequest") {
		if member.Disabled {
			continue
		}
		fields = append(fields, member.Name)
	}
	slices.Sort(fields)
	return fields
}

// forkInheritedCreateRequest is this test's own expectation of what a fork
// copies from previewSourceTool. Every value is written here from the fixture
// and the create contract; the production copy policy is deliberately not an
// input, so a field the policy stops copying or starts rewriting fails loudly.
func forkInheritedCreateRequest() map[string]any {
	inherited := map[string]any{
		"ToolType":             "code-interpreter",
		"Description":          "source description",
		"Persistent":           true,
		"DefaultTimeout":       "300s",
		"NetworkConfiguration": map[string]any{"NetworkMode": "SANDBOX"},
		"Tags":                 []any{map[string]any{"Key": "env", "Value": "unit"}},
		"RoleArn":              "qcs::cam::uin/100000:roleName/source-role",
		"StorageMounts":        []any{map[string]any{"Name": "data", "MountPath": "/data", "ReadOnly": true}},
		"CustomConfiguration": map[string]any{
			"Image": "repo/app:latest", "ImageRegistryType": "enterprise", "Command": []any{"serve"},
			"LivenessProbe": map[string]any{"HttpGet": map[string]any{"Path": "/health", "Port": float64(8080)}},
			"RestartPolicy": "Always",
			"RestartConfig": map[string]any{"MaxRestarts": float64(0)},
		},
		"ComputerConfiguration": map[string]any{"WAAConfiguration": map[string]any{"ImageId": "img-source"}, "OSWorldConfiguration": map[string]any{"Version": "osworld2"}},
		"LogConfiguration":      map[string]any{"LogSources": map[string]any{"Files": []any{"/logs/app.log"}}},
	}
	// The preview contract adds the keepalive members and ContentFormat; the
	// stable contract has neither, so an expectation for them would be stale.
	if apimeta.ActiveChannel() == apimeta.Preview {
		inherited["LogConfiguration"] = map[string]any{
			"LogSources":    map[string]any{"Files": []any{"/logs/app.log"}},
			"ContentFormat": "auto",
		}
		inherited["KeepaliveConfiguration"] = map[string]any{"KeepaliveMode": "MIXED", "KeepaliveTimeout": "600s"}
		inherited["AutoPause"] = false
		inherited["AutoResume"] = true
	}
	return inherited
}

// forkDerivedFrom names the source member a create field is computed from when
// the two names differ, so the presence check follows the real source.
var forkDerivedFrom = map[string]string{
	"DefaultTimeout": "DefaultTimeoutSeconds",
}

// forkCopyPolicyProblems reports every way the source-copy policy can drift from
// the create contract: a contract field with no policy, a second declaration of
// one field, a stale exception for a field the contract no longer has, an
// inherited value the source fixture never provides, or an exception without a
// reason.
func forkCopyPolicyProblems(
	contractFields []string,
	fixtureFields map[string]bool,
	inherited map[string]any,
	replacement, overrideOnly map[string]string,
) []string {
	var problems []string
	declared := map[string]int{}
	for name := range inherited {
		declared[name]++
	}
	for name := range replacement {
		declared[name]++
		if strings.TrimSpace(replacement[name]) == "" {
			problems = append(problems, "replacement field "+name+" has no reason")
		}
	}
	for name := range overrideOnly {
		declared[name]++
		if strings.TrimSpace(overrideOnly[name]) == "" {
			problems = append(problems, "override-only field "+name+" has no reason")
		}
	}
	contract := map[string]bool{}
	for _, name := range contractFields {
		contract[name] = true
		switch declared[name] {
		case 0:
			problems = append(problems, "field "+name+" is missing from the source-copy policy")
		case 1:
		default:
			problems = append(problems, fmt.Sprintf("field %s is declared %d times across the inherited, replacement and override-only sets", name, declared[name]))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(declared)) {
		if !contract[name] {
			problems = append(problems, "field "+name+" is not a create-contract member, so its policy is stale")
		}
	}
	for _, name := range slices.Sorted(maps.Keys(inherited)) {
		source := name
		if derived, ok := forkDerivedFrom[name]; ok {
			source = derived
		}
		if !fixtureFields[source] {
			problems = append(problems, "field "+name+" has no value in the source fixture")
		}
	}
	return problems
}

// forkNormalize round-trips a value through JSON so two Go representations of
// the same wire value compare equal.
func forkNormalize(t *testing.T, value any) any {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encode %#v: %v", value, err)
	}
	var decoded any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("decode %#v: %v", value, err)
	}
	return decoded
}

// TestForkCopyPolicyRejectsDrift keeps the coverage guard honest: each input the
// test must not silently accept is reported as a problem.
func TestForkCopyPolicyRejectsDrift(t *testing.T) {
	contract := []string{"ToolName", "ToolType"}
	fixture := map[string]bool{"ToolName": true, "ToolType": true}
	inherited := func() map[string]any { return map[string]any{"ToolType": "code-interpreter"} }
	replacement := func() map[string]string {
		return map[string]string{"ToolName": "a fork must use the new name supplied by --tool-name"}
	}
	base := func() []string {
		return forkCopyPolicyProblems(contract, fixture, inherited(), replacement(), nil)
	}
	if problems := base(); len(problems) != 0 {
		t.Fatalf("a consistent policy reported problems: %v", problems)
	}
	// A contract field with no policy at all.
	if problems := forkCopyPolicyProblems([]string{"ToolName", "ToolType", "Tags"}, fixture, inherited(), replacement(), nil); len(problems) == 0 {
		t.Fatal("a contract field without any policy passed")
	}
	// An inherited value the source fixture never provides.
	withoutFixture := map[string]bool{"ToolName": true}
	if problems := forkCopyPolicyProblems(contract, withoutFixture, inherited(), replacement(), nil); len(problems) == 0 {
		t.Fatal("an inherited field without a fixture value passed")
	}
	// A stale exception for a field the contract dropped.
	stale := replacement()
	stale["ClientToken"] = "an idempotency token must be newly supplied"
	if problems := forkCopyPolicyProblems(contract, fixture, inherited(), stale, nil); len(problems) == 0 {
		t.Fatal("an exception for a field outside the contract passed")
	}
	// The same field declared as both replacement and override-only.
	overlap := forkCopyPolicyProblems(contract, fixture, inherited(), replacement(),
		map[string]string{"ToolName": "override-only wins over the copied name"})
	if len(overlap) == 0 {
		t.Fatal("a field declared twice passed")
	}
	// An exception with no reason.
	reasonless := replacement()
	reasonless["ToolName"] = " "
	if problems := forkCopyPolicyProblems(contract, fixture, inherited(), reasonless, nil); len(problems) == 0 {
		t.Fatal("an exception without a reason passed")
	}
}
