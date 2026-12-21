package deployment

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/command"

// Defs returns the deployment commands.
func Defs() []command.Def {
	return []command.Def{
		detailsDef("deployment.create", "create"),
		deleteDef(),
		detailsDef("deployment.get", ""),
		listDef(),
		proxyDef(),
		detailsDef("deployment.update", "update"),
	}
}
