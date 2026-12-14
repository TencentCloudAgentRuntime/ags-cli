package get

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/sandboxconfig"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/tooltags"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// ControlPlane supplies the tool lookup used by the get workflow.
type ControlPlane interface {
	GetTool(ctx context.Context, toolID string) (apivalue.Object, error)
}

// Module returns this package's command module.
func Module() command.Module {
	spec := command.Spec{
		ID:           "tool.get",
		Path:         []string{"tool", "get"},
		Use:          "get <tool-id>",
		Short:        "Get tool details",
		SupportsJSON: true,
		Args: []command.ArgSpec{
			{Name: "tool-id", Required: true, Description: "Sandbox tool ID."},
		},
		Flags: []command.FlagSpec{resourcewait.Flag()},
		Output: command.OutputSpec{
			DataType:    "SandboxTool",
			Description: "Sandbox tool details.",
		},
		Failures: append([]string{"MISSING_REQUIRED_ARG", "TOOL_NOT_FOUND"}, resourcewait.StatusFailureCodes()...),
	}
	groups := []command.GroupSpec{
		{
			Path:    []string{"tool"},
			Use:     "tool",
			Short:   "Manage sandbox tools",
			Long:    "Manage sandbox tools (templates). Tools define the type and capabilities of sandbox instances.",
			Aliases: []string{"t"},
		},
	}
	return command.Module{
		Descriptor: command.Descriptor{
			Spec:   spec,
			Groups: groups,
			Source: command.SourceWorkflow,
		},
		Build: func(deps command.Deps) (command.Runtime, error) {
			cp, ok := deps.ControlPlane.(ControlPlane)
			if !ok {
				return command.Runtime{}, fmt.Errorf("tool.get requires command.Deps.ControlPlane implementing tool/get.ControlPlane")
			}
			return command.Runtime{
				Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
					toolID := req.ArgValues["tool-id"]
					if toolID == "" && len(req.Args) > 0 {
						toolID = req.Args[0]
					}
					if strings.TrimSpace(toolID) == "" {
						return nil, output.NewUsageError("MISSING_REQUIRED_ARG", "missing tool id", "Provide <tool-id>.")
					}
					var tool apivalue.Object
					var err error
					if resourcewait.Requested(req) {
						tool, err = resourcewait.WaitForTool(ctx, toolID, cp.GetTool, resourcewait.OptionsFromDeps(deps))
					} else {
						tool, err = cp.GetTool(ctx, toolID)
					}
					if err != nil {
						return nil, err
					}
					return Result(tool), nil
				}),
			}, nil
		},
	}
}

// Result returns the canonical command result for a Tool. Lifecycle mutation
// commands reuse it after --wait reaches ACTIVE.
func Result(tool apivalue.Object) *command.Result {
	return &command.Result{
		Data: CanonicalData(tool),
		Text: func(w io.Writer) {
			renderToolDetails(w, tool)
		},
	}
}

func renderToolDetails(w io.Writer, tool apivalue.Object) {
	tagsStr := strings.Join(tooltags.Sorted(tool.Objects("Tags")), ", ")
	if tagsStr == "" {
		tagsStr = "-"
	}
	networkMode := tool.Object("NetworkConfiguration").String("NetworkMode")
	if networkMode == "" {
		networkMode = "-"
	}
	kvs := []keyValue{
		{key: "ID", value: tool.String("ToolId")},
		{key: "Name", value: tool.String("ToolName")},
		{key: "Type", value: tool.String("ToolType")},
		{key: "Status", value: tool.String("Status")},
		{key: "NetworkMode", value: networkMode},
		{key: "Description", value: tool.String("Description")},
		{key: "Tags", value: tagsStr},
		{key: "Created", value: formatShortTime(tool.String("CreateTime"))},
	}
	if value := tool.String("StatusReason"); value != "" {
		kvs = append(kvs, keyValue{key: "StatusReason", value: value})
	}
	if value := tool.String("RoleArn"); value != "" {
		kvs = append(kvs, keyValue{key: "RoleArn", value: value})
	}
	if mounts := formatStorageMountsDetail(tool.Objects("StorageMounts")); mounts != "" {
		kvs = append(kvs, keyValue{key: "StorageMounts", value: mounts})
	}
	for _, field := range sandboxconfig.Details(tool, true) {
		kvs = append(kvs, keyValue{key: field.Name, value: field.Value})
	}
	printKV(w, kvs)
}

// CanonicalData is shared by get, list and waited mutation results.
func CanonicalData(tool apivalue.Object) map[string]any {
	data := map[string]any{}
	for _, field := range []string{"ToolId", "ToolName", "ToolType", "Status", "StatusReason", "Description", "CreateTime", "UpdateTime", "RoleArn"} {
		data[field] = tool.String(field)
	}
	for _, field := range []string{"Persistent", "DefaultTimeoutSeconds", "NetworkConfiguration", "StorageMounts", "CustomConfiguration", "ComputerConfiguration", "LogConfiguration"} {
		data[field] = tool[field]
	}
	// Keep the historical tag map unless it would discard wire extensions.
	tags, err := tool.ReadObjects("Tags")
	if err != nil {
		return apivalue.ExtendResponse(data, tool)
	}
	for _, tag := range tags {
		for name := range tag {
			if name != "Key" && name != "Value" {
				return apivalue.ExtendResponse(data, tool)
			}
		}
	}
	data["Tags"] = tooltags.Values(tags)
	return apivalue.ExtendResponse(data, tool)
}

type keyValue struct {
	key   string
	value string
}

func printKV(w io.Writer, pairs []keyValue) {
	maxLen := 0
	for _, kv := range pairs {
		if len(kv.key) > maxLen {
			maxLen = len(kv.key)
		}
	}
	for _, kv := range pairs {
		fmt.Fprintf(w, "%-*s  %s\n", maxLen, kv.key+":", kv.value)
	}
}

func formatStorageMountsDetail(mounts []apivalue.Object) string {
	if len(mounts) == 0 {
		return ""
	}
	var lines []string
	for i, mount := range mounts {
		lines = append(lines, fmt.Sprintf("\n  [%d] %s", i+1, mount.String("Name")))
		if cos := mount.Object("StorageSource").Object("Cos"); cos != nil {
			lines = append(lines, fmt.Sprintf("      Bucket: %s", cos.String("BucketName")))
			lines = append(lines, fmt.Sprintf("      Path:   %s", cos.String("BucketPath")))
		}
		lines = append(lines, fmt.Sprintf("      Mount:  %s", mount.String("MountPath")))
		readOnly, _ := mount["ReadOnly"].(bool)
		lines = append(lines, fmt.Sprintf("      RO:     %t", readOnly))
	}
	return strings.Join(lines, "\n")
}

func formatShortTime(isoTime string) string {
	if isoTime == "" {
		return "-"
	}
	if parsed, err := time.Parse(time.RFC3339, isoTime); err == nil {
		return parsed.Format("01-02 15:04")
	}
	if len(isoTime) >= 16 {
		return isoTime[5:16]
	}
	return isoTime
}
