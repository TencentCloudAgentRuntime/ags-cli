package cli

import (
	"context"
	"fmt"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/controlplane"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/token"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// resolveUser returns the effective sandbox user.
// Priority: flag value > config default_user > "user".
func resolveUser(flagValue string) string {
	if flagValue != "" {
		return flagValue
	}
	if cfgUser := config.GetSandboxUser(); cfgUser != "" {
		return cfgUser
	}
	return "user"
}

// ConnectWithToken connects to an existing sandbox instance using an access token.
// Only data-plane clients (Files, Commands, Code) are initialized.
func ConnectWithToken(ctx context.Context, instanceID string, accessToken string) (*sandbox.Clients, error) {
	return sandbox.New(instanceID, config.Get().DataPlaneRegionDomain(), accessToken)
}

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

// acquireInstanceToken acquires an access token for the given instance
// by checking cache first, then calling the control plane API.
func acquireInstanceToken(ctx context.Context, instanceID string) (string, error) {
	tokenCache, err := newTokenCache()
	if err == nil {
		if cachedToken, ok := tokenCache.Get(instanceID); ok && cachedToken != "" {
			MaskSecret(cachedToken)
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

	if cachedToken, found := tokenCache.Get(instanceID); found {
		MaskSecret(cachedToken)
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
	resp, err := (&controlplane.SDK{}).Call(ctx, "AcquireSandboxInstanceToken", map[string]any{"InstanceId": instanceID})
	if err != nil {
		return "", err
	}
	accessToken := resp.String("Token")
	MaskSecret(accessToken)
	return accessToken, nil
}

// connectSandbox is the injectable factory for data-plane sandbox connections.
// Tests can override this to inject fakes.
var connectSandbox = connectSandboxDefault

func connectSandboxDefault(ctx context.Context, instanceID string) (*sandbox.Clients, error) {
	accessToken, err := GetCachedTokenOrAcquire(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	return ConnectWithToken(ctx, instanceID, accessToken)
}

// ConnectSandboxWithCache connects to an existing sandbox using cached token.
func ConnectSandboxWithCache(ctx context.Context, instanceID string) (*sandbox.Clients, error) {
	sandbox, err := connectSandbox(ctx, instanceID)
	return sandbox, output.WithContext(err, map[string]any{"Stage": "remote_connect", "InstanceId": instanceID})
}
