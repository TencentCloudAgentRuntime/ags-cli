package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/token"
	"go/types"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	js "github.com/google/jsonschema-go/jsonschema"
	"golang.org/x/tools/go/packages"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta/patch"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/cmdschema"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/invocation"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/mcpserver/adapter"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/mcpserver/fsguard"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/mcpserver/policy"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/request"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/testchannel"
)

func TestRegistryMutationPolicy(t *testing.T) {
	testchannel.Both(t, func(t *testing.T) {
		for d := range testRegistry(t).All() {
			s := cmdschema.FromDef(d)
			if effects := d.Spec.Output.ConditionalEffects; len(effects) > 0 {
				if !command.ValidateEffects(effects) {
					t.Errorf("%s: invalid conditional effects %q", s.Name, effects)
				}
				if policy.Classify(d) != policy.AlwaysDenied && !policy.ExplicitlyReviewed(s.Name) {
					t.Errorf("%s: conditional effects require explicit MCP review", s.Name)
				}
			}
			if s.ConditionalCreatesResource && (!s.Mutation || s.CreatesResource) {
				t.Errorf("%s: conditional creation requires Mutation=true and CreatesResource=false", s.Name)
			}
			if policy.Classify(d) != policy.AlwaysDenied {
				changed := d
				changed.Spec.Output.ConditionalEffects = append(slices.Clone(d.Spec.Output.ConditionalEffects), "delete:x")
				if policy.Classify(changed) != policy.AlwaysDenied {
					t.Errorf("%s: unreviewed conditional delete remains selectable", s.Name)
				}
			}
			if s.Mutation && policy.ReadOnly(d) {
				t.Errorf("%s: mutation classified as read-only", s.Name)
			}
		}
	})
}

func eachSelectable(t *testing.T, check func(*testing.T, adapter.Plan)) {
	t.Helper()
	for d := range testRegistry(t).All() {
		if policy.Classify(d) == policy.AlwaysDenied {
			continue
		}
		t.Run(d.Spec.ID, func(t *testing.T) {
			p, err := adapter.Project(d)
			if err != nil {
				t.Fatal(err)
			}
			check(t, p)
		})
	}
}

func TestAuditAllToolsProjection(t *testing.T) {
	validName := regexp.MustCompile("^agr_[a-z0-9_]+$")
	names := map[string]string{}
	testchannel.Both(t, func(t *testing.T) {
		eachSelectable(t, func(t *testing.T, p adapter.Plan) {
			name := p.Tool.Name
			if prior := names[name]; name == "agr_search" || len(name) > 64 || !validName.MatchString(name) || prior != "" && prior != p.Def.Spec.ID {
				t.Fatalf("invalid or duplicate tool %q (previously %q)", name, prior)
			}
			names[name] = p.Def.Spec.ID
			schema := p.Tool.InputSchema.(*js.Schema)
			resolved, err := schema.Resolve(nil)
			if err != nil {
				t.Fatal(err)
			}
			args := auditInput(p)
			if err := resolved.Validate(args); err != nil {
				t.Fatalf("invalid probe %v: %v", args, err)
			}
			args["unexpected"] = true
			if resolved.Validate(args) == nil {
				t.Error("additional properties accepted")
			}
			delete(args, "unexpected")
			auditProperties(t, p, maps.Clone(args))
			if policy.Delete(p.Def) {
				auditDelete(t, p, args)
			}
		})
	})
}

func TestAuditImageRegistryType(t *testing.T) {
	testchannel.Both(t, func(t *testing.T) {
		for _, id := range []string{"pre-cache-image-task.create", "pre-cache-image-task.get"} {
			t.Run(id, func(t *testing.T) {
				p := core(t, Options{Include: []string{id}})[0]
				args := map[string]any{"image": "nginx:latest", "image_registry_type": "bogus"}
				if id == "pre-cache-image-task.get" {
					args["image_digest"] = "sha256:unit"
				}
				opts := mockOptions(func(_ context.Context, action, _ string, _ []byte) ([]byte, error) {
					t.Fatalf("invalid image_registry_type reached %s", action)
					return nil, nil
				})
				if code := auditRun(t, p, args, opts); code != "INVALID_USAGE" {
					t.Fatalf("got %q, want INVALID_USAGE", code)
				}
				args["image_registry_type"] = "personal"
				reached := false
				validOpts := mockOptions(func(_ context.Context, _ string, _ string, payload []byte) ([]byte, error) {
					reached = true
					var req struct{ ImageRegistryType string }
					if err := json.Unmarshal(payload, &req); err != nil || req.ImageRegistryType != "personal" {
						t.Fatalf("unexpected request: %s", payload)
					}
					return []byte(`{"Response":{}}`), nil
				})
				if code := auditRun(t, p, args, validOpts); code != "" || !reached {
					t.Fatalf("valid selector: reached=%t code=%q", reached, code)
				}
			})
		}
	})
}

