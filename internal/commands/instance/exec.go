package instance

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync/atomic"

	sdkcommand "github.com/TencentCloudAgentRuntime/ags-go-sdk/tool/command"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apicli"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/observe"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/overlay"
)

func execDef() command.Def {
	spec := command.Spec{
		ID:    "instance.exec",
		Path:  []string{"instance", "exec"},
		Use:   "exec [instance-id] -- <command> [args...]",
		Short: "Execute a shell command in an instance (existing or temporary)",
		Long: `Execute a shell command in a sandbox instance.

Provide an instance id, or use --create-temp-instance to spin up a
temporary sandbox for this single execution.

Use '--' to separate flags from the remote command.

Examples:
  agr instance exec ins-xxxx -- ls -la
  agr instance exec ins-xxxx -s -- ping -c 5 localhost
  agr instance exec ins-xxxx --env FOO=bar -- echo $FOO
  # Create the tool first, then reuse its name or id here.
  agr instance exec --create-temp-instance --tool-name my-tool -- python -V
  agr instance exec --create-temp-instance --tool-id sdt-xxxx --cleanup never -- bash`,
		Args: []command.ArgSpec{
			{Name: "instance-id", Description: "Optional instance id."},
			{Name: "command", Required: true, Repeatable: true, AfterDash: true, Description: "Remote command and its arguments, forwarded after --."},
		},
		Flags: []command.FlagSpec{
			{Name: "stream", Shorthand: "s", Usage: "Stream output in real-time", Type: command.FlagBool, IncompatibleWith: []string{"output=json"}, AllowsOutput: []string{"text", "ndjson"}},
			{Name: "cwd", Usage: "Working directory", Type: command.FlagString},
			{Name: "env", Usage: "Environment variables (KEY=VALUE format)", Type: command.FlagStringArray},
			{Name: "user", Usage: "User to run commands as (default: \"user\")", Type: command.FlagString},
			{Name: "create-temp-instance", Usage: "Create a temporary sandbox instance, run, then clean up per --cleanup", Type: command.FlagBool, Workflow: true},
			{Name: "cleanup", Usage: "Cleanup policy for temporary instance: always|success|never", Type: command.FlagString, Default: "always", SchemaType: "enum", Values: []string{"always", "success", "never"}, Workflow: true},
			{Name: "tool-name", Shorthand: "t", Usage: "Tool name for temporary instance", Type: command.FlagString, Workflow: true},
			{Name: "tool-id", Usage: "Tool ID for temporary instance", Type: command.FlagString, Workflow: true},
		},
		SupportsJSON:   true,
		SupportsNDJSON: true,
		Failures:       []string{"MISSING_INSTANCE", "REMOTE_COMMAND_FAILED", "INVALID_ENV", "CONFLICTING_FLAGS", "INVALID_CLEANUP", "MISSING_REQUIRED_FLAG", "MISSING_COMMAND_SEPARATOR", "NDJSON_REQUIRES_STREAM", "STREAM_JSON_CONFLICT"},
		Output: command.OutputSpec{
			Effects:            []string{"update:instance"},
			ConditionalEffects: []string{"create:instance", "delete:instance"},
			DataType:           "ExecResult",
			Description:        "Shell command execution result.",
		},
	}
	return command.Def{
		Spec:   spec,
		Groups: apicli.GroupsFor("instance"),
		Source: command.SourceWorkflow,
		Build: func(deps command.Deps) (command.Runtime, error) {
			deps = deps.WithDefaults()
			return command.Runtime{
				Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
					return runExec(ctx, req, deps)
				}),
			}, nil
		},
	}
}

