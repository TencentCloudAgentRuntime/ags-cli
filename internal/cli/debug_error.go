package cli

import (
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/command"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/redact"
)

// cliScope assumes sequential CLI invocations in one process. execute calls
// startSecretScope and defers closeSecrets. Tests bypassing execute should
// use t.Cleanup(startSecretScope()) to isolate direct registrations.
var (
	cliScopeMu sync.Mutex
	cliScope   *redact.SecretScope
)

func activeSecretScope() *redact.SecretScope {
	cliScopeMu.Lock()
	defer cliScopeMu.Unlock()
	if cliScope == nil {
		cliScope = &redact.SecretScope{}
	}
	return cliScope
}

func startSecretScope() func() {
	scope := &redact.SecretScope{}
	cliScopeMu.Lock()
	prev := cliScope
	cliScope = scope
	cliScopeMu.Unlock()
	return func() {
		scope.Close()
		cliScopeMu.Lock()
		if cliScope == scope {
			cliScope = prev
		}
		cliScopeMu.Unlock()
	}
}

const diagnosticLimit = 8192

// Legacy commands and errors before dispatch use the same diagnostic policy
// as registry commands. Only load configuration when a diagnostic needs it.
func cliDiagnosticDeps() command.Deps {
	ensureSecretsLoadedForRedaction()
	return command.Deps{
		Globals:       command.Globals{SecretID: secretID, SecretKey: secretKey, Token: tokenFlag},
		RedactScope:   activeSecretScope(),
		PreserveCause: true,
		ClassifyError: classifyWithUsage,
	}
}

func cliRedactor() redact.Redactor { return cliDiagnosticDeps().Redactor() }

func redactSensitive(text string) string { return cliRedactor().RedactString(text) }

func sanitizeFailure(failure *output.Failure) *output.Failure {
	if failure == nil {
		return nil
	}
	return cliRedactor().SanitizeFailure(failure)
}

// Redact before truncating: truncation must not leave a partial credential.
func redactDiagnostic(text string) string {
	return truncateDiagnostic(redactSensitive(text), diagnosticLimit)
}

func truncateDiagnostic(text string, limit int) string {
	if len(text) > limit {
		end := limit
		for end > 0 && !utf8.RuneStart(text[end]) {
			end--
		}
		text = text[:end] + " [truncated]"
	}
	return text
}

// debugError is called only at the process error exit. Error() on wrappers often
// already includes the child message, so do not repeat those messages per link.
func debugError(err error) {
	if !debugFlag || err == nil {
		return
	}
	if done, ok := err.(*envelopeAlreadyWritten); ok {
		err = done.cause
	}
	sanitized := unwrapSanitizedCLIError(err)
	if sanitized != nil {
		err = sanitized
	}
	defer debugTunnelLog(err)
	type node struct {
		err       error
		sanitized bool
	}
	var nodes []node
	remaining := 32
	var visit func(error)
	visit = func(current error) {
		if current == nil || remaining == 0 {
			return
		}
		remaining--
		jqErr, ok := current.(*output.JQError)
		protected := ok && jqErr.Protected
		nodes = append(nodes, node{current, protected || len(nodes) == 0 && sanitized != nil})
		if protected {
			// The static replacement already includes the entire synthetic cause.
			return
		}
		switch wrapped := current.(type) {
		case interface{ Unwrap() []error }:
			for _, child := range wrapped.Unwrap() {
				visit(child)
			}
		case interface{ Unwrap() error }:
			visit(wrapped.Unwrap())
		}
	}
	visit(err)
	if len(nodes) == 0 {
		return
	}
	const separator = "\n  caused by: "
	// Bound each node before deduplication: a long wrapper must not hide the
	// child merely because its full Error() contains a cause beyond the limit.
	limit := (diagnosticLimit-len("Debug: error=\n")-(len(nodes)-1)*len(separator))/len(nodes) - len(" [truncated]")
	var parts []string
	var fullParts []string
	for _, n := range nodes {
		current := n.err
		message := current.Error()
		if !n.sanitized {
			message = redactSensitive(message)
		}
		if message != "" && !strings.Contains(strings.Join(fullParts, "\n"), message) {
			fullParts = append(fullParts, fmt.Sprintf("%T: %s", current, message))
		}
		if message != "" && !strings.Contains(strings.Join(parts, "\n"), message) {
			parts = append(parts, truncateDiagnostic(fmt.Sprintf("%T: %s", current, message), limit))
		}
	}
	if len(parts) > 0 {
		writeRedactedDebugDiagnostic("Debug: error="+strings.Join(parts, separator)+"\n", "Debug: error="+strings.Join(fullParts, separator)+"\n")
	}
}
