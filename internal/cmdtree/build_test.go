package cmdtree

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type fakeControlPlane struct {
	action  string
	request map[string]any
}

func (f *fakeControlPlane) Call(_ context.Context, action string, request map[string]any) (apivalue.Object, error) {
	f.action = action
	f.request = request
	return map[string]any{"Action": action, "Request": request}, nil
}

func TestBuildExecutesGeneratedAPIModule(t *testing.T) {
	registry := command.NewRegistry()
	if err := registry.Register(apicli.NewDef(apicli.BindingFor("tool.list"))); err != nil {
		t.Fatalf("register module: %v", err)
	}
	ios, _, stdout, _ := iostreams.Test()
	cp := &fakeControlPlane{}
	root, err := Build(registry, command.Deps{IO: ios, ControlPlane: cp}, Options{RootUse: "agr"})
	if err != nil {
		t.Fatalf("Build returned error: %v", err)
	}
	root.SetArgs([]string{"tool", "list", "--limit", "7"})
	if err := root.Execute(); err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if cp.action != "DescribeSandboxToolList" {
		t.Fatalf("action = %q", cp.action)
	}
	if cp.request["Limit"] != 7 {
		t.Fatalf("Limit = %#v, want 7", cp.request["Limit"])
	}
	var rendered map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &rendered); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout.String())
	}
	if rendered["Action"] != "DescribeSandboxToolList" {
		t.Fatalf("rendered Action = %#v", rendered["Action"])
	}
}

func TestBuildCommandMissingRequiredFlag(t *testing.T) {
	def := simpleModule("probe", []string{"probe"}, nil)
	def.Spec.Flags = []command.FlagSpec{{Name: "provider-id", Type: command.FlagString, Required: true}}
	cmd, err := BuildCommand(def, command.Deps{})
	if err != nil {
		t.Fatal(err)
	}
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs([]string{})
	err = cmd.ExecuteContext(t.Context())
	var usage *output.CLIError
	if !errors.As(err, &usage) || usage.ExitCode != output.ExitUsage || usage.Failure == nil ||
		usage.Failure.Code != "MISSING_REQUIRED_FLAG" || !strings.Contains(usage.Failure.Message, "--provider-id") {
		t.Fatalf("missing flag error = %#v", err)
	}
}

func TestBuildCommandDefaultRenderPrefersTextErr(t *testing.T) {
	ios, _, stdout, _ := iostreams.Test()
	renderErr := errors.New("render failed")
	def := simpleModule("probe", []string{"probe"}, nil)
	def.Build = func(command.Deps) (command.Runtime, error) {
		return command.Runtime{Handler: command.HandlerFunc(func(context.Context, command.Request) (*command.Result, error) {
			return &command.Result{
				TextErr: func(w io.Writer) error {
					if w != ios.Out {
						t.Fatal("TextErr received the wrong writer")
					}
					return renderErr
				},
				Text: func(io.Writer) { t.Fatal("unexpected Text fallback") },
			}, nil
		})}, nil
	}
	cmd, err := BuildCommand(def, command.Deps{IO: ios, PreserveCause: true})
	if err != nil {
		t.Fatal(err)
	}
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs([]string{})
	if err := cmd.ExecuteContext(t.Context()); !errors.Is(err, renderErr) || stdout.Len() != 0 {
		t.Fatalf("renderer error = %v, stdout = %q", err, stdout)
	}
}

func TestBuildCommandScopesHandlerAndRenderer(t *testing.T) {
	def := simpleModule("probe", []string{"probe"}, nil)
	var scope *redact.SecretScope
	def.Build = func(deps command.Deps) (command.Runtime, error) {
		scope = deps.RedactScope
		return command.Runtime{
			Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
				if scope == nil || redact.Scope(ctx) != scope {
					t.Fatal("missing handler scope")
				}
				redact.Register(ctx, "handler-token")
				return &command.Result{Warnings: []string{"handler-token"}}, nil
			}),
			Renderer: command.RendererFunc(func(ctx context.Context, result *command.Result) error {
				if redact.Scope(ctx) != scope || result.Warnings[0] != "[REDACTED]" {
					t.Fatal("renderer did not receive scoped diagnostics")
				}
				redact.Register(ctx, "renderer-token")
				return output.NewCLIError(&output.Failure{Code: "AUTH_FAILED", Kind: output.KindAuthOrPermission, Message: "handler-token renderer-token"})
			}),
		}, nil
	}
	cmd, err := BuildCommand(def, command.Deps{})
	if err != nil {
		t.Fatal(err)
	}
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs([]string{})
	if err := cmd.ExecuteContext(t.Context()); err == nil || err.Error() != "[REDACTED] [REDACTED]" {
		t.Fatalf("renderer error = %v", err)
	}
	if redact.New(scope).RedactString("renderer-token") != "renderer-token" {
		t.Error("scope still live after rendering")
	}
}

func TestBuildRejectsMissingGroupMetadata(t *testing.T) {
	registry := command.NewRegistry()
	if err := registry.Register(simpleModule("x.y", []string{"x", "y"}, nil)); err != nil {
		t.Fatalf("register module: %v", err)
	}
	_, err := Build(registry, command.Deps{}, Options{RootUse: "agr"})
	if err == nil || !strings.Contains(err.Error(), "missing group metadata") {
		t.Fatalf("expected missing group metadata error, got %v", err)
	}
}

