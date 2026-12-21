package apikey

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/command"

// Defs returns the apikey commands.
func Defs() []command.Def {
	return []command.Def{
		createDef(),
		deleteDef(),
		listDef(),
	}
}
