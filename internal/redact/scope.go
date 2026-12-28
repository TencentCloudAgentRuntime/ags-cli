// Package redact sanitizes diagnostics without modifying command data.
package redact

import (
	"context"
	"slices"
	"strings"
	"sync"
)

type scopeKey struct{}

// SecretScope owns the dynamic credentials of one request. Close after all
// diagnostics and stream tails have been processed. Late registrations are ignored.
type SecretScope struct {
	mu     sync.Mutex
	values map[string][]string
	closed bool
}

func WithScope(ctx context.Context, scope *SecretScope) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if scope == nil || Scope(ctx) == scope {
		return ctx
	}
	return context.WithValue(ctx, scopeKey{}, scope)
}

func Scope(ctx context.Context) *SecretScope {
	if ctx == nil {
		return nil
	}
	scope, _ := ctx.Value(scopeKey{}).(*SecretScope)
	return scope
}

// Register adds a secret to the scope on ctx. No-op when ctx has no scope.
func Register(ctx context.Context, secret string) {
	if strings.TrimSpace(secret) == "" {
		return
	}
	if scope := Scope(ctx); scope != nil {
		scope.add(secret)
	}
}

// Register adds secret to this scope when non-nil and non-blank.
func (s *SecretScope) Register(secret string) {
	if s == nil || strings.TrimSpace(secret) == "" {
		return
	}
	s.add(secret)
}

// HasSecrets reports whether any secret was registered and the scope is not closed.
func (s *SecretScope) HasSecrets() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && len(s.values) > 0
}

func (s *SecretScope) add(secret string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.addLocked(secret)
}

func (s *SecretScope) addLocked(secret string) {
	if s.values == nil {
		s.values = make(map[string][]string)
	}
	if _, seen := s.values[secret]; !seen {
		// Compute escaped forms once, even if a diagnostic spans many writes.
		s.values[secret] = secretForms([]string{secret})
	}
}

func (s *SecretScope) Close() {
	if s == nil {
		return
	}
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
	values := slices.Clip(r.fixed)
	for _, forms := range r.scope.values {
		values = append(values, forms...)
	}
	return values
}