func TestBuildRejectsDuplicateSiblingAlias(t *testing.T) {
	group := command.GroupSpec{Path: []string{"x"}, Use: "x"}
	registry := command.NewRegistry()
	if err := registry.Register(simpleModule("x.one", []string{"x", "one"}, []command.GroupSpec{group})); err != nil {
		t.Fatalf("register first: %v", err)
	}
	second := simpleModule("x.two", []string{"x", "two"}, []command.GroupSpec{group})
	second.Spec.Aliases = []string{"one"}
	if err := registry.Register(second); err != nil {
		t.Fatalf("register second: %v", err)
	}
	_, err := Build(registry, command.Deps{}, Options{RootUse: "agr"})
	if err == nil || !strings.Contains(err.Error(), "duplicate command alias/name") {
		t.Fatalf("expected duplicate alias error, got %v", err)
	}
}

func TestBuildRejectsDuplicateShorthand(t *testing.T) {
	registry := command.NewRegistry()
	module := simpleModule("x", []string{"x"}, nil)
	module.Spec.Flags = []command.FlagSpec{
		{Name: "first", Shorthand: "f", Type: command.FlagString},
		{Name: "force", Shorthand: "f", Type: command.FlagBool},
	}
	if err := registry.Register(module); err != nil {
		t.Fatalf("register module: %v", err)
	}
	_, err := Build(registry, command.Deps{}, Options{RootUse: "agr"})
	if err == nil || !strings.Contains(err.Error(), "duplicate shorthand") {
		t.Fatalf("expected duplicate shorthand error, got %v", err)
	}
}

func TestBuildRejectsWorkflowGeneratedFlagConflict(t *testing.T) {
	registry := command.NewRegistry()
	module := simpleModule("x", []string{"x"}, nil)
	module.Spec.Flags = []command.FlagSpec{
		{Name: "request", Type: command.FlagString, Generated: true},
		{Name: "request", Type: command.FlagBool, Workflow: true},
	}
	if err := registry.Register(module); err != nil {
		t.Fatalf("register module: %v", err)
	}
	_, err := Build(registry, command.Deps{}, Options{RootUse: "agr"})
	if err == nil || !strings.Contains(err.Error(), "workflow flag") {
		t.Fatalf("expected workflow flag conflict error, got %v", err)
	}
}

func TestBuildRejectsMixedModuleChangedID(t *testing.T) {
	module := mixedAPIModule()
	module.Spec.ID = "instance.remove"
	err := buildSingle(module)
	if err == nil || !strings.Contains(err.Error(), "changed generated command id") {
		t.Fatalf("expected changed id error, got %v", err)
	}
}

func TestBuildRejectsMixedModuleChangedPath(t *testing.T) {
	module := mixedAPIModule()
	module.Spec.Path = []string{"instance", "remove"}
	err := buildSingle(module)
	if err == nil || !strings.Contains(err.Error(), "changed generated path") {
		t.Fatalf("expected changed path error, got %v", err)
	}
}

func TestBuildRejectsMixedModuleChangedAPIAction(t *testing.T) {
	module := mixedAPIModule()
	module.API.Action = "DeleteSandboxInstance"
	err := buildSingle(module)
	if err == nil || !strings.Contains(err.Error(), "changed generated API action") {
		t.Fatalf("expected changed API action error, got %v", err)
	}
}

func TestBuildRejectsMixedModuleMissingAPIBinding(t *testing.T) {
	module := mixedAPIModule()
	module.API = nil
	err := buildSingle(module)
	if err == nil || !strings.Contains(err.Error(), "missing generated API binding") {
		t.Fatalf("expected missing generated snapshot error, got %v", err)
	}
}

func TestBuildRejectsMixedWorkflowFlagGeneratedAliasConflict(t *testing.T) {
	module := mixedAPIModule()
	module.Spec.Flags = append(module.Spec.Flags, command.FlagSpec{
		Name:     "workflow-id",
		Aliases:  []string{"id"},
		Type:     command.FlagString,
		Workflow: true,
	})
	err := buildSingle(module)
	if err == nil || !strings.Contains(err.Error(), "workflow flag") {
		t.Fatalf("expected workflow/generated flag conflict, got %v", err)
	}
}

func TestBuildRejectsMixedWorkflowFlagGeneratedShorthandConflict(t *testing.T) {
	module := mixedAPIModule()
	module.Spec.Flags = append(module.Spec.Flags, command.FlagSpec{
		Name:      "generated-short",
		Shorthand: "x",
		Type:      command.FlagString,
		Generated: true,
	})
	module.Spec.Flags = append(module.Spec.Flags, command.FlagSpec{
		Name:      "workflow-short",
		Shorthand: "x",
		Type:      command.FlagString,
		Workflow:  true,
	})
	err := buildSingle(module)
	if err == nil || !strings.Contains(err.Error(), "workflow flag") {
		t.Fatalf("expected workflow/generated shorthand conflict, got %v", err)
	}
}

func TestBuildRejectsMixedModuleMissingOutputDataType(t *testing.T) {
	module := mixedAPIModule()
	module.Spec.Output.DataType = ""
	err := buildSingle(module)
	if err == nil || !strings.Contains(err.Error(), "must declare output data type") {
		t.Fatalf("expected output data type error, got %v", err)
	}
}

