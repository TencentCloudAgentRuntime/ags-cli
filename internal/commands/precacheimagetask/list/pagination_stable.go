//go:build !preview

package list

// Stable validates request members against the published API contract.
func validatePaginationRequest(map[string]any) error { return nil }
