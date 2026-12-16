package api

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/command"

// Defs returns the api commands.
func Defs() []command.Def {
	return []command.Def{
		callDef(),
	}
}
