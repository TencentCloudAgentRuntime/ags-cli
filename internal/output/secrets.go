package output

import (
	"slices"
	"sync"
)

var runtimeSecrets struct {
	sync.Mutex
	values []string
}

// MaskSecret registers a credential obtained at runtime, such as a data-plane
// access token, so diagnostics and debug logs replace it.
func MaskSecret(secret string) {
	runtimeSecrets.Lock()
	defer runtimeSecrets.Unlock()
	if secret != "" && !slices.Contains(runtimeSecrets.values, secret) {
		runtimeSecrets.values = append(runtimeSecrets.values, secret)
	}
}

// RuntimeSecrets returns a snapshot for diagnostic redaction.
func RuntimeSecrets() []string {
	runtimeSecrets.Lock()
	defer runtimeSecrets.Unlock()
	return slices.Clone(runtimeSecrets.values)
}