func auditInput(p adapter.Plan) map[string]any {
	s := p.Tool.InputSchema.(*js.Schema)
	args := map[string]any{}
	for _, key := range s.Required {
		prop := s.Properties[key]
		switch {
		case len(prop.Enum) > 0:
			args[key] = prop.Enum[0]
		case prop.Type == "array":
			args[key] = []any{"audit-1"}
		case prop.Type == "object":
			args[key] = map[string]any{}
		case prop.Type == "integer":
			args[key] = 1
		case prop.Type == "boolean":
			args[key] = true
		default:
			args[key] = "audit-1"
		}
	}
	switch p.Def.Spec.ID {
	case "harness.revision.diff":
		args["from"], args["to"] = "live", "draft"
	case "identity.update":
		args["name"] = "audit-1"
	case "instance.create":
		args["tool_id"] = "sdt-1"
	case "instance.file.upload":
		args["content"] = "test"
	case "instance.file.download":
		args["inline"] = true
	case "pre-cache-image-cleanup-policy.create", "pre-cache-image-cleanup-policy.update":
		args["idle_ttl"] = "1h"
	case "pre-cache-image-task.get":
		args["pre_cache_image_id"] = "pcimg-1"
	case "tool.create":
		args["tool_type"] = "code-interpreter"
		args["network_configuration"] = map[string]any{"NetworkMode": "SANDBOX"}
	case "tool.update":
		args["description"] = "audit-1"
	}
	return args
}

var propertyName = strings.NewReplacer("-", "_", ".", "_").Replace

func auditProperties(t *testing.T, p adapter.Plan, args map[string]any) {
	t.Helper()
	d := p.Def
	s := p.Tool.InputSchema.(*js.Schema)
	props := s.Properties
	reserved := []string{"confirm", "local_path", "content", "inline", "encoding", "overwrite"}
	for _, key := range []string{"request", "stream", "generate_skeleton", "yes"} {
		if props[key] != nil {
			t.Errorf("exposed %s", key)
		}
	}
	members := map[string]string{}
	for _, arg := range d.Spec.Args {
		key := propertyName(arg.Name)
		isFileLocalPath := key == "local_path" && (d.Spec.ID == "instance.file.upload" || d.Spec.ID == "instance.file.download")
		if slices.Contains(reserved, key) && !isFileLocalPath {
			t.Errorf("reserved argument %s", key)
		}
		members[cmdschema.ArgName(arg.Name)] = key
	}
	for _, f := range d.Spec.Flags {
		key := propertyName(f.Name)
		if slices.Contains(reserved, key) || f.Hidden && props[key] != nil {
			t.Errorf("reserved or exposed hidden flag %s", key)
		}
	}
	meta := cmdschema.FromDef(d)
	if r := meta.RequestSchema; r != nil {
		for name, prop := range r.Properties {
			if prop.CliFlag == nil {
				continue
			}
			key := propertyName(*prop.CliFlag)
			members[name] = key
			if len(prop.Values) > 0 && !slices.Contains([]string{"request", "yes", "stream", "generate-skeleton"}, *prop.CliFlag) {
				projected := props[key]
				if projected == nil || !slices.EqualFunc(projected.Enum, prop.Values, func(got any, want string) bool { return got == want }) {
					t.Errorf("%s: projected=%v, want enum %v", key, projected, prop.Values)
				}
			}
		}
		for _, name := range r.Required {
			if key := members[name]; props[key] == nil || !slices.Contains(s.Required, key) {
				t.Errorf("missing required API member %s", name)
			}
		}
	}
	if d.API != nil {
		for member := range apimeta.Get().Members(d.API.RequestType) {
			if member.Required && props[members[member.Name]] == nil {
				t.Errorf("unmapped required API member %s", member.Name)
			}
		}
		for _, field := range d.API.Fields {
			if field.Required && props[members[field.Name]] == nil {
				t.Errorf("unmapped required field %s", field.Name)
			}
			if field.Parser == "common.default_int" {
				for _, input := range field.Inputs {
					if prop := props[propertyName(input.Name)]; input.Positional && (prop == nil || prop.Type != "integer" || prop.MinLength != nil) {
						t.Errorf("%s must be an integer positional argument", field.Name)
					}
				}
			}
		}
	}
	// Exercise the actual decoder and BuildRequestFrom, replacing only the
	// business handler so it can observe the normalized request.
	expected := map[string]string{}
	for _, f := range meta.Flags {
		if f.Type != "json" || f.Name == "request" {
			continue
		}
		key := propertyName(f.Name)
		prop := props[key]
		if prop == nil || prop.Type != "object" && prop.Type != "array" {
			t.Fatalf("missing structured flag %s", key)
		}
		var value any = map[string]any{"probe": "value"}
		if prop.Type == "array" {
			value = []any{value}
		}
		args[key] = value
		raw, _ := json.Marshal(value)
		expected[f.Name] = string(raw)
	}
	if len(expected) == 0 {
		return
	}
	var req command.Request
	p.Def.Build = func(command.Deps) (command.Runtime, error) {
		return command.Runtime{Handler: command.HandlerFunc(func(_ context.Context, r command.Request) (*command.Result, error) {
			req = r
			return &command.Result{}, nil
		})}, nil
	}
	if policy.Delete(d) {
		args["confirm"] = true
	}
	if code := auditRun(t, p, args, invocation.Options{Config: &config.Config{}, WatchSignals: context.WithCancel}); code != "" {
		t.Fatal(code)
	}
	for flag, want := range expected {
		if got := req.Flags[flag]; !got.Changed || got.String != want {
			t.Errorf("--%s: got %+v want %s", flag, got, want)
		}
	}
}

