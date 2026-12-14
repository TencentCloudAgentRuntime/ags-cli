// Package identity implements the top-level "agr identity" command group.
//
// Architecture note (migration-friendly adapter pattern):
//
// These commands are implemented as pure "workflow" modules that call Cloud API
// Actions via ControlPlane.Call(action, request). When the backend API schema
// stabilizes and is added to api.json + mapping.yaml:
//
//  1. Run `go run ./cmd/internal/cobragen` to refresh the API bindings
//  2. Change Source from command.SourceWorkflow to command.SourceMixedAPI
//  3. Use apicli.DescriptorFor(id) for flags (keeps custom validation/rendering)
//
// The command IDs, paths, and flag names are chosen to match the expected
// Cloud API field names, ensuring a seamless transition.
package identity

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"

// ControlPlane shares the object contract of generated commands.
type ControlPlane = apicli.ControlPlane
