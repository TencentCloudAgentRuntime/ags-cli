package sandbox

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/token"
	"github.com/TencentCloudAgentRuntime/ags-cli/tests/testutil/cloudmock"
)

// testHome puts the token cache in a directory the test owns, so a real
// ~/.agr/tokens.json never participates.
func testHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func stubControlPlane(t *testing.T, tokenValue string, err error) *int {
	t.Helper()
	calls := 0
	cloudmock.Install(t, func(action string, request map[string]any) (map[string]any, error) {
		calls++
		if action != "AcquireSandboxInstanceToken" || request["InstanceId"] == nil {
			t.Fatalf("unexpected %s: %v", action, request)
		}
		return map[string]any{"Token": tokenValue}, err
	})
	return &calls
}

func TestSandboxHelperCacheMissFetchesAndWritesOnce(t *testing.T) {
	testHome(t)
	rpcCalls := stubControlPlane(t, "fresh-token", nil)
	counted := &countingTokenCache{}
	previous := newTokenCache
	t.Cleanup(func() { newTokenCache = previous })
	constructions := 0
	newTokenCache = func() (instanceTokenCache, error) {
		constructions++
		cache, err := token.NewCache()
		if err != nil {
			return nil, err
		}
		counted.Cache = cache
		return counted, nil
	}

	got, err := GetCachedTokenOrAcquire(t.Context(), "ins-once")
	if err != nil {
		t.Fatalf("GetCachedTokenOrAcquire: %v", err)
	}
	if got != "fresh-token" {
		t.Fatalf("token = %q, want fresh-token", got)
	}
	if constructions != 1 || counted.lookups != 1 || *rpcCalls != 1 || counted.writes != 1 {
		t.Fatalf("cache constructions=%d lookups=%d RPCs=%d writes=%d; want one of each", constructions, counted.lookups, *rpcCalls, counted.writes)
	}

	if cached, ok := counted.Cache.Get("ins-once"); !ok || cached != "fresh-token" {
		t.Fatalf("cache after miss = %q, %t; want the fetched token", cached, ok)
	}
}

type countingTokenCache struct {
	*token.Cache
	lookups, writes int
}

func (c *countingTokenCache) Get(instanceID string) (string, bool) {
	c.lookups++
	return c.Cache.Get(instanceID)
}

func (c *countingTokenCache) Set(instanceID, accessToken string) error {
	if err := c.Cache.Set(instanceID, accessToken); err != nil {
		return err
	}
	c.writes++
	return nil
}

func TestSandboxHelperSecondCallIsServedFromCache(t *testing.T) {
	testHome(t)
	rpcCalls := stubControlPlane(t, "cached-token", nil)

	for i := range 2 {
		got, err := GetCachedTokenOrAcquire(t.Context(), "ins-twice")
		if err != nil || got != "cached-token" {
			t.Fatalf("call %d: token=%q err=%v", i+1, got, err)
		}
	}
	if *rpcCalls != 1 {
		t.Fatalf("control-plane RPC ran %d times for two lookups, want 1", *rpcCalls)
	}
}

// AcquireInstanceToken serves the proxy/vnc/tunnel commands and keeps its
// original tolerance for an unusable cache directory.
func TestSandboxHelperAcquireInstanceTokenCacheBehaviour(t *testing.T) {
	testHome(t)
	rpcCalls := stubControlPlane(t, "acquired-token", nil)

	for i := range 2 {
		got, err := AcquireInstanceToken(t.Context(), "ins-acquire")
		if err != nil || got != "acquired-token" {
			t.Fatalf("call %d: token=%q err=%v", i+1, got, err)
		}
	}
	if *rpcCalls != 1 {
		t.Fatalf("control-plane RPC ran %d times for two calls, want 1", *rpcCalls)
	}
}

func TestSandboxHelperPropagatesControlPlaneError(t *testing.T) {
	testHome(t)
	stubControlPlane(t, "", fmt.Errorf("control plane unavailable"))

	if _, err := GetCachedTokenOrAcquire(t.Context(), "ins-error"); err == nil {
		t.Fatal("control-plane failure was swallowed")
	}
	cache, cacheErr := token.NewCache()
	if cacheErr != nil {
		t.Fatal(cacheErr)
	}
	if _, ok := cache.Get("ins-error"); ok {
		t.Fatal("failed fetch was written to the cache")
	}
}

func TestSandboxHelperReturnsCacheCreationError(t *testing.T) {
	// An unusable HOME makes the cache directory impossible to create.
	home := t.TempDir()
	blocker := home + "/not-a-dir"
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", blocker)
	t.Setenv("USERPROFILE", blocker)

	if _, err := GetCachedTokenOrAcquire(t.Context(), "ins-nohome"); err == nil {
		t.Fatal("GetCachedTokenOrAcquire ignored an unusable cache directory")
	}
	rpcCalls := stubControlPlane(t, "uncached-token", nil)
	if got, err := AcquireInstanceToken(t.Context(), "ins-nohome"); err != nil || got != "uncached-token" || *rpcCalls != 1 {
		t.Fatalf("AcquireInstanceToken with unusable cache: token=%q err=%v RPCs=%d", got, err, *rpcCalls)
	}
}

func TestInstanceTokenValidation(t *testing.T) {
	for _, acquire := range []func(context.Context, string) (string, error){AcquireInstanceToken, GetCachedTokenOrAcquire} {
		t.Run("invalid response", func(t *testing.T) {
			home := testHome(t)
			responses := map[string]map[string]any{"object": {"Token": map[string]any{}}, "empty": {"Token": ""}, "blank": {"Token": "  "}, "missing": {}, "null": {"Token": nil}}
			cloudmock.Install(t, func(_ string, request map[string]any) (map[string]any, error) {
				return responses[request["InstanceId"].(string)], nil
			})
			for i := range responses {
				if _, err := acquire(t.Context(), i); err == nil || !strings.Contains(err.Error(), "Token") {
					t.Errorf("response %s: %v", i, err)
				}
			}
			if _, err := os.Stat(filepath.Join(home, token.CacheDir, token.CacheFile)); !os.IsNotExist(err) {
				t.Fatal("invalid token persisted")
			}
		})
		t.Run("empty cache", func(t *testing.T) {
			testHome(t)
			cache, err := token.NewCache()
			if err != nil {
				t.Fatal(err)
			}
			calls := stubControlPlane(t, "fresh-token", nil)
			for i, stale := range []string{"", "  "} {
				if err := cache.Set("ins-cache", stale); err != nil {
					t.Fatal(err)
				}
				got, err := acquire(t.Context(), "ins-cache")
				saved, ok := cache.Get("ins-cache")
				if err != nil || got != "fresh-token" || !ok || saved != got || *calls != i+1 {
					t.Fatalf("empty token not refreshed: err=%v calls=%d", err, *calls)
				}
			}
		})
	}
}
