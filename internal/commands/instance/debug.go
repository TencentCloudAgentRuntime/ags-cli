package instance

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/toolcopy"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	requestio "github.com/TencentCloudAgentRuntime/ags-cli/internal/request"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/textview"
)

const (
	envdMountName     = "envd"
	envdMountPath     = "/envd"
	envdImageRef      = "ccr.ccs.tencentyun.com/ags-image/envd:0.5.14-oci@sha256:43c08fd82898943f93f551d9ccb0cd1792d45d5ae4e315f9146e69efe216f27d"
	envdImageSubPath  = "/usr/bin/envd"
	envdRegistryType  = "personal"
	debugPortName     = "envd"
	debugPort         = 49983
	debugPortProtocol = "TCP"
	debugProbeScheme  = "HTTP"
	debugHealthPath   = "/health"
	defaultNameMaxLen = 50
	defaultTimeout    = "1h"
	debugReadyTimeout = 10 * time.Minute
	debugPollInterval = 5 * time.Second
	debugCleanupWait  = 30 * time.Second
	debugCleanupHint  = "Cleanup was attempted for the temporary debug resources. Re-run the same 'agr instance debug' command to retry."
)

func debugDef() command.Def {
	spec := command.Spec{
		ID:    "instance.debug",
		Path:  []string{"instance", "debug"},
		Use:   "debug",
		Short: "Create a debug instance from an existing tool",
		Long: `Create a temporary debug tool from an existing tool, wait for it to be ready,
then start a debug instance.

Review the source command, arguments and probe before running the suggested
exec command. If the source has no usable startup command, the example lists
the working directory with /bin/sh. Run the cleanup commands in order when
finished.`,
		Examples: []string{
			"agr instance debug --tool-id sdt-xxxx",
			`agr instance debug --tool-name my-tool -o json --jq '.Data | {SourceCommand, SourceArgs, SourceProbe, Exec: .Connection.Exec, CleanupCommands}'`,
		},
		SupportsJSON: true,
		Flags: []command.FlagSpec{
			{Name: "tool-id", Usage: "Source sandbox tool ID", Type: command.FlagString, Workflow: true},
			{Name: "tool-name", Shorthand: "t", Usage: "Source sandbox tool name", Type: command.FlagString, Workflow: true},
			{Name: "timeout", Usage: "Instance lifetime timeout for the created debug instance", Type: command.FlagString, Default: defaultTimeout, Workflow: true},
			{Name: "auth-mode", Usage: "Auth mode for the debug instance: DEFAULT, TOKEN, NONE, PUBLIC", Values: []string{"DEFAULT", "TOKEN", "NONE", "PUBLIC"}, Type: command.FlagString, Workflow: true},
			{
				Name:     "mount-options",
				Usage:    "MountOptions as JSON array, @file, or - for stdin",
				Format:   `[{"Name":"<name>","MountPath":"<path>"}]`,
				Examples: []string{`agr instance debug --tool-id sdt-xxxx --mount-options '[{"Name":"data","MountPath":"/workspace"}]'`},
				Type:     command.FlagString, Workflow: true,
			},
			{
				Name:     "custom-configuration",
				Usage:    "CustomConfiguration JSON object for the debug instance, @file, or - for stdin",
				Format:   `{"Env":[{"Name":"KEY","Value":"VAL"}],"SecurityContext":{"Privileged":false,"Capabilities":{"Drop":["ALL"]}}}`,
				Examples: []string{`agr instance debug --tool-id sdt-xxxx --custom-configuration '{"Env":[{"Name":"MY_VAR","Value":"hello"}]}'`, `agr instance debug --tool-id sdt-xxxx --custom-configuration '{"SecurityContext":{"Privileged":false,"Capabilities":{"Drop":["ALL"]}}}' -o text`},
				Type:     command.FlagString, Workflow: true,
			},
			{
				Name:     "metadata",
				Usage:    "Metadata as JSON array, @file, or - for stdin",
				Format:   `[{"Name":"<name>","Value":"<value>"}]`,
				Examples: []string{`agr instance debug --tool-id sdt-xxxx --metadata '[{"Name":"env","Value":"debug"}]'`},
				Type:     command.FlagString, Workflow: true,
			},
			{Name: "client-token", Usage: "Client token for duplicate creation protection", Type: command.FlagString, Workflow: true},
		},
		Output: command.OutputSpec{
			DataType:    "DebugInstanceResult",
			Description: "Debug tool and instance details, optional source command, arguments and probe, connection examples and ordered cleanup commands.",
			Effects:     []string{"create:tool", "create:instance"},
		},
		Failures: append([]string{
			"CONFLICTING_FLAGS", "CLIENT_TOKEN_CONFLICT", "DEBUG_MOUNT_CONFLICT", "DEBUG_ROLE_ARN_REQUIRED",
			"INVALID_JSON_FLAG", "INVALID_REQUEST_INPUT", "MISSING_REQUIRED_FLAG", "TOOL_NOT_FOUND", "INSTANCE_NOT_FOUND",
		}, resourcewait.FailureCodes()...),
	}
	return command.Def{
		Spec:   spec,
		Groups: apicli.GroupsFor("instance"),
		Source: command.SourceWorkflow,
		Build: func(deps command.Deps) (command.Runtime, error) {
			if deps.ControlPlane == nil || deps.Tools == nil || deps.Instances == nil || deps.InstanceDeletion == nil || deps.ToolDeletion == nil {
				return command.Runtime{}, fmt.Errorf("instance.debug requires control-plane calls, instance and tool lookups, and cleanup support")
			}
			deps = deps.WithDefaults()
			return command.Runtime{
				Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
					return runDebug(ctx, req, deps)
				}),
			}, nil
		},
	}
}

