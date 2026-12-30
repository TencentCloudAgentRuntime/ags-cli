package credential

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cmdtree"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/invocation"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

type fakeCP struct {
	action  string
	request map[string]any
	resp    apivalue.Object
}

func (f *fakeCP) Call(_ context.Context, action string, request map[string]any) (apivalue.Object, error) {
	f.action = action
	f.request = request
	return f.resp, nil
}

// --- provider create ---
func TestProviderCreate(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{"ProviderId": "agc-123"}}
	rt, _ := providerCreateDef().Build(command.Deps{ControlPlane: fake})
	result, err := rt.Handler.Run(context.Background(), command.Request{Flags: map[string]command.FlagValue{
		"name": {String: "my-p", Changed: true}, "type": {String: "OAuth2", Changed: true},
		"description":     {String: "desc", Changed: true},
		"provider-config": {String: `[{"Key":"client_id","Value":"x"}]`, Changed: true},
		"tags":            {Strings: []string{"k=v"}, Changed: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Data.(apivalue.Object).String("ProviderId") != "agc-123" || len(result.Effects) != 1 || result.Effects[0].Id != "agc-123" {
		t.Fatalf("unexpected create result: %#v", result)
	}

	assertEqual(t, "action", fake.action, "CreateCredentialProvider")
	assertEqual(t, "Name", fake.request["Name"], "my-p")
	assertEqual(t, "Type", fake.request["Type"], "OAuth2")
}

// --- provider list ---
func TestProviderList(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{"ProviderSet": []any{}, "TotalCount": 0}}
	rt, _ := providerListDef().Build(command.Deps{ControlPlane: fake})
	_, err := rt.Handler.Run(context.Background(), command.Request{Flags: map[string]command.FlagValue{
		"provider-ids": {String: "agc-1", Changed: true},
		"filter":       {Strings: []string{"type=OAuth2"}, Changed: true},
		"limit":        {Int: 20}, "offset": {Int: 0},
	}})
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "action", fake.action, "DescribeCredentialProviderList")
	ids := fake.request["ProviderIds"].([]string)
	assertEqual(t, "ids[0]", ids[0], "agc-1")
}

// --- provider get ---
func TestProviderGet(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{"ProviderSet": []any{map[string]any{"ProviderId": "agc-x", "Name": "test"}}, "TotalCount": 1}}
	rt, _ := providerGetDef().Build(command.Deps{ControlPlane: fake})
	result, err := rt.Handler.Run(context.Background(), command.Request{Args: []string{"agc-x"}, Flags: map[string]command.FlagValue{}})
	if err != nil {
		t.Fatal(err)
	}
	data := result.Data.(map[string]any)
	assertEqual(t, "ProviderId", data["ProviderId"], "agc-x")
}

func TestProviderGetNotFound(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{"ProviderSet": []any{}}}
	rt, _ := providerGetDef().Build(command.Deps{ControlPlane: fake})
	_, err := rt.Handler.Run(context.Background(), command.Request{Args: []string{"agc-nope"}, Flags: map[string]command.FlagValue{}})
	if err == nil {
		t.Fatal("expected not found error")
	}
}

// --- provider update ---
func TestProviderUpdate(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{}}
	rt, _ := providerUpdateDef().Build(command.Deps{ControlPlane: fake})
	_, err := rt.Handler.Run(context.Background(), command.Request{Args: []string{"agc-upd"}, Flags: map[string]command.FlagValue{
		"name": {String: "new", Changed: true}, "description": {}, "provider-config": {}, "tags": {}, "status": {},
	}})
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "action", fake.action, "UpdateCredentialProvider")
	assertEqual(t, "ProviderId", fake.request["ProviderId"], "agc-upd")
}

func TestProviderUpdateNoFields(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{}}
	rt, _ := providerUpdateDef().Build(command.Deps{ControlPlane: fake})
	_, err := rt.Handler.Run(context.Background(), command.Request{Args: []string{"agc-x"}, Flags: map[string]command.FlagValue{
		"name": {}, "description": {}, "provider-config": {}, "tags": {}, "status": {},
	}})
	if err == nil {
		t.Fatal("expected error")
	}
}

