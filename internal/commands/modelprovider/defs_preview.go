//go:build preview

package modelprovider

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/command"

// Defs returns the modelprovider commands.
func Defs() []command.Def {
	return []command.Def{
		createDef(),
		deleteDef(),
		getDef(),
		listDef(),
		revisionGetDef(),
		revisionListDef(),
		updateDef(),
	}
}
