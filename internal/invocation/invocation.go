// Package invocation runs registry commands without a terminal or flag parser.
package invocation

import (
	"context"
	"fmt"
	"io"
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
	// The caller owns an explicitly supplied scope. Run closes its own scope.
	RedactScope  *redact.SecretScope
	UseDiskCache bool
	WatchSignals func(context.Context) (context.Context, context.CancelFunc)
	// Override replaces selected services after the defaults have been wired.
	Override func(*command.Deps)
}

// NewDeps binds every service to the same copy of the resolved configuration.
// Missing streams are isolated from the process, including its standard input.
func NewDeps(id string, opts Options) command.Deps {
	cfg := *config.Resolve(opts.Config)
	streams := iostreams.IOStreams{}
	if opts.IO != nil {
		streams = *opts.IO
	}
	if streams.Out == nil {
		streams.Out = io.Discard
	}
	if streams.ErrOut == nil {
		streams.ErrOut = io.Discard
	}
	globals := opts.Globals
	deps := command.Deps{
		Config:       &cfg,
		RedactScope:  opts.RedactScope,
		Globals:      globals,
		IO:           &streams,
		Stdin:        streams.In,
		WatchSignals: opts.WatchSignals,
		NewSpinner: func() *progress.Spinner {
			return progress.NewForCLI(streams.ErrOut, globals.IsJSON || globals.IsNDJSON, globals.NonInteractive, streams.IsStderrTTY(), globals.NoColor)
		},
	}
	deps.ClassifyError = redactingClassifier(deps.Classify, credentials(deps))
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
	if opts.Override != nil {
		opts.Override(&deps)
	}
	bindServices(&deps)
	return deps
}

func bindServices(deps *command.Deps) {
	deps.Sandbox = scopedService(deps.RedactScope, deps.Sandbox)
	deps.AcquireInstanceToken = scopedService(deps.RedactScope, deps.AcquireInstanceToken)
	deps.GetCachedTokenOrAcquire = scopedService(deps.RedactScope, deps.GetCachedTokenOrAcquire)
}

// Services can also be called directly, outside Execute.
func scopedService[T any](scope *redact.SecretScope, service func(context.Context, string) (T, error)) func(context.Context, string) (T, error) {
	if scope == nil || service == nil {
		return service
	}
	return func(ctx context.Context, id string) (T, error) {
		return service(redact.WithScope(ctx, scope), id)
	}
}

func credentials(deps command.Deps) redact.Redactor {
	auth := config.Resolve(deps.Config).Auth
	return redact.New(deps.RedactScope, auth.SecretID, auth.SecretKey, auth.Token, deps.Globals.SecretID, deps.Globals.SecretKey, deps.Globals.Token)
}

func redactingClassifier(classify func(error) *output.CLIError, r redact.Redactor) func(error) *output.CLIError {
	return func(err error) *output.CLIError {
		classified := classify(err)
		if classified == nil {
			return nil
		}
		clean := *classified
		clean.Failure = r.SanitizeFailure(classified.Failure)
		return &clean
	}
}

func sanitizeDiagnostics(result *command.Result, r redact.Redactor) {
	result.Failure = r.SanitizeFailure(result.Failure)
	result.Warnings = r.SanitizeWarnings(result.Warnings)
	result.MetaExtra = r.SanitizeMetaExtra(result.MetaExtra)
}

// Execute uses the caller-owned scope from NewDeps or, secondarily, ctx.
// Otherwise it closes its own scope after sanitizing diagnostics. The CLI
// explicitly opts into process secrets and handles its own diagnostics.
func Execute(ctx context.Context, def command.Def, deps command.Deps, request func() (command.Request, error)) (*command.Result, error) {
	if deps.RedactScope == nil && deps.UseProcessSecrets {
		return execute(ctx, def, deps, request)
	}
	if deps.RedactScope == nil {
		deps.RedactScope = redact.Scope(ctx)
		if deps.RedactScope == nil {
			deps.RedactScope = &redact.SecretScope{}
			defer deps.RedactScope.Close()
		}
		bindServices(&deps)
		// Bind only this copy. The caller may reuse deps concurrently.
		deps.ClassifyError = redactingClassifier(deps.Classify, redact.New(deps.RedactScope))
	}
	result, err := execute(ctx, def, deps, request)
	// A raw cause could expose the token again through errors.Unwrap.
	sanitizeError := func(err error) error {
		clean := *deps.Classify(err)
		clean.Cause = nil
		return &clean
	}
	if err != nil {
		err = sanitizeError(err)
	}
	if result != nil {
		clean := *result
		sanitizeDiagnostics(&clean, credentials(deps))
		if clean.Cause != nil {
			clean.Cause = sanitizeError(clean.Cause)
		}
		result = &clean
	}
	return result, err
}

// execute preserves build-before-input validation and the original result
// and cause for callers that own the full diagnostic lifecycle.
func execute(ctx context.Context, def command.Def, deps command.Deps, request func() (command.Request, error)) (*command.Result, error) {
	if def.Build == nil {
		return nil, fmt.Errorf("command %q has no runtime", def.Spec.ID)
	}
	runtime, err := def.Build(deps)
	if err != nil {
		return nil, err
	}
	if runtime.Handler == nil {
		return nil, fmt.Errorf("command %q runtime missing handler", def.Spec.ID)
	}
	req, err := request()
	if err != nil {
		return nil, err
	}
	if req.Stdin == nil {
		req.Stdin = deps.Stdin
	}
	return runtime.Handler.Run(redact.WithScope(ctx, deps.RedactScope), req)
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
	if opts.RedactScope == nil {
		opts.RedactScope = redact.Scope(ctx)
	}
	if opts.RedactScope == nil {
		opts.RedactScope = &redact.SecretScope{}
		defer opts.RedactScope.Close()
	}
	deps := NewDeps(def.Spec.ID, opts)
	req.CommandID = def.Spec.ID
	raw, err := execute(ctx, def, deps, func() (command.Request, error) { return req, nil })
	duration := time.Since(start).Milliseconds()
	result := raw
	if err != nil {
		classified := deps.Classify(err)
		result = &command.Result{Failure: classified.Failure, ExitCode: classified.ExitCode}
	} else if result == nil {
		result = &command.Result{}
	}
	// Keep handler-owned data and diagnostics intact for local callers.
	clean := *result
	if clean.Failure == nil && clean.Cause != nil {
		clean.Failure = deps.Classify(clean.Cause).Failure
	}
	sanitizeDiagnostics(&clean, credentials(deps))
	clean.Failure = client.AttachFix(clean.Failure)
	env := BuildEnvelope(def, &clean, duration)
	output.FinalizeEnvelope(env)
	return Outcome{Envelope: env, ExitCode: result.ExitCode, Result: raw}
}
