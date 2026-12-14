package instance

import (
	"context"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/overlay"
)

func resolveExecutionOverlay(ctx context.Context, deps command.Deps, flags overlay.OverlayFlags, args []string) (*overlay.ResolvedOverlay, error) {
	// Sanitize at the boundary, before the cleanup message reaches stderr or
	// ExecutionContext (including the final NDJSON event).
	remove := func(ctx context.Context, id string) error {
		if err := deps.OverlayDelete(ctx, id); err != nil {
			return deps.Classify(err)
		}
		return nil
	}
	return overlay.ResolveOverlay(ctx, flags, args, deps.OverlayCreate, remove, deps.Stderr)
}

// A returned error alone would drop the cleanup outcome from the envelope.
func executionFailure(deps command.Deps, resolved *overlay.ResolvedOverlay, err error) (*command.Result, error) {
	warnings := resolved.CleanupWarnings()
	if len(warnings) == 0 {
		return nil, err
	}
	primary := deps.Classify(err)
	return &command.Result{
		Failure: primary.Failure, ExitCode: primary.ExitCode, Cause: err,
		Data:     map[string]any{"ExecutionContext": resolved.ExecContext},
		Warnings: warnings,
	}, nil
}