// --- provider delete ---
func TestProviderDelete(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{}}
	rt, _ := providerDeleteDef().Build(command.Deps{ControlPlane: fake})
	_, err := rt.Handler.Run(context.Background(), command.Request{Args: []string{"agc-del"}, Flags: map[string]command.FlagValue{}})
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "action", fake.action, "DeleteCredentialProvider")
	assertEqual(t, "ProviderId", fake.request["ProviderId"], "agc-del")
}

// --- secret set ---
func TestSecretSet(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{}}
	rt, _ := secretSetDef().Build(command.Deps{ControlPlane: fake})
	_, err := rt.Handler.Run(context.Background(), command.Request{Flags: map[string]command.FlagValue{
		"credential-provider-id": {String: "agc-s", Changed: true},
		"user-id":                {String: "u1", Changed: true},
		"secret":                 {String: "pw123", Changed: true},
		"scope":                  {String: "read:user", Changed: true},
		"overwrite-allowed":      {Bool: true},
		"from-stdin":             {}, "metadata": {},
	}})
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "action", fake.action, "SetManagedSecret")
	assertEqual(t, "Secret", fake.request["Secret"], "pw123")
	assertEqual(t, "Scope", fake.request["Scope"], "read:user")
	assertEqual(t, "OverwriteAllowed", fmt.Sprint(fake.request["OverwriteAllowed"]), "true")
}

func TestBuildCommandSecretSetStdin(t *testing.T) {
	parent, err := os.CreateTemp(t.TempDir(), "stdin")
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = parent
	t.Cleanup(func() { os.Stdin = old; _ = parent.Close() })
	if _, err := parent.WriteString("process input"); err != nil {
		t.Fatal(err)
	}
	if _, err := parent.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"tree", "execute", "run"} {
		for _, source := range []string{"missing", "streams", "deps", "request", "empty"} {
			if entry == "tree" && (source == "request" || source == "empty") {
				continue // Cobra builds the request itself.
			}
			t.Run(entry+"/"+source, func(t *testing.T) {
				cp := &fakeCP{}
				deps := command.Deps{ControlPlane: cp}
				req := command.Request{Flags: map[string]command.FlagValue{
					"credential-provider-id": {String: "agc-s"},
					"user-id":                {String: "u1"},
					"scope":                  {String: "read:user"},
					"from-stdin":             {Bool: true, Changed: true},
				}}
				if source != "missing" {
					deps.IO = &iostreams.IOStreams{In: strings.NewReader("streams")}
				}
				if source == "deps" || source == "request" || source == "empty" {
					deps.Stdin = strings.NewReader("deps")
				}
				want := source
				if source == "empty" {
					want = ""
				}
				if source == "request" || source == "empty" {
					req.Stdin = strings.NewReader(want)
				}
				var err error
				switch entry {
				case "tree":
					cmd, buildErr := cmdtree.BuildCommand(secretSetDef(), deps)
					if buildErr != nil {
						t.Fatal(buildErr)
					}
					cmd.SilenceUsage, cmd.SilenceErrors = true, true
					cmd.SetArgs([]string{"--credential-provider-id", "agc-s", "--user-id", "u1", "--scope", "read:user", "--from-stdin"})
					err = cmd.ExecuteContext(t.Context())
				case "execute":
					_, err = invocation.Execute(t.Context(), secretSetDef(), invocation.FromDeps(deps), func() (command.Request, error) { return req, nil })
				case "run":
					got := invocation.Run(t.Context(), secretSetDef(), req, invocation.Options{IO: deps.IO, Override: func(d *command.Deps) {
						d.ControlPlane, d.Stdin = cp, deps.Stdin
					}})
					if got.Envelope.Failure != nil {
						err = output.NewCLIError(got.Envelope.Failure)
					}
				}
				if source == "missing" {
					assertUsageError(t, err, "INVALID_SECRET")
					assertEqual(t, "action", cp.action, "")
				} else {
					if err != nil {
						t.Fatal(err)
					}
					assertEqual(t, "action", cp.action, "SetManagedSecret")
					assertEqual(t, "Secret", cp.request["Secret"], want)
				}
				if pos, err := parent.Seek(0, io.SeekCurrent); err != nil || pos != 0 {
					t.Fatal("read process stdin")
				}
			})
		}
	}
}