func runDebug(ctx context.Context, req command.Request, deps command.Deps) (*command.Result, error) {
	for _, name := range []string{"mount-options", "custom-configuration", "metadata"} {
		if err := req.InputSource.Check(req.Flags[name].String); err != nil {
			return nil, err
		}
	}
	toolID := req.Flags["tool-id"].String
	toolName := req.Flags["tool-name"].String

	if toolID != "" && toolName != "" {
		return nil, output.NewError(failure.ConflictingFlags, "cannot specify both --tool-id and --tool-name", "Provide either --tool-id or --tool-name.")
	}
	if toolID == "" && toolName == "" {
		return nil, output.NewError(failure.MissingRequiredFlag, "must specify either --tool-id or --tool-name/-t", "Provide --tool-id for a tool ID or --tool-name for a tool name.")
	}

	// Resolve tool-name to tool-id via DescribeSandboxToolList.
	sourceToolID := toolID
	if toolName != "" {
		resp, err := deps.ControlPlane.Call(ctx, "DescribeSandboxToolList", map[string]any{
			"Filters": []map[string]any{
				{"Name": "ToolName", "Values": []string{toolName}},
			},
		})
		if err != nil {
			return nil, err
		}
		id := resolveToolIDFromList(resp, toolName)
		if id == "" {
			return nil, output.NewError(failure.ToolNotFound, fmt.Sprintf("tool not found: %s", toolName), "Run 'agr tool list' to find available tools.")
		}
		sourceToolID = id
	}

	sourceTool, err := deps.Tools.GetTool(ctx, sourceToolID)
	if err != nil {
		return nil, err
	}
	if err := validateDebugMountAvailable(sourceTool["StorageMounts"]); err != nil {
		return nil, err
	}
	if strings.TrimSpace(sourceTool.String("RoleArn")) == "" {
		return nil, output.NewError(failure.DebugRoleARNRequired,
			"source tool must have RoleArn to add the envd image mount",
			"Use a source tool with RoleArn configured because image storage mounts require it.",
		)
	}

	instanceTimeout := req.Flags["timeout"].String
	if strings.TrimSpace(instanceTimeout) == "" {
		instanceTimeout = defaultTimeout
	}

	// Pre-parse instance flags early to fail fast on invalid JSON before creating resources.
	extraInstanceParams := map[string]any{}
	if v := req.Flags["auth-mode"].String; v != "" {
		extraInstanceParams["AuthMode"] = v
	}
	for _, flagDef := range []struct {
		flag string
		key  string
	}{
		{"mount-options", "MountOptions"},
		{"custom-configuration", "CustomConfiguration"},
		{"metadata", "Metadata"},
	} {
		if v := req.Flags[flagDef.flag].String; v != "" {
			data, err := req.InputSource.ReadFlagFrom(v, req.Input(deps))
			if err != nil {
				return nil, err
			}
			var parsed any
			if err := json.Unmarshal(data, &parsed); err != nil {
				return nil, output.NewError(failure.InvalidJSONFlag,
					fmt.Sprintf("invalid JSON for --%s: %v", flagDef.flag, err),
					fmt.Sprintf("Provide a valid JSON value for --%s, @file, or - for stdin.", flagDef.flag),
				)
			}
			extraInstanceParams[flagDef.key] = parsed
		}
	}

	debugToolName := defaultDebugToolName(sourceTool.String("ToolName"), sourceToolID, deps.Now())
	description := fmt.Sprintf("Debug tool for %s (%s)", displayToolName(sourceTool, sourceToolID), sourceToolID)

	addedMount := envdMount()
	createReq, err := buildCreateRequest(sourceTool, debugToolName, description, req.Flags["client-token"].String, addedMount)
	if err != nil {
		return nil, err
	}
	resp, err := deps.ControlPlane.Call(ctx, "CreateSandboxTool", createReq)
	if err != nil {
		return nil, err
	}

	debugToolID := resp.String("ToolId")
	if strings.TrimSpace(debugToolID) == "" {
		return nil, fmt.Errorf("no tool id returned from CreateSandboxTool")
	}
	if _, err := waitForToolReady(ctx, deps.Tools, debugToolID); err != nil {
		cleanupDebugResources(ctx, deps, "", debugToolID)
		return nil, err
	}

	startResp, err := deps.ControlPlane.Call(ctx, "StartSandboxInstance", func() map[string]any {
		r := map[string]any{
			"ToolId":  debugToolID,
			"Timeout": instanceTimeout,
		}
		for k, v := range extraInstanceParams {
			r[k] = v
		}
		return r
	}())
	if err != nil {
		cleanupDebugResources(ctx, deps, "", debugToolID)
		return nil, err
	}
	instanceID := startResp.Object("Instance").String("InstanceId")
	if strings.TrimSpace(instanceID) == "" {
		cleanupDebugResources(ctx, deps, "", debugToolID)
		return nil, fmt.Errorf("no instance id returned from StartSandboxInstance")
	}
	instance, err := waitForInstanceRunning(ctx, deps.Instances, instanceID, resourcewait.OptionsFromDeps(deps))
	if err != nil {
		cleanupDebugResources(ctx, deps, instanceID, debugToolID)
		cliErr := output.ClassifyError(err)
		if cliErr != nil && cliErr.Failure != nil && strings.HasPrefix(cliErr.Failure.Code, "WAIT_") {
			cliErr.Failure.Hint = debugCleanupHint
		}
		return nil, err
	}

	sourceConfig := sourceTool.Object("CustomConfiguration")
	connection := connectionData(instanceID, sourceConfig)
	cleanup := []string{
		fmt.Sprintf("agr instance delete %s --yes --wait", instanceID),
		fmt.Sprintf("agr tool delete %s --yes --wait", debugToolID),
	}
	data := map[string]any{
		"SourceToolId":    sourceToolID,
		"SourceToolName":  sourceTool.String("ToolName"),
		"ToolId":          debugToolID,
		"ToolName":        debugToolName,
		"InstanceId":      instanceID,
		"Instance":        instance,
		"Status":          instance.String("Status"),
		"Timeout":         instanceTimeout,
		"Connection":      connection,
		"CleanupCommands": cleanup,
		"Command":         []string{envdMountPath},
		"AddedMount":      addedMount,
	}
	var sourceFields []textview.KeyValue
	for _, field := range []string{"Command", "Args", "Probe"} {
		if value := sourceConfig[field]; value != nil {
			key := "Source" + field
			data[key] = value
			sourceFields = append(sourceFields, textview.KeyValue{Key: key, Value: sourceConfig.Display(field)})
		}
	}
	return &command.Result{
		Data: data,
		Effects: []output.Effect{
			{Kind: "create", Resource: "tool", Id: debugToolID},
			{Kind: "create", Resource: "instance", Id: instanceID},
		},
		Text: func(w io.Writer) {
			fmt.Fprintf(w, "Debug instance ready: %s\n", instanceID)
			rows := []textview.KeyValue{
				{Key: "InstanceID", Value: instanceID},
				{Key: "Status", Value: instance.String("Status")},
				{Key: "ToolID", Value: debugToolID},
				{Key: "ToolName", Value: debugToolName},
				{Key: "SourceToolID", Value: sourceToolID},
				{Key: "Timeout", Value: instanceTimeout},
				{Key: "Exec", Value: connection["Exec"]},
				{Key: "Login", Value: connection["Login"]},
				{Key: "Proxy", Value: connection["Proxy"]},
				{Key: "Command", Value: envdMountPath},
				{Key: "AddedMount", Value: fmt.Sprintf("%s:%s -> %s", envdImageRef, envdImageSubPath, envdMountPath)},
			}
			textview.PrintKV(w, append(rows, sourceFields...))
			fmt.Fprintln(w, "CleanupCommands:")
			for _, cmd := range cleanup {
				fmt.Fprintln(w, "  "+cmd)
			}
		},
	}, nil
}

