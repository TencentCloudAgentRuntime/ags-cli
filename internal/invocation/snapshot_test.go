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
	"time"

	"github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/filesystem"
	sdkerrors "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/errors"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/controlplane"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/deploymenttoken"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
	requestio "github.com/TencentCloudAgentRuntime/ags-cli/internal/request"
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
			deps, release := NewDeps(ctx, "instance.exec", opts)
			defer release()
			raw, releaseRaw := NewDeps(ctx, "api.call", opts)
			defer releaseRaw()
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
		if action == "AcquireDeploymentToken" {
			return map[string]any{
				"Token":     "dynamic-" + args["DeploymentId"].(string),
				"ExpiresAt": time.Now().Add(5 * time.Hour).Format(time.RFC3339),
			}, nil
		}
		if action != "AcquireSandboxInstanceToken" {
			t.Fatalf("unexpected action %q", action)
		}
		return map[string]any{"Token": "dynamic-" + args["InstanceId"].(string)}, nil
	})
	cfg := &config.Config{Region: "ap-shanghai", Domain: "example.com", Auth: config.AuthConfig{SecretID: "fake-id", SecretKey: "fake-key", Token: "dynamic-"}}
	for _, source := range []string{"default", "context", "explicit"} {
		t.Run(source, func(t *testing.T) {
			var caller redact.SecretScope
			defer caller.Close()
			ctx := t.Context()
			var captured command.DeploymentPlane
			opts := Options{Config: cfg, Override: func(d *command.Deps) {
				captured = d.Deployments
				d.ClassifyError = output.ClassifyError
			}}
			switch source {
			case "context":
				ctx = redact.WithScope(ctx, &caller)
			case "explicit":
				opts.RedactScope = &caller
			}
			deps, release := NewDeps(ctx, "instance.exec", opts)
			if deps.RedactScope == nil || source == "explicit" && deps.RedactScope != &caller {
				t.Fatal("missing direct service scope")
			}
			defer release()
			id := "ins-" + source
			if _, err := deps.AcquireInstanceToken(ctx, id); err != nil {
				t.Fatal(err)
			}
			if _, err := deps.GetCachedTokenOrAcquire(ctx, id+"-cache"); err != nil {
				t.Fatal(err)
			}
			if _, err := deps.Sandbox(ctx, id+"-sandbox"); err != nil {
				t.Fatal(err)
			}
			deployment, err := deps.Deployments.GetDeploymentToken(ctx, id+"-deployment")
			if err != nil || deployment.String("Token") != "dynamic-"+id+"-deployment" {
				t.Fatalf("missing deployment token: %v", err)
			}
			get := deploymenttoken.NewTokenSource(ctx, deps.Deployments, id+"-refresh", nil)
			if got, err := get(ctx); err != nil || got != "dynamic-"+id+"-refresh" {
				t.Fatalf("missing refreshed deployment token: %v", err)
			}
			refresh := deploymenttoken.NewTokenSource(context.Background(), captured, id+"-captured", nil)
			if got, err := refresh(ctx); err != nil || got != "dynamic-"+id+"-captured" {
				t.Fatalf("missing credential from captured deployment service: %v", err)
			}
			for _, suffix := range []string{"", "-cache", "-sandbox", "-deployment", "-refresh", "-captured"} {
				cause := output.NewAuthError("AUTH_FAILED", "rejected dynamic-"+id+suffix, "")
				got := deps.Classify(fmt.Errorf("auth: %w", cause))
				if got.Error() != "rejected [REDACTED]" || got.Cause != nil {
					t.Errorf("direct service %q returned an unsafe diagnostic", suffix)
				}
				if source == "context" && redact.New(&caller).RedactString(cause.Error()) != "rejected [REDACTED]" {
					t.Errorf("direct service %q ignored its context", suffix)
				}
			}
		})
	}
	if !slices.Equal(before, output.RuntimeSecrets()) {
		t.Error("direct service retained a token globally")
	}
}