func auditRun(t *testing.T, p adapter.Plan, args map[string]any, opts invocation.Options) string {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	env, err := p.Run(t.Context(), raw, opts, &fsguard.Guard{})
	// Check both result channels, even when validation or execution failed.
	data, marshalErr := json.Marshal(env)
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	if bytes.Contains(data, []byte(inlineMarker)) {
		t.Errorf("%s leaked file content in the envelope", p.Def.Spec.ID)
	}
	if err != nil && strings.Contains(err.Error(), inlineMarker) {
		t.Errorf("%s leaked file content in the error", p.Def.Spec.ID)
	}
	if err != nil {
		return output.ClassifyError(err).Failure.Code
	}
	if env.Failure != nil {
		return env.Failure.Code
	}
	return ""
}

func auditDelete(t *testing.T, p adapter.Plan, args map[string]any) {
	t.Helper()
	props := p.Tool.InputSchema.(*js.Schema).Properties
	if props["confirm"] == nil || props["confirm"].Type != "boolean" {
		t.Fatal("missing confirm")
	}
	opts := mockOptions(func(_ context.Context, action, _ string, _ []byte) ([]byte, error) {
		// Harness preview reads the deployment to describe the deletion plan.
		if p.Def.Spec.ID == "harness.delete" && args["dry_run"] == true && action == "DescribeHarness" {
			return []byte(`{"Response":{"Harness":{"HarnessId":"audit-1"}}}`), nil
		}
		t.Errorf("unexpected cloud call %s", action)
		return nil, errors.New("unexpected request")
	})
	if code := auditRun(t, p, args, opts); code != "CONFIRMATION_REQUIRED" {
		t.Errorf("unconfirmed delete: %s", code)
	}
	supports := slices.ContainsFunc(p.Def.Spec.Flags, func(f command.FlagSpec) bool { return f.Name == "dry-run" && !f.Hidden && f.Type == command.FlagBool })
	if supports != (props["dry_run"] != nil) {
		t.Fatal("incorrect dry_run support")
	}
	args["dry_run"] = true
	if code := auditRun(t, p, args, opts); supports && code != "" || !supports && code != "INVALID_USAGE" {
		t.Errorf("dry_run: %s", code)
	}
	if supports {
		args["dry_run"] = false
		if code := auditRun(t, p, args, opts); code != "CONFIRMATION_REQUIRED" {
			t.Errorf("dry_run false: %s", code)
		}
	}
	// Non-interactive workflow handlers may require explicit consent too.
	delete(args, "dry_run")
	args["confirm"] = true
	var sent bool
	opts = mockOptions(func(_ context.Context, action, _ string, _ []byte) ([]byte, error) {
		if action == "DescribeHarness" {
			return []byte(`{"Response":{"Harness":{"HarnessId":"audit-1"}}}`), nil
		}
		sent = true
		return []byte(`{"Response":{}}`), nil
	})
	if code := auditRun(t, p, args, opts); !sent || code == "CONFIRMATION_REQUIRED" {
		t.Errorf("confirmed delete did not reach cloud: %s", code)
	}
}

const inlineMarker = "AGR_MCP_SENTINEL_SECRET_9F3A"

