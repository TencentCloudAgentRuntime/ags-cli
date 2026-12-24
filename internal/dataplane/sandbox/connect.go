package sandbox

import (
	"context"
	"fmt"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/controlplane"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/token"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

type instanceTokenCache interface {
	Get(instanceID string) (string, bool)
	Set(instanceID, accessToken string) error
}

var newTokenCache = func() (instanceTokenCache, error) {
	cache, err := token.NewCache()
	if err != nil {
		return nil, err
	}
	return cache, nil
}

// Connector uses the SDK's snapshot for both token acquisition and routing.
// A nil SDK retains the CLI's process configuration and cache behavior.
type Connector struct {
	SDK         *controlplane.SDK
	TokenSource TokenSource
}

func (c Connector) token(ctx context.Context, id string, requireCache bool) (string, error) {
	sdk := c.SDK
	if sdk == nil {
		sdk = &controlplane.SDK{}
	}
	ctx = sdk.TokenContext(ctx)
	if c.TokenSource != nil {
		return c.memoryToken(ctx, sdk, id)
	}
	var cache instanceTokenCache
	if sdk.Config == nil || sdk.UseDiskCache {
		var err error
		cache, err = newTokenCache()
		if err != nil && requireCache {
			return "", fmt.Errorf("failed to create token cache: %w", err)
		}
		if err == nil {
			if value, ok := cache.Get(id); ok && strings.TrimSpace(value) != "" {
				redact.Register(ctx, value)
				return value, nil
			}
		}
	}
	value, err := sdk.AcquireInstanceToken(ctx, id)
	if err != nil {
		return "", err
	}
	// The SDK already registered fresh credentials in the request scope.
	if redact.Scope(ctx) == nil {
		output.MaskSecret(value)
	}
	if cache != nil {
		_ = cache.Set(id, value)
	}
	return value, nil
}

func (c Connector) AcquireInstanceToken(ctx context.Context, id string) (string, error) {
	return c.token(ctx, id, false)
}

func (c Connector) GetCachedTokenOrAcquire(ctx context.Context, id string) (string, error) {
	return c.token(ctx, id, true)
}

func (c Connector) Connect(ctx context.Context, id string) (*Clients, error) {
	value, err := c.GetCachedTokenOrAcquire(ctx, id)
	var clients *Clients
	if err == nil {
		var cfg *config.Config
		if c.SDK != nil {
			cfg = c.SDK.Config
		}
		clients, err = New(id, config.Resolve(cfg).DataPlaneRegionDomain(), value)
	}
	return clients, output.WithContext(err, map[string]any{"Stage": "remote_connect", "InstanceId": id})
}

func AcquireInstanceToken(ctx context.Context, id string) (string, error) {
	return Connector{}.AcquireInstanceToken(ctx, id)
}

func GetCachedTokenOrAcquire(ctx context.Context, id string) (string, error) {
	return Connector{}.GetCachedTokenOrAcquire(ctx, id)
}

func ConnectWithCache(ctx context.Context, id string) (*Clients, error) {
	return Connector{}.Connect(ctx, id)
}