func TestRequestScopeOwnership(t *testing.T) {
	var inherited, explicit redact.SecretScope
	defer inherited.Close()
	defer explicit.Close()
	ctx := redact.WithScope(t.Context(), &inherited)
	for _, tc := range []struct {
		name string
		opts Options
		want *redact.SecretScope
	}{
		{"context", Options{}, &inherited},
		{"explicit", Options{RedactScope: &explicit}, &explicit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other, release := NewDeps(t.Context(), "other", Options{Override: func(d *command.Deps) {
				d.AcquireInstanceToken = func(ctx context.Context, id string) (string, error) {
					redact.Register(ctx, id)
					return id, nil
				}
			}})
			defer release()
			opts := tc.opts
			opts.Override = func(d *command.Deps) {
				if d.RedactScope != tc.want {
					t.Fatal("scope not established before Override")
				}
				d.AcquireInstanceToken = func(ctx context.Context, id string) (string, error) {
					if _, err := other.AcquireInstanceToken(ctx, "other-token"); err != nil {
						return "", err
					}
					return id, nil
				}
			}
			def := command.Def{Build: func(d command.Deps) (command.Runtime, error) {
				return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, _ command.Request) (*command.Result, error) {
					if redact.Scope(ctx) != tc.want || d.RedactScope != tc.want {
						t.Fatal("request and handler scopes differ")
					}
					_, err := d.AcquireInstanceToken(context.Background(), tc.name+"-token")
					return nil, err
				})}, nil
			}}
			if _, err := Execute(ctx, def, opts, func() (command.Request, error) { return command.Request{}, nil }); err != nil {
				t.Fatal(err)
			}
			input := tc.name + "-token other-token"
			if redact.New(tc.want).RedactString(input) != "[REDACTED] other-token" ||
				other.Redactor().RedactString(input) != tc.name+"-token [REDACTED]" {
				t.Error("request closed a borrowed scope or crossed service boundaries")
			}
		})
	}
	if redact.New(&inherited).RedactString("explicit-token") != "explicit-token" {
		t.Error("explicit scope leaked into the context scope")
	}
}

