package controlplane

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

func TestSDKCallRegistersResponseCredentials(t *testing.T) {
	before := output.RuntimeSecrets()
	for _, tc := range []struct {
		action, field string
		request       map[string]any
	}{
		{"AcquireSandboxInstanceToken", "Token", map[string]any{"InstanceId": "ins-test"}},
		{"AcquireDeploymentToken", "Token", map[string]any{"DeploymentId": "dpl-test"}},
		{"GetSkillPackageDownloadURL", "DownloadURL", map[string]any{"RegistryId": "reg-test", "RecordId": "rec-test", "VersionId": "ver-test"}},
		{"GetSkillPackageUploadURL", "UploadURL", map[string]any{"RegistryId": "reg-test", "RecordId": "rec-test", "VersionId": "ver-test"}},
		{"CreateRegistryRecord", "UploadURL", map[string]any{"RegistryId": "reg-test", "Name": "unit", "DescriptorType": "SKILL"}},
		{"UpdateRegistryRecord", "UploadURL", map[string]any{"RegistryId": "reg-test", "RecordId": "rec-test"}},
		{"CreateAPIKey", "APIKey", map[string]any{"Name": "unit"}},
		{"CreateWorkloadAccessTokenForUserId", "WorkloadAccessToken", map[string]any{"WorkloadIdentityId": "wi-test", "UserId": "user"}},
		{"GetManagedSecret", "Secret", map[string]any{"CredentialProviderId": "agc-test", "WorkloadIdentityToken": "wti", "Scope": "read"}},
		{"AcquireOAuth2AccessToken", "AccessToken", map[string]any{"CredentialProviderId": "agc-test", "WorkloadIdentityToken": "wti", "OAuth2Flow": "AUTHORIZATION_CODE"}},
	} {
		t.Run(tc.action, func(t *testing.T) {
			value := "fixture-response-credential"
			if strings.HasSuffix(tc.field, "URL") {
				value = "https://cos.example.test/pkg.tar?q-signature=fake-signature&q-ak=fake-key"
			}
			sdk := &SDK{
				Config: &config.Config{Region: "ap-shanghai", Auth: config.AuthConfig{SecretID: "sid", SecretKey: "skey"}},
				RawSender: func(context.Context, string, string, []byte) ([]byte, error) {
					return fmt.Appendf(nil, `{"Response":{%q:%q,"Name":"public-name"}}`, tc.field, value), nil
				},
			}
			var scope redact.SecretScope
			defer scope.Close()
			response, err := sdk.Call(redact.WithScope(t.Context(), &scope), tc.action, tc.request)
			if err != nil || response.String(tc.field) != value {
				t.Fatalf("unexpected response or error: %v", err)
			}
			// A downstream error can contain the complete URL as a query value.
			diagnostic := value + " public-name " + url.QueryEscape(value)
			if redact.New(&scope).RedactString(diagnostic) != "[REDACTED] public-name [REDACTED]" {
				t.Error("response credential or its escaped form missing from request scope")
			}
			if _, err := sdk.Call(t.Context(), tc.action, tc.request); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(before, output.RuntimeSecrets()) {
				t.Fatal("SDK call registered a credential globally")
			}
		})
	}
}

func TestSDKProcessSecrets(t *testing.T) {
	const access, traffic = "fixture-cache-access-token", "fixture-cache-traffic-token"
	sdk := &SDK{
		Config:            &config.Config{Auth: config.AuthConfig{SecretID: "sid", SecretKey: "skey"}},
		UseProcessSecrets: true,
		tokenCache:        &recordingCache{err: errors.New("write failed")},
		RawSender: func(_ context.Context, action, _ string, _ []byte) ([]byte, error) {
			switch action {
			case "StartSandboxInstance":
				return []byte(`{"Response":{"Instance":{"InstanceId":"ins-test","AuthMode":"TOKEN"}}}`), nil
			case "AcquireSandboxInstanceToken":
				return []byte(`{"Response":{"Token":"` + access + `","TrafficToken":"` + traffic + `"}}`), nil
			default:
				return nil, fmt.Errorf("unexpected action %s", action)
			}
		},
	}
	warned := false
	sdk.Warnf = func(string, ...any) {
		warned = true
		values := output.RuntimeSecrets()
		if !slices.Contains(values, access) || !slices.Contains(values, traffic) {
			t.Error("access and traffic tokens must be registered before the cache warning")
		}
	}
	if _, err := sdk.Call(t.Context(), "StartSandboxInstance", map[string]any{"ToolName": "unit"}); err != nil || !warned {
		t.Fatalf("expected cache warning, got error %v", err)
	}
}

func TestSDKBoundScopeWithFreshContext(t *testing.T) {
	before := output.RuntimeSecrets()
	var scope redact.SecretScope
	defer scope.Close()
	sdk := &SDK{
		Config:            &config.Config{Region: "ap-shanghai", Auth: config.AuthConfig{SecretID: "sid", SecretKey: "skey"}},
		RedactScope:       &scope,
		UseProcessSecrets: true,
		RawSender: func(ctx context.Context, action, _ string, _ []byte) ([]byte, error) {
			if redact.Scope(ctx) != &scope {
				t.Error("transport missing bound scope")
			}
			if action == "AcquireSandboxInstanceToken" {
				return []byte(`{"Response":{"Token":"private-token","TrafficToken":"traffic-credential"}}`), nil
			}
			return []byte(`{"Response":{"Token":"unrelated-field"}}`), nil
		},
	}
	if _, err := sdk.AcquireInstanceToken(context.Background(), "ins-test"); err != nil {
		t.Fatal(err)
	}
	if _, err := sdk.Call(context.Background(), "DescribeSandboxInstanceList", nil); err != nil {
		t.Fatal(err)
	}
	if redact.New(&scope).RedactString("private-token traffic-credential unrelated-field") != "[REDACTED] [REDACTED] unrelated-field" {
		t.Error("bound scope did not match credentials by action")
	}
	if !slices.Equal(before, output.RuntimeSecrets()) {
		t.Error("request scope must take priority over process registration")
	}
}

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
