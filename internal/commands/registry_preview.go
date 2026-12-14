//go:build preview

package commands

import (
	"slices"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/harness"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/commands/modelprovider"
)

func previewCommands() []command.Def {
	return slices.Concat(harness.Defs(), modelprovider.Defs())
}