func auditInline(t *testing.T, p adapter.Plan, path string) {
	t.Helper()
	base := auditInput(p)
	if policy.Delete(p.Def) {
		base["confirm"] = true
	}
	var reached bool
	opts := mockOptions(func(context.Context, string, string, []byte) ([]byte, error) {
		reached = true
		return nil, errors.New("mock transport")
	})
	if code := auditRun(t, p, base, opts); !reached {
		t.Fatalf("baseline %v did not reach mock transport: %s", base, code)
	}
	for key, prop := range p.Tool.InputSchema.(*js.Schema).Properties {
		structured := prop.Type == "array" || prop.Type == "object"
		if !structured && prop.Type != "string" {
			continue
		}
		for _, probe := range []string{"@" + path, "-"} {
			args := maps.Clone(base)
			// Replace mutually exclusive selectors with a complete alternate input.
			switch p.Def.Spec.ID {
			case "instance.file.download", "instance.file.upload":
				if key == "local_path" {
					delete(args, "inline")
					delete(args, "content")
				}
			case "instance.create":
				if key == "tool_name" || key == "snapshot_id" || key == "source_instance_id" {
					delete(args, "tool_id")
				}
			case "pre-cache-image-task.get":
				if key == "image" || key == "image_digest" || key == "image_registry_type" {
					delete(args, "pre_cache_image_id")
					args["image"], args["image_digest"], args["image_registry_type"] = "nginx:latest", "sha256:unit", "personal"
				}
			}
			args[key] = probe
			opts := mockOptions(func(_ context.Context, action, _ string, payload []byte) ([]byte, error) {
				if bytes.Contains(payload, []byte(inlineMarker)) {
					t.Errorf("%s leaked file content to %s", key, action)
				}
				return nil, errors.New("mock transport")
			})
			if structured {
				reject := mockOptions(func(_ context.Context, action, _ string, _ []byte) ([]byte, error) {
					t.Errorf("%s reached %s with unstructured input", key, action)
					return nil, errors.New("unexpected request")
				})
				if code := auditRun(t, p, args, reject); code != "INVALID_USAGE" {
					t.Errorf("%s accepted scalar probe: %s", key, code)
				}
				if prop.Items == nil || prop.Items.Type != "string" {
					continue
				}
				args[key] = []any{probe}
			}
			auditRun(t, p, args, opts)
		}
	}
}

func TestAuditRuntimeInlineAndDeps(t *testing.T) {
	testchannel.Both(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "sentinel.json")
		if err := os.WriteFile(path, []byte(`{"Name":"`+inlineMarker+`"}`), 0600); err != nil {
			t.Fatal(err)
		}
		eachSelectable(t, func(t *testing.T, p adapter.Plan) {
			auditInline(t, p, path)
		})
		checkRejected := func(t *testing.T, opts invocation.Options) {
			t.Helper()
			def := command.Def{Build: func(command.Deps) (command.Runtime, error) {
				return command.Runtime{Handler: command.HandlerFunc(func(context.Context, command.Request) (*command.Result, error) {
					t.Fatal("unsafe inline invocation reached handler")
					return nil, nil
				})}, nil
			}}
			_, err := invocation.Execute(t.Context(), def, opts, func() (command.Request, error) { return command.Request{}, nil })
			if err == nil {
				t.Fatal("expected dependency rejection")
			}
		}
		t.Run("direct-nil-config", func(t *testing.T) {
			id, source := config.Get().Auth.SecretID, config.GetSource("secret_id")
			t.Cleanup(func() {
				config.SetSecretID(id)
				config.SetSource("secret_id", source)
			})
			const processID = "mock-process-id"
			config.SetSecretID(processID)
			opts := invocation.Options{InputSource: request.InlineOnly, Config: nil, WatchSignals: context.WithCancel}
			checkRejected(t, opts)
			deps, release := invocation.NewDeps(t.Context(), "", opts)
			defer release()
			if deps.Config != nil || deps.Redactor().RedactString(processID) != processID {
				t.Fatal("inline dependencies inherited process configuration")
			}
		})
		for name, override := range map[string]func(*command.Deps){
			"config":  func(d *command.Deps) { d.Config = nil },
			"io":      func(d *command.Deps) { d.IO = nil },
			"signals": func(d *command.Deps) { d.WatchSignals = nil },
			"stdin":   func(d *command.Deps) { d.Stdin = strings.NewReader("") },
			"io-in":   func(d *command.Deps) { d.IO.In = strings.NewReader("") },
		} {
			t.Run(name, func(t *testing.T) {
				opts := invocation.Options{Config: &config.Config{}, InputSource: request.InlineOnly, WatchSignals: context.WithCancel, Override: override}
				checkRejected(t, opts)
			})
		}
	})
}

var riskName = regexp.MustCompile(`(?i)secret|token|credential|role[-_]?arn|vnc|(?:download|upload)[-_]?url|approve|reject|api[-_]?key|password|private[-_]?key|from[-_]?stdin|header|authorization|cookie|(?:pre)?signed[-_]?url|access[-_]?key|passphrase|cert|ssh|source[-_]?config`)

