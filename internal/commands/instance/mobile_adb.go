package instance

import (
	"context"
	"fmt"
	"io"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/mobileadb"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/tunnelstore"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// mobileADBStore is the tunnel registry reader used to resolve an instance id to its
// local adb tunnel port.
type mobileADBStore interface {
	Get(string) (tunnelstore.TunnelEntry, bool, error)
}

// mobileADBDeps contains store and adb execution hooks so tests can run without a
// real adb binary or tunnel registry.
type mobileADBDeps struct {
	NewStore        func() (mobileADBStore, error)
	RequireADB      func() (string, error)
	RunADBBuffered  func(ctx context.Context, adbPath string, args ...string) (stdout string, stderr string, exitCode int, err error)
	RunADBStreaming func(ctx context.Context, adbPath string, args []string, stdin io.Reader, stdout, stderr io.Writer) (exitCode int, err error)
}

func mobileADBDef() command.Def { return mobileADBWithRuntime(mobileADBDeps{}) }

func mobileADBWithRuntime(injected mobileADBDeps) command.Def {
	spec := command.Spec{
		ID:    "instance.mobile.adb",
		Path:  []string{"instance", "mobile", "adb"},
		Use:   "adb <instance-id> -- <adb-args...>",
		Short: "Execute adb command on mobile instance by ID",
		Long: `Execute an adb command targeting a specific mobile instance.

Use '--' to separate from adb arguments.

Examples:
  agr instance mobile adb ins-xxxx -- shell ls /sdcard
  agr instance mobile adb ins-xxxx -- install app.apk
  agr instance mobile adb ins-xxxx -- logcat`,
		Args: []command.ArgSpec{
			{Name: "instance-id", Required: true},
			{Name: "adb-args", Required: true, Repeatable: true, AfterDash: true},
		},
		Failures: []string{"NO_ACTIVE_TUNNEL", "REMOTE_COMMAND_FAILED", "MISSING_SEPARATOR"},
		Output: command.OutputSpec{
			Effects:  []string{"update:instance"},
			DataType: "MobileADBResult",
		},
		SupportsJSON: true,
		LocalOnly:    true,
	}
	return command.Def{
		Spec:   spec,
		Groups: mobileGroups(),
		Source: command.SourceWorkflow,
		Build: func(deps command.Deps) (command.Runtime, error) {
			deps = deps.WithDefaults()
			rt := defaultMobileADBDeps(injected)
			return command.Runtime{Handler: command.HandlerFunc(func(ctx context.Context, req command.Request) (*command.Result, error) {
				return runADB(ctx, req, deps, rt)
			})}, nil
		},
	}
}

func defaultMobileADBDeps(rt mobileADBDeps) mobileADBDeps {
	if rt.NewStore == nil {
		rt.NewStore = func() (mobileADBStore, error) { return tunnelstore.NewStore() }
	}
	if rt.RequireADB == nil {
		rt.RequireADB = mobileadb.Require
	}
	if rt.RunADBBuffered == nil {
		rt.RunADBBuffered = mobileadb.RunBufferedContext
	}
	if rt.RunADBStreaming == nil {
		rt.RunADBStreaming = mobileadb.RunStreamingContext
	}
	return rt
}

func runADB(ctx context.Context, req command.Request, deps command.Deps, rt mobileADBDeps) (*command.Result, error) {
	if req.DashPos != 1 || len(req.Args) <= 1 {
		return nil, output.NewError(failure.MissingSeparator,
			"usage: agr instance mobile adb <instance-id> -- <adb-args...>\nUse '--' immediately after <instance-id> to separate the adb command.",
			"Use: agr instance mobile adb <instance-id> -- <adb-args...>")
	}

	instanceID := req.Args[0]
	adbArgs := req.Args[1:]

	adbPath, err := rt.RequireADB()
	if err != nil {
		return nil, err
	}

	store, err := rt.NewStore()
	if err != nil {
		return nil, fmt.Errorf("failed to initialize tunnel store: %w", err)
	}
	entry, ok, err := store.Get(instanceID)
	if err != nil {
		return nil, fmt.Errorf("failed to read tunnel store: %w", err)
	}
	if !ok {
		return nil, noActiveTunnelError(instanceID, true)
	}

	adbAddr := fmt.Sprintf("127.0.0.1:%d", entry.Port)
	fullArgs := append([]string{"-s", adbAddr}, adbArgs...)

	result := &command.Result{}
	if deps.Globals.IsJSON {
		stdout, stderr, exitCode, err := rt.RunADBBuffered(ctx, adbPath, fullArgs...)
		if err != nil {
			return nil, err
		}
		result.Data = map[string]any{"Stdout": stdout, "Stderr": stderr, "ExitCode": exitCode}
		result.ExitCode = exitCode
	} else {
		exitCode, err := rt.RunADBStreaming(ctx, adbPath, fullArgs, req.Input(deps), deps.IO.Out, deps.IO.ErrOut)
		if err != nil {
			return nil, err
		}
		result.StreamDone = true
		result.ExitCode = exitCode
	}

	if result.ExitCode != 0 {
		result.Failure = output.RemoteCommandFailure()
	}
	return result, nil
}

func noActiveTunnelError(instanceID string, includeHint bool) error {
	message := fmt.Sprintf("no active tunnel for %s", instanceID)
	hint := "Run 'agr instance mobile connect <instance-id>' to establish a local ADB tunnel first."
	if includeHint {
		message = fmt.Sprintf("no active tunnel for %s; run 'agr instance mobile connect %s' first", instanceID, instanceID)
	}
	return output.NewError(failure.NoActiveTunnel, message, hint)
}