type rejectingSecretPlane struct{ err error }

func (cp rejectingSecretPlane) Call(_ context.Context, action string, params map[string]any) (apivalue.Object, error) {
	if cp.err != nil {
		return nil, cp.err
	}
	field := "WorkloadIdentityToken"
	if action == "SetManagedSecret" {
		field = "Secret"
	}
	return nil, output.NewCLIError(&output.Failure{Code: "AUTH_FAILED", Kind: output.KindAuthOrPermission, Message: "rejected " + params[field].(string)})
}

func TestSecretSetRedactsRejectedValue(t *testing.T) {
	const secret = "fixture-managed/value"
	for _, source := range []string{"secret", "from-stdin"} {
		t.Run(source, func(t *testing.T) {
			req := command.Request{Flags: map[string]command.FlagValue{
				"credential-provider-id": {String: "agc-s"},
				"user-id":                {String: "u1"},
				"scope":                  {String: "read:user"},
			}}
			if source == "secret" {
				req.Flags["secret"] = command.FlagValue{String: secret, Changed: true}
			} else {
				req.Flags["from-stdin"] = command.FlagValue{Bool: true, Changed: true}
			}
			streams := func() *iostreams.IOStreams { return &iostreams.IOStreams{In: strings.NewReader(secret)} }
			deps := command.Deps{IO: streams(), ControlPlane: rejectingSecretPlane{}}
			_, err := invocation.Execute(t.Context(), secretSetDef(), invocation.FromDeps(deps), func() (command.Request, error) { return req, nil })
			if err == nil || err.Error() != "rejected [REDACTED]" || errors.Unwrap(err) != nil {
				t.Error("expected a redacted Execute error without a raw cause")
			}
			got := invocation.Run(t.Context(), secretSetDef(), req, invocation.Options{
				IO:       streams(),
				Override: func(d *command.Deps) { d.ControlPlane = rejectingSecretPlane{} },
			})
			if f := got.Envelope.Failure; f == nil || f.Code != "AUTH_FAILED" || f.Message != "rejected [REDACTED]" {
				t.Error("expected a redacted failure in the envelope")
			}
		})
	}
}

const testWorkloadToken = "workload-private-suffix"

func secretGetRequest() (command.Request, error) {
	return command.Request{Flags: map[string]command.FlagValue{
		"credential-provider-id":  {String: "agc-s"},
		"workload-identity-token": {String: testWorkloadToken},
		"scope":                   {String: "read:user"},
	}}, nil
}

func TestReturnedCredentialRedactsRendererError(t *testing.T) {
	const value = "returned-credential-fixture"
	for _, tc := range []struct {
		def   command.Def
		field string
	}{
		{secretGetDef(), "Secret"},
		{oauth2AcquireDef(), "AccessToken"},
	} {
		t.Run(tc.def.Spec.ID, func(t *testing.T) {
			cp := &fakeCP{resp: apivalue.Object{tc.field: value}}
			req, _ := secretGetRequest()
			if tc.field == "AccessToken" {
				req.Flags["flow"] = command.FlagValue{String: "AUTHORIZATION_CODE"}
			}
			renderer := command.RendererFunc(func(_ context.Context, result *command.Result) error {
				got := result.Data.(apivalue.Object).String(tc.field)
				if got != value {
					t.Fatal("credential missing from command data")
				}
				return output.NewCLIError(&output.Failure{Code: "AUTH_FAILED", Kind: output.KindAuthOrPermission, Message: "rejected " + got})
			})
			deps := command.Deps{ControlPlane: cp}
			_, err := invocation.ExecuteAndRender(t.Context(), tc.def, invocation.FromDeps(deps), func() (command.Request, error) { return req, nil }, renderer)
			if err == nil || err.Error() != "rejected [REDACTED]" || errors.Unwrap(err) != nil {
				t.Error("renderer diagnostic exposed the returned credential")
			}
		})
	}
}

