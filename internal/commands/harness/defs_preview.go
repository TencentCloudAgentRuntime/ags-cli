//go:build preview

// Package harness defines the harness commands.
package harness

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/command"

// Defs returns the harness commands.
func Defs() []command.Def {
	return []command.Def{
		acpDef(),
		createDef(),
		deleteDef(),
		endpointDef(),
		engineListDef(),
		getDef(),
		listDef(),
		promptDef(),
		proxyDef(),
		revisionCreateDef(),
		revisionDiffDef(),
		revisionGetDef(),
		revisionListDef(),
		revisionPublishDef(),
		statusDef(),
		toolGetDef(),
		toolListDef(),
		updateDef(),
		webDef(),
	}
}
