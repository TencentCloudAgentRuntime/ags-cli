package gpu

import (
	"cmp"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

// resourceListDef lists individual GPU resources and their sandbox bindings.
func resourceListDef() command.Def {
	return listDef(apicli.BindingFor("gpu.resource.list"), "Resources", "No GPU resources found",
		[]string{"RESOURCE ID", "GROUP ID", "STATE", "ALLOCATION STATE", "SANDBOX INSTANCE ID", "EXPIRES AT"},
		func(item apivalue.Object) []string {
			return []string{
				item.String("ResourceId"), item.String("ResourceGroupId"), item.String("State"),
				item.String("AllocationState"), cmp.Or(item.String("InstanceId"), "-"),
				cmp.Or(item.String("ExpireAt"), "-"),
			}
		}, nil)
}
