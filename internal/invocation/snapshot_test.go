package invocation

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/filesystem"
	sdkerrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
	"github.com/TencentCloudAgentRuntime/ags-cli/tests/testutil/cloudmock"
)

type snapshotTransport func(*http.Request) (*http.Response, error)

func (f snapshotTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type expectedConfig struct{}

func TestConcurrentSnapshots(t *testing.T) {
	t.Setenv("TENCENTCLOUD_TOKEN", "must-never-be-used")
	before := output.RuntimeSecrets()
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	http.DefaultTransport = snapshotTransport(func(req *http.Request) (*http.Response, error) {
		if req.Body != nil {
			defer func() { _ = req.Body.Close() }()
		}
		cfg := req.Context().Value(expectedConfig{}).(*config.Config)
		token := "sandbox-" + cfg.Region
		body := fmt.Sprintf(`{"Response":{"Token":%q,"RequestId":"test"}}`, token)
		if req.Method == http.MethodGet {
			if !strings.HasSuffix(req.URL.Host, "-ins-same."+cfg.DataPlaneRegionDomain()) || req.Header.Get("X-Access-Token") != token {
				t.Error("crossed sandbox domain or access token")
			}
			body = "file"
		} else if req.URL.Host != cfg.CloudEndpoint || req.Header.Get("X-TC-Region") != cfg.Region || req.Header.Get("X-TC-Token") != cfg.Auth.Token || !strings.Contains(req.Header.Get("Authorization"), "Credential="+cfg.Auth.SecretID+"/") {
			t.Errorf("crossed signing configuration for %s", cfg.Region)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	var wg sync.WaitGroup
	for i, region := range []string{"ap-shanghai", "ap-guangzhou"} {
		cfg := &config.Config{Region: region, Domain: region + ".example.com", CloudEndpoint: "api." + region + ".example.com", Auth: config.AuthConfig{SecretID: "AKID" + region, SecretKey: "key-" + region, Token: "session-" + region}}
		if i == 0 {
			cfg.Auth.Token = ""
		}
		wg.Go(func() {
			var scope redact.SecretScope
			defer scope.Close()
			ctx := redact.WithScope(context.WithValue(t.Context(), expectedConfig{}, cfg), &scope)
			opts := Options{Config: cfg, RedactScope: &scope}
			deps := NewDeps("instance.exec", opts)
			raw := NewDeps("api.call", opts)
			for range 3 {
				if _, err := deps.ControlPlane.Call(ctx, "DescribeSandboxInstanceList", nil); err != nil {
					t.Error(err)
					return
				}
				resp, err := raw.RawAPI.RawCall(ctx, "DescribeSandboxInstanceList", []byte("{}"))
				if err != nil || resp.MetaExtra["CloudEndpoint"] != cfg.CloudEndpoint {
					t.Errorf("raw endpoint: %v", err)
					return
				}
				clients, err := deps.Sandbox(ctx, "ins-same")
				if err != nil {
					t.Error(err)
					return
				}
				reader, err := clients.Files.Read(ctx, "/file", &filesystem.ReadConfig{})
				if err != nil {
					t.Error(err)
					return
				}
				if b, err := io.ReadAll(reader); err != nil || string(b) != "file" {
					t.Errorf("file: %v", err)
				}
			}
			if redact.New(&scope).RedactString("sandbox-"+region) != "[REDACTED]" {
				t.Error("missing token in request scope")
			}
			classified := deps.Classify(sdkerrors.NewTencentCloudSDKError("AuthFailure.InvalidToken", "expired", "req"))
			if strings.Contains(classified.Failure.Hint, "expired") != (cfg.Auth.Token != "") {
				t.Errorf("wrong auth hint for %s", region)
			}
		})
	}
	wg.Wait()
	if !slices.Equal(before, output.RuntimeSecrets()) {
		t.Fatal("acquired token retained globally")
	}
}

func TestNewDepsBindsSecretScope(t *testing.T) {
	before := output.RuntimeSecrets()
	cloudmock.Install(t, func(action string, args map[string]any) (map[string]any, error) {
		if action != "AcquireSandboxInstanceToken" {
			t.Fatalf("unexpected action %q", action)
		}
		return map[string]any{"Token": "dynamic-" + args["InstanceId"].(string)}, nil
	})
	cfg := &config.Config{Region: "ap-shanghai", Domain: "example.com", Auth: config.AuthConfig{SecretID: "fake-id", SecretKey: "fake-key"}}
	for _, path := range []string{"execute", "acquire", "cached", "sandbox"} {
		t.Run(path, func(t *testing.T) {
			var scope redact.SecretScope
			defer scope.Close()
			deps := NewDeps("instance.exec", Options{Config: cfg, RedactScope: &scope})
			ctx := t.Context()
			id := "ins-" + path
			secret := "dynamic-" + id
			var err error
			switch path {
			case "execute":
				def := command.Def{Build: func(d command.Deps) (command.Runtime, error) {
					return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, _ command.Request) (*command.Result, error) {
						if redact.Scope(ctx) != &scope {
							t.Error("handler missing request scope")
						}
						_, err := d.AcquireInstanceToken(ctx, id)
						return nil, err
					})}, nil
				}}
				_, err = Execute(ctx, def, deps, func() (command.Request, error) { return command.Request{}, nil })
			case "acquire":
				_, err = deps.AcquireInstanceToken(ctx, id)
			case "cached":
				_, err = deps.GetCachedTokenOrAcquire(ctx, id)
			case "sandbox":
				_, err = deps.Sandbox(ctx, id)
			}
			if err != nil {
				t.Fatal(err)
			}
			f := deps.Classify(output.NewAuthError("AUTH_FAILED", "rejected "+secret, "")).Failure
			if strings.Contains(f.Message, secret) || !strings.Contains(f.Message, "[REDACTED]") {
				t.Errorf("unmasked failure: %q", f.Message)
			}
		})
	}
	if !slices.Equal(before, output.RuntimeSecrets()) {
		t.Error("request token retained in process secrets after Close")
	}
}

func TestConcurrentDefaultOptionsRun(t *testing.T) {
	def := command.Def{
		Spec: command.Spec{ID: "probe"},
		Build: func(deps command.Deps) (command.Runtime, error) {
			return command.Runtime{Handler: command.HandlerFunc(func(context.Context, command.Request) (*command.Result, error) {
				return &command.Result{Data: deps.Config.Region}, nil
			})}, nil
		},
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			got := Run(t.Context(), def, command.Request{}, Options{})
			if got.ExitCode != 0 || got.Envelope.Status != "succeeded" {
				t.Errorf("unexpected outcome: %+v", got.Envelope)
			}
		}()
	}
	close(start)
	wg.Wait()
}

