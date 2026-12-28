// Package invocation runs registry commands with per-request dependencies.
//
// Only handlers using the supplied streams, configuration and cancellation
// are isolated from the host process. Interactive login owns the terminal,
// mobile connect starts a daemon with an inherited environment, and commands
// that install signal handlers affect the whole process. Embedders must opt
// into those commands explicitly or run them in a separate process.
package invocation

import (
	"cmp"
	"context"
	"fmt"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/client"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/controlplane"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/dataplane/sandbox"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/observe"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/overlay"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/progress"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
	requestio "github.com/TencentCloudAgentRuntime/ags-cli/internal/request"
)

// Options can be reused across requests. Mutable inputs such as streams and
// custom services must be safe for the caller's chosen concurrency model.
type Options struct {
	InputSource    requestio.InputSource
	Observer       observe.Observer
	MaxOutputBytes int

	Config  *config.Config
	Globals command.Globals
	IO      *iostreams.IOStreams
	// Run and Execute borrow an explicitly supplied scope and close their own.
	RedactScope *redact.SecretScope
	TokenSource sandbox.TokenSource
	// UseDiskCache shares ~/.agr/tokens.json, keyed only by instance ID.
	// Enable it only for a single-profile CLI, never across config snapshots.
	UseDiskCache bool
	WatchSignals func(context.Context) (context.Context, context.CancelFunc)
	// PreserveCause is reserved for the single-run CLI (--debug error chain).
	PreserveCause bool
	// Override runs once, with the request's scope and default services.
	Override func(*command.Deps)
	services *command.Deps
}

// FromDeps adapts an injected set of services (e.g. a standalone command
// tree). Missing services stay absent to avoid accidental live requests.
func FromDeps(d command.Deps) Options {
	return Options{
		Observer: d.Observer, MaxOutputBytes: d.MaxOutputBytes, InputSource: d.InputSource,
		Config: d.Config, Globals: d.Globals, IO: d.IO, WatchSignals: d.WatchSignals,
		RedactScope: d.RedactScope, PreserveCause: d.PreserveCause, services: &d,
	}
}

// NewDeps binds services for one request. Direct callers must call release
// after processing diagnostics. Reuse Options, never the resulting services.
func NewDeps(ctx context.Context, id string, opts Options) (command.Deps, func()) {
	scope := opts.RedactScope
	release := func() {}
	if scope == nil {
		scope = redact.Scope(ctx)
	}
	if scope == nil {
		scope = &redact.SecretScope{}
		release = scope.Close
	}

	var d command.Deps
	if opts.services != nil {
		d = *opts.services
	}
	d.Observer, d.InputSource, d.MaxOutputBytes = opts.Observer, opts.InputSource, opts.MaxOutputBytes
	d.Config, d.Globals, d.IO = opts.Config, opts.Globals, opts.IO.Isolated()
	// Inline requests must never inherit the process configuration.
	if d.Config != nil || d.InputSource != requestio.InlineOnly {
		d.Config = config.Resolve(d.Config)
	}
	d.WatchSignals, d.RedactScope, d.PreserveCause = opts.WatchSignals, scope, opts.PreserveCause
	var sdk *controlplane.SDK
	if opts.services == nil {
		sdk = wireServices(id, &d, opts.UseDiskCache, opts.TokenSource)
	}
	prevCfg := d.Config
	if opts.Override != nil {
		opts.Override(&d)
		// Ownership is fixed before any services can be captured.
		d.RedactScope, d.PreserveCause = scope, opts.PreserveCause
		if d.Config != nil {
			d.Config = config.Resolve(d.Config)
		}
	}
	// Preserve missing inline dependencies for runHandler to reject. In
	// particular, an override must never fall back to the process config.
	if d.InputSource != requestio.InlineOnly || d.Config != nil && d.IO != nil {
		d = d.WithDefaults()
	}
	if opts.Override != nil {
		// Only services still sharing the original snapshot follow the
		// final defaults. Preserve an explicit service-specific override.
		if sdk != nil && sdk.Config == prevCfg {
			sdk.Config = d.Config
		}
		if raw, ok := d.RawAPI.(controlplane.RawAPIClient); ok && raw.Config == prevCfg {
			raw.Config = d.Config
			d.RawAPI = raw
		}
	}
	if opts.Override != nil || opts.services != nil {
		bindOverrides(&d, sdk)
	}
	return d, release
}

