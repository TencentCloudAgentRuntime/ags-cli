package session

import (
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

// Defs returns the session commands.
func Defs() []command.Def {
	return apicli.Family("session.", sessionDef)
}