// Review individual signals, including the declaring object for API fields.
// A command's exposure tier never authorizes new fields.
var reviewedRiskSignals = map[string][]string{
	// Key management lists only masked keys and metadata.
	"apikey.delete": {"id.apikey"},
	"apikey.list":   {"id.apikey", "DescribeAPIKeyListResponse.APIKeySet"},

	// Affinity uses a header name, not the header value.
	"deployment.create": {"AffinityConfiguration.HeaderName"},
	"deployment.get":    {"AffinityConfiguration.HeaderName"},
	"deployment.list":   {"AffinityConfiguration.HeaderName"},
	"deployment.update": {"AffinityConfiguration.HeaderName"},

	// Provider sources reference credentials and TokenHub keys by ID.
	"model-provider.get":           {"OpenAICompatibleSource.Credential", "CredentialReference.CredentialProviderId", "ModelProviderSource.TokenHub", "TokenHubSource.ApiKeyId"},
	"model-provider.list":          {"OpenAICompatibleSource.Credential", "CredentialReference.CredentialProviderId", "ModelProviderSource.TokenHub", "TokenHubSource.ApiKeyId"},
	"model-provider.revision.get":  {"OpenAICompatibleSource.Credential", "CredentialReference.CredentialProviderId", "ModelProviderSource.TokenHub", "TokenHubSource.ApiKeyId"},
	"model-provider.revision.list": {"OpenAICompatibleSource.Credential", "CredentialReference.CredentialProviderId", "ModelProviderSource.TokenHub", "TokenHubSource.ApiKeyId"},

	// Registry credential IDs and storage role ARNs identify existing resources.
	"pre-cache-image-task.create": {"ImageRegistryConfig.CredentialId"},
	"tool.create":                 {"flag.RoleArn", "CreateSandboxToolRequest.RoleArn"},
	"tool.fork":                   {"flag.RoleArn", "CreateSandboxToolRequest.RoleArn"},
	"tool.list":                   {"SandboxTool.RoleArn"},
	"volume.create":               {"flag.StorageRoleArn", "CreateVolumeRequest.StorageRoleArn", "Volume.StorageRoleArn"},
	"volume.list":                 {"Volume.StorageRoleArn"},
	"volume-template.create":      {"flag.StorageRoleArn", "CreateVolumeTemplateRequest.StorageRoleArn", "VolumeTemplate.StorageRoleArn"},
	"volume-template.list":        {"VolumeTemplate.StorageRoleArn"},
}

func auditRisk(t *testing.T, spec *apimeta.Spec, d command.Def, observed map[string]map[string]bool) {
	id := d.Spec.ID
	selectable := policy.Classify(d) != policy.AlwaysDenied
	check := func(prefix, name string) {
		// Idempotency and pagination tokens, output limits and auth mode
		// are metadata. Match the full normalized name, never a substring.
		switch name {
		case "ClientToken", "NextToken", "MaxOutputTokens", "AuthMode":
			return
		}
		if !selectable || !riskName.MatchString(name) {
			return
		}
		signal := prefix + name
		if observed[id] == nil {
			observed[id] = make(map[string]bool)
		}
		observed[id][signal] = true
		if !slices.Contains(reviewedRiskSignals[id], signal) {
			t.Errorf("%s: review risk %s", id, signal)
		}
	}
	for part := range strings.SplitSeq(id, ".") {
		check("id.", part)
	}
	for _, a := range d.Spec.Args {
		check("arg.", cmdschema.ArgName(a.Name))
	}
	for _, f := range d.Spec.Flags {
		check("flag.", cmdschema.ArgName(f.Name))
	}
	action, ok := apimeta.ActionForCommand(d.Spec.ID)
	if d.API != nil {
		action = d.API.Action
	} else if !ok {
		if selectable && !policy.ExplicitlyReviewed(id) {
			t.Errorf("%s: selectable command without an API schema requires explicit review", d.Spec.ID)
		}
		return
	}
	binding, ok := spec.Actions[action]
	if !ok {
		t.Fatalf("%s: missing action %s", d.Spec.ID, action)
	}
	if d.API != nil && (binding.Input != d.API.RequestType || binding.Output != d.API.ResponseType) {
		t.Errorf("%s: inconsistent API binding for %s", d.Spec.ID, action)
	}
	seen := map[string]bool{}
	var visit func(string)
	visit = func(name string) {
		if seen[name] {
			return
		}
		seen[name] = true
		obj := spec.Objects[name]
		if obj == nil {
			t.Errorf("%s: missing API object %q", d.Spec.ID, name)
			return
		}
		for _, m := range obj.Members {
			check(name+".", m.Name)
			if spec.Objects[m.Member] != nil || m.Type == "object" {
				visit(m.Member)
			}
		}
	}
	visit(binding.Input)
	visit(binding.Output)
}

