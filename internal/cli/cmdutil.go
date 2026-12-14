package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/client"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/textview"
	"github.com/spf13/cobra"
)

// ═══════════════════════════════════════════════════════════════════════════
// Global IOStreams — set once in Execute(), overridable for tests
// ═══════════════════════════════════════════════════════════════════════════

var ios *iostreams.IOStreams

func initIOStreams() {
	if ios == nil {
		ios = iostreams.System()
	}
}

// SetIOStreams allows tests to inject a custom IOStreams.
func SetIOStreams(s *iostreams.IOStreams) {
	ios = s
}

// requireOnePositional behaves like cobra.ExactArgs(1) but reports an absent
// value as MISSING_REQUIRED_ARG instead of a generic usage error; extra
// arguments stay INVALID_USAGE.
func requireOnePositional(argName, hint string) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			return output.NewUsageError("MISSING_REQUIRED_ARG", "missing required argument <"+argName+">", hint)
		}
		if len(args) != 1 {
			return fmt.Errorf("%s accepts 1 arg(s), received %d", cmd.CommandPath(), len(args))
		}
		return nil
	}
}

// IO returns the current IOStreams.
func IO() *iostreams.IOStreams { return ios }

// ═══════════════════════════════════════════════════════════════════════════
// KeyValue — used by text-mode renderers
// ═══════════════════════════════════════════════════════════════════════════

// KeyValue is one row in the CLI's simple text key/value renderer.
type KeyValue struct {
	Key   string
	Value string
}

// ═══════════════════════════════════════════════════════════════════════════
// CmdResult
// ═══════════════════════════════════════════════════════════════════════════

// CmdResult is the command-layer result consumed by Wrap. It separates machine
// data from optional text rendering so the same command can support text and
// JSON output.
type CmdResult struct {
	Data       any
	Warnings   []string
	Effects    []output.Effect
	ExitCode   int
	Failure    *output.Failure
	RenderText func(w io.Writer) // receives ios.Out from Wrap
	Handled    bool
	Cause      error
	// MetaExtra is merged into the envelope Meta object. It carries
	// command-specific metadata that should ride alongside Backend /
	// DurationMs / Effects, e.g. raw API call metadata
	// (RequestMode, Action, Service, ApiVersion, CloudEndpoint).
	MetaExtra map[string]any
}

// OK returns a successful command result with optional text rendering.
func OK(data any, text func(w io.Writer)) *CmdResult {
	return &CmdResult{Data: data, RenderText: text}
}

// OKWithEffects returns a successful command result annotated with resource
// side effects for the JSON envelope.
func OKWithEffects(data any, text func(w io.Writer), effects ...output.Effect) *CmdResult {
	return &CmdResult{Data: data, RenderText: text, Effects: effects}
}

// PartialResult returns data plus warnings using the partial-success exit code.
func PartialResult(data any, warnings []string, text func(w io.Writer)) *CmdResult {
	return &CmdResult{Data: data, Warnings: warnings, ExitCode: output.ExitPartialSuccess, RenderText: text}
}

// FailedData returns a structured failure while preserving any response data
// that should still be emitted.
func FailedData(data any, failure *output.Failure, exitCode int, text func(w io.Writer)) *CmdResult {
	return &CmdResult{Data: data, Failure: failure, ExitCode: exitCode, RenderText: text}
}

// StreamDone marks commands that have already streamed their output and only
// need exit-code propagation.
func StreamDone(exitCode int) *CmdResult {
	return &CmdResult{Handled: true, ExitCode: exitCode}
}

// FromCommandResult adapts the registry command.Result type to the legacy
// CmdResult wrapper used by older cli package code.
func FromCommandResult(result *command.Result) *CmdResult {
	if result == nil {
		return nil
	}
	if result.StreamDone {
		return &CmdResult{Handled: true, ExitCode: result.ExitCode, Cause: result.Cause}
	}
	return &CmdResult{
		Data:       result.Data,
		Warnings:   result.Warnings,
		Effects:    result.Effects,
		ExitCode:   result.ExitCode,
		Failure:    result.Failure,
		RenderText: result.Text,
		MetaExtra:  result.MetaExtra,
		Cause:      result.Cause,
	}
}

// ═══════════════════════════════════════════════════════════════════════════
// CmdFunc + Wrap
// ═══════════════════════════════════════════════════════════════════════════

// CmdFunc is the legacy command handler signature used by cli package commands.
type CmdFunc func(cmd *cobra.Command, args []string) (*CmdResult, error)

// Wrap adds uniform timing, JSON envelope rendering, text rendering, and
// structured error classification around a command handler.
func Wrap(commandID string, fn CmdFunc) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		start := time.Now()
		debugCommand(commandID)
		result, err := fn(cmd, args)
		dm := time.Since(start).Milliseconds()

		if err != nil {
			cliErr := ClassifyCLIError(err)
			if isJSON() {
				if jqErr := output.RenderEnvelope(ios.Out, buildEnvelope(commandID, &CmdResult{Failure: cliErr.Failure}, dm), jqExpr); jqErr != nil {
					return output.NewUsageError("INVALID_JQ_EXPRESSION", jqErr.Error(), "Check your --jq expression syntax.")
				}
				return &envelopeAlreadyWritten{code: cliErr.ExitCode, cause: err}
			}
			return cliErr
		}

		if result == nil {
			return nil
		}

		if result.Handled {
			if result.ExitCode != 0 {
				return &envelopeAlreadyWritten{code: result.ExitCode, cause: result.Cause}
			}
			return nil
		}

		if isJSON() {
			if jqErr := output.RenderEnvelope(ios.Out, buildEnvelope(commandID, result, dm), jqExpr); jqErr != nil {
				return output.NewUsageError("INVALID_JQ_EXPRESSION", jqErr.Error(), "Check your --jq expression syntax.")
			}
			if result.ExitCode != 0 {
				return &envelopeAlreadyWritten{code: result.ExitCode, cause: resultDiagnosticCause(result)}
			}
			return nil
		}

		prepareResultFailure(context.Background(), result)
		output.CheckFailure(commandID, result.Failure)
		if result.RenderText != nil {
			result.RenderText(ios.Out)
		}
		if result.ExitCode != 0 {
			if result.Failure == nil || (result.RenderText != nil && result.Failure.Kind == output.KindRemoteExecFailed) {
				return &envelopeAlreadyWritten{code: result.ExitCode, cause: result.Cause}
			}
			return resultFailureError(result)
		}
		return nil
	}
}