func TestTokenServiceOverrides(t *testing.T) {
	const token = "sensitive-service-token"
	before := output.RuntimeSecrets()
	cloudmock.Install(t, func(action string, _ map[string]any) (map[string]any, error) {
		if action != "AcquireSandboxInstanceToken" {
			t.Fatalf("unexpected action %q", action)
		}
		return map[string]any{"Token": token}, nil
	})
	cfg := &config.Config{Region: "ap-shanghai", Domain: "example.com", Auth: config.AuthConfig{SecretID: "fake-id", SecretKey: "fake-key"}}
	for _, mode := range []string{"captured", "borrowed", "cache"} {
		t.Run(mode, func(t *testing.T) {
			other, releaseOther := NewDeps(t.Context(), "other", Options{Config: cfg})
			defer releaseOther()
			opts := Options{Config: cfg, Override: func(d *command.Deps) {
				switch mode {
				case "captured":
					d.OverlayCreate = func(_ context.Context, _, id string) (string, error) {
						return d.AcquireInstanceToken(context.Background(), id)
					}
				case "borrowed":
					d.GetCachedTokenOrAcquire = other.GetCachedTokenOrAcquire
				case "cache":
					d.GetCachedTokenOrAcquire = func(context.Context, string) (string, error) { return token, nil }
				}
			}}
			get := func(ctx context.Context, d command.Deps) error {
				var value string
				var err error
				if mode == "captured" {
					value, err = d.OverlayCreate(ctx, "", "ins-test")
				} else {
					value, err = d.GetCachedTokenOrAcquire(ctx, "ins-test")
				}
				if err != nil || value != token {
					t.Fatalf("missing service token: %v", err)
				}
				return output.NewAuthError("AUTH_FAILED", "rejected "+value, "")
			}
			def := command.Def{Spec: command.Spec{ID: "probe"}, Build: func(d command.Deps) (command.Runtime, error) {
				return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, _ command.Request) (*command.Result, error) {
					return nil, get(ctx, d)
				})}, nil
			}}
			run := Run(t.Context(), def, command.Request{}, opts)
			if run.Envelope.Failure == nil || run.Envelope.Failure.Message != "rejected [REDACTED]" {
				t.Fatal("Run missed service credential")
			}
			_, err := Execute(t.Context(), def, opts, func() (command.Request, error) { return command.Request{}, nil })
			if err == nil || err.Error() != "rejected [REDACTED]" {
				t.Fatal("Execute missed service credential")
			}
			direct, release := NewDeps(t.Context(), "probe", opts)
			defer release()
			if got := direct.Classify(get(t.Context(), direct)); got.Error() != "rejected [REDACTED]" {
				t.Fatal("direct call missed service credential")
			}
		})
	}
	if !slices.Equal(before, output.RuntimeSecrets()) {
		t.Fatal("service override registered a credential globally")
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
	opts := Options{Override: func(d *command.Deps) {
		d.AcquireInstanceToken = func(ctx context.Context, id string) (string, error) {
			redact.Register(ctx, id)
			return id, nil
		}
	}}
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
			result, err := Execute(t.Context(), def, opts, func() (command.Request, error) { return command.Request{}, nil })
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

func TestOverrideStreamsReachServices(t *testing.T) {
	old, _, _, oldErr := iostreams.Test()
	current, input, _, newErr := iostreams.Test()
	d, release := NewDeps(t.Context(), "instance.create", Options{
		IO:       old,
		Override: func(d *command.Deps) { d.IO = current },
	})
	defer release()
	redact.Register(redact.WithScope(t.Context(), d.RedactScope), "sdk-credential")
	d.ControlPlane.(*controlplane.SDK).Warnf("denied %s", "sdk-credential")
	if d.Stdin != input || oldErr.Len() != 0 || newErr.String() != "denied [REDACTED]" {
		t.Fatal("SDK warning or stdin ignored the final request streams")
	}
}

type injectedPlane struct{}

func (injectedPlane) Call(context.Context, string, map[string]any) (apivalue.Object, error) {
	return apivalue.Object{"APIKey": "private-response", "Name": "public-name"}, nil
}

func TestInjectedControlPlaneCredential(t *testing.T) {
	d, release := NewDeps(t.Context(), "apikey.create", FromDeps(command.Deps{ControlPlane: injectedPlane{}}))
	defer release()
	response, err := d.ControlPlane.Call(context.Background(), "CreateAPIKey", nil)
	if err != nil || response.String("APIKey") != "private-response" {
		t.Fatal("injected response changed")
	}
	if d.Redactor().RedactString("private-response public-name") != "[REDACTED] public-name" {
		t.Fatal("injected response missed request redaction")
	}
}

func TestInlineOverrideConfigIsolation(t *testing.T) {
	prevCfg := *config.Get()
	t.Cleanup(func() { *config.Get() = prevCfg })
	prevTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = prevTransport })

	var gotHost string
	http.DefaultTransport = snapshotTransport(func(req *http.Request) (*http.Response, error) {
		gotHost = req.URL.Host
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"Response":{"InstanceSet":[],"TotalCount":0,"RequestId":"req-1"}}`)),
		}, nil
	})

	d, release := NewDeps(t.Context(), "instance.list", Options{
		InputSource:  requestio.InlineOnly,
		WatchSignals: context.WithCancel,
		Override: func(d *command.Deps) {
			d.Config = &config.Config{
				Region:        "ap-guangzhou",
				CloudEndpoint: "request.example.test",
				Auth:          config.AuthConfig{SecretID: "id", SecretKey: "key"},
			}
		},
	})
	defer release()

	config.Get().CloudEndpoint = "after.example.test"
	if _, err := d.ControlPlane.Call(t.Context(), "DescribeSandboxInstanceList", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if gotHost != "request.example.test" {
		t.Fatalf("request sent to %q, want request.example.test", gotHost)
	}
}

func TestOverrideConfigOwnership(t *testing.T) {
	for _, id := range []string{"instance.list", "api.call"} {
		t.Run(id, func(t *testing.T) {
			serviceConfig := func(d command.Deps) *config.Config {
				if id == "api.call" {
					return d.RawAPI.(controlplane.RawAPIClient).Config
				}
				return d.ControlPlane.(*controlplane.SDK).Config
			}
			t.Run("reset to defaults", func(t *testing.T) {
				d, release := NewDeps(t.Context(), id, Options{
					Config:   &config.Config{CloudEndpoint: "original.example.test"},
					Override: func(d *command.Deps) { d.Config = nil },
				})
				defer release()
				if d.Config == nil || serviceConfig(d) != d.Config {
					t.Fatal("service did not follow the defaulted request configuration")
				}
			})
			t.Run("explicit service config", func(t *testing.T) {
				custom := &config.Config{CloudEndpoint: "custom.example.test"}
				d, release := NewDeps(t.Context(), id, Options{
					Config: &config.Config{CloudEndpoint: "original.example.test"},
					Override: func(d *command.Deps) {
						if id == "api.call" {
							d.RawAPI = controlplane.RawAPIClient{Config: custom}
						} else {
							d.ControlPlane.(*controlplane.SDK).Config = custom
						}
					},
				})
				defer release()
				if serviceConfig(d) != custom || d.Config.CloudEndpoint != "original.example.test" {
					t.Fatal("explicit service configuration was not preserved independently")
				}
			})
		})
	}
}

func TestInlineClassificationWithoutConfig(t *testing.T) {
	t.Setenv("TENCENTCLOUD_TOKEN", "mock-host-token")
	d := command.Deps{InputSource: requestio.InlineOnly}
	err := sdkerrors.NewTencentCloudSDKError("AuthFailure.TokenFailure", "invalid", "request")
	if hint := d.Classify(err).Failure.Hint; strings.Contains(hint, "Session token") {
		t.Fatalf("inline classification used host credentials: %s", hint)
	}
}
