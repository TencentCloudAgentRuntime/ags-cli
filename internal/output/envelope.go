package output

import (
	"slices"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
)

// PreviewNotice is shared by the text diagnostic and JSON envelopes.
const PreviewNotice = "Experimental preview surface enabled (AGR_UNSTABLE_PREVIEW=1); no stability SLA."

// FinalizeEnvelope applies the channel notice and validates the unfiltered failure.
func FinalizeEnvelope(env *Envelope) {
	env.markPreview()
	CheckFailure(env.Command, env.Failure)
}

func (env *Envelope) markPreview() {
	if apimeta.ActiveChannel() != apimeta.Preview {
		return
	}
	if env.Meta == nil {
		env.Meta = &Meta{}
	}
	env.Meta.Channel = string(apimeta.Preview)
	if !slices.Contains(env.Warnings, PreviewNotice) {
		env.Warnings = append(env.Warnings, PreviewNotice)
	}
}

// FailureCheckForTest is installed once at test startup, before any writes.
var FailureCheckForTest func(commandID string, failure *Failure)

// CheckFailure checks the unfiltered command failure in strict test processes.
func CheckFailure(commandID string, failure *Failure) {
	if failure != nil && FailureCheckForTest != nil && (failure.sdkCode == "" || failure.sdkCode != failure.Code) {
		FailureCheckForTest(commandID, failure)
	}
}

// Envelope is the unified JSON output for all commands using -o json.
type Envelope struct {
	SchemaVersion string      `json:"SchemaVersion"`
	Command       string      `json:"Command"`
	Status        string      `json:"Status"` // succeeded, failed, partial
	Data          interface{} `json:"Data"`
	Failure       *Failure    `json:"Failure"`
	Warnings      []string    `json:"Warnings"`
	Meta          *Meta       `json:"Meta"`
	ExitCodes     any         `json:"ExitCodes,omitempty"`
}

// Failure describes a CLI-level failure.
type Failure struct {
	sdkCode   string         // Original pass-through code, excluded from public envelopes.
	preflight *string        // Unique code snapshot shared by sanitizing copies.
	Code      string         `json:"Code"`
	Kind      string         `json:"Kind"`
	Message   string         `json:"Message"`
	Hint      string         `json:"Hint,omitempty"`
	Fix       string         `json:"Fix,omitempty"`
	Retryable bool           `json:"Retryable"`
	Details   map[string]any `json:"Details,omitempty"`
}

// MarkPreflight records the origin of a startup error for strict checks.
func (f *Failure) MarkPreflight() {
	code := f.Code
	f.preflight = &code
}

// IsPreflight reports whether the failure was raised during startup.
func (f *Failure) IsPreflight() bool { return f.preflight != nil && f.Code == *f.preflight }

// IsPreflightFrom also checks the specific startup error across sanitizing copies.
func (f *Failure) IsPreflightFrom(err error) bool {
	original, ok := err.(*CLIError)
	return ok && original != nil && original.Failure != nil && f.IsPreflight() && f.preflight == original.Failure.preflight
}

// SDKCode returns the original SDK code for private subprocess handoffs.
func (f *Failure) SDKCode() string { return f.sdkCode }

// RecordSDKCode preserves provenance for strict tests. A translated code
// (e.g. CLIENT_TOKEN_CONFLICT) still belongs to the CLI.
func (f *Failure) RecordSDKCode(original string) {
	if FailureCheckForTest != nil && f.Code == original {
		f.sdkCode = original
	}
}

// Meta holds envelope metadata.
type Meta struct {
	Channel    string         `json:"Channel,omitempty"`
	Backend    string         `json:"Backend"`
	DurationMs int64          `json:"DurationMs"`
	Effects    []Effect       `json:"Effects,omitempty"`
	Extra      map[string]any `json:"Extra,omitempty"`
}

// Effect describes a side effect of the command.
type Effect struct {
	Kind     string `json:"Kind"`
	Resource string `json:"Resource"`
	Id       string `json:"Id"`
}

// NewSuccessEnvelope creates a succeeded envelope.
func NewSuccessEnvelope(command string, data interface{}, backend string, durationMs int64) *Envelope {
	return &Envelope{
		SchemaVersion: "agr.v1",
		Command:       command,
		Status:        "succeeded",
		Data:          data,
		Failure:       nil,
		Warnings:      []string{},
		Meta: &Meta{
			Backend:    backend,
			DurationMs: durationMs,
		},
	}
}

// NewFailedEnvelope creates a failed envelope.
func NewFailedEnvelope(command string, failure *Failure, backend string, durationMs int64) *Envelope {
	return &Envelope{
		SchemaVersion: "agr.v1",
		Command:       command,
		Status:        "failed",
		Data:          nil,
		Failure:       failure,
		Warnings:      []string{},
		Meta: &Meta{
			Backend:    backend,
			DurationMs: durationMs,
		},
	}
}

// NewPartialEnvelope creates a partial success envelope.
func NewPartialEnvelope(command string, data interface{}, warnings []string, backend string, durationMs int64) *Envelope {
	return &Envelope{
		SchemaVersion: "agr.v1",
		Command:       command,
		Status:        "partial",
		Data:          data,
		Failure:       nil,
		Warnings:      warnings,
		Meta: &Meta{
			Backend:    backend,
			DurationMs: durationMs,
		},
	}
}