// WrapNoJSON rejects JSON/NDJSON output modes before running text-only commands.
func WrapNoJSON(fn func(*cobra.Command, []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		if isJSON() || isNDJSON() {
			return output.NewUsageError(
				"UNSUPPORTED_OUTPUT",
				"this command does not support -o json or -o ndjson",
				"Use text output for this command, or run 'agr schema -o json' for machine-readable command metadata.",
			)
		}
		return fn(cmd, args)
	}
}

type envelopeAlreadyWritten struct {
	code  int
	cause error
}

// Error satisfies the error interface for the sentinel returned after an
// envelope has already been written.
func (e *envelopeAlreadyWritten) Error() string { return "envelope already written" }

func (e *envelopeAlreadyWritten) Unwrap() error { return e.cause }

func resultDiagnosticCause(result *CmdResult) error {
	if result.Cause != nil {
		return result.Cause
	}
	if result.Failure != nil {
		return resultFailureError(result)
	}
	return nil
}

func resultFailureError(result *CmdResult) error {
	return &output.CLIError{Failure: result.Failure, ExitCode: result.ExitCode, Cause: result.Cause}
}

func prepareResultFailure(ctx context.Context, result *CmdResult) {
	if result.Failure != nil {
		result.Failure = sanitizeFailureContext(ctx, result.Failure)
		client.AttachFix(result.Failure)
	}
}

func resultStatus(result *CmdResult) string {
	switch {
	// A subprocess exit of 1 overlaps AGR's partial-success exit code.
	case result.Failure != nil && result.Failure.Kind == output.KindRemoteExecFailed:
		return "failed"
	case result.ExitCode == output.ExitPartialSuccess || (result.Failure != nil && result.Failure.Kind == output.KindPartialSuccess):
		return "partial"
	case result.Failure != nil || result.ExitCode != 0:
		return "failed"
	default:
		return "succeeded"
	}
}

// RenderEnvelope applies the channel watermark and checks the unfiltered failure.
func buildEnvelope(commandID string, result *CmdResult, durationMs int64) *output.Envelope {
	return buildEnvelopeContext(context.Background(), commandID, result, durationMs)
}

func buildEnvelopeContext(ctx context.Context, commandID string, result *CmdResult, durationMs int64) *output.Envelope {
	prepareResultFailure(ctx, result)
	env := output.NewSuccessEnvelope(commandID, result.Data, config.GetBackend(), durationMs)
	env.Status = resultStatus(result)
	env.Failure = withIdempotencyHint(commandID, result.Failure)
	if result.Warnings != nil {
		env.Warnings = result.Warnings
	}
	env.Meta.Effects = result.Effects
	env.Meta.Extra = result.MetaExtra
	if commandID == "schema" {
		env.ExitCodes = exitCodeTable()
	}
	return env
}

// ═══════════════════════════════════════════════════════════════════════════
// Format helpers
// ═══════════════════════════════════════════════════════════════════════════

func withIdempotencyHint(commandID string, failure *output.Failure) *output.Failure {
	if failure == nil || !failure.Retryable {
		return failure
	}
	if def, ok := lookupDef(commandID); ok && strings.Contains(schemaFromDef(def).Idempotency, "client_token") {
		copyFailure := *failure
		if !strings.Contains(copyFailure.Hint, "--client-token") {
			if copyFailure.Hint != "" {
				copyFailure.Hint += " "
			}
			copyFailure.Hint += "Safe to retry with --client-token <stable-uuid> for duplicate creation protection."
		}
		return &copyFailure
	}
	return failure
}

func isJSON() bool   { return effectiveOutput() == "json" }
func isNDJSON() bool { return effectiveOutput() == "ndjson" }

func debugf(format string, args ...any) {
	if !debugFlag {
		return
	}
	text := fmt.Sprintf(format, args...)
	writeDebugDiagnostic(text, text)
}

func debugCommand(commandID string) {
	debugf("Debug: command=%s output=%s region=%s domain=%s cloud_endpoint=%s config=%s loaded=%t\n",
		commandID,
		effectiveOutput(),
		config.GetRegion(),
		config.GetDomain(),
		config.GetCloudEndpoint(),
		config.ConfigFilePath(),
		config.ConfigFileLoaded(),
	)
}

// ═══════════════════════════════════════════════════════════════════════════
// Text rendering helpers — receive io.Writer from Wrap
// ═══════════════════════════════════════════════════════════════════════════

func printKV(w io.Writer, pairs []KeyValue) {
	rows := make([]textview.KeyValue, len(pairs))
	for i, pair := range pairs {
		rows[i] = textview.KeyValue(pair)
	}
	textview.PrintKV(w, rows)
}