func TestExecuteSecretGetRedaction(t *testing.T) {
	def := secretGetDef()
	for _, tc := range []struct {
		name, source, fixed string
		override            bool
	}{
		{"default", "", "", false},
		{"context", "context", "", false},
		{"overlap-default", "", "workload-", false},
		{"overlap-context", "context", "workload-", false},
		{"overlap-explicit", "explicit", "workload-", false},
		{"override-explicit", "explicit", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			var scope redact.SecretScope
			defer scope.Close()
			classified := false
			opts := invocation.Options{
				Config: &config.Config{Auth: config.AuthConfig{Token: tc.fixed}},
				Override: func(d *command.Deps) {
					d.ControlPlane = rejectingSecretPlane{}
					if tc.override {
						d.ClassifyError = func(err error) *output.CLIError {
							classified = true
							return output.ClassifyError(err)
						}
					}
				},
			}
			switch tc.source {
			case "context":
				ctx = redact.WithScope(ctx, &scope)
			case "explicit":
				opts.RedactScope = &scope
			}
			_, err := invocation.Execute(ctx, def, opts, secretGetRequest)
			if tc.override && !classified {
				t.Error("custom classifier was ignored")
			}
			if tc.source != "" && redact.New(&scope).RedactString(testWorkloadToken) != "[REDACTED]" {
				t.Error("caller scope was ignored or closed")
			}
			if err == nil || err.Error() != "rejected [REDACTED]" || output.ClassifyError(err).Failure.Message != "rejected [REDACTED]" {
				t.Error("expected redacted error before and after classification")
			}
		})
	}
}

func TestConcurrentExecutePreservesSharedFailure(t *testing.T) {
	def := secretGetDef()
	shared := output.NewCLIError(&output.Failure{Code: "AUTH_FAILED", Kind: output.KindAuthOrPermission, Message: "denied"})
	opts := invocation.Options{
		Override: func(d *command.Deps) { d.ControlPlane = rejectingSecretPlane{err: shared} },
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			_, err := invocation.Execute(t.Context(), def, opts, secretGetRequest)
			if err == nil || err.Error() != "denied" {
				t.Errorf("expected authorization failure, got %v", err)
			}
		})
	}
	wg.Wait()
	if shared.Failure.Fix != "" {
		t.Error("classification mutated the shared error")
	}
}

func TestSecretSetFromStdin(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{}}
	rt, _ := secretSetDef().Build(command.Deps{ControlPlane: fake})
	_, err := rt.Handler.Run(context.Background(), command.Request{
		Stdin: strings.NewReader("stdin-pw"),
		Flags: map[string]command.FlagValue{
			"credential-provider-id": {String: "agc-s", Changed: true},
			"user-id":                {String: "u2", Changed: true},
			"secret":                 {}, "from-stdin": {Bool: true},
			"scope": {String: "read:user", Changed: true}, "overwrite-allowed": {}, "metadata": {},
		}})
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "Secret", fake.request["Secret"], "stdin-pw")
}

func TestSecretSetFromStdinRejectsOversize(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{}}
	rt, _ := secretSetDef().Build(command.Deps{ControlPlane: fake})
	// 65537 bytes — one byte past the 65536-byte cap. Must not be silently
	// truncated and submitted; the command should return a usage error.
	oversize := strings.Repeat("x", 65537)
	_, err := rt.Handler.Run(context.Background(), command.Request{
		Stdin: strings.NewReader(oversize),
		Flags: map[string]command.FlagValue{
			"credential-provider-id": {String: "agc-s", Changed: true},
			"user-id":                {String: "u2", Changed: true},
			"secret":                 {}, "from-stdin": {Bool: true},
			"scope": {String: "read:user", Changed: true}, "overwrite-allowed": {}, "metadata": {},
		}})
	assertUsageError(t, err, "INVALID_SECRET")
	if fake.action != "" {
		t.Fatalf("command should not have called ControlPlane, action=%q", fake.action)
	}
}