func TestConcurrentExecuteSecretScopes(t *testing.T) {
	before := output.RuntimeSecrets()
	deps := NewDeps("probe", Options{Override: func(d *command.Deps) {
		d.AcquireInstanceToken = func(ctx context.Context, id string) (string, error) {
			redact.Register(ctx, id)
			return id, nil
		}
	}})
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			token := fmt.Sprintf("dynamic-token-%d", i)
			var scope *redact.SecretScope
			def := command.Def{Build: func(d command.Deps) (command.Runtime, error) {
				return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, _ command.Request) (*command.Result, error) {
					scope = redact.Scope(ctx)
					if scope == nil || scope != d.RedactScope {
						t.Error("missing execution scope")
					}
					// The service must stay bound even if it receives a fresh context.
					_, err := d.AcquireInstanceToken(context.Background(), token)
					if err != nil {
						return nil, err
					}
					cause := output.NewAuthError("AUTH_FAILED", token, "")
					if d.Classify(cause).Failure.Message != "[REDACTED]" {
						t.Error("classifier missed service token")
					}
					return &command.Result{Failure: cause.Failure, Cause: cause}, nil
				})}, nil
			}}
			result, err := Execute(t.Context(), def, deps, func() (command.Request, error) { return command.Request{}, nil })
			if err != nil || result == nil || result.Failure.Message != "[REDACTED]" || result.Cause.Error() != "[REDACTED]" {
				t.Error("unsanitized diagnostics")
			}
			if redact.New(scope).RedactString(token) != token {
				t.Error("temporary scope still open")
			}
		})
	}
	wg.Wait()
	if !slices.Equal(before, output.RuntimeSecrets()) {
		t.Error("service registered a token globally")
	}
}