func TestAuditPolicyAndRisk(t *testing.T) {
	seen := map[string]bool{}
	observed := map[string]map[string]bool{}
	channels := 0
	testchannel.Both(t, func(t *testing.T) {
		channels++
		dir := filepath.Join("..", "..", "api", "ags", "v20250920")
		var spec *apimeta.Spec
		var err error
		if apimeta.ActiveChannel() == apimeta.Preview {
			spec, err = patch.LoadEffectiveSpec(dir)
		} else {
			spec, err = apimeta.LoadSpec(filepath.Join(dir, "api.json"))
		}
		if err != nil {
			t.Fatal(err)
		}
		for d := range testRegistry(t).All() {
			id := d.Spec.ID
			seen[id] = true
			auditRisk(t, spec, d, observed)
			// Missing effects deny implicit selection, but must still fail this audit.
			if d.Source == command.SourceBuiltin || d.Spec.Hidden || !d.Spec.SupportsJSON || d.Spec.LocalOnly {
				continue
			}
			if policy.ExplicitlyReviewed(id) && policy.Classify(d) == policy.AlwaysDenied {
				continue
			}
			effects := d.Spec.Output.Effects
			emptyAllowed := len(effects) == 0 && policy.Classify(d) == policy.AllowedDefault && id == "instance.file.download"
			if !emptyAllowed && !command.ValidateEffects(effects) {
				t.Errorf("%s: invalid effects %q", id, effects)
			}
			if strings.HasSuffix(id, ".delete") && !slices.ContainsFunc(effects, func(e string) bool { return strings.HasPrefix(e, "delete:") }) {
				t.Errorf("%s missing delete effect", id)
			}
		}
	})
	// A channel-specific -run filter omits part of the registry union.
	if channels < 2 {
		return
	}
	for id, signals := range reviewedRiskSignals {
		if len(signals) == 0 {
			t.Errorf("empty risk review for %s", id)
		}
		for _, signal := range signals {
			if !observed[id][signal] {
				t.Errorf("stale risk exception %s: %s", id, signal)
			}
			delete(observed[id], signal)
		}
	}
	for _, id := range policy.ExplicitIDs() {
		if !seen[id] {
			t.Errorf("stale policy ID %s", id)
		}
	}
}

const internalPath = "github.com/TencentCloudAgentRuntime/ags-cli/internal/"