func waitForToolReady(ctx context.Context, cp command.ToolGetter, toolID string) (apivalue.Object, error) {
	waitCtx, cancel := context.WithTimeout(ctx, debugReadyTimeout)
	defer cancel()
	startedAt := time.Now()
	for attempts := 1; ; attempts++ {
		tool, err := cp.GetTool(waitCtx, toolID)
		if err != nil {
			return nil, err
		}
		status := strings.ToUpper(tool.String("Status"))
		switch status {
		case "ACTIVE", "READY":
			return tool, nil
		case "FAILED":
			message := fmt.Sprintf("debug tool %s failed to become ready (status: %s)", toolID, status)
			details := map[string]any{
				"ResourceType": "tool",
				"ResourceId":   toolID,
				"Operation":    string(resourcewait.OperationCreate),
				"LastStatus":   status,
				"Attempts":     attempts,
				"Elapsed":      time.Since(startedAt).Round(time.Millisecond).String(),
			}
			if reason := strings.TrimSpace(tool.String("StatusReason")); reason != "" {
				message += ": " + reason
				details["StatusReason"] = reason
			}
			return nil, output.NewCLIError(&output.Failure{
				Code:    string(failure.WaitFailed),
				Kind:    output.KindGenericError,
				Message: message,
				Details: details,
				Hint:    debugCleanupHint,
			})
		}
		if err := waitBeforeRetry(waitCtx); err != nil {
			return nil, fmt.Errorf("timed out waiting for debug tool %s to become ready: %w", toolID, err)
		}
	}
}

