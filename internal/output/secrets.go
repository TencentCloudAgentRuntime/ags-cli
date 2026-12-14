package output

import (
	"context"
	"slices"
	"sync"
)

type secretScopeKey struct{}
type secretScope struct {
	sync.Mutex
	values []string
}

var runtimeSecrets secretScope

// WithSecretScope isolates credentials registered during one long-lived server request.
func WithSecretScope(ctx context.Context) context.Context {
	return context.WithValue(ctx, secretScopeKey{}, &secretScope{})
}

// MaskSecret registers a process-wide credential for single-shot CLI diagnostics.
func MaskSecret(secret string) { runtimeSecrets.add(secret) }

// MaskSecretContext registers a credential with the request, falling back to the CLI scope.
func MaskSecretContext(ctx context.Context, secret string) {
	if scope, ok := ctx.Value(secretScopeKey{}).(*secretScope); ok {
		scope.add(secret)
		return
	}
	MaskSecret(secret)
}

func (s *secretScope) add(secret string) {
	s.Lock()
	defer s.Unlock()
	if secret != "" && !slices.Contains(s.values, secret) {
		s.values = append(s.values, secret)
	}
}

// RuntimeSecrets returns a snapshot for diagnostic redaction.
func RuntimeSecrets() []string {
	runtimeSecrets.Lock()
	defer runtimeSecrets.Unlock()
	return slices.Clone(runtimeSecrets.values)
}

// RuntimeSecretsContext includes both process credentials and this request's credentials.
func RuntimeSecretsContext(ctx context.Context) []string {
	values := RuntimeSecrets()
	if scope, ok := ctx.Value(secretScopeKey{}).(*secretScope); ok {
		scope.Lock()
		defer scope.Unlock()
		for _, secret := range scope.values {
			if !slices.Contains(values, secret) {
				values = append(values, secret)
			}
		}
	}
	return values
}
