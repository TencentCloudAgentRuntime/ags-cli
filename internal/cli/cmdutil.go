package cli

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/client"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/failure"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/invocation"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/iostreams"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/textview"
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

func renderEnvelope(w io.Writer, env *output.Envelope, expr string) error {
	protect := activeSecretScope().HasSecrets()
	if compiledJQExpr == expr {
		return output.RenderEnvelopeCompiled(w, env, compiledJQ, protect)
	}
	// Help, early errors and direct callers can bypass persistentPreRun.
	return output.RenderEnvelopeWithProtection(w, env, expr, protect)
}

const jqCompileHint = "Check your --jq expression syntax."

func jqUsageError(err *output.JQError) *output.CLIError {
	hint := jqCompileHint
	if err.Phase == output.JQPhaseEval {
		hint = "The command may already have completed. Verify its effects before retrying. Check your --jq expression against the JSON envelope structure."
	}
	usage := output.NewError(failure.InvalidJQExpression, err.Error(), hint).WithCause(err)
	if err.Protected {
		// Both the replacement message and hint are static. Redacting again
		// can corrupt the marker when a secret is a substring of it.
		return usage
	}
	return ClassifyCLIError(usage)
}

func classifyEnvelopeRenderError(err error, effects ...output.Effect) error {
	var jqErr *output.JQError
	if errors.As(err, &jqErr) {
		usage := jqUsageError(jqErr)
		if jqErr.Phase == output.JQPhaseEval && len(effects) > 0 {
			return &jqErrorWithEffects{CLIError: usage, effects: effects}
		}
		return &sanitizedCLIError{usage}
	}
	var writeErr *output.OutputWriteError
	if errors.As(err, &writeErr) {
		return &stdoutWriteError{err: err, effects: effects}
	}
	return err
}

type jqErrorWithEffects struct {
	*output.CLIError
	effects []output.Effect // Already sanitized in the original envelope.
}

func (e *jqErrorWithEffects) Unwrap() error { return e.CLIError }

type stdoutWriteError struct {
	err     error
	effects []output.Effect
}

func (e *stdoutWriteError) Error() string { return "failed to write stdout: " + e.err.Error() }
func (e *stdoutWriteError) Unwrap() error { return e.err }

type writeErrTracker struct {
	w   io.Writer
	err error
}

func (w *writeErrTracker) Write(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	n, err := w.w.Write(p)
	w.err = err
	return n, err
}

// Preserve an existing command failure when rendering its text also fails.
func renderText(textErr func(io.Writer) error, text func(io.Writer), exitCode int, effects ...output.Effect) error {
	var err error
	tracker := writeErrTracker{w: ios.Out}
	if textErr != nil {
		err = textErr(&tracker)
	} else if text != nil {
		text(&tracker)
	}
	if exitCode != 0 {
		return nil
	}
	if tracker.err != nil {
		return &stdoutWriteError{err: tracker.err, effects: effects}
	}
	return err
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
			return output.NewError(failure.MissingRequiredArg, "missing required argument <"+argName+">", hint)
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
	RenderText func(w io.Writer)
	TextErr    func(w io.Writer) error // Preferred over RenderText when present.
	Handled    bool
	Cause      error
	// MetaExtra is merged into the envelope Meta object. It carries
	// command-specific metadata that should ride alongside Backend /
	// DurationMs / Effects, e.g. raw API call metadata
	// (RequestMode, Action, Service, ApiVersion, CloudEndpoint).
	MetaExtra map[string]any

	// invocation.Execute already sanitized Failure, Warnings, Effects and MetaExtra.
	diagnosticsSanitized bool
	confirmedEffectError bool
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

// FromCommandResult adapts a sanitized result from invocation.Execute for Wrap.
func FromCommandResult(result *command.Result) *CmdResult {
	if result == nil {
		return nil
	}
	if result.StreamDone {
		return &CmdResult{Handled: true, ExitCode: result.ExitCode, Cause: result.Cause, diagnosticsSanitized: true}
	}
	return &CmdResult{
		Data:                 result.Data,
		Warnings:             result.Warnings,
		Effects:              result.Effects,
		ExitCode:             result.ExitCode,
		Failure:              result.Failure,
		RenderText:           result.Text,
		TextErr:              result.TextErr,
		MetaExtra:            result.MetaExtra,
		Cause:                result.Cause,
		diagnosticsSanitized: true,
		confirmedEffectError: result.ConfirmedEffectError,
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
				failure := &CmdResult{Failure: cliErr.Failure, diagnosticsSanitized: true}
				if renderErr := renderEnvelope(ios.Out, buildEnvelope(commandID, failure, dm), jqExpr); renderErr != nil {
					return classifyEnvelopeRenderError(renderErr)
				}
				return &envelopeAlreadyWritten{code: cliErr.ExitCode, cause: err}
			}
			return &sanitizedCLIError{cliErr}
		}

		if result == nil {
			return nil
		}

		if result.Failure != nil && result.ExitCode == 0 {
			result.ExitCode = cmp.Or(output.ExitCodeForKind(result.Failure.Kind), output.ExitGenericError)
		}

		if result.Handled {
			if result.ExitCode != 0 {
				return &envelopeAlreadyWritten{code: result.ExitCode, cause: result.Cause}
			}
			return nil
		}

		if isJSON() {
			env := buildEnvelope(commandID, result, dm)
			if renderErr := renderEnvelope(ios.Out, env, jqExpr); renderErr != nil {
				return classifyEnvelopeRenderError(renderErr, env.Meta.Effects...)
			}
			if result.ExitCode != 0 {
				return &envelopeAlreadyWritten{code: result.ExitCode, cause: resultDiagnosticCause(result)}
			}
			return nil
		}

		prepareResultFailure(result)
		output.CheckFailure(commandID, result.Failure)
		effects := result.Effects
		if !result.diagnosticsSanitized && len(effects) != 0 {
			effects = invocation.SanitizeDiagnostics(&command.Result{Effects: effects}, cliRedactor()).Effects
		}
		if err := renderText(result.TextErr, result.RenderText, result.ExitCode, effects...); err != nil {
			return err
		}
		if result.ExitCode != 0 {
			writeConfirmedEffects(effects)
			if result.Failure == nil || ((result.TextErr != nil || result.RenderText != nil) && result.Failure.Kind == output.KindRemoteExecFailed) {
				return &envelopeAlreadyWritten{code: result.ExitCode, cause: result.Cause}
			}
			return &sanitizedCLIError{resultFailureError(result)}
		}
		return nil
	}
}