func waitForInstanceRunning(ctx context.Context, cp command.InstanceGetter, instanceID string, options resourcewait.Options) (apivalue.Object, error) {
	return resourcewait.WaitForInstanceWithPolicy(
		ctx,
		instanceID,
		cp.GetInstance,
		resourcewait.InstancePolicy(resourcewait.OperationCreate),
		options,
	)
}

func waitBeforeRetry(ctx context.Context) error {
	timer := time.NewTimer(debugPollInterval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func cleanupDebugResources(ctx context.Context, deps command.Deps, instanceID, toolID string) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), debugCleanupWait)
	defer cancel()
	warn := func(resource, id string, err error) {
		message := fmt.Sprintf("Warning: failed to cleanup debug %s %s: %v", resource, id, err)
		fmt.Fprintln(deps.IO.ErrOut, deps.Redactor().RedactString(message))
	}
	if strings.TrimSpace(instanceID) != "" {
		if err := deps.InstanceDeletion.DeleteInstance(cleanupCtx, instanceID); err != nil {
			warn("instance", instanceID, err)
		}
	}
	if strings.TrimSpace(toolID) != "" {
		if err := deps.ToolDeletion.DeleteTool(cleanupCtx, toolID); err != nil {
			warn("tool", toolID, err)
		}
	}
}

func connectionData(instanceID string, sourceConfig apivalue.Object) map[string]string {
	var startup struct {
		Command []string
		Args    []string
	}
	example := "/bin/sh -c 'pwd && ls -la'"
	if err := apivalue.Project(sourceConfig, &startup); err == nil && len(startup.Command) > 0 {
		if executable := strings.TrimSpace(startup.Command[0]); executable != "" {
			example = shellJoin(slices.Concat([]string{executable}, startup.Command[1:], startup.Args))
		}
	}
	return map[string]string{
		"Exec":  fmt.Sprintf("agr instance exec %s -- %s", instanceID, example),
		"Login": fmt.Sprintf("agr instance login %s --user \"YOUR_USER\"", instanceID),
		"Proxy": fmt.Sprintf("agr instance proxy %s", instanceID),
	}
}

func buildCreateRequest(sourceTool apivalue.Object, toolName, description, clientToken string, addedMount map[string]any) (map[string]any, error) {
	req, err := toolcopy.Request(sourceTool)
	if err != nil {
		return nil, err
	}
	customConfig, err := customConfigurationRequest(req["CustomConfiguration"])
	if err != nil {
		return nil, err
	}
	storageMounts, err := storageMountsRequest(req["StorageMounts"], addedMount)
	if err != nil {
		return nil, err
	}
	req["ToolName"] = toolName
	req["Description"] = description
	req["StorageMounts"] = storageMounts
	req["CustomConfiguration"] = customConfig
	if strings.TrimSpace(clientToken) != "" {
		req["ClientToken"] = clientToken
	}
	return req, nil
}

