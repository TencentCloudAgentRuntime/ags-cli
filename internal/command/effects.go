package command

import "strings"

// ParseEffect splits a declared effect into its operation and resource.
func ParseEffect(raw string) (kind, resource string, ok bool) {
	kind, resource, _ = strings.Cut(raw, ":")
	resource = strings.TrimSpace(resource)
	switch kind {
	case "read", "create", "update", "delete":
		if resource != "" {
			return kind, resource, true
		}
	}
	return "", "", false
}

// ValidateEffects requires at least one effect and validates every entry.
func ValidateEffects(effects []string) bool {
	for _, effect := range effects {
		if _, _, ok := ParseEffect(effect); !ok {
			return false
		}
	}
	return len(effects) > 0
}
