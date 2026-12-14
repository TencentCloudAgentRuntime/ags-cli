// Package credential implements the top-level "agr credential" command group.
// See identity/controlplane.go for the migration-friendly adapter pattern notes.
package credential

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"

// ControlPlane shares the object contract of generated commands.
type ControlPlane = apicli.ControlPlane