func customConfigurationRequest(source any) (map[string]any, error) {
	var custom map[string]any
	if source != nil {
		if err := jsonRoundTrip(source, &custom); err != nil {
			return nil, err
		}
	}
	if custom == nil {
		custom = map[string]any{}
	}
	delete(custom, "ImageDigest")
	delete(custom, "LivenessProbe")
	delete(custom, "RestartPolicy")
	delete(custom, "RestartConfig")
	custom["Command"] = []string{envdMountPath}
	custom["Args"] = []string{}
	custom["Ports"] = debugPorts()
	custom["Probe"] = debugProbe()
	return custom, nil
}

func debugPorts() []map[string]any {
	return []map[string]any{{
		"Name":     debugPortName,
		"Port":     debugPort,
		"Protocol": debugPortProtocol,
	}}
}

func debugProbe() map[string]any {
	return map[string]any{
		"HttpGet": map[string]any{
			"Path":   debugHealthPath,
			"Port":   debugPort,
			"Scheme": debugProbeScheme,
		},
		"ReadyTimeoutMs":   30000,
		"ProbeTimeoutMs":   2000,
		"ProbePeriodMs":    1000,
		"SuccessThreshold": 1,
		"FailureThreshold": 30,
	}
}

func storageMountsRequest(value any, addedMount map[string]any) ([]map[string]any, error) {
	wrapper, err := apivalue.Decode(map[string]any{"Mounts": value})
	if err != nil {
		return nil, err
	}
	source := wrapper.Objects("Mounts")
	mounts := make([]map[string]any, 0, len(source)+1)
	for _, mount := range source {
		if mount == nil {
			continue
		}
		var item map[string]any
		if err := jsonRoundTrip(mount, &item); err != nil {
			return nil, err
		}
		if storageSource, ok := item["StorageSource"].(map[string]any); ok {
			if image, ok := storageSource["Image"].(map[string]any); ok {
				delete(image, "Digest")
			}
		}
		mounts = append(mounts, item)
	}
	mounts = append(mounts, addedMount)
	return mounts, nil
}

func validateDebugMountAvailable(value any) error {
	wrapper, err := apivalue.Decode(map[string]any{"Mounts": value})
	if err != nil {
		return err
	}
	mounts := wrapper.Objects("Mounts")
	for _, mount := range mounts {
		if mount == nil {
			continue
		}
		if strings.EqualFold(mount.String("Name"), envdMountName) || mount.String("MountPath") == envdMountPath {
			return output.NewError(failure.DebugMountConflict,
				"source tool already uses the debug mount name or path",
				"Choose a source tool that does not define mount name envd or mount path /envd.",
			)
		}
	}
	return nil
}

func envdMount() map[string]any {
	return map[string]any{
		"Name":      envdMountName,
		"MountPath": envdMountPath,
		"ReadOnly":  true,
		"StorageSource": map[string]any{
			"Image": map[string]any{
				"Reference":         envdImageRef,
				"ImageRegistryType": envdRegistryType,
				"SubPath":           envdImageSubPath,
			},
		},
	}
}

// resolveToolIDFromList extracts the ToolId of the first tool matching toolName
// from a DescribeSandboxToolList response.
func resolveToolIDFromList(response apivalue.Object, toolName string) string {
	for _, tool := range response.Objects("SandboxToolSet") {
		if tool.String("ToolName") == toolName {
			return tool.String("ToolId")
		}
	}
	return ""
}

func defaultDebugToolName(sourceName, sourceToolID string, now time.Time) string {
	base := strings.TrimSpace(sourceName)
	if base == "" {
		base = strings.TrimSpace(sourceToolID)
	}
	if base == "" {
		base = "tool"
	}
	suffix := "-debug-" + now.UTC().Format("20060102150405")
	if len(base)+len(suffix) > defaultNameMaxLen {
		base = base[:max(1, defaultNameMaxLen-len(suffix))]
		base = strings.TrimRight(base, "-_")
		if base == "" {
			base = "tool"
		}
	}
	return base + suffix
}

func displayToolName(tool apivalue.Object, fallbackID string) string {
	if name := tool.String("ToolName"); name != "" {
		return name
	}
	return fallbackID
}

func jsonRoundTrip(src any, dst any) error {
	raw, err := json.Marshal(src)
	if err != nil {
		return err
	}
	return requestio.DecodeJSON(raw, dst)
}