func TestBuildRejectsNonDefaultAPIModuleMissingOutputDataType(t *testing.T) {
	module := mixedAPIModule()
	module.Source = command.SourceWorkflow
	module.Spec.Output.DataType = ""
	err := buildSingle(module)
	if err == nil || !strings.Contains(err.Error(), "must declare output data type") {
		t.Fatalf("expected output data type error, got %v", err)
	}
}

func TestStringArrayBindingPreservesValues(t *testing.T) {
	spec := command.Spec{Flags: []command.FlagSpec{apicli.TagFlag("Tags")}}
	for _, tags := range [][]string{{""}, {"a=1,b=2"}, {"", "a=1"}, {"a=1", ""}, {"a\r\nb=c", "a\nb=z"}} {
		cmd := &cobra.Command{}
		if err := RegisterLeafFlags(cmd, spec); err != nil {
			t.Fatal(err)
		}
		var argv []string
		for _, tag := range tags {
			argv = append(argv, "--tags", tag)
		}
		if err := cmd.ParseFlags(argv); err != nil {
			t.Fatal(err)
		}
		cli, err := BuildRequest(cmd, spec, nil)
		if err != nil {
			t.Fatal(err)
		}
		typed, err := BuildRequestFrom(spec, nil, nil, -1, map[string]any{"tags": tags})
		if err != nil {
			t.Fatal(err)
		}
		if v := cli.Flags["tags"]; !v.Changed || !reflect.DeepEqual(v.Strings, tags) || !reflect.DeepEqual(v.Raw, tags) {
			t.Errorf("CLI tags %q: got %#v", tags, v)
		}
		if v := typed.Flags["tags"]; !v.Changed || !reflect.DeepEqual(v.Strings, tags) || !reflect.DeepEqual(v.Raw, tags) {
			t.Errorf("typed tags %q: got %#v", tags, v)
		}
	}
}

