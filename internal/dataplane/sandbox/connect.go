package sandbox

import (
	"context"
	"fmt"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/controlplane"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/token"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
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

// AcquireInstanceToken acquires an access token for the given instance
// by checking cache first, then calling the control plane API.
func AcquireInstanceToken(ctx context.Context, instanceID string) (string, error) {
	tokenCache, err := newTokenCache()
	if err == nil {
		if cachedToken, ok := tokenCache.Get(instanceID); ok && strings.TrimSpace(cachedToken) != "" {
			output.MaskSecretContext(ctx, cachedToken)
			return cachedToken, nil
		}
	}

	accessToken, err := fetchInstanceTokenFromControlPlane(ctx, instanceID)
	if err != nil {
		return "", err
	}

	if tokenCache != nil {
		_ = tokenCache.Set(instanceID, accessToken)
	}

	return accessToken, nil
}

// GetCachedTokenOrAcquire gets the access token from cache, or acquires a new one.
func GetCachedTokenOrAcquire(ctx context.Context, instanceID string) (string, error) {
	tokenCache, err := newTokenCache()
	if err != nil {
		return "", fmt.Errorf("failed to create token cache: %w", err)
	}

	if cachedToken, found := tokenCache.Get(instanceID); found && strings.TrimSpace(cachedToken) != "" {
		output.MaskSecretContext(ctx, cachedToken)
		return cachedToken, nil
	}

	accessToken, err := fetchInstanceTokenFromControlPlane(ctx, instanceID)
	if err != nil {
		return "", err
	}

	_ = tokenCache.Set(instanceID, accessToken)
	return accessToken, nil
}

// fetchInstanceTokenFromControlPlane requests a new access token and registers
// it with the output redactor. It neither reads nor writes the token cache, so
// each caller decides its own cache policy without a second lookup.
func fetchInstanceTokenFromControlPlane(ctx context.Context, instanceID string) (string, error) {
	accessToken, err := (&controlplane.SDK{}).AcquireInstanceToken(ctx, instanceID)
	if err != nil {
		return "", err
	}
	output.MaskSecretContext(ctx, accessToken)
	return accessToken, nil
}

func connectSandboxDefault(ctx context.Context, instanceID string) (*Clients, error) {
	accessToken, err := GetCachedTokenOrAcquire(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	return New(instanceID, config.Get().DataPlaneRegionDomain(), accessToken)
}

// ConnectWithCache connects to an existing sandbox using cached token.
func ConnectWithCache(ctx context.Context, instanceID string) (*Clients, error) {
	sandbox, err := connectSandboxDefault(ctx, instanceID)
	return sandbox, output.WithContext(err, map[string]any{"Stage": "remote_connect", "InstanceId": instanceID})
}