func wireServices(id string, d *command.Deps, useDiskCache bool, source sandbox.TokenSource) *controlplane.SDK {
	d.NewSpinner = func() *progress.Spinner {
		g := d.Globals
		return progress.NewForCLI(d.IO.ErrOut, g.IsJSON || g.IsNDJSON, g.NonInteractive, d.IO.IsStderrTTY(), g.NoColor)
	}
	sdk := &controlplane.SDK{
		Config: d.Config, RedactScope: d.RedactScope,
		UseDiskCache: useDiskCache,
		Warnf: func(format string, args ...any) {
			d.Stderr("%s", d.Redactor().RedactString(fmt.Sprintf(format, args...)))
		},
	}
	connector := sandbox.Connector{SDK: sdk, TokenSource: source}
	d.Sandbox = connector.Connect
	d.AcquireInstanceToken = connector.AcquireInstanceToken
	d.GetCachedTokenOrAcquire = connector.GetCachedTokenOrAcquire
	cloud := overlay.Cloud{SDK: sdk}
	d.OverlayCreate, d.OverlayDelete = cloud.Create, cloud.Delete
	if id == "api.call" {
		d.RawAPI = controlplane.RawAPIClient{Config: d.Config}
	} else {
		d.ControlPlane = sdk
		d.Instances, d.Tools = sdk, sdk
		d.InstanceDeletion, d.ToolDeletion, d.NotFound = sdk, sdk, sdk
		d.Deployments, d.DeploymentWait = sdk, sdk
	}
	return sdk
}

// Execute returns sanitized diagnostics. The single-run CLI explicitly opts
// into PreserveCause to retain raw causes for its own --debug renderer.
func Execute(ctx context.Context, def command.Def, opts Options, request func() (command.Request, error)) (*command.Result, error) {
	return execute(ctx, def, opts, request, false, nil)
}

// ExecuteAndRender lets the standalone command tree use the same lifecycle.
// A runtime renderer takes precedence over the fallback for non-streamed results.
func ExecuteAndRender(ctx context.Context, def command.Def, opts Options, request func() (command.Request, error), fallback command.Renderer) (*command.Result, error) {
	return execute(ctx, def, opts, request, true, fallback)
}

