// Package redact sanitizes diagnostics without modifying command data.
package redact

import (
	"context"
	"maps"
	"slices"
	"sync"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

type scopeKey struct{}

// SecretScope owns the dynamic credentials of one request. Close after all
// diagnostics and stream tails have been processed. Late registrations are ignored.
type SecretScope struct {
	mu     sync.Mutex
	values map[string]struct{}
	closed bool
}

func WithScope(ctx context.Context, scope *SecretScope) context.Context {
	if scope == nil || Scope(ctx) == scope {
		return ctx
	}
	return context.WithValue(ctx, scopeKey{}, scope)
}

func Scope(ctx context.Context) *SecretScope {
	scope, _ := ctx.Value(scopeKey{}).(*SecretScope)
	return scope
}

// Register retains the single-run CLI behavior when no scope is installed.
func Register(ctx context.Context, secret string) {
	if secret == "" {
		return
	}
	if scope := Scope(ctx); scope != nil {
		scope.add(secret)
		return
	}
	output.MaskSecret(secret)
}

func (s *SecretScope) add(secret string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if s.values == nil {
		s.values = make(map[string]struct{})
	}
	s.values[secret] = struct{}{}
}

func (s *SecretScope) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.values = nil
}

// Redactor holds immutable credentials and optionally consults a live scope.
type Redactor struct {
	fixed []string
	scope *SecretScope
}

func New(scope *SecretScope, credentials ...string) Redactor {
	return Redactor{fixed: secretForms(credentials), scope: scope}
}

func (r Redactor) secrets() []string {
	if r.scope == nil {
		return r.fixed
	}
	r.scope.mu.Lock()
	defer r.scope.mu.Unlock()
	if len(r.scope.values) == 0 {
		return r.fixed
	}
	values := slices.Collect(maps.Keys(r.scope.values))
	return append(slices.Clip(r.fixed), secretForms(values)...)
}