// Count distinct references across both builds, including function values
// and closures. Command-owned subprocess and signal calls belong exclusively
// to the denied workflows named below.
var boundaryAllowlist = map[string]int{
	"apicli/parsers.readJSONFlagValue -> os.ReadFile":                                    1,
	"command.Deps.WithDefaults -> config.Snapshot":                                       1, // CLI fallback, gated by NewDeps for inline requests
	"commands/deployment.waitForSignal -> os/signal.NotifyContext":                       1, // deployment.proxy
	"commands/harness.acpDef -> os/signal.NotifyContext":                                 1, // harness.acp
	"commands/harness.runtimeOf -> os/signal.NotifyContext":                              1, // harness.proxy
	"commands/harness.watchSignals -> os/signal.NotifyContext":                           1, // harness.prompt
	"commands/harness.webDef -> utils.OpenBrowser":                                       1, // harness.web
	"commands/instance.NewTunnelCommand -> os/exec.Command":                              1, // instance.mobile.connect
	"commands/instance.OpenTunnelLog -> os.MkdirAll":                                     1,
	"commands/instance.OpenTunnelLog -> os.OpenFile":                                     1,
	"commands/instance.defaultMobileADBDeps -> dataplane/mobileadb.Require":              1,
	"commands/instance.defaultMobileADBDeps -> dataplane/mobileadb.RunBufferedContext":   1,
	"commands/instance.defaultMobileADBDeps -> dataplane/mobileadb.RunStreamingContext":  1,
	"commands/instance.defaultMobileADBDeps -> dataplane/tunnelstore.NewStore":           1,
	"commands/instance.defaultMobileConnectDeps -> dataplane/mobileadb.ConnectWithRetry": 1,
	"commands/instance.defaultMobileConnectDeps -> dataplane/mobileadb.Require":          1,
	"commands/instance.defaultMobileConnectDeps -> dataplane/tunnelstore.NewStore":       1,
	"commands/instance.defaultMobileStoreDeps -> dataplane/mobileadb.Require":            1,
	"commands/instance.defaultMobileStoreDeps -> dataplane/tunnelstore.NewStore":         1,
	"commands/instance.makeStateChangeHandler -> dataplane/tunnelstore.NewStore":         1, // hidden mobile tunnel
	"commands/instance.resolveCodeInput -> os.ReadFile":                                  1,
	"commands/instance.runMobileADB -> dataplane/mobileadb.Run":                          1,
	"commands/instance.uploadReader -> os.Open":                                          1,
	"commands/instance.uploadReader -> os.Stat":                                          1,
	"commands/instance.waitForSignal -> os/signal.NotifyContext":                         1, // instance.mobile.connect
	"commands/instance.writeDownloadResult -> os.Create":                                 1,
	"commands/internal/harnesscli.TextFlag -> os.ReadFile":                               1,
	"dataplane/mobileadb.ConnectWithRetry -> os/exec.Command":                            1,
	"dataplane/mobileadb.Require -> os.Lstat":                                            1,
	"dataplane/mobileadb.Run -> os/exec.Command":                                         1,
	"dataplane/mobileadb.RunBuffered -> dataplane/mobileadb.RunBufferedContext":          1,
	"dataplane/mobileadb.RunBufferedContext -> dataplane/mobileadb.RunStreamingContext":  1,
	"dataplane/mobileadb.RunStreaming -> dataplane/mobileadb.RunStreamingContext":        1,
	"dataplane/mobileadb.RunStreamingContext -> os/exec.CommandContext":                  1,
	"dataplane/pty.*Session.Connect -> os.Stdin":                                         3,
	"dataplane/pty.*Session.Connect -> os.Stdout":                                        1,
	"dataplane/pty.startResizeWatcher -> os/signal.Notify":                               1,
	"dataplane/pty.termSize -> os.Stdout":                                                1,
	"dataplane/token.*Cache.loadLocked -> os.Lstat":                                      1,
	"dataplane/token.*Cache.loadLocked -> os.ReadFile":                                   1,
	"dataplane/token.*Cache.loadLocked -> os.Rename":                                     1,
	"dataplane/token.*Cache.readUnlocked -> os.Lstat":                                    1,
	"dataplane/token.*Cache.readUnlocked -> os.ReadFile":                                 1,
	"dataplane/token.*Cache.saveLocked -> os.CreateTemp":                                 1,
	"dataplane/token.*Cache.saveLocked -> os.Lstat":                                      1,
	"dataplane/token.*Cache.saveLocked -> os.Remove":                                     4,
	"dataplane/token.*Cache.saveLocked -> os.Rename":                                     1,
	"dataplane/token.NewCache -> os.MkdirAll":                                            1,
	"dataplane/tunnelstore.*Store.loadLocked -> os.Lstat":                                1,
	"dataplane/tunnelstore.*Store.loadLocked -> os.ReadFile":                             1,
	"dataplane/tunnelstore.*Store.loadLocked -> os.Rename":                               1,
	"dataplane/tunnelstore.*Store.saveLocked -> os.CreateTemp":                           1,
	"dataplane/tunnelstore.*Store.saveLocked -> os.Lstat":                                1,
	"dataplane/tunnelstore.*Store.saveLocked -> os.Remove":                               4,
	"dataplane/tunnelstore.*Store.saveLocked -> os.Rename":                               1,
	"dataplane/tunnelstore.NewStore -> os.MkdirAll":                                      1,
	"dataplane/tunnelstore.isOurTunnelProcess -> os.Readlink":                            1,
	"dataplane/tunnelstore.isOurTunnelProcess -> os/exec.Command":                        1,
	"dataplane/webshell.*manager.UploadTTYD -> os.Open":                                  1,
	"dataplane/webshell.validateTTYDBinary -> os.Open":                                   1,
	"dataplane/webshell.validateTTYDBinary -> os.Stat":                                   1,
	"invocation.BuildEnvelope -> config.GetBackend":                                      1, // constant cloud backend
	"iostreams.System -> os.Stderr":                                                      2,
	"iostreams.System -> os.Stdin":                                                       2,
	"iostreams.System -> os.Stdout":                                                      2,
	"output.RenderEnvelopeToStdout -> os.Stdout":                                         1, // CLI renderer
	"request.InputSource.ParseJSONFlagValue -> request.ParseJSONFlagValue":               1,
	"request.InputSource.ReadFlagFrom -> request.ReadFlagFrom":                           1,
	"request.MergePositional -> request.ReadFlagFrom":                                    1,
	"request.ParseFlag -> request.ReadFlagFrom":                                          1,
	"request.readFlagFrom -> os.ReadFile":                                                1,
	"utils.OpenBrowser -> os/exec.Command":                                               1,
}

