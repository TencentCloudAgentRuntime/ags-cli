package precache

import (
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
)

// Defs returns the precache commands.
func Defs() []command.Def {
	return append(apicli.Family("pre-cache-image-cleanup-policy.", cleanupPolicyDef),
		createDef(),
		getDef(),
		listDef(),
	)
}