func writeConfirmedEffects(effects []output.Effect) {
	if len(effects) == 0 {
		return
	}
	parts := make([]string, len(effects))
	for i, effect := range effects {
		parts[i] = effect.Kind + " " + effect.Resource
		if strings.TrimSpace(effect.Id) != "" {
			parts[i] += " " + effect.Id
		}
	}
	fmt.Fprintln(ios.ErrOut, "Effects:", strings.Join(parts, ", "))
}

// WrapNoJSON rejects JSON/NDJSON output modes before running text-only commands.
func WrapNoJSON(fn func(*cobra.Command, []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		if isJSON() || isNDJSON() {
			return output.NewError(failure.UnsupportedOutput,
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

// sanitizedCLIError keeps the classified error accessible via errors.As while
// telling the CLI exit path that its failure is ready to print.
type sanitizedCLIError struct{ *output.CLIError }

func (e *sanitizedCLIError) Unwrap() error { return e.CLIError }

func unwrapSanitizedCLIError(err error) *output.CLIError {
	switch e := err.(type) {
	case *sanitizedCLIError:
		return e.CLIError
	case *jqErrorWithEffects:
		return e.CLIError
	default:
		return nil
	}
}

func sanitizedOrClassifyCLIError(err error) *output.CLIError {
	if sanitized := unwrapSanitizedCLIError(err); sanitized != nil {
		return sanitized
	}
	return ClassifyCLIError(err)
}

func resultDiagnosticCause(result *CmdResult) error {
	if result.Cause != nil {
		return result.Cause
	}
	if result.Failure != nil {
		if result.diagnosticsSanitized {
			return &sanitizedCLIError{resultFailureError(result)}
		}
		return resultFailureError(result)
	}
	return nil
}

func resultFailureError(result *CmdResult) *output.CLIError {
	return &output.CLIError{Failure: result.Failure, ExitCode: result.ExitCode, Cause: result.Cause}
}

func prepareResultFailure(result *CmdResult) {
	if result.Failure != nil {
		if !result.diagnosticsSanitized {
			result.Failure = sanitizeFailure(result.Failure)
		}
		if !result.confirmedEffectError {
			client.AttachFix(result.Failure)
		}
	}
}

func buildEnvelope(commandID string, result *CmdResult, durationMs int64) *output.Envelope {
	response := &command.Result{
		Data: result.Data, Warnings: result.Warnings, Effects: result.Effects,
		Failure: result.Failure, ExitCode: result.ExitCode, MetaExtra: result.MetaExtra,
	}
	if !result.diagnosticsSanitized && (response.Failure != nil || len(response.Warnings) != 0 || len(response.MetaExtra) != 0 || len(response.Effects) != 0) {
		response = invocation.SanitizeDiagnostics(response, cliRedactor())
	}
	if response.Failure != nil && !result.confirmedEffectError {
		client.AttachFix(response.Failure)
	}
	def := command.Def{Spec: command.Spec{ID: commandID}}
	if response.Failure != nil && response.Failure.Retryable {
		if registered, ok := lookupDef(commandID); ok {
			def = registered
		}
	}
	env := invocation.BuildEnvelope(def, response, durationMs)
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
	if def, ok := lookupDef(commandID); ok {
		return invocation.WithIdempotencyHint(def, failure)
	}
	return failure
}

func isJSON() bool   { return effectiveOutput() == "json" }
func isNDJSON() bool { return effectiveOutput() == "ndjson" }

func debugf(format string, args ...any) {
	if !debugFlag {
		return
	}
	text := redactSensitive(fmt.Sprintf(format, args...))
	writeRedactedDebugDiagnostic(text, text)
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
