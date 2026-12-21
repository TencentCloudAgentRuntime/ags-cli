package gpu

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/command"

// Defs returns the gpu commands.
func Defs() []command.Def {
	return []command.Def{
		groupListDef(),
		resourceListDef(),
		specListDef(),
	}
}
