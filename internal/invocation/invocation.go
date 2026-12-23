// Package invocation runs registry commands without a terminal or flag parser.
package invocation

import (
	"context"
	"fmt"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/client"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/controlplane"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/overlay"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/progress"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

type Options struct {
	Config  *config.Config
	Globals command.Globals
	IO      *iostreams.IOStreams
	// Run and Execute borrow an explicitly supplied scope and close their own.
	RedactScope  *redact.SecretScope
	UseDiskCache bool
	WatchSignals func(context.Context) (context.Context, context.CancelFunc)
	// Override replaces selected services after the defaults have been wired.
	Override func(*command.Deps)
}

// NewDeps binds every service to the same copy of the resolved configuration.
// Missing streams are isolated from the process, including its standard input.
// For direct service calls, close deps.RedactScope when done. Execute creates
// a fresh scope per call unless one was supplied via Options or context.
func NewDeps(id string, opts Options) command.Deps {
	deps := newDeps(id, opts)
	if opts.Override != nil {
		opts.Override(&deps)
	}
	// Overrides may retain a reference to deps for later service calls.
	deps = deps.WithDirectScope()
	return deps
}

func newDeps(id string, opts Options) command.Deps {
	cfg := *config.Resolve(opts.Config)
	streams := opts.IO.Isolated()
	globals := opts.Globals
	deps := command.Deps{
		Config:       &cfg,
		RedactScope:  opts.RedactScope,
		Globals:      globals,
		IO:           streams,
		Stdin:        streams.In,
		WatchSignals: opts.WatchSignals,
		NewSpinner: func() *progress.Spinner {
			return progress.NewForCLI(streams.ErrOut, globals.IsJSON || globals.IsNDJSON, globals.NonInteractive, streams.IsStderrTTY(), globals.NoColor)
		},
	}
	sdk := &controlplane.SDK{Config: &cfg, UseDiskCache: opts.UseDiskCache, Warnf: deps.Stderr}
	connector := sandbox.Connector{SDK: sdk}
	deps.Sandbox = connector.Connect
	deps.AcquireInstanceToken = connector.AcquireInstanceToken
	deps.GetCachedTokenOrAcquire = connector.GetCachedTokenOrAcquire
	cloud := overlay.Cloud{SDK: sdk}
	deps.OverlayCreate, deps.OverlayDelete = cloud.Create, cloud.Delete
	if id == "api.call" {
		deps.RawAPI = controlplane.RawAPIClient{Config: &cfg}
	} else {
		deps.ControlPlane = sdk
		deps.Instances, deps.Tools = sdk, sdk
		deps.InstanceDeletion, deps.ToolDeletion, deps.NotFound = sdk, sdk, sdk
		deps.Deployments, deps.DeploymentWait = sdk, sdk
	}
	return deps
}

// Execute returns sanitized diagnostics. The single-run CLI explicitly opts
// into process secrets and retains raw causes for its own renderer.
func Execute(ctx context.Context, def command.Def, deps command.Deps, request func() (command.Request, error)) (*command.Result, error) {
	return execute(ctx, def, deps, request, false, nil)
}

// ExecuteAndRender lets the standalone command tree use the same lifecycle.
// A runtime renderer takes precedence over the fallback for non-streamed results.
func ExecuteAndRender(ctx context.Context, def command.Def, deps command.Deps, request func() (command.Request, error), fallback command.Renderer) (*command.Result, error) {
	return execute(ctx, def, deps, request, true, fallback)
}

func execute(ctx context.Context, def command.Def, deps command.Deps, request func() (command.Request, error), render bool, fallback command.Renderer) (*command.Result, error) {
	ctx, deps, closeScope := deps.ForRequest(ctx, nil)
	defer closeScope()
	raw, renderer, err := runHandler(ctx, def, deps, request)
	result := raw
	if raw != nil && deps.RedactScope != nil {
		result = sanitizeResult(raw, deps)
		if raw.Cause != nil {
			// Streaming handlers already classified the cause for their final event.
			if result.Failure != nil {
				result.Cause = &output.CLIError{Failure: result.Failure, ExitCode: result.ExitCode}
			} else {
				result.Cause = deps.Classify(raw.Cause)
			}
		}
	}
	if render && err == nil && result != nil && !result.StreamDone {
		if renderer == nil {
			renderer = fallback
		}
		if renderer != nil {
			err = renderer.Render(ctx, result)
		}
	}
	if err != nil && deps.RedactScope != nil {
		err = deps.Classify(err)
	}
	return result, err
}

// Build precedes input validation, so a failed build never consumes stdin.
func runHandler(ctx context.Context, def command.Def, deps command.Deps, request func() (command.Request, error)) (*command.Result, command.Renderer, error) {
	if def.Build == nil {
		return nil, nil, fmt.Errorf("command %q has no runtime", def.Spec.ID)
	}
	runtime, err := def.Build(deps)
	if err != nil {
		return nil, nil, err
	}
	if runtime.Handler == nil {
		return nil, nil, fmt.Errorf("command %q runtime missing handler", def.Spec.ID)
	}
	req, err := request()
	if err != nil {
		return nil, nil, err
	}
	req.Stdin = req.Input(deps)
	result, err := runtime.Handler.Run(ctx, req)
	return result, runtime.Renderer, err
}

func sanitizeResult(raw *command.Result, deps command.Deps) *command.Result {
	r := deps.Redactor()
	clean := *raw
	// Only Execute exposes a sanitized cause. Run retains it on the raw result.
	clean.Cause = nil
	clean.Failure = r.SanitizeFailure(raw.Failure)
	clean.Warnings = r.SanitizeWarnings(raw.Warnings)
	clean.MetaExtra = r.SanitizeMetaExtra(raw.MetaExtra)
	return &clean
}

// Outcome keeps the raw result separate from the sanitized machine response.
type Outcome struct {
	Envelope *output.Envelope
	ExitCode int
	Result   *command.Result
}

// Run executes a normalized request. No output formatting or process exit is performed.
func Run(ctx context.Context, def command.Def, req command.Request, opts Options) Outcome {
	start := time.Now()
	ctx, deps, closeScope := newDeps(def.Spec.ID, opts).ForRequest(ctx, opts.Override)
	defer closeScope()
	req.CommandID = def.Spec.ID
	raw, _, err := runHandler(ctx, def, deps, func() (command.Request, error) { return req, nil })
	duration := time.Since(start).Milliseconds()
	var result *command.Result
	switch {
	case err != nil:
		classified := deps.Classify(err)
		result = &command.Result{Failure: classified.Failure, ExitCode: classified.ExitCode}
	case raw == nil:
		result = &command.Result{}
	default:
		result = sanitizeResult(raw, deps)
		if result.Failure == nil && raw.Cause != nil {
			result.Failure = deps.Classify(raw.Cause).Failure
		}
	}
	result.Failure = client.AttachFix(result.Failure)
	env := BuildEnvelope(def, result, duration)
	output.FinalizeEnvelope(env)
	return Outcome{Envelope: env, ExitCode: result.ExitCode, Result: raw}
}
