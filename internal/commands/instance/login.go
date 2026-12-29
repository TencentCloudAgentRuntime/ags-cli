package instance

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apivalue"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/pty"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// Session is the interactive PTY connection opened against a sandbox instance.
//
// Connect blocks until the remote shell exits. Its first return value is the
// remote shell's exit code (0 for a clean `exit`); its second return value is
// non-nil only when the data-plane session itself fails (transport, auth,
// envd RPC) and never just because the remote shell returned non-zero.
type Session interface {
	Connect(ctx context.Context, instanceID, user, shell string) (int, error)
}

// LoginDeps contains data-plane and terminal dependencies that tests can
// replace without invoking a real PTY or access-token flow.
type LoginDeps struct {
	RequireTTY  func() error
	Interactive func() bool
	GetToken    func(ctx context.Context, instanceID string) (string, error)
	NewSession  func(accessToken, domain string) Session
}

func loginDef() command.Def { return LoginWithRuntime(LoginDeps{}) }

// LoginWithRuntime overrides process-specific services for this command.
func LoginWithRuntime(injected LoginDeps) command.Def {
	spec := command.Spec{
		ID:    "instance.login",
		Path:  []string{"instance", "login"},
		Use:   "login <instance-id>",
		Short: "Login to instance via terminal",
		Long: `Login to a sandbox instance interactively using a native PTY session.

Connects a terminal session directly in your current console.

Examples:
  agr instance login ins-xxxx
  agr instance login ins-xxxx --user root`,
		Args:     []command.ArgSpec{{Name: "instance-id", Required: true}},
		Flags:    []command.FlagSpec{{Name: "user", Usage: "User to run terminal as (default: \"user\")", Type: command.FlagString}},
		Output:   command.OutputSpec{Effects: []string{"update:instance"}},
		Failures: []string{"TTY_REQUIRED", "DATA_PLANE_SESSION_ERROR", "INSTANCE_NOT_FOUND"},
	}
	return command.Def{
		Spec:   spec,
		Groups: apicli.GroupsFor("instance"),
		Source: command.SourceWorkflow,
		Build: func(deps command.Deps) (command.Runtime, error) {
			deps = deps.WithDefaults()
			if deps.Instances == nil {
				return command.Runtime{}, fmt.Errorf("instance.login requires command.Deps.Instances")
			}
			rt := defaultLoginDeps(injected, deps)
			return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
				return runLogin(ctx, req, deps, rt)
			})}, nil
		},
	}
}

func defaultLoginDeps(rt LoginDeps, deps command.Deps) LoginDeps {
	if rt.RequireTTY == nil {
		rt.RequireTTY = func() error {
			if !deps.IO.IsStdinTTY() {
				return output.NewError(failure.TTYRequired, "this command requires a TTY", "Run the command from an interactive terminal.")
			}
			return nil
		}
	}
	if rt.Interactive == nil {
		rt.Interactive = func() bool { return !deps.Globals.NonInteractive }
	}
	if rt.GetToken == nil {
		rt.GetToken = deps.GetCachedTokenOrAcquire
	}
	if rt.NewSession == nil {
		rt.NewSession = func(accessToken, domain string) Session {
			return pty.NewSession(accessToken, domain)
		}
	}
	return rt
}

func runLogin(ctx context.Context, req command.Request, deps command.Deps, rt LoginDeps) (*command.Result, error) {
	if err := rt.RequireTTY(); err != nil {
		return nil, err
	}
	if !rt.Interactive() {
		return nil, output.NewError(failure.TTYRequired, "instance login requires interactive mode", "Run the command from an interactive terminal.")
	}

	instanceID := req.ArgValues["instance-id"]
	if instanceID == "" && len(req.Args) > 0 {
		instanceID = req.Args[0]
	}
	cfg := config.Resolve(deps.Config)
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	instance, err := deps.Instances.GetInstance(ctx, instanceID)
	if err != nil {
		return nil, err
	}
	if err := validateRunning(instanceID, instance); err != nil {
		return nil, err
	}

	var accessToken string
	if !strings.EqualFold(strings.TrimSpace(instance.String("AuthMode")), "NONE") {
		accessToken, err = rt.GetToken(ctx, instanceID)
		if err != nil {
			return nil, fmt.Errorf("failed to get access token: %w", err)
		}
	}
	session := rt.NewSession(accessToken, cfg.DataPlaneRegionDomain())
	user := resolveSandboxUser(req, cfg)
	shell := "/bin/bash"
	for {
		exitCode, err := session.Connect(ctx, instanceID, user.name, shell)
		if err == nil {
			// Preserve the remote exit status, including a nonzero exit after Ctrl-C.
			return &command.Result{StreamDone: true, ExitCode: exitCode}, nil
		}
		var streamErr *pty.StreamError
		switch {
		case ctx.Err() != nil || errors.As(err, &streamErr):
			return nil, classifySessionError(err)
		case user.retryAsRoot(ctx, err):
			user = sandboxUser{name: "root"}
		case shell == "/bin/bash" && missingBash(err):
			shell = "/bin/sh"
		default:
			return nil, classifySessionError(err)
		}
	}
}

func missingBash(err error) bool {
	msg := err.Error()
	return msg == "/bin/bash: no such file or directory" || msg == "/bin/bash: not found" ||
		strings.HasSuffix(msg, " /bin/bash: no such file or directory") ||
		strings.HasSuffix(msg, " /bin/bash: not found") ||
		strings.HasSuffix(msg, `exec: "/bin/bash": executable file not found in $PATH`)
}

func classifySessionError(err error) error {
	if err == nil {
		return nil
	}
	var classified *output.CLIError
	if errors.As(err, &classified) {
		return classified.WithCause(err)
	}
	msg := err.Error()

	var connectErr *connect.Error
	if errors.As(err, &connectErr) {
		code := strings.ToUpper(strings.ReplaceAll(connectErr.Code().String(), " ", "_"))
		return output.NewCLIError(&output.Failure{
			Code:    string(failure.DataPlaneSessionError),
			Kind:    output.KindGenericError,
			Message: "data-plane PTY session failed: " + connectErr.Error(),
			Hint:    "This error came from the envd data-plane session. Rerun with --debug and share stderr diagnostics if it persists.",
			Details: map[string]any{"ConnectCode": code},
		}).WithCause(err)
	}

	return output.NewCLIError(&output.Failure{
		Code:    string(failure.DataPlaneSessionError),
		Kind:    output.KindGenericError,
		Message: "data-plane PTY session failed: " + msg,
		Hint:    "Rerun with --debug and share stderr diagnostics if the problem persists.",
	}).WithCause(err)
}

func validateRunning(instanceID string, value any) error {
	instance, err := apivalue.Decode(value)
	if err != nil {
		return err
	}
	status := strings.ToUpper(instance.String("Status"))
	if status == "RUNNING" {
		return nil
	}
	switch status {
	case "CREATING", "STARTING":
		return fmt.Errorf("instance %s is still being created. Please wait for it to finish and try again", instanceID)
	case "STOPPED", "STOPPING":
		return fmt.Errorf("instance %s is stopped. Please start it first using 'agr instance create' or contact support", instanceID)
	case "ERROR", "FAILED":
		return fmt.Errorf("instance %s is in error state. Please contact support or create a new instance", instanceID)
	default:
		return fmt.Errorf("instance %s is not running (status: %s). Please wait for it to be ready", instanceID, instance.String("Status"))
	}
}
