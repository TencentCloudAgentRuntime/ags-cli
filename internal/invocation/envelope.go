package invocation

import (
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/apimeta"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// BuildEnvelope assembles a result with already sanitized diagnostics. The CLI adds
// schema metadata before RenderEnvelope, while Run finalizes in memory.
func BuildEnvelope(def command.Def, result *command.Result, durationMs int64) *output.Envelope {
	env := output.NewSuccessEnvelope(def.Spec.ID, result.Data, config.GetBackend(), durationMs)
	switch {
	case !result.StreamDone && result.Failure != nil && result.Failure.Kind == output.KindPartialSuccess:
		env.Status = "partial"
	case result.Failure != nil || result.Cause != nil:
		env.Status = "failed"
	case result.ExitCode == output.ExitPartialSuccess && !result.StreamDone && result.Data != nil:
		env.Status = "partial"
	case result.ExitCode != 0:
		env.Status = "failed"
	}
	env.Failure = WithIdempotencyHint(def, result.Failure)
	if result.Warnings != nil {
		env.Warnings = result.Warnings
	}
	env.Meta.Effects = result.Effects
	env.Meta.Extra = result.MetaExtra
	return env
}

func WithIdempotencyHint(def command.Def, failure *output.Failure) *output.Failure {
	if failure == nil || !failure.Retryable || strings.Contains(failure.Hint, "--client-token") || !usesClientToken(def) {
		return failure
	}
	f := *failure
	if f.Hint != "" {
		f.Hint += " "
	}
	f.Hint += "Safe to retry with --client-token <stable-uuid> for duplicate creation protection."
	return &f
}

// An explicit declaration wins. With raw requests disabled only members
// exposed by the command binding can be supplied by the caller.
func usesClientToken(def command.Def) bool {
	if def.Spec.Idempotency != "" {
		return strings.Contains(def.Spec.Idempotency, "client_token")
	}
	const member = "ClientToken"
	api := def.API
	if api == nil || !apimeta.Get().HasObject(api.RequestType) {
		_, ok := def.Spec.RequestPropertyEnums[member]
		return ok
	}
	if !apimeta.Get().HasMember(api.RequestType, member) {
		return false
	}
	if !api.DisableRequestFlag {
		return true
	}
	for _, field := range api.Fields {
		if field.Name == member {
			return true
		}
	}
	return false
}
