package sandbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/controlplane"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

type TokenKey struct{ Account, Region, Endpoint, Domain, Instance string }

func Key(cfg *config.Config, id string) TokenKey {
	cfg = config.Resolve(cfg)
	h := sha256.New()
	for _, part := range []string{cfg.Auth.SecretID, cfg.Auth.SecretKey, cfg.Auth.Token} {
		fmt.Fprintf(h, "%d:%s", len(part), part)
	}
	return TokenKey{hex.EncodeToString(h.Sum(nil)), cfg.Region, cfg.ControlPlaneEndpoint(), cfg.Domain, id}
}

type TokenSource interface {
	Token(context.Context, TokenKey, func(context.Context) (string, error)) (string, error)
	Invalidate(TokenKey, string)
}

const tokenCapacity = 1024

// MemoryTokens caches up to 1024 entries per server, evicting an arbitrary
// entry at capacity. A single refresh per key may populate the cache even if
// all waiters cancel. Only server shutdown or the 30s RPC deadline stops it.
type MemoryTokens struct {
	ctx    context.Context
	group  singleflight.Group
	mu     sync.Mutex
	tokens map[TokenKey]string
}

func NewMemoryTokens(ctx context.Context) *MemoryTokens {
	return &MemoryTokens{ctx: ctx, tokens: make(map[TokenKey]string)}
}
func (s *MemoryTokens) lookup(k TokenKey) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tokens[k]
}
func (s *MemoryTokens) Token(ctx context.Context, k TokenKey, acquire func(context.Context) (string, error)) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if v := s.lookup(k); v != "" {
		return v, nil
	}
	key, _ := json.Marshal(k)
	result := s.group.DoChan(string(key), func() (any, error) {
		if v := s.lookup(k); v != "" {
			return v, nil
		}
		call, cancel := context.WithTimeout(s.ctx, 30*time.Second)
		defer cancel()
		token, err := acquire(call)
		if err == nil {
			s.mu.Lock()
			if len(s.tokens) >= tokenCapacity {
				for old := range s.tokens {
					delete(s.tokens, old)
					break
				}
			}
			s.tokens[k] = token
			s.mu.Unlock()
		}
		return token, err
	})
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case r := <-result:
		if r.Err != nil {
			return "", r.Err
		}
		return r.Val.(string), nil
	}
}

func (s *MemoryTokens) Invalidate(k TokenKey, used string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tokens[k] == used {
		delete(s.tokens, k)
	}
}

func (c Connector) memoryToken(ctx context.Context, sdk *controlplane.SDK, id string) (string, error) {
	value, err := c.TokenSource.Token(ctx, Key(sdk.Config, id), func(call context.Context) (string, error) {
		// A canceled leader may already have released its scope and streams.
		scope := &redact.SecretScope{}
		defer scope.Close()
		shared := &controlplane.SDK{Config: sdk.Config, Contract: sdk.Contract, RawSender: sdk.RawSender, RedactScope: scope}
		return shared.AcquireInstanceToken(call, id)
	})
	if err == nil {
		redact.Register(ctx, value)
	}
	return value, err
}
