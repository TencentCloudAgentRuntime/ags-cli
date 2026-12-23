package output

import (
	"slices"
	"strings"
	"sync"
)

var runtimeSecrets struct {
	sync.Mutex
	values []string
	seen   map[string]bool
}

// MaskSecret registers a credential obtained at runtime, such as a data-plane
// access token, so diagnostics and debug logs replace it.
func MaskSecret(secret string) {
	if strings.TrimSpace(secret) == "" {
		return
	}
	runtimeSecrets.Lock()
	defer runtimeSecrets.Unlock()
	if !runtimeSecrets.seen[secret] {
		if runtimeSecrets.seen == nil {
			runtimeSecrets.seen = map[string]bool{}
		}
		runtimeSecrets.seen[secret] = true
		runtimeSecrets.values = append(runtimeSecrets.values, secret)
	}
}

// RuntimeSecrets returns a snapshot for diagnostic redaction.
func RuntimeSecrets() []string {
	runtimeSecrets.Lock()
	defer runtimeSecrets.Unlock()
	return slices.Clone(runtimeSecrets.values)
}
