package get

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	instanceview "github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/instance/internal/instanceview"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/resourcewait"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/internal/sandboxconfig"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// ControlPlane supplies the instance lookup used by the get workflow.
type ControlPlane interface {
	GetInstance(ctx context.Context, instanceID string) (apivalue.Object, error)
}

// Module returns this package's command module.
func Module() command.Module {
	spec := command.Spec{
		ID:           "instance.get",
		Path:         []string{"instance", "get"},
		Use:          "get <instance-id>",
		Short:        "Get instance details",
		Long:         "Get detailed information about a specific instance.",
		Args:         []command.ArgSpec{{Name: "instance-id", Required: true}},
		Flags:        []command.FlagSpec{resourcewait.Flag()},
		SupportsJSON: true,
		Output:       command.OutputSpec{DataType: "Instance"},
		Failures:     append([]string{"INSTANCE_NOT_FOUND", "MISSING_REQUIRED_ARG"}, resourcewait.StatusFailureCodes()...),
	}
	return command.Module{
		Descriptor: command.Descriptor{
			Spec: spec,
			Groups: []command.GroupSpec{{
				Path:    []string{"instance"},
				Use:     "instance",
				Short:   "Manage sandbox instances",
				Long:    "Manage sandbox instances and related data-plane workflows.",
				Aliases: []string{"i"},
			}},
			Source: command.SourceWorkflow,
		},
		Build: func(deps command.Deps) (command.Runtime, error) {
			cp, ok := deps.ControlPlane.(ControlPlane)
			if !ok {
				return command.Runtime{}, fmt.Errorf("instance.get requires command.Deps.ControlPlane implementing instance/get.ControlPlane")
			}
			return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
				instanceID := req.ArgValues["instance-id"]
				if instanceID == "" && len(req.Args) > 0 {
					instanceID = req.Args[0]
				}
				if strings.TrimSpace(instanceID) == "" {
					return nil, output.NewUsageError("MISSING_REQUIRED_ARG", "missing instance id", "Provide <instance-id>.")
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
				return Result(instance), nil
			})}, nil
		},
	}
}

// Result returns the canonical command result for an Instance. Lifecycle
// mutation commands reuse it after --wait reaches the expected state.
func Result(instance apivalue.Object) *command.Result {
	return &command.Result{
		Data: instanceview.CanonicalData(instance),
		Text: func(w io.Writer) {
			renderInstanceDetails(w, instance)
		},
	}
}

func renderInstanceDetails(w io.Writer, instance apivalue.Object) {
	kvs := []instanceview.KeyValue{
		{Key: "ID", Value: instance.String("InstanceId")},
		{Key: "ToolID", Value: instance.String("ToolId")},
		{Key: "ToolName", Value: instance.String("ToolName")},
		{Key: "Status", Value: instance.String("Status")},
		{Key: "Created", Value: instance.String("CreateTime")},
	}
	if value := instance.String("UpdateTime"); value != "" {
		kvs = append(kvs, instanceview.KeyValue{Key: "Updated", Value: value})
	}
	if instance["TimeoutSeconds"] != nil {
		kvs = append(kvs, instanceview.KeyValue{Key: "Timeout", Value: instanceview.Timeout(uint64(instance.Int64("TimeoutSeconds")))})
	}
	if value := instance.String("ExpiresAt"); value != "" {
		kvs = append(kvs, instanceview.KeyValue{Key: "Expires", Value: value})
	}
	if value := instance.String("StopReason"); value != "" {
		kvs = append(kvs, instanceview.KeyValue{Key: "StopReason", Value: value})
	}
	if mountOpts := instanceview.MountOptionsDetail(instance.Objects("MountOptions")); mountOpts != "" {
		kvs = append(kvs, instanceview.KeyValue{Key: "MountOptions", Value: mountOpts})
	}
	for _, field := range sandboxconfig.Details(instance, false) {
		kvs = append(kvs, instanceview.KeyValue{Key: field.Name, Value: field.Value})
	}
	instanceview.PrintKV(w, kvs)
}