func runExec(ctx context.Context, req command.Request, deps command.Deps) (*command.Result, error) {
	opts := execOptionsFromRequest(req, deps.Config)

	if err := deps.Globals.ValidateStream(opts.Stream); err != nil {
		return nil, err
	}

	instanceArgs, remoteArgs := splitExecArgs(req.Args, req.DashPos)
	if len(remoteArgs) == 0 {
		return nil, output.NewError(failure.MissingCommandSeparator,
			"usage: agr instance exec [<instance-id>|--create-temp-instance ...] -- <command> [args...]",
			"Use '--' to separate the remote command from flags.",
		)
	}
	cmdStr := shellJoin(remoteArgs)
	envs, err := parseExecEnv(opts.Env)
	if err != nil {
		return nil, err
	}
	if err := deps.Config.Validate(); err != nil {
		return nil, err
	}
	resolved, err := resolveExecutionOverlay(ctx, deps, opts.Overlay, instanceArgs)
	if err != nil {
		return nil, err
	}
	instanceID := resolved.InstanceID

	if opts.Stream && deps.Globals.IsNDJSON {
		return runExecStreamNDJSON(ctx, deps, opts, resolved, instanceID, cmdStr, envs)
	}

	clients, err := deps.Sandbox(ctx, instanceID)
	if err != nil {
		resolved.CleanupForPreExecutionFailure()
		return executionFailure(deps, resolved, fmt.Errorf("failed to connect to instance %s: %w", instanceID, err))
	}

	var callbacks sdkcommand.OnOutputConfig
	if opts.Stream {
		callbacks = sdkcommand.OnOutputConfig{
			OnStdout: func(data []byte) { fmt.Fprint(deps.IO.Out, string(data)) },
			OnStderr: func(data []byte) { fmt.Fprint(deps.IO.ErrOut, string(data)) },
		}
	} else if deps.Observer != nil {
		report := func(data []byte) { observe.Emit(ctx, observe.ExecProgress, int64(len(data))) }
		callbacks = sdkcommand.OnOutputConfig{OnStdout: report, OnStderr: report}
	}
	result, err := opts.runCommand(ctx, clients, cmdStr, envs, callbacks)
	err = output.WithContext(err, map[string]any{"Stage": "remote_execute", "Operation": "exec", "InstanceId": instanceID})
	if err != nil {
		resolved.Cleanup(false)
		return executionFailure(deps, resolved, fmt.Errorf("failed to execute command: %w", err))
	}
	if opts.Stream {
		resolved.Cleanup(result.ExitCode == 0)
		stream := &command.Result{StreamDone: true, ExitCode: int(result.ExitCode)}
		if result.ExitCode != 0 {
			stream.Failure = output.RemoteCommandFailure()
		}
		return stream, nil
	}

	data := &output.ExecData{
		Stdout:           string(result.Stdout),
		Stderr:           string(result.Stderr),
		ExitCode:         int(result.ExitCode),
		ExecutionContext: resolved.ExecContext,
	}
	if result.Error != nil {
		data.Error = map[string]any{"Message": *result.Error}
	}

	if result.ExitCode != 0 {
		resolved.Cleanup(false)
		return &command.Result{
			Warnings: resolved.CleanupWarnings(),
			Data:     data,
			ExitCode: int(result.ExitCode),
			Failure:  output.RemoteCommandFailure(),
			Text: func(w io.Writer) {
				if len(result.Stdout) > 0 {
					fmt.Fprint(w, string(result.Stdout))
				}
				if len(result.Stderr) > 0 {
					fmt.Fprintln(deps.IO.ErrOut, "--- stderr ---")
					fmt.Fprint(deps.IO.ErrOut, string(result.Stderr))
				}
				if result.Error != nil {
					fmt.Fprintf(deps.IO.ErrOut, "--- error ---\n%s\n", *result.Error)
				}
			},
		}, nil
	}

	resolved.Cleanup(true)
	return &command.Result{
		Warnings: resolved.CleanupWarnings(),
		Data:     data,
		Text: func(w io.Writer) {
			if len(result.Stdout) > 0 {
				fmt.Fprint(w, string(result.Stdout))
			}
			if len(result.Stderr) > 0 {
				fmt.Fprintln(deps.IO.ErrOut, "--- stderr ---")
				fmt.Fprint(deps.IO.ErrOut, string(result.Stderr))
			}
		},
	}, nil
}

