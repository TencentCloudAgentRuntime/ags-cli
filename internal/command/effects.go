package command

import "github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"

// ParseEffect splits a declared effect into its operation and resource.
func ParseEffect(raw string) (kind, resource string, ok bool) {
	return apimeta.ParseEffect(raw)
}

// ValidateEffects requires at least one effect and validates every entry.
func ValidateEffects(effects []string) bool {
	return apimeta.ValidateEffects(effects)
}