func TestSecretSetFromStdinAtLimit(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{}}
	rt, _ := secretSetDef().Build(command.Deps{ControlPlane: fake})
	// Exactly 65536 bytes — the boundary; must be accepted, not rejected.
	atLimit := strings.Repeat("x", 65536)
	_, err := rt.Handler.Run(context.Background(), command.Request{
		Stdin: strings.NewReader(atLimit),
		Flags: map[string]command.FlagValue{
			"credential-provider-id": {String: "agc-s", Changed: true},
			"user-id":                {String: "u2", Changed: true},
			"secret":                 {}, "from-stdin": {Bool: true},
			"scope": {String: "read:user", Changed: true}, "overwrite-allowed": {}, "metadata": {},
		}})
	if err != nil {
		t.Fatalf("expected accept at limit, got error: %v", err)
	}
	if got, ok := fake.request["Secret"].(string); !ok || len(got) != 65536 {
		t.Fatalf("Secret len = %v, want 65536", len(got))
	}
}

func TestSecretSetConflict(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{}}
	rt, _ := secretSetDef().Build(command.Deps{ControlPlane: fake})
	_, err := rt.Handler.Run(context.Background(), command.Request{
		Stdin: strings.NewReader("stdin-pw"),
		Flags: map[string]command.FlagValue{
			"credential-provider-id": {String: "agc-s", Changed: true},
			"user-id":                {String: "u1", Changed: true},
			"secret":                 {String: "flag-pw", Changed: true},
			"from-stdin":             {Bool: true},
			"scope":                  {String: "read:user", Changed: true}, "overwrite-allowed": {}, "metadata": {},
		}})
	assertUsageError(t, err, "CONFLICTING_INPUTS")
	if fake.action != "" {
		t.Fatalf("command should not have calledControlPlane, action=%q", fake.action)
	}
}

func TestSecretSetMissing(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{}}
	rt, _ := secretSetDef().Build(command.Deps{ControlPlane: fake})
	_, err := rt.Handler.Run(context.Background(), command.Request{Flags: map[string]command.FlagValue{
		"credential-provider-id": {String: "agc-s", Changed: true},
		"user-id":                {String: "u1", Changed: true},
		"scope":                  {String: "read:user", Changed: true},
		"secret":                 {}, "from-stdin": {}, "overwrite-allowed": {}, "metadata": {},
	}})
	assertUsageError(t, err, "MISSING_SECRET")
}

// --- secret list ---
func TestSecretList(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{"ManagedSecretSet": []any{}, "TotalCount": 0}}
	rt, _ := secretListDef().Build(command.Deps{ControlPlane: fake})
	_, err := rt.Handler.Run(context.Background(), command.Request{Flags: map[string]command.FlagValue{
		"credential-provider-id": {String: "agc-s", Changed: true},
		"user-ids":               {String: "u1,u2", Changed: true},
		"filter":                 {Strings: []string{"scope=read:user"}, Changed: true},
		"limit":                  {Int: 20}, "offset": {Int: 0},
	}})
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "action", fake.action, "DescribeManagedSecretList")
	uids := fake.request["UserIds"].([]string)
	assertEqual(t, "uids count", fmt.Sprint(len(uids)), "2")
}