func TestAuditStaticBoundaries(t *testing.T) {
	other := "windows"
	if runtime.GOOS == "windows" {
		other = "linux"
	}
	sites := map[token.Position]string{}
	covered := map[string]bool{}
	var ignored []string
	for _, target := range []string{runtime.GOOS, other} {
		cfg := &packages.Config{Dir: "../..", Mode: packages.LoadAllSyntax, Env: append(os.Environ(), "GOWORK=off")}
		if target != runtime.GOOS {
			cfg.Env = append(cfg.Env, "GOOS="+target, "GOARCH=amd64", "CGO_ENABLED=0")
		}
		pkgs, err := packages.Load(cfg,
			"./internal/commands/...", "./internal/apicli/...", "./internal/request", "./internal/cmdtree", "./internal/utils", "./internal/dataplane/...",
			"./internal/controlplane/...", "./internal/cloudapi/...", "./internal/client/...", "./internal/invocation/...",
			"./internal/command/...", "./internal/overlay/...", "./internal/pagination/...", "./internal/progress/...",
			"./internal/output/...", "./internal/iostreams/...", "./internal/mcpserver/adapter/...",
		)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range pkgs {
			if p.IllTyped || len(p.Errors) > 0 {
				t.Fatalf("%s: %v", p.PkgPath, p.Errors)
			}
			ignored = append(ignored, p.IgnoredFiles...)
			for _, file := range p.GoFiles {
				covered[file] = true
			}
			for _, file := range p.Syntax {
				for _, decl := range file.Decls {
					auditDecl(p, decl, sites)
				}
			}
		}
	}
	for _, file := range ignored {
		if !covered[file] && strings.HasSuffix(file, ".go") && !strings.HasSuffix(file, "_test.go") {
			t.Errorf("unaudited build-constrained file %s", file)
		}
	}
	counts := map[string]int{}
	for _, pair := range sites {
		counts[pair]++
	}
	for pair, n := range counts {
		if n > boundaryAllowlist[pair] {
			t.Errorf("unreviewed reference %s: %d, allowed %d", pair, n, boundaryAllowlist[pair])
		}
	}
	for pair, n := range boundaryAllowlist {
		if counts[pair] < n {
			t.Errorf("stale exception %s: %d, found %d", pair, n, counts[pair])
		}
	}
	testchannel.Both(t, func(t *testing.T) {
		reg := testRegistry(t)
		for _, id := range []string{
			"instance.mobile.connect", "instance.mobile.adb", "instance.mobile.disconnect", "instance.mobile.list", "instance.mobile.tunnel",
			"deployment.proxy", "harness.acp", "harness.proxy", "harness.prompt", "harness.web", "instance.login", "instance.proxy",
		} {
			if d, ok := reg.Lookup(id); ok && policy.Classify(d) != policy.AlwaysDenied {
				t.Errorf("%s owns process or signal calls", id)
			}
		}
	})
}

func auditDecl(p *packages.Package, decl ast.Decl, sites map[token.Position]string) {
	scan := func(name string, node ast.Node) {
		caller := strings.TrimPrefix(p.PkgPath, internalPath) + "." + name
		ast.Inspect(node, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok {
				return true
			}
			obj := p.TypesInfo.Uses[id]
			// Only package-scope objects, including dot imports. Method selections
			// such as deps.Config.Validate have no package-scope declaration.
			if obj == nil || obj.Pkg() == nil || obj.Parent() != obj.Pkg().Scope() {
				return true
			}
			if boundaryReference(obj) {
				symbol := strings.TrimPrefix(obj.Pkg().Path(), internalPath) + "." + obj.Name()
				sites[p.Fset.PositionFor(id.Pos(), false)] = caller + " -> " + symbol
			}
			return true
		})
	}
	switch d := decl.(type) {
	case *ast.FuncDecl:
		name := d.Name.Name
		if d.Recv != nil {
			recv := p.TypesInfo.Defs[d.Name].(*types.Func).Signature().Recv()
			name = types.TypeString(recv.Type(), func(*types.Package) string { return "" }) + "." + name
		}
		scan(name, d)
	case *ast.GenDecl:
		for _, spec := range d.Specs {
			if v, ok := spec.(*ast.ValueSpec); ok {
				scan(v.Names[0].Name, v)
			}
		}
	}
}

// The caller has already checked package scope. Count wrapper references
// too, including when a function is passed to a runtime as a callback.
func boundaryReference(obj types.Object) bool {
	if obj.Pkg().Path() == internalPath+"config" {
		switch obj.(type) {
		case *types.Func, *types.Var:
			return obj.Name() != "Resolve"
		}
		return false
	}
	switch obj.Pkg().Path() + "." + obj.Name() {
	case "os.Open", "os.OpenFile", "os.Create", "os.CreateTemp", "os.ReadFile", "os.WriteFile", "os.Stat", "os.Lstat", "os.Mkdir", "os.MkdirAll", "os.Remove", "os.RemoveAll", "os.Rename",
		"os.OpenRoot", "os.DirFS", "os.ReadDir", "os.Readlink", "os.MkdirTemp", "os.Symlink", "os.Link", "os.StartProcess", "os.Exit", "os.Setenv",
		"path/filepath.Walk", "path/filepath.WalkDir", "os/exec.Command", "os/exec.CommandContext", "os.Stdin", "os.Stdout", "os.Stderr", "os/signal.Notify", "os/signal.NotifyContext",
		internalPath + "iostreams.System", internalPath + "utils.OpenBrowser", internalPath + "dataplane/tunnelstore.NewStore",
		internalPath + "request.ReadFlagFrom", internalPath + "request.ParseFlag", internalPath + "request.ParseJSONFlagValue", internalPath + "request.MergePositional",
		internalPath + "dataplane/mobileadb.ConnectWithRetry", internalPath + "dataplane/mobileadb.Require", internalPath + "dataplane/mobileadb.Run",
		internalPath + "dataplane/mobileadb.RunStreaming", internalPath + "dataplane/mobileadb.RunStreamingContext",
		internalPath + "dataplane/mobileadb.RunBuffered", internalPath + "dataplane/mobileadb.RunBufferedContext":
		return true
	}
	return false
}