func TestBuildRequestCapturesDashPosition(t *testing.T) {
	spec := command.Spec{
		ID: "instance.exec",
		Args: []command.ArgSpec{
			{Name: "args", Repeatable: true},
		},
		Flags: []command.FlagSpec{
			{Name: "env", Type: command.FlagStringArray},
		},
	}
	var req command.Request
	cmd := &cobra.Command{
		Use:  "exec",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			var err error
			req, err = BuildRequest(cmd, spec, args)
			return err
		},
	}
	if err := registerFlags(cmd.Flags(), spec.Flags); err != nil {
		t.Fatalf("register flags: %v", err)
	}
	cmd.SetArgs([]string{"ins-1", "--env", "A=B", "--", "echo", "hello"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if req.DashPos != 1 {
		t.Fatalf("DashPos = %d, want 1", req.DashPos)
	}
	if strings.Join(req.RawArgs, " ") != "ins-1 echo hello" {
		t.Fatalf("RawArgs = %#v", req.RawArgs)
	}
}

func TestArgsValidatorIgnoresAfterDashArgs(t *testing.T) {
	spec := command.Spec{
		ID:   "instance.mobile.adb",
		Path: []string{"instance", "mobile", "adb"},
		Args: []command.ArgSpec{
			{Name: "instance-id", Required: true},
			{Name: "adb-args", Required: true, Repeatable: true, AfterDash: true},
		},
	}
	newCmd := func() *cobra.Command {
		return &cobra.Command{
			Use:           "adb",
			Args:          argsValidator(spec),
			SilenceErrors: true,
			SilenceUsage:  true,
			RunE:          func(*cobra.Command, []string) error { return nil },
		}
	}

	t.Run("forwarded args are not excess positionals", func(t *testing.T) {
		cmd := newCmd()
		cmd.SetArgs([]string{"ins-1", "--", "shell", "ls", "/sdcard"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute returned error: %v", err)
		}
	})

	t.Run("zero args enforces required positional", func(t *testing.T) {
		cmd := newCmd()
		cmd.SetArgs([]string{})
		err := cmd.Execute()
		var cliErr *output.CLIError
		if !errors.As(err, &cliErr) || cliErr.Failure.Code != "MISSING_REQUIRED_ARG" {
			t.Fatalf("error = %v, want MISSING_REQUIRED_ARG", err)
		}
		if !strings.Contains(cliErr.Failure.Message, "<instance-id>") {
			t.Errorf("message = %q", cliErr.Failure.Message)
		}
	})

	t.Run("dash-delimited edge forms reach handler for separator errors", func(t *testing.T) {
		for _, args := range [][]string{
			{"ins-1"},
			{"--", "shell", "ls"},
			{"ins-1", "extra", "--", "shell", "ls"},
		} {
			cmd := newCmd()
			cmd.SetArgs(args)
			if err := cmd.Execute(); err != nil {
				t.Fatalf("args %v returned error: %v", args, err)
			}
		}
	})

	t.Run("BuildRequest does not bind after-dash tail to optional pre-dash arg", func(t *testing.T) {
		execSpec := command.Spec{
			ID:   "instance.exec",
			Path: []string{"instance", "exec"},
			Args: []command.ArgSpec{
				{Name: "instance-id", Required: false},
				{Name: "command", Required: true, Repeatable: true, AfterDash: true},
			},
		}
		var req command.Request
		cmd := &cobra.Command{
			Use:           "exec",
			Args:          argsValidator(execSpec),
			SilenceErrors: true,
			SilenceUsage:  true,
			RunE: func(cmd *cobra.Command, args []string) error {
				var err error
				req, err = BuildRequest(cmd, execSpec, args)
				return err
			},
		}
		cmd.SetArgs([]string{"--", "echo", "hi"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute returned error: %v", err)
		}
		if got := req.ArgValues["instance-id"]; got != "" {
			t.Fatalf("ArgValues[instance-id] = %q, want empty when omitted before --", got)
		}
		if req.DashPos != 0 || strings.Join(req.Args, " ") != "echo hi" {
			t.Fatalf("DashPos=%d Args=%v, want DashPos=0 Args=[echo hi]", req.DashPos, req.Args)
		}
	})
}

func TestBuildAcceptsValidMixedModule(t *testing.T) {
	if err := buildSingle(mixedAPIModule()); err != nil {
		t.Fatalf("valid mixed module rejected: %v", err)
	}
}

func simpleModule(id string, path []string, groups []command.GroupSpec) command.Def {
	return command.Def{
		Spec:   command.Spec{ID: id, Path: path, Aliases: []string{"alias-" + id}},
		Groups: groups,
		Build: func(command.Deps) (command.Runtime, error) {
			return command.Runtime{
				Handler: command.HandlerFunc(func(context.Context, command.Request) (*command.Result, error) {
					return &command.Result{Data: map[string]any{"ok": true}}, nil
				}),
				Renderer: command.RendererFunc(func(context.Context, *command.Result) error { return nil }),
			}, nil
		},
	}
}

func mixedAPIModule() command.Def {
	api := command.APIBinding{
		Spec: command.Spec{
			ID:           "instance.delete",
			Path:         []string{"instance", "delete"},
			Use:          "delete <instance-id>",
			SupportsJSON: true,
			Args: []command.ArgSpec{
				{Name: "instance-id", Required: true},
			},
			Output: command.OutputSpec{DataType: "StopSandboxInstanceResponse"},
		},
		Groups: []command.GroupSpec{
			{Path: []string{"instance"}, Use: "instance", Short: "Manage instances"},
		},
		Action:       "StopSandboxInstance",
		RequestType:  "StopSandboxInstanceRequest",
		ResponseType: "StopSandboxInstanceResponse",
		Fields: []apicli.FieldSpec{
			{
				Name: "InstanceId",
				Inputs: []apicli.InputSpec{
					{Name: "instance-id", Positional: true},
					{Name: "id", Flag: "id", Type: command.FlagString, Shorthand: "i"},
				},
			},
		},
	}
	generatedSpec := api.CommandSpec()
	finalSpec := generatedSpec
	finalSpec.Flags = append(finalSpec.Flags, command.FlagSpec{
		Name:     "ignore-not-found",
		Type:     command.FlagBool,
		Workflow: true,
	})
	finalSpec.Output = command.OutputSpec{DataType: "DeleteData"}
	return command.Def{
		Spec:   finalSpec,
		Groups: api.Groups,
		API:    &api,
		Source: command.SourceMixedAPI,
		Build: func(command.Deps) (command.Runtime, error) {
			return command.Runtime{
				Handler: command.HandlerFunc(func(context.Context, command.Request) (*command.Result, error) {
					return &command.Result{}, nil
				}),
			}, nil
		},
	}
}

func buildSingle(module command.Def) error {
	registry := command.NewRegistry()
	if err := registry.Register(module); err != nil {
		return err
	}
	_, err := Build(registry, command.Deps{}, Options{RootUse: "agr"})
	return err
}

var _ apicli.ControlPlane = (*fakeControlPlane)(nil)

func TestBuildCommand_FlagUsageIncludesStructuredHelp(t *testing.T) {
	module := command.Def{
		Spec: command.Spec{
			ID:   "test.cmd",
			Path: []string{"test", "cmd"},
			Flags: []command.FlagSpec{
				{
					Name:     "filters",
					Type:     command.FlagString,
					Usage:    "Filter results",
					Format:   `[{"Name":"<field>","Values":["<value>"]}]`,
					Fields:   []string{"Name: filter field", "Values: accepted values for the field"},
					Values:   []string{"Status: RUNNING, STOPPED"},
					Examples: []string{`agr test cmd --filters '[{"Name":"Status","Values":["RUNNING"]}]'`},
				},
				{Name: "offset", Type: command.FlagInt, Usage: "Offset"},
			},
		},
		Groups: []command.GroupSpec{{Path: []string{"test"}, Use: "test", Short: "Test"}},
		Build: func(command.Deps) (command.Runtime, error) {
			return command.Runtime{
				Handler: command.HandlerFunc(func(context.Context, command.Request) (*command.Result, error) {
					return &command.Result{}, nil
				}),
			}, nil
		},
	}

	cmd, err := BuildCommand(module, command.Deps{})
	if err != nil {
		t.Fatalf("BuildCommand: %v", err)
	}

	f := cmd.Flags().Lookup("filters")
	if f == nil {
		t.Fatal("--filters flag not found")
	}
	for _, want := range []string{
		"Filter results",
		"Format:",
		`[{"Name":"<field>","Values":["<value>"]}]`,
		"Fields:",
		"Name: filter field",
		"Values: accepted values for the field",
		"Values:",
		"Status: RUNNING, STOPPED",
		"Examples:",
		`agr test cmd --filters '[{"Name":"Status","Values":["RUNNING"]}]'`,
	} {
		if !strings.Contains(f.Usage, want) {
			t.Fatalf("--filters usage missing %q:\n%s", want, f.Usage)
		}
	}

	f2 := cmd.Flags().Lookup("offset")
	if f2 == nil {
		t.Fatal("--offset flag not found")
	}
	if f2.Usage != "Offset" {
		t.Fatalf("--offset usage = %q, want Offset", f2.Usage)
	}
}

func TestBuildCommand_FlagUsageKeepsDefaultOnDescriptionLine(t *testing.T) {
	module := command.Def{
		Spec: command.Spec{
			ID:   "test.defaults",
			Path: []string{"test", "defaults"},
			Flags: []command.FlagSpec{
				{
					Name:    "language",
					Type:    command.FlagString,
					Usage:   "Programming language",
					Default: "python",
					Values:  []string{"python", "bash"},
				},
				{
					Name:     "offset",
					Type:     command.FlagInt,
					Usage:    "Offset",
					Default:  10,
					Examples: []string{"agr test defaults --offset 5"},
				},
				{Name: "stream", Type: command.FlagBool, Usage: "Stream output"},
			},
		},
		Build: func(command.Deps) (command.Runtime, error) {
			return command.Runtime{
				Handler: command.HandlerFunc(func(context.Context, command.Request) (*command.Result, error) {
					return &command.Result{}, nil
				}),
			}, nil
		},
	}

	cmd, err := BuildCommand(module, command.Deps{})
	if err != nil {
		t.Fatalf("BuildCommand: %v", err)
	}

	usages := cmd.UsageString()
	lines := strings.Split(usages, "\n")
	lineWith := func(marker string) string {
		for _, line := range lines {
			if strings.Contains(line, marker) {
				return line
			}
		}
		t.Fatalf("usage has no line containing %q:\n%s", marker, usages)
		return ""
	}
	for _, tc := range []struct{ flag, want string }{
		{"--language string", `(default "python")`},
		{"--offset int", "(default 10)"},
	} {
		if line := lineWith(tc.flag); !strings.Contains(line, tc.want) {
			t.Fatalf("%s line missing %q: %q", tc.flag, tc.want, line)
		}
	}
	if line := lineWith("--stream"); strings.Contains(line, "(default") {
		t.Fatalf("zero-value bool must not render a default: %q", line)
	}
	if line := lineWith("bash"); strings.Contains(line, "(default") {
		t.Fatalf("enum value line must not carry the default: %q", line)
	}
	if strings.Contains(usages, "agr test defaults --offset 5\n (default") {
		t.Fatalf("default must not follow the example block:\n%s", usages)
	}

	// The rendered default must not rewrite the flag the schema and
	// characterization tests read.
	f := cmd.Flags().Lookup("language")
	if f == nil {
		t.Fatal("--language flag not found")
	}
	if f.DefValue != "python" {
		t.Fatalf("--language DefValue = %q, want python", f.DefValue)
	}
	if strings.Contains(f.Usage, "(default") {
		t.Fatalf("--language usage must stay unmodified, got %q", f.Usage)
	}
}

func TestBuildCommand_PreservesDeclaredFlagOrderWhenRequested(t *testing.T) {
	module := command.Def{
		Spec: command.Spec{
			ID:                "test.ordered",
			Path:              []string{"test", "ordered"},
			PreserveFlagOrder: true,
			Flags: []command.FlagSpec{
				{Name: "primary", Type: command.FlagString},
				{Name: "zeta", Type: command.FlagString},
				{Name: "alpha", Type: command.FlagString},
			},
		},
		Build: func(command.Deps) (command.Runtime, error) {
			return command.Runtime{Handler: command.HandlerFunc(func(context.Context, command.Request) (*command.Result, error) {
				return &command.Result{}, nil
			})}, nil
		},
	}

	cmd, err := BuildCommand(module, command.Deps{})
	if err != nil {
		t.Fatalf("BuildCommand: %v", err)
	}
	cmd.InitDefaultHelpFlag()
	var got []string
	cmd.Flags().VisitAll(func(flag *pflag.Flag) {
		got = append(got, flag.Name)
	})
	want := []string{"primary", "zeta", "alpha", "help"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("flag order = %v, want %v", got, want)
	}
}

func TestBuildCommand_FlagUsagePreservesExistingAnnotations(t *testing.T) {
	module := command.Def{
		Spec: command.Spec{
			ID:   "test.ann",
			Path: []string{"test", "ann"},
			Flags: []command.FlagSpec{
				{
					Name:        "config",
					Type:        command.FlagString,
					Usage:       "Config file",
					Format:      "@file or -",
					Annotations: map[string][]string{"custom.key": {"custom-value"}},
				},
			},
		},
		Groups: []command.GroupSpec{{Path: []string{"test"}, Use: "test", Short: "Test"}},
		Build: func(command.Deps) (command.Runtime, error) {
			return command.Runtime{
				Handler: command.HandlerFunc(func(context.Context, command.Request) (*command.Result, error) {
					return &command.Result{}, nil
				}),
			}, nil
		},
	}

	cmd, err := BuildCommand(module, command.Deps{})
	if err != nil {
		t.Fatalf("BuildCommand: %v", err)
	}

	f := cmd.Flags().Lookup("config")
	if f == nil {
		t.Fatal("--config flag not found")
	}
	if ann, ok := f.Annotations["custom.key"]; !ok || ann[0] != "custom-value" {
		t.Fatalf("missing or wrong custom.key: %v", f.Annotations)
	}
	if !strings.Contains(f.Usage, "Format:\n  @file or -") {
		t.Fatalf("--config usage missing format:\n%s", f.Usage)
	}
}

func TestFlagAliasDocumentationAndConflicts(t *testing.T) {
	spec := command.FlagSpec{
		Name:                 "filters",
		Aliases:              []string{"filter", "legacy-filter"},
		Type:                 command.FlagString,
		HideAliases:          true,
		RejectAliasConflicts: true,
	}
	for _, tc := range []struct {
		name     string
		args     []string
		want     string
		wantErr  string
		wantHint string
	}{
		{name: "canonical", args: []string{"--filters", "a"}, want: "a"},
		{name: "alias", args: []string{"--filter", "a"}, want: "a"},
		{name: "second alias", args: []string{"--legacy-filter", "a"}, want: "a"},
		{name: "both", args: []string{"--filters", "a", "--filter", "b"}, wantErr: "cannot combine --filters with --filter"},
		{name: "both reversed", args: []string{"--filter", "b", "--filters", "a"}, wantErr: "cannot combine --filters with --filter"},
		{
			name:     "two aliases without canonical flag",
			args:     []string{"--filter", "a", "--legacy-filter", "b"},
			wantErr:  "cannot combine --filter with --legacy-filter",
			wantHint: "Use either --filter or --legacy-filter.",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
			if err := registerFlags(flags, []command.FlagSpec{spec}); err != nil {
				t.Fatalf("registerFlags: %v", err)
			}
			if alias := flags.Lookup("filter"); alias == nil || !alias.Hidden {
				t.Fatalf("alias flag = %+v, want a hidden --filter", alias)
			}
			if tc.wantErr == "" && flags.Lookup("filters") == nil {
				t.Fatal("--filters flag not found")
			}
			if err := flags.Parse(tc.args); err != nil {
				t.Fatalf("Parse: %v", err)
			}
			value, err := readFlagValue(flags, spec)
			if tc.wantErr != "" {
				var cliErr *output.CLIError
				if !errors.As(err, &cliErr) {
					t.Fatalf("error = %v, want a CLI usage error", err)
				}
				if cliErr.Failure.Code != "CONFLICTING_FLAGS" || cliErr.Failure.Kind != output.KindUsage || cliErr.ExitCode != output.ExitUsage {
					t.Fatalf("failure = %+v, exit %d", cliErr.Failure, cliErr.ExitCode)
				}
				if cliErr.Failure.Message != tc.wantErr {
					t.Fatalf("message = %q, want %q", cliErr.Failure.Message, tc.wantErr)
				}
				if tc.wantHint != "" && cliErr.Failure.Hint != tc.wantHint {
					t.Errorf("hint = %q, want %q", cliErr.Failure.Hint, tc.wantHint)
				}
				return
			}
			if err != nil {
				t.Fatalf("readFlagValue: %v", err)
			}
			if !value.Changed || value.String != tc.want {
				t.Fatalf("value = %+v, want %q", value, tc.want)
			}
		})
	}
}

func TestFlagAliasesKeepFirstSpellingWithoutConflictCheck(t *testing.T) {
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	spec := command.FlagSpec{Name: "filters", Aliases: []string{"filter"}, Type: command.FlagString}
	if err := registerFlags(flags, []command.FlagSpec{spec}); err != nil {
		t.Fatalf("registerFlags: %v", err)
	}
	if flags.Lookup("filter").Hidden {
		t.Fatal("an alias without HideAliases must stay visible")
	}
	if err := flags.Parse([]string{"--filters", "a", "--filter", "b"}); err != nil {
		t.Fatalf("Parse: %v", err)
	}
	value, err := readFlagValue(flags, spec)
	if err != nil {
		t.Fatalf("readFlagValue: %v", err)
	}
	if !value.Changed || value.String != "a" {
		t.Fatalf("value = %+v, want the canonical spelling to win", value)
	}
}

func TestArgsValidatorMissingRequiredArg(t *testing.T) {
	newCmd := func(withRequestFlag bool) *cobra.Command {
		cmd := &cobra.Command{Use: "test"}
		if withRequestFlag {
			cmd.Flags().String("request", "", "")
		}
		return cmd
	}

	t.Run("single missing required arg", func(t *testing.T) {
		spec := command.Spec{
			ID:   "instance.get",
			Path: []string{"instance", "get"},
			Args: []command.ArgSpec{{Name: "instance-id", Required: true}},
		}
		err := argsValidator(spec)(newCmd(false), nil)
		var cliErr *output.CLIError
		if !errors.As(err, &cliErr) {
			t.Fatalf("error = %v, want *output.CLIError", err)
		}
		if cliErr.Failure.Code != "MISSING_REQUIRED_ARG" || cliErr.Failure.Kind != output.KindUsage || cliErr.ExitCode != output.ExitUsage {
			t.Fatalf("failure = %+v exit=%d", cliErr.Failure, cliErr.ExitCode)
		}
		if cliErr.Failure.Message != "missing required argument <instance-id>" {
			t.Errorf("message = %q", cliErr.Failure.Message)
		}
		if cliErr.Failure.Hint != "Run 'agr instance get --help' to see the required arguments." {
			t.Errorf("hint = %q", cliErr.Failure.Hint)
		}
	})

	t.Run("multiple and partially missing required args", func(t *testing.T) {
		spec := command.Spec{
			ID:   "instance.file.upload",
			Path: []string{"instance", "file", "upload"},
			Args: []command.ArgSpec{
				{Name: "instance-id", Required: true},
				{Name: "local-path", Required: true},
				{Name: "remote-path", Required: true},
			},
		}
		validate := argsValidator(spec)

		var cliErr *output.CLIError
		if err := validate(newCmd(false), []string{"ins-1"}); !errors.As(err, &cliErr) {
			t.Fatalf("error = %v, want *output.CLIError", err)
		}
		if cliErr.Failure.Code != "MISSING_REQUIRED_ARG" || cliErr.Failure.Message != "missing required arguments <local-path>, <remote-path>" {
			t.Fatalf("failure = %+v", cliErr.Failure)
		}

		cliErr = nil
		if err := validate(newCmd(false), []string{"ins-1", "a.txt"}); !errors.As(err, &cliErr) {
			t.Fatalf("error = %v, want *output.CLIError", err)
		}
		if cliErr.Failure.Code != "MISSING_REQUIRED_ARG" || cliErr.Failure.Message != "missing required argument <remote-path>" {
			t.Fatalf("failure = %+v", cliErr.Failure)
		}
	})

	t.Run("placeholder args name falls back to count message", func(t *testing.T) {
		spec := command.Spec{
			ID:   "instance.mobile.adb",
			Path: []string{"instance", "mobile", "adb"},
			Args: []command.ArgSpec{{Name: "args", Required: true, Repeatable: true}},
		}
		err := argsValidator(spec)(newCmd(false), nil)
		var cliErr *output.CLIError
		if !errors.As(err, &cliErr) {
			t.Fatalf("error = %v, want *output.CLIError", err)
		}
		if cliErr.Failure.Code != "MISSING_REQUIRED_ARG" || cliErr.Failure.Kind != output.KindUsage || cliErr.ExitCode != output.ExitUsage {
			t.Fatalf("failure = %+v exit=%d", cliErr.Failure, cliErr.ExitCode)
		}
		if cliErr.Failure.Message != "instance.mobile.adb requires at least 1 arg(s), got 0" {
			t.Errorf("message = %q", cliErr.Failure.Message)
		}
	})

	t.Run("request flag bypasses missing required positional", func(t *testing.T) {
		spec := command.Spec{
			ID:   "instance.snapshot.delete",
			Path: []string{"instance", "snapshot", "delete"},
			Args: []command.ArgSpec{{Name: "snapshot-id", Required: true}},
		}
		cmd := newCmd(true)
		if err := cmd.Flags().Set("request", `{"SnapshotId":"snap-1"}`); err != nil {
			t.Fatalf("set --request: %v", err)
		}
		if err := argsValidator(spec)(cmd, nil); err != nil {
			t.Fatalf("argsValidator with --request = %v, want nil", err)
		}
	})

	t.Run("excess args stay non-CLIError unless repeatable", func(t *testing.T) {
		single := command.Spec{
			ID:   "instance.pause",
			Path: []string{"instance", "pause"},
			Args: []command.ArgSpec{{Name: "instance-id", Required: true}},
		}
		err := argsValidator(single)(newCmd(false), []string{"ins-1", "ins-2"})
		if err == nil {
			t.Fatal("expected excess-arg error")
		}
		var cliErr *output.CLIError
		if errors.As(err, &cliErr) {
			t.Fatalf("excess args should stay plain error for INVALID_USAGE classification, got %+v", cliErr.Failure)
		}
		if !strings.Contains(err.Error(), "accepts at most 1 arg(s), got 2") {
			t.Errorf("error = %q", err.Error())
		}

		repeatable := command.Spec{
			ID:   "instance.delete",
			Path: []string{"instance", "delete"},
			Args: []command.ArgSpec{{Name: "instance-id", Required: true, Repeatable: true}},
		}
		if err := argsValidator(repeatable)(newCmd(false), []string{"ins-1", "ins-2"}); err != nil {
			t.Fatalf("repeatable args rejected 2 ids: %v", err)
		}
	})
}

func TestBuildCommandWaitFailureSurvivesBrokenStdout(t *testing.T) {
	ios, _, _, _ := iostreams.Test()
	reader, writer := io.Pipe()
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	ios.Out = writer
	rendered := false
	def := simpleModule("probe", []string{"probe"}, nil)
	def.Build = func(d command.Deps) (command.Runtime, error) {
		return command.Runtime{
			Handler: command.HandlerFunc(func(context.Context, command.Request) (*command.Result, error) {
				return &command.Result{
					Effects: []output.Effect{{Kind: "create", Resource: "instance", Id: "ins-1"}},
				}, output.NewCLIError(&output.Failure{Code: "WAIT_TIMEOUT", Kind: output.KindTimeout})
			}),
			Renderer: command.RendererFunc(func(_ context.Context, result *command.Result) error {
				_, err := io.WriteString(d.IO.Out, result.Effects[0].Id)
				rendered = errors.Is(err, io.ErrClosedPipe)
				return err
			}),
		}, nil
	}
	cmd, err := BuildCommand(def, command.Deps{IO: ios})
	if err != nil {
		t.Fatal(err)
	}
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs([]string{})
	err = cmd.ExecuteContext(t.Context())
	var cliErr *output.CLIError
	if !rendered || !errors.As(err, &cliErr) || cliErr.Failure.Code != "WAIT_TIMEOUT" || cliErr.ExitCode != output.ExitTimeout {
		t.Fatalf("rendered=%t, error=%#v", rendered, err)
	}
}

func TestBuildCommandFailedWaitLeavesStdoutEmpty(t *testing.T) {
	ios, _, stdout, _ := iostreams.Test()
	def := simpleModule("probe", []string{"probe"}, nil)
	def.Build = func(command.Deps) (command.Runtime, error) {
		return command.Runtime{
			Handler: command.HandlerFunc(func(context.Context, command.Request) (*command.Result, error) {
				return &command.Result{
					Data:    map[string]any{"InstanceId": "ins-1", "Status": "STARTING"},
					Effects: []output.Effect{{Kind: "create", Resource: "instance", Id: "ins-1"}},
					Text:    func(w io.Writer) { _, _ = io.WriteString(w, "Instance created: ins-1\n") },
				}, output.NewCLIError(&output.Failure{Code: "WAIT_FAILED", Kind: output.KindGenericError})
			}),
		}, nil
	}
	cmd, err := BuildCommand(def, command.Deps{IO: ios})
	if err != nil {
		t.Fatal(err)
	}
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs([]string{})
	err = cmd.ExecuteContext(t.Context())
	var cliErr *output.CLIError
	if !errors.As(err, &cliErr) || cliErr.Failure.Code != "WAIT_FAILED" || cliErr.ExitCode != output.ExitGenericError || stdout.Len() != 0 {
		t.Fatalf("stdout=%q error=%#v", stdout, err)
	}
}

func TestBuildCommandFailureCannotExitSuccessfully(t *testing.T) {
	def := simpleModule("probe", []string{"probe"}, nil)
	def.Build = func(command.Deps) (command.Runtime, error) {
		return command.Runtime{Handler: command.HandlerFunc(func(context.Context, command.Request) (*command.Result, error) {
			return &command.Result{Failure: &output.Failure{Code: "INTERNAL_ERROR", Kind: output.KindSuccess}}, nil
		})}, nil
	}
	cmd, err := BuildCommand(def, command.Deps{})
	if err != nil {
		t.Fatal(err)
	}
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs([]string{})
	err = cmd.ExecuteContext(t.Context())
	var cliErr *output.CLIError
	if !errors.As(err, &cliErr) || cliErr.ExitCode != output.ExitGenericError {
		t.Fatalf("error=%#v", err)
	}
}

func TestRepeatableArgsRequireWorkflow(t *testing.T) {
	d := command.Def{
		Spec: command.Spec{ID: "test", Path: []string{"test"},
			Args:   []command.ArgSpec{{Name: "id", Repeatable: true}},
			Output: command.OutputSpec{DataType: "Result"}},
		API: &command.APIBinding{}, Source: command.SourceAPICli,
	}
	if err := validateDef(d); err == nil || !strings.Contains(err.Error(), "cannot be repeatable") {
		t.Fatalf("generated definition: %v", err)
	}
	d.Source = command.SourceMixedAPI
	if err := validateDef(d); err != nil {
		t.Fatalf("mixed definition: %v", err)
	}
}

func TestValidateDefRejectsContradictoryMetadata(t *testing.T) {
	for _, tc := range []struct {
		flag   command.FlagSpec
		api    *command.APIBinding
		output command.OutputSpec
		want   string
	}{
		{flag: command.FlagSpec{Name: "id", Hidden: true, Required: true}, want: "cannot be hidden"},
		{flag: command.FlagSpec{Name: "id", Required: true}, api: &command.APIBinding{}, want: "conflicts with --request"},
		{output: command.OutputSpec{Effects: []string{"write:tool"}}, want: "invalid effects"},
		{output: command.OutputSpec{ConditionalEffects: []string{"create: "}}, want: "invalid conditional effects"},
	} {
		d := command.Def{Spec: command.Spec{ID: "test", Path: []string{"test"}, Output: tc.output}, API: tc.api}
		if tc.flag.Name != "" {
			d.Spec.Flags = []command.FlagSpec{tc.flag}
		}
		if err := validateDef(d); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("validateDef returned %v, want %q", err, tc.want)
		}
	}
}

func TestRequiredFlagUsage(t *testing.T) {
	for _, usage := range []string{"Name", "Name (required)", "Name\n\nDetails"} {
		got := flagUsage(command.FlagSpec{Usage: usage, Required: true, Values: []string{"example"}})
		if !strings.HasPrefix(got, "Name (required)\n\n") || strings.Count(got, "(required)") != 1 {
			t.Errorf("usage %q: got %q", usage, got)
		}
	}
}