// --- secret get ---
func TestSecretGet(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{"Secret": "real-secret", "Metadata": []any{}}}
	rt, _ := secretGetDef().Build(command.Deps{ControlPlane: fake})
	result, err := rt.Handler.Run(context.Background(), command.Request{Flags: map[string]command.FlagValue{
		"credential-provider-id":  {String: "agc-g", Changed: true},
		"workload-identity-token": {String: "eyJ-token", Changed: true},
		"scope":                   {String: "read:user", Changed: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "action", fake.action, "GetManagedSecret")
	assertEqual(t, "WorkloadIdentityToken", fake.request["WorkloadIdentityToken"], "eyJ-token")
	assertEqual(t, "Scope", fake.request["Scope"], "read:user")
	data := result.Data.(apivalue.Object)
	assertEqual(t, "Secret", data["Secret"], "real-secret")
}

// --- secret delete ---
func TestSecretDelete(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{}}
	rt, _ := secretDeleteDef().Build(command.Deps{ControlPlane: fake})
	_, err := rt.Handler.Run(context.Background(), command.Request{Flags: map[string]command.FlagValue{
		"credential-provider-id": {String: "agc-d", Changed: true},
		"user-id":                {String: "u1", Changed: true},
		"scope":                  {String: "read:user", Changed: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "action", fake.action, "DeleteManagedSecret")
	assertEqual(t, "Scope", fake.request["Scope"], "read:user")
}

func TestSecretDeleteAllScopes(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{}}
	rt, _ := secretDeleteDef().Build(command.Deps{ControlPlane: fake})
	_, err := rt.Handler.Run(context.Background(), command.Request{Flags: map[string]command.FlagValue{
		"credential-provider-id": {String: "agc-d", Changed: true},
		"user-id":                {String: "u1", Changed: true},
		"scope":                  {},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, hasScope := fake.request["Scope"]; hasScope {
		t.Error("expected no Scope when flag not set")
	}
}

// --- oauth2 acquire ---
func TestOAuth2Acquire(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{
		"AuthorizationUrl": "https://auth.example.com/...",
		"SessionUri":       "urn:ietf:params:oauth:request_uri:xxx",
		"SessionStatus":    "IN_PROGRESS",
	}}
	rt, _ := oauth2AcquireDef().Build(command.Deps{ControlPlane: fake})
	result, err := rt.Handler.Run(context.Background(), command.Request{Flags: map[string]command.FlagValue{
		"workload-identity-token": {String: "eyJ-tok", Changed: true},
		"credential-provider-id":  {String: "agc-oauth", Changed: true},
		"flow":                    {String: "AUTHORIZATION_CODE", Changed: true},
		"scopes":                  {Strings: []string{"read:user"}, Changed: true},
		"return-url":              {String: "https://cb.example.com", Changed: true},
		"custom-state":            {},
		"custom-parameters":       {String: `[{"Key":"prompt","Value":"consent"}]`, Changed: true},
		"force-authentication":    {},
		"session-uri":             {},
	}})
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "action", fake.action, "AcquireOAuth2AccessToken")
	assertEqual(t, "CredentialProviderId", fake.request["CredentialProviderId"], "agc-oauth")
	assertEqual(t, "OAuth2Flow", fake.request["OAuth2Flow"], "AUTHORIZATION_CODE")
	if got, want := fake.request["CustomParameters"], []map[string]string{{"Key": "prompt", "Value": "consent"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("CustomParameters = %#v, want %#v", got, want)
	}
	data := result.Data.(apivalue.Object)
	assertEqual(t, "SessionStatus", data["SessionStatus"], "IN_PROGRESS")
}

// --- oauth2 complete ---
func TestOAuth2Complete(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{}}
	rt, _ := oauth2CompleteDef().Build(command.Deps{ControlPlane: fake})
	_, err := rt.Handler.Run(context.Background(), command.Request{Flags: map[string]command.FlagValue{
		"session-uri": {String: "urn:ietf:xxx", Changed: true},
		"user-id":     {String: "user-1", Changed: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "action", fake.action, "CompleteOAuth2AccessTokenAuth")
	assertEqual(t, "SessionUri", fake.request["SessionUri"], "urn:ietf:xxx")
	assertEqual(t, "UserId", fake.request["UserId"], "user-1")
}

func TestCredentialObjectArrayFlags(t *testing.T) {
	for _, tc := range []struct {
		module                           command.Def
		flag, property, fieldKey, sample string
	}{
		{oauth2AcquireDef(), "custom-parameters", "CustomParameters", "Key", "prompt"},
		{secretSetDef(), "metadata", "Metadata", "Name", "k"},
		{providerCreateDef(), "provider-config", "Config", "Key", "description"},
		{providerUpdateDef(), "provider-config", "Config", "Key", "description"},
	} {
		for _, input := range []struct {
			name, value string
			want        []map[string]string
		}{
			{"unknown key", fmt.Sprintf(`[{%q:%q,"Value":"v","Extra":"x"}]`, tc.fieldKey, tc.sample), nil},
			{"null array", `null`, nil},
			{"null item", fmt.Sprintf(`[{%q:%q,"Value":"v"},null]`, tc.fieldKey, tc.sample), nil},
			{"missing both members", `[{}]`, nil},
			{"missing key", `[{"Value":"v"}]`, nil},
			{"missing value", fmt.Sprintf(`[{%q:%q}]`, tc.fieldKey, tc.sample), nil},
			{"null key", fmt.Sprintf(`[{%q:null,"Value":"v"}]`, tc.fieldKey), nil},
			{"null value", fmt.Sprintf(`[{%q:%q,"Value":null}]`, tc.fieldKey, tc.sample), nil},
			{"numeric value", fmt.Sprintf(`[{%q:%q,"Value":123}]`, tc.fieldKey, tc.sample), nil},
			{"boolean key", fmt.Sprintf(`[{%q:true,"Value":"v"}]`, tc.fieldKey), nil},
			{"object value", fmt.Sprintf(`[{%q:%q,"Value":{}}]`, tc.fieldKey, tc.sample), nil},
			{"array value", fmt.Sprintf(`[{%q:%q,"Value":[]}]`, tc.fieldKey, tc.sample), nil},
			{"stdin", "-", []map[string]string{{tc.fieldKey: tc.sample, "Value": "from stdin"}}},
			{"empty array", `[]`, []map[string]string{}},
			{"empty strings", fmt.Sprintf(`[{%q:%q,"Value":""},{%q:"","Value":"v"}]`, tc.fieldKey, tc.sample, tc.fieldKey),
				[]map[string]string{{tc.fieldKey: tc.sample, "Value": ""}, {tc.fieldKey: "", "Value": "v"}}},
		} {
			t.Run(tc.module.Spec.ID+"/"+input.name, func(t *testing.T) {
				fake := &fakeCP{}
				rt, err := tc.module.Build(command.Deps{ControlPlane: fake})
				if err != nil {
					t.Fatal(err)
				}
				_, err = rt.Handler.Run(t.Context(), command.Request{
					Args:  []string{"agc-1"},
					Stdin: strings.NewReader(fmt.Sprintf(`[{%q:%q,"Value":"from stdin"}]`, tc.fieldKey, tc.sample)),
					Flags: map[string]command.FlagValue{
						"scope":  {String: "read:user", Changed: true},
						"secret": {String: "example", Changed: true},
						tc.flag:  {String: input.value, Changed: true},
					},
				})
				if input.want != nil {
					if err != nil {
						t.Fatal(err)
					}
					if got := fake.request[tc.property]; !reflect.DeepEqual(got, input.want) {
						t.Errorf("%s = %#v, want %#v", tc.property, got, input.want)
					}
					return
				}
				failure := assertUsageError(t, err, "INVALID_JSON_FLAG")
				wantExample := fmt.Sprintf(`{"%s":"...","Value":"..."}`, tc.fieldKey)
				if failure.Details["Field"] != tc.flag || failure.Details["Stage"] != "request_parse" || !strings.Contains(failure.Hint, wantExample) {
					t.Errorf("expected flag context and an example with %s, got %+v", wantExample, failure)
				}
				if fake.action != "" {
					t.Fatalf("invalid --%s called %q", tc.flag, fake.action)
				}
			})
		}
	}
}

func TestCredentialRejectsExplicitBlankFlagsBeforeCallingAPI(t *testing.T) {
	for _, tc := range []struct {
		module command.Def
		flag   string
	}{
		{secretSetDef(), "scope"},
		{secretGetDef(), "scope"},
		{secretDeleteDef(), "scope"},
		{oauth2CompleteDef(), "session-uri"},
		{oauth2CompleteDef(), "user-id"},
	} {
		for _, input := range []struct{ name, value string }{{"empty", ""}, {"spaces", "   "}} {
			t.Run(tc.module.Spec.ID+"/"+tc.flag+"/"+input.name, func(t *testing.T) {
				fake := &fakeCP{}
				rt, err := tc.module.Build(command.Deps{ControlPlane: fake})
				if err != nil {
					t.Fatal(err)
				}
				flags := map[string]command.FlagValue{
					"scope":                   {String: "read:user", Changed: true},
					"credential-provider-id":  {String: "agc-1", Changed: true},
					"workload-identity-token": {String: "token", Changed: true},
					"user-id":                 {String: "user-1", Changed: true},
					"secret":                  {String: "example", Changed: true},
					"session-uri":             {String: "urn:example:session", Changed: true},
				}
				flags[tc.flag] = command.FlagValue{String: input.value, Changed: true}
				_, err = rt.Handler.Run(t.Context(), command.Request{Flags: flags})
				assertUsageError(t, err, "INVALID_REQUEST_INPUT")
				if !strings.Contains(err.Error(), "--"+tc.flag) || fake.action != "" {
					t.Fatalf("--%s %q returned %v and called %q", tc.flag, input.value, err, fake.action)
				}
			})
		}
	}
}

// --- helper ---
func assertUsageError(t *testing.T, err error, want string) *output.Failure {
	t.Helper()
	var cliErr *output.CLIError
	if !errors.As(err, &cliErr) || cliErr.Failure.Code != want || cliErr.ExitCode != output.ExitUsage {
		t.Fatalf("expected usage error %s, got %v", want, err)
	}
	return cliErr.Failure
}

func assertEqual(t *testing.T, field string, got, want any) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("%s = %v, want %v", field, got, want)
	}
}

func TestMalformedPairsNeverCallControlPlane(t *testing.T) {
	for _, tc := range []struct {
		def    command.Def
		flag   string
		values []string
		code   string
	}{
		{providerCreateDef(), "tags", []string{"env=prod", " env =test"}, "DUPLICATE_TAG"},
		{providerUpdateDef(), "tags", []string{"team=runtime", ""}, "INVALID_TAG"},
		{providerListDef(), "filter", []string{"type=AKSK", "bad"}, "INVALID_FILTER"},
		{secretListDef(), "filter", []string{}, "INVALID_FILTER"},
	} {
		t.Run(tc.def.Spec.ID, func(t *testing.T) {
			fake := &fakeCP{}
			rt, err := tc.def.Build(command.Deps{ControlPlane: fake})
			if err != nil {
				t.Fatal(err)
			}
			_, err = rt.Handler.Run(t.Context(), command.Request{Args: []string{"p"}, Flags: map[string]command.FlagValue{
				tc.flag: {Changed: true, Strings: tc.values},
			}})
			assertUsageError(t, err, tc.code)
			if fake.action != "" {
				t.Fatalf("called %s with malformed input", fake.action)
			}
		})
	}
}

func TestOAuth2AcquireEmptyScopesNormalizesToEmptySlice(t *testing.T) {
	fake := &fakeCP{resp: map[string]any{"SessionStatus": "SUCCEEDED"}}
	rt, err := oauth2AcquireDef().Build(command.Deps{ControlPlane: fake})
	if err != nil {
		t.Fatal(err)
	}
	_, err = rt.Handler.Run(t.Context(), command.Request{
		Flags: map[string]command.FlagValue{
			"workload-identity-token": {String: "tok", Changed: true},
			"credential-provider-id":  {String: "agc-1", Changed: true},
			"flow":                    {String: "AUTHORIZATION_CODE", Changed: true},
			"scopes":                  {Strings: []string{""}, Changed: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	scopes, ok := fake.request["Scopes"].([]string)
	if !ok || scopes == nil || len(scopes) != 0 {
		t.Fatalf("Scopes = %#v, want non-nil empty slice", fake.request["Scopes"])
	}
}
