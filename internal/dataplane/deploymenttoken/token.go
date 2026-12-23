package deploymenttoken

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

const tokenRefreshBefore = 2 * time.Hour

type tokenManager struct {
	mu        sync.RWMutex
	token     string
	expires   time.Time
	lifecycle context.Context
	acquire   func(context.Context) (apivalue.Object, error)
	now       func() time.Time
	group     singleflight.Group
}

func newTokenManager(
	lifecycle context.Context,
	acquire func(context.Context) (apivalue.Object, error),
	now func() time.Time,
) *tokenManager {
	if now == nil {
		now = time.Now
	}
	if lifecycle == nil {
		lifecycle = context.Background()
	}
	return &tokenManager{lifecycle: lifecycle, acquire: acquire, now: now}
}

// NewTokenSource returns a refreshing Deployment token provider bound to
// lifecycle, shared with harness data-plane commands.
func NewTokenSource(lifecycle context.Context, cp TokenGetter, deploymentID string, now func() time.Time) func(context.Context) (string, error) {
	return deploymentTokenManager(lifecycle, cp, deploymentID, now).Token
}

// NewPrefetchedTokenSource acquires the initial token synchronously under ctx,
// then reuses the same cache and singleflight refresh under lifecycle. No caller
// can use the source until the initial acquisition has completed.
func NewPrefetchedTokenSource(ctx, lifecycle context.Context, cp TokenGetter, deploymentID string, now func() time.Time) (func(context.Context) (string, error), error) {
	manager := deploymentTokenManager(lifecycle, cp, deploymentID, now)
	if _, err := manager.refresh(ctx); err != nil {
		return nil, err
	}
	return manager.Token, nil
}

func deploymentTokenManager(lifecycle context.Context, cp TokenGetter, deploymentID string, now func() time.Time) *tokenManager {
	return newTokenManager(lifecycle, func(ctx context.Context) (apivalue.Object, error) {
		return acquireToken(ctx, cp, deploymentID)
	}, now)
}

func (m *tokenManager) Token(ctx context.Context) (string, error) {
	if token, fresh := m.current(true); fresh {
		return token, nil
	}
	result := m.group.DoChan("deployment-token", func() (any, error) {
		// A caller can enter after another refresh has completed but before its
		// singleflight call begins, so recheck under the coalesced operation.
		if token, fresh := m.current(true); fresh {
			return token, nil
		}
		return m.refresh(m.lifecycle)
	})
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case resolved := <-result:
		if resolved.Err != nil {
			return "", resolved.Err
		}
		token, _ := resolved.Val.(string)
		return token, nil
	}
}

func (m *tokenManager) refresh(ctx context.Context) (string, error) {
	response, err := m.acquire(ctx)
	if err != nil {
		return m.fallback(err)
	}
	token := response.String("Token")
	if strings.TrimSpace(token) == "" {
		return m.fallback(fmt.Errorf("deployment token response did not contain a token"))
	}
	expiry, ok := response["ExpiresAt"].(string)
	if !ok {
		return m.fallback(fmt.Errorf("deployment token response did not contain an expiry"))
	}
	expires, err := time.Parse(time.RFC3339, expiry)
	if err != nil {
		return m.fallback(fmt.Errorf("invalid deployment token expiry: %w", err))
	}
	if !expires.After(m.now()) {
		return m.fallback(fmt.Errorf("deployment token is already expired"))
	}
	m.mu.Lock()
	m.token, m.expires = token, expires
	m.mu.Unlock()
	return token, nil
}

func (m *tokenManager) current(requireFresh bool) (string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.token == "" || !m.expires.After(m.now()) {
		return "", false
	}
	if requireFresh && m.expires.Sub(m.now()) <= tokenRefreshBefore {
		return m.token, false
	}
	return m.token, true
}

func (m *tokenManager) fallback(refreshErr error) (string, error) {
	if token, valid := m.current(false); valid {
		return token, nil
	}
	return "", refreshErr
}

// TokenGetter supplies short-lived credentials for a deployment.
type TokenGetter interface {
	GetDeploymentToken(context.Context, string) (apivalue.Object, error)
}

func acquireToken(ctx context.Context, cp TokenGetter, deploymentID string) (apivalue.Object, error) {
	value, err := cp.GetDeploymentToken(ctx, deploymentID)
	if err != nil {
		return nil, err
	}
	// A standalone service may own a scope even when lifecycle is unscoped.
	if scoped, ok := cp.(interface {
		TokenContext(context.Context) context.Context
	}); ok {
		ctx = scoped.TokenContext(ctx)
	}
	redact.Register(ctx, value.String("Token"))
	return value, nil
}
