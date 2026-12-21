package tool

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/command"

// Defs returns the tool commands.
func Defs() []command.Def {
	return []command.Def{
		createDef(),
		deleteDef(),
		forkDef(),
		getDef(),
		listDef(),
		updateDef(),
	}
}
