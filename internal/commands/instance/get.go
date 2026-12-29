package instance

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/sandboxconfig"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/textview"
)

func getDef() command.Def {
	spec := command.Spec{
		ID:           "instance.get",
		Path:         []string{"instance", "get"},
		Use:          "get <instance-id>",
		Short:        "Get instance details",
		Long:         "Get detailed information about a specific instance.",
		Args:         []command.ArgSpec{{Name: "instance-id", Required: true}},
		Flags:        []command.FlagSpec{resourcewait.Flag()},
		SupportsJSON: true,
		Output:       command.OutputSpec{DataType: "Instance", Effects: []string{"read:instance"}},
		Failures:     append([]string{"INSTANCE_NOT_FOUND", "MISSING_REQUIRED_ARG"}, resourcewait.StatusFailureCodes()...),
	}
	return command.Def{
		Spec:   spec,
		Groups: apicli.GroupsFor("instance"),
		Source: command.SourceWorkflow,
		Build: func(deps command.Deps) (command.Runtime, error) {
			cp := deps.Instances
			if cp == nil {
				return command.Runtime{}, fmt.Errorf("instance.get requires command.Deps.Instances")
			}
			return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
				instanceID := req.ArgValues["instance-id"]
				if instanceID == "" && len(req.Args) > 0 {
					instanceID = req.Args[0]
				}
				if strings.TrimSpace(instanceID) == "" {
					return nil, output.NewError(failure.MissingRequiredArg, "missing instance id", "Provide <instance-id>.")
				}
				var instance apivalue.Object
				var err error
				if resourcewait.Requested(req) {
					instance, err = resourcewait.WaitForInstance(ctx, instanceID, cp.GetInstance, resourcewait.OptionsFromDeps(deps))
				} else {
					instance, err = cp.GetInstance(ctx, instanceID)
				}
				if err != nil {
					return nil, err
				}
				return getResult(instance), nil
			})}, nil
		},
	}
}

// getResult returns the canonical command result for an Instance. Lifecycle
// mutation commands reuse it after --wait reaches the expected state.
func getResult(instance apivalue.Object) *command.Result {
	return &command.Result{
		Data: canonicalData(instance),
		Text: func(w io.Writer) {
			renderInstanceDetails(w, instance)
		},
	}
}

func renderInstanceDetails(w io.Writer, instance apivalue.Object) {
	kvs := []textview.KeyValue{
		{Key: "ID", Value: instance.String("InstanceId")},
		{Key: "ToolID", Value: instance.String("ToolId")},
		{Key: "ToolName", Value: instance.String("ToolName")},
		{Key: "Status", Value: instance.String("Status")},
		{Key: "Created", Value: instance.String("CreateTime")},
	}
	if value := instance.String("UpdateTime"); value != "" {
		kvs = append(kvs, textview.KeyValue{Key: "Updated", Value: value})
	}
	if instance["TimeoutSeconds"] != nil {
		kvs = append(kvs, textview.KeyValue{Key: "Timeout", Value: formatTimeout(uint64(instance.Int64("TimeoutSeconds")))})
	}
	if value := instance.String("ExpiresAt"); value != "" {
		kvs = append(kvs, textview.KeyValue{Key: "Expires", Value: value})
	}
	if value := instance.String("StopReason"); value != "" {
		kvs = append(kvs, textview.KeyValue{Key: "StopReason", Value: value})
	}
	if mountOpts := mountOptionsDetail(instance.Objects("MountOptions")); mountOpts != "" {
		kvs = append(kvs, textview.KeyValue{Key: "MountOptions", Value: mountOpts})
	}
	for _, field := range sandboxconfig.Details(instance, false) {
		kvs = append(kvs, textview.KeyValue{Key: field.Name, Value: field.Value})
	}
	textview.PrintKV(w, kvs)
}