func execute(ctx context.Context, def command.Def, opts Options, request func() (command.Request, error), render bool, fallback command.Renderer) (*command.Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	deps, release := NewDeps(ctx, def.Spec.ID, opts)
	defer release()
	ctx = redact.WithScope(ctx, deps.RedactScope)
	raw, renderer, err := runHandler(ctx, def, deps, request)
	result, err := normalizeConfirmedEffectError(ctx, deps, raw, err)
	if result == nil && raw != nil && (err == nil || len(raw.Effects) > 0) {
		result = SanitizeDiagnostics(raw, deps.Redactor())
		if raw.Cause != nil {
			if deps.PreserveCause {
				result.Cause = raw.Cause
			} else if result.Failure != nil {
				// Streaming handlers already classified the cause for their final event.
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
			if result.Failure != nil || result.ExitCode != 0 {
				// A broken writer must not replace the command's failure.
				_ = renderer.Render(ctx, result)
			} else {
				err = renderer.Render(ctx, result)
			}
		}
	}
	if err != nil && !deps.PreserveCause {
		err = deps.Classify(err)
	}
	return result, err
}

// normalizeConfirmedEffectError returns a sanitized terminal result only when
// a handler confirmed a mutation before failing. Otherwise leave the error
// for the caller's usual handling.
func normalizeConfirmedEffectError(ctx context.Context, deps command.Deps, raw *command.Result, err error) (*command.Result, error) {
	if err == nil || raw == nil || len(raw.Effects) == 0 || raw.StreamDone || raw.Failure != nil {
		return nil, err
	}
	result := SanitizeDiagnostics(raw, deps.Redactor())
	// The handler's text describes success before the wait was attempted.
	result.Text, result.TextErr = nil, nil
	cause := err
	if ctxErr := ctx.Err(); ctxErr != nil {
		// A transport can obscure cancellation. Carry its original details
		// into classification so they are redacted exactly once.
		f := deps.ClassifyRaw(err).Failure
		if f.Kind == output.KindNetwork || f.Code == "NETWORK_ERROR" || f.Code == "ClientError.NetworkError" {
			cause = output.WithContext(ctxErr, f.Details)
		}
	}
	classified := deps.Classify(cause)
	failure := *classified.Failure
	failure.Retryable = false
	switch failure.Code {
	case "WAIT_TIMEOUT", "WAIT_FAILED", "WAIT_PREEMPTED":
		// The waiter already suggests a resource-specific status check.
	default:
		failure.Fix = ""
		failure.Hint = "The operation was accepted. Inspect Meta.Effects or the returned resource ID and check the remote state before retrying."
	}
	result.Failure = &failure
	result.ExitCode = cmp.Or(classified.ExitCode, output.ExitCodeForKind(failure.Kind), output.ExitGenericError)
	if deps.PreserveCause {
		result.Cause = err
	} else {
		result.Cause = &output.CLIError{Failure: result.Failure, ExitCode: result.ExitCode}
	}
	return result, nil
}

// Build precedes input validation, so a failed build never consumes stdin.
func runHandler(ctx context.Context, def command.Def, deps command.Deps, request func() (command.Request, error)) (*command.Result, command.Renderer, error) {
	if deps.InputSource == requestio.InlineOnly && (deps.Config == nil || deps.IO == nil || deps.WatchSignals == nil || deps.Stdin != nil || deps.IO.In != nil) {
		return nil, nil, fmt.Errorf("incomplete or unsafe inline invocation dependencies")
	}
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
	req.InputSource = deps.InputSource
	req.Stdin = req.Input(deps)
	if req.InputSource == requestio.InlineOnly && req.Stdin != nil {
		return nil, nil, fmt.Errorf("incomplete or unsafe inline invocation dependencies")
	}
	ctx = observe.WithObserver(ctx, deps.Observer)
	observe.Emit(ctx, observe.Started, 0)
	defer observe.Emit(ctx, observe.Completed, 0)
	result, err := runtime.Handler.Run(ctx, req)
	return result, runtime.Renderer, err
}

// SanitizeDiagnostics copies diagnostic fields without changing command data
// or the original result. Only Execute exposes a sanitized cause.
func SanitizeDiagnostics(raw *command.Result, r redact.Redactor) *command.Result {
	clean := *raw
	clean.Cause = nil
	clean.Failure = r.SanitizeFailure(raw.Failure)
	clean.Warnings = r.SanitizeWarnings(raw.Warnings)
	clean.MetaExtra = r.SanitizeMetaExtra(raw.MetaExtra)
	clean.Effects = nil
	if len(raw.Effects) > 0 {
		clean.Effects = make([]output.Effect, len(raw.Effects))
		for i, effect := range raw.Effects {
			clean.Effects[i] = output.Effect{
				Kind:     r.RedactString(effect.Kind),
				Resource: r.RedactString(effect.Resource),
				Id:       r.RedactString(effect.Id),
			}
		}
	}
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
	deps, release := NewDeps(ctx, def.Spec.ID, opts)
	defer release()
	ctx = redact.WithScope(ctx, deps.RedactScope)
	req.CommandID = def.Spec.ID
	raw, _, err := runHandler(ctx, def, deps, func() (command.Request, error) { return req, nil })
	duration := time.Since(start).Milliseconds()
	result, err := normalizeConfirmedEffectError(ctx, deps, raw, err)
	if result == nil {
		result = &command.Result{}
		if err == nil && raw != nil {
			result = SanitizeDiagnostics(raw, deps.Redactor())
			if result.Failure == nil {
				err = raw.Cause
			}
		}
		if err != nil {
			classified := deps.Classify(err)
			result.Failure = classified.Failure
			result.ExitCode = cmp.Or(result.ExitCode, classified.ExitCode)
		}
		if result.Failure != nil {
			failure := *result.Failure
			result.ExitCode = cmp.Or(result.ExitCode, output.ExitCodeForKind(failure.Kind), output.ExitGenericError)
			result.Failure = client.AttachFix(&failure)
		}
	}
	env := BuildEnvelope(def, result, duration)
	output.FinalizeEnvelope(env)
	return Outcome{Envelope: env, ExitCode: result.ExitCode, Result: raw}
}
