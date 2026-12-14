package cli

import (
	"fmt"
	"os"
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

// acquireInstanceToken serves the proxy/vnc/tunnel commands and keeps its
// original tolerance for an unusable cache directory.
func TestSandboxHelperAcquireInstanceTokenCacheBehaviour(t *testing.T) {
	testHome(t)
	rpcCalls := stubControlPlane(t, "acquired-token", nil)

	for i := range 2 {
		got, err := acquireInstanceToken(t.Context(), "ins-acquire")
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
	if got, err := acquireInstanceToken(t.Context(), "ins-nohome"); err != nil || got != "uncached-token" || *rpcCalls != 1 {
		t.Fatalf("acquireInstanceToken with unusable cache: token=%q err=%v RPCs=%d", got, err, *rpcCalls)
	}
}

func TestOverlayAcquiresOnceAtConnectAndLeavesCacheOnStop(t *testing.T) {
	testHome(t)
	const id = "ins-overlay"
	const secret = "overlay-mock-token"
	var calls []string
	cloudmock.Install(t, func(action string, request map[string]any) (map[string]any, error) {
		calls = append(calls, action)
		if action != "StartSandboxInstance" && request["InstanceId"] != id {
			t.Fatalf("unexpected %s request: %v", action, request)
		}
		switch action {
		case "StartSandboxInstance":
			if len(request) != 1 || request["ToolId"] != "sdt-test" {
				t.Fatalf("unexpected start request: %v", request)
			}
			return map[string]any{"Instance": map[string]any{"InstanceId": id, "AuthMode": "TOKEN"}}, nil
		case "AcquireSandboxInstanceToken":
			return map[string]any{"Token": secret}, nil
		case "StopSandboxInstance":
			return map[string]any{}, nil
		default:
			t.Fatalf("unexpected action %s", action)
			return nil, nil
		}
	})
	got, err := overlayCloudCreate(t.Context(), "", "sdt-test")
	if err != nil || got != id || len(calls) != 1 {
		t.Fatalf("start: %q %v calls=%v", got, err, calls)
	}
	if _, err := ConnectSandboxWithCache(t.Context(), got); err != nil {
		t.Fatal(err)
	}
	if redactSensitive(secret) == secret {
		t.Error("acquired token was not masked")
	}
	if err := overlayCloudDelete(t.Context(), got); err != nil {
		t.Fatal(err)
	}
	cache, err := token.NewCache()
	if err != nil {
		t.Fatal(err)
	}
	if value, ok := cache.Get(id); !ok || value != secret {
		t.Fatal("overlay cleanup evicted the cached token")
	}
	if fmt.Sprint(calls) != "[StartSandboxInstance AcquireSandboxInstanceToken StopSandboxInstance]" {
		t.Errorf("unexpected overlay calls: %v", calls)
	}
}
