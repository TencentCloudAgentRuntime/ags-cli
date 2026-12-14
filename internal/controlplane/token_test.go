package controlplane

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
)

type recordingCache struct {
	writes    int
	id, token string
	err       error
}

func (c *recordingCache) Set(id, token string) error {
	c.writes++
	c.id, c.token = id, token
	return c.err
}

func (c *recordingCache) Delete(string) error { return errors.New("unexpected delete") }

func TestStartTokenPolicy(t *testing.T) {
	config.SetSecretID("sid")
	config.SetSecretKey("skey")
	const instance = `{"InstanceId":"ins-new","AuthMode":"TOKEN"}`
	for _, tc := range []struct {
		name                       string
		request                    map[string]any
		instance                   string
		tokenFailure, writeFailure bool
	}{
		{"create", map[string]any{"ToolName": "unit"}, instance, false, false},
		{"clone", map[string]any{"SourceInstanceId": "ins-source"}, instance, false, false},
		{"snapshot", map[string]any{"SnapshotId": "snapshot-test"}, instance, false, false},
		{"debug", map[string]any{"ToolId": "sdt-debug", "Timeout": "1h"}, instance, false, false},
		{"no auth", map[string]any{"ToolId": "sdt-unit", "AuthMode": "NONE"}, `{"InstanceId":"ins-new","AuthMode":"NONE"}`, false, false},
		{"missing ID", map[string]any{"ToolId": "sdt-unit"}, `{"AuthMode":"NONE"}`, false, false},
		{"token unavailable", map[string]any{"ToolId": "sdt-unit"}, instance, true, false},
		{"cache unavailable", map[string]any{"ToolId": "sdt-unit"}, instance, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			var warnings strings.Builder
			cache := &recordingCache{}
			if tc.writeFailure {
				cache.err = errors.New("write failed")
			}
			sdk := &SDK{
				tokenCache: cache,
				Warnf:      func(format string, args ...any) { fmt.Fprintf(&warnings, format, args...) },
				RawSender: func(_ context.Context, action, _ string, raw []byte) ([]byte, error) {
					calls = append(calls, action)
					switch action {
					case "StartSandboxInstance":
						if string(raw) != renderJSON(tc.request) {
							t.Errorf("start payload: %s", raw)
						}
						return []byte(`{"Response":{"Instance":` + tc.instance + `}}`), nil
					case "AcquireSandboxInstanceToken":
						if string(raw) != `{"InstanceId":"ins-new"}` {
							t.Errorf("token payload: %s", raw)
						}
						if tc.tokenFailure {
							return nil, errors.New("token failed")
						}
						return []byte(`{"Response":{"Token":"fake-token"}}`), nil
					default:
						t.Fatalf("unexpected %s", action)
						return nil, nil
					}
				},
			}
			response, err := sdk.Call(t.Context(), "StartSandboxInstance", tc.request)
			if (err != nil) != (tc.name == "missing ID") || (err == nil && response.Object("Instance").String("InstanceId") != "ins-new") {
				t.Fatalf("response=%v error=%v", response, err)
			}
			wantCalls := []string{"StartSandboxInstance"}
			wantWrites := 0
			if tc.instance == instance {
				wantCalls = append(wantCalls, "AcquireSandboxInstanceToken")
				if !tc.tokenFailure {
					wantWrites = 1
				}
			}
			if !slices.Equal(calls, wantCalls) || cache.writes != wantWrites || (wantWrites == 1 && (cache.id != "ins-new" || cache.token != "fake-token")) {
				t.Fatalf("calls=%v writes=%d", calls, cache.writes)
			}
			if (warnings.Len() > 0) != (tc.tokenFailure || tc.writeFailure) || (warnings.Len() > 0 && !strings.Contains(warnings.String(), "Failed to cache access token")) {
				t.Fatalf("warnings: %q", warnings.String())
			}
		})
	}
}

func TestConcurrentCache(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	sdk := &SDK{}
	var wg sync.WaitGroup
	start := make(chan struct{})
	caches := make([]instanceTokenCache, 16)
	for i := range caches {
		wg.Go(func() { <-start; caches[i] = sdk.cache() })
	}
	close(start)
	wg.Wait()
	for _, cache := range caches {
		if cache == nil || cache != caches[0] {
			t.Fatal("concurrent callers did not receive the same initialized cache")
		}
	}
}

func TestRawCallBypassesResourcePolicies(t *testing.T) {
	config.SetSecretID("sid")
	config.SetSecretKey("skey")
	for _, action := range []string{"StartSandboxInstance", "UnmappedFutureAction"} {
		calls := 0
		const payload = `{ "Future": 9223372036854775808 }`
		raw := RawAPIClient{Sender: func(_ context.Context, got, _ string, body []byte) ([]byte, error) {
			calls++
			if action != got || string(body) != payload {
				t.Fatalf("sent %s: %s", got, body)
			}
			return []byte(`{"Response":{"Instance":{"InstanceId":"ins-new"},"RequestId":"req-test"},"Extra":9223372036854775808}`), nil
		}}
		got, err := raw.RawCall(t.Context(), action, []byte(payload))
		if err != nil || calls != 1 || len(got.Warnings) != 1 ||
			got.MetaExtra["RequestMode"] != "raw_action_call" || got.MetaExtra["Action"] != action ||
			renderJSON(got.Response) != `{"Extra":9223372036854775808,"Response":{"Instance":{"InstanceId":"ins-new"},"RequestId":"req-test"}}` {
			t.Fatalf("raw %s: calls=%d result=%v err=%v", action, calls, got, err)
		}
	}
}

func TestCacheInitializationFailureOnlyWarnsOnce(t *testing.T) {
	home := t.TempDir()
	blocker := filepath.Join(home, "file")
	if err := os.WriteFile(blocker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", blocker)
	t.Setenv("USERPROFILE", blocker)
	config.SetSecretID("sid")
	config.SetSecretKey("skey")
	var warnings strings.Builder
	sdk := &SDK{
		Warnf: func(format string, args ...any) { fmt.Fprintf(&warnings, format, args...) },
		RawSender: func(_ context.Context, action, _ string, _ []byte) ([]byte, error) {
			if action != "StartSandboxInstance" {
				t.Fatalf("unexpected %s with unavailable cache", action)
			}
			return []byte(`{"Response":{"Instance":{"InstanceId":"ins-new"}}}`), nil
		},
	}
	for range 2 {
		if _, err := sdk.Call(t.Context(), "StartSandboxInstance", map[string]any{"ToolId": "sdt-unit"}); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Count(warnings.String(), "Failed to initialize token cache") != 1 {
		t.Fatalf("warnings: %q", warnings.String())
	}
}

func TestCacheResourceTokenRejectsMalformedResponses(t *testing.T) {
	config.SetSecretID("sid")
	config.SetSecretKey("skey")
	for _, resp := range []string{`{}`, `{"Token":{}}`, `{"Token":""}`, `{"Token":"   "}`, `{"Token":null}`} {
		cache := &recordingCache{}
		sdk := &SDK{tokenCache: cache, RawSender: func(_ context.Context, action, _ string, _ []byte) ([]byte, error) {
			if action != "AcquireSandboxInstanceToken" {
				t.Fatalf("unexpected %s", action)
			}
			return []byte(`{"Response":` + resp + `}`), nil
		}}
		if err := sdk.cacheResourceToken(t.Context(), "ins-bad"); err == nil || cache.writes != 0 {
			t.Errorf("%s: err=%v writes=%d", resp, err, cache.writes)
		}
	}
}
