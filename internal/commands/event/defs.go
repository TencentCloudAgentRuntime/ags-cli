package event

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/command"

// Defs returns the event commands.
func Defs() []command.Def {
	return []command.Def{
		listDef(),
	}
}