func runExecStreamNDJSON(ctx context.Context, deps command.Deps, opts execOptions, resolved *overlay.ResolvedOverlay, instanceID, cmdStr string, envs map[string]string) (*command.Result, error) {
	nw := output.NewNDJSONWriter(deps.IO.Out, "instance.exec")
	_ = nw.WriteStarted(map[string]any{"InstanceId": instanceID, "ExecutionContext": resolved.ExecContext})
	clients, err := deps.Sandbox(ctx, instanceID)
	if err != nil {
		cliErr := deps.Classify(err)
		resolved.CleanupForPreExecutionFailure()
		_ = nw.WriteFailed(map[string]any{"ExecutionContext": resolved.ExecContext}, cliErr.Failure)
		return &command.Result{StreamDone: true, ExitCode: cliErr.ExitCode, Failure: cliErr.Failure, Cause: err}, nil
	}
	callbacks := sdkcommand.OnOutputConfig{
		OnStdout: func(data []byte) { _ = nw.WriteStdout(string(data)) },
		OnStderr: func(data []byte) { _ = nw.WriteStderr(string(data)) },
	}
	result, err := opts.runCommand(ctx, clients, cmdStr, envs, callbacks)
	err = output.WithContext(err, map[string]any{"Stage": "remote_execute", "Operation": "exec", "InstanceId": instanceID})
	if err != nil {
		cliErr := deps.Classify(err)
		resolved.Cleanup(false)
		_ = nw.WriteFailed(map[string]any{"ExecutionContext": resolved.ExecContext}, cliErr.Failure)
		return &command.Result{StreamDone: true, ExitCode: cliErr.ExitCode, Failure: cliErr.Failure, Cause: err}, nil
	}
	if result.ExitCode != 0 {
		resolved.Cleanup(false)
		failure := output.RemoteCommandFailure()
		_ = nw.WriteFailed(
			map[string]any{"ExitCode": int(result.ExitCode), "ExecutionContext": resolved.ExecContext},
			failure,
		)
		return &command.Result{StreamDone: true, ExitCode: int(result.ExitCode), Failure: failure}, nil
	}
	resolved.Cleanup(true)
	_ = nw.WriteCompleted(map[string]any{"ExitCode": 0, "ExecutionContext": resolved.ExecContext})
	return &command.Result{StreamDone: true}, nil
}

type execOptions struct {
	Stream  bool
	Cwd     string
	Env     []string
	User    sandboxUser
	Overlay overlay.OverlayFlags
}

func execOptionsFromRequest(req command.Request, cfg *config.Config) execOptions {
	return execOptions{
		Stream: req.Flags["stream"].Bool,
		Cwd:    req.Flags["cwd"].String,
		Env:    req.Flags["env"].Strings,
		User:   resolveSandboxUser(req, cfg),
		Overlay: overlay.OverlayFlags{
			CreateTempInstance: req.Flags["create-temp-instance"].Bool,
			Cleanup:            req.Flags["cleanup"].String,
			ToolName:           req.Flags["tool-name"].String,
			ToolID:             req.Flags["tool-id"].String,
		},
	}
}

func (opts execOptions) runCommand(ctx context.Context, clients *sandbox.Clients, cmd string, envs map[string]string, callbacks sdkcommand.OnOutputConfig) (*sdkcommand.Result, error) {
	// Run can return a stream error after the remote command has produced
	// output. Replaying it then could repeat side effects.
	var sawOutput atomic.Bool
	observe := func(write func([]byte)) func([]byte) {
		return func(data []byte) {
			sawOutput.Store(true)
			if write != nil {
				write(data)
			}
		}
	}
	callbacks.OnStdout = observe(callbacks.OnStdout)
	callbacks.OnStderr = observe(callbacks.OnStderr)
	user := opts.User
	run, fallback := clients.Commands.Run, clients.RunSh
	for {
		proc := &sdkcommand.ProcessConfig{User: user.name, Envs: envs}
		if opts.Cwd != "" {
			proc.Cwd = &opts.Cwd
		}
		result, err := run(ctx, cmd, proc, &callbacks)
		if err == nil || result != nil || sawOutput.Load() || ctx.Err() != nil {
			return result, err
		}
		// Each transition consumes one fallback and preserves the other.
		switch {
		case user.retryAsRoot(ctx, err):
			user = sandboxUser{name: "root"}
		case fallback != nil && missingBash(err):
			run, fallback = fallback, nil
		default:
			return nil, err
		}
	}
}

func splitExecArgs(args []string, dashPos int) ([]string, []string) {
	if dashPos < 0 {
		return args, nil
	}
	if dashPos > len(args) {
		dashPos = len(args)
	}
	return args[:dashPos], args[dashPos:]
}

func parseExecEnv(values []string) (map[string]string, error) {
	envs := make(map[string]string)
	for _, env := range values {
		parts := strings.SplitN(env, "=", 2)
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" {
			return nil, output.NewError(failure.InvalidEnv, fmt.Sprintf("invalid environment variable format: %s (expected KEY=VALUE, key must be non-empty)", env), "Use --env KEY=VALUE.")
		}
		envs[strings.TrimSpace(parts[0])] = parts[1]
	}
	return envs, nil
}

func shellJoin(args []string) string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		if arg == "" {
			quoted[i] = "''"
			continue
		}
		quoted[i] = "'" + strings.ReplaceAll(arg, "'", `'"'"'`) + "'"
	}
	return strings.Join(quoted, " ")
}
