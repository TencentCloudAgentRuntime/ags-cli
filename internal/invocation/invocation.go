// Package invocation runs registry commands without a terminal or flag parser.
package invocation

import (
	"context"
	"fmt"
	"io"
	"strings"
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
	if streams.In == nil {
		streams.In = strings.NewReader("")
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
	r := credentials(&cfg, opts)
	deps.ClassifyError = func(err error) *output.CLIError {
		classified := client.ClassifyErrorWithConfig(err, &cfg)
		if classified == nil {
			return nil
		}
		clean := *classified
		clean.Failure = r.SanitizeFailure(classified.Failure)
		return &clean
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
	if opts.Override != nil {
		opts.Override(&deps)
	}
	deps.Sandbox = scopedService(opts.RedactScope, deps.Sandbox)
	deps.AcquireInstanceToken = scopedService(opts.RedactScope, deps.AcquireInstanceToken)
	deps.GetCachedTokenOrAcquire = scopedService(opts.RedactScope, deps.GetCachedTokenOrAcquire)
	return deps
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

func credentials(cfg *config.Config, opts Options) redact.Redactor {
	return redact.New(opts.RedactScope, cfg.Auth.SecretID, cfg.Auth.SecretKey, cfg.Auth.Token, opts.Globals.SecretID, opts.Globals.SecretKey, opts.Globals.Token)
}

// Execute preserves build-before-input validation and returns the original
// result and cause, including for commands that have already streamed output.
func Execute(ctx context.Context, def command.Def, deps command.Deps, request func() (command.Request, error)) (*command.Result, error) {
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
	raw, err := Execute(ctx, def, deps, func() (command.Request, error) { return req, nil })
	duration := time.Since(start).Milliseconds()
	result := raw
	if err != nil {
		classified := deps.Classify(err)
		result = &command.Result{Failure: classified.Failure, ExitCode: classified.ExitCode}
	} else if result == nil {
		result = &command.Result{}
	}
	// Keep handler-owned data and diagnostics intact for local callers.
	r := credentials(deps.Config, opts)
	clean := *result
	if clean.Failure == nil && clean.Cause != nil {
		clean.Failure = deps.Classify(clean.Cause).Failure
	}
	clean.Failure = client.AttachFix(r.SanitizeFailure(clean.Failure))
	clean.Warnings = r.SanitizeWarnings(result.Warnings)
	clean.MetaExtra = r.SanitizeMetaExtra(result.MetaExtra)
	env := BuildEnvelope(def, &clean, duration)
	output.FinalizeEnvelope(env)
	return Outcome{Envelope: env, ExitCode: result.ExitCode, Result: raw}
}
