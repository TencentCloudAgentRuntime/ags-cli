package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

const diagnosticLimit = 8192

var diagnosticURL = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^\s<>"']+`)

// Only the credential after an explicit scheme is replaced. Real Bearer/Basic
// credentials are long; the length floor keeps prose such as "basic
// authentication failed" intact.
var diagnosticAuthToken = regexp.MustCompile(`(?i)\b((?:Bearer|Basic)\s+["']?)[A-Za-z0-9._~+/-]{16,}=*`)
var diagnosticQuery = regexp.MustCompile(`([?&;])([^=&#;]+)=([^&#;]*)`)

// Redaction replaces credential values only and never removes surrounding
// text: lost failure context defeats the purpose of diagnostics. Text formats
// are not parsed; credentials the CLI holds are replaced by exact value.
func redactSensitive(text string) string {
	return redactSensitiveContext(context.Background(), text)
}

func redactSensitiveContext(ctx context.Context, text string) string {
	text = diagnosticURL.ReplaceAllStringFunc(text, redactURL)
	text = diagnosticAuthToken.ReplaceAllString(text, "${1}[REDACTED]")
	return maskSecrets(text, knownSecretsContext(ctx))
}

// knownSecrets returns the non-empty raw and URL-encoded credential values.
func knownSecrets() []string {
	return knownSecretsContext(context.Background())
}

func knownSecretsContext(ctx context.Context) []string {
	ensureSecretsLoadedForRedaction()
	values := append([]string{secretID, secretKey, tokenFlag, config.GetSecretID(), config.GetSecretKey(), config.GetToken()}, output.RuntimeSecretsContext(ctx)...)
	var secrets []string
	for _, value := range values {
		for _, form := range []string{value, url.QueryEscape(value)} {
			if form != "" && !slices.Contains(secrets, form) {
				secrets = append(secrets, form)
			}
		}
	}
	return secrets
}

func maskSecrets(text string, secrets []string) string {
	return maskRanges(text, secretRanges(text, secrets))
}

// secretRanges returns the byte ranges covered by any occurrence of any secret,
// in order. Overlapping occurrences (of one value or of different values) are
// merged so every covered byte is replaced.
func secretRanges(text string, secrets []string) [][2]int {
	var found [][2]int
	for _, secret := range secrets {
		for start := 0; ; start++ {
			i := strings.Index(text[start:], secret)
			if i < 0 {
				break
			}
			start += i
			found = append(found, [2]int{start, start + len(secret)})
		}
	}
	slices.SortFunc(found, func(a, b [2]int) int { return a[0] - b[0] })
	var merged [][2]int
	for _, r := range found {
		if n := len(merged); n > 0 && r[0] < merged[n-1][1] {
			merged[n-1][1] = max(merged[n-1][1], r[1])
		} else {
			merged = append(merged, r)
		}
	}
	return merged
}

func maskRanges(text string, ranges [][2]int) string {
	var out strings.Builder
	last := 0
	for _, r := range ranges {
		out.WriteString(text[last:r[0]])
		out.WriteString("[REDACTED]")
		last = r[1]
	}
	out.WriteString(text[last:])
	return out.String()
}

// Redact before truncating: truncation must not leave a partial credential.
func redactDiagnostic(text string) string {
	return redactDiagnosticContext(context.Background(), text)
}

func redactDiagnosticContext(ctx context.Context, text string) string {
	return truncateDiagnostic(redactSensitiveContext(ctx, text), diagnosticLimit)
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

// Redact components in place instead of parsing/re-encoding the whole URL.
// A malformed escape in an unrelated parameter must not hide the whole query.
func redactURL(raw string) string {
	schemeEnd := strings.Index(raw, "://") + 3
	authorityEnd := len(raw)
	if i := strings.IndexAny(raw[schemeEnd:], "/?#"); i >= 0 {
		authorityEnd = schemeEnd + i
	}
	authority := raw[schemeEnd:authorityEnd]
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		if colon := strings.IndexByte(authority[:at], ':'); colon >= 0 {
			raw = raw[:schemeEnd] + authority[:colon+1] + "REDACTED" + authority[at:] + raw[authorityEnd:]
		}
	}
	queryStart := strings.IndexByte(raw, '?')
	fragment := strings.IndexByte(raw, '#')
	if queryStart < 0 || (fragment >= 0 && fragment < queryStart) {
		return raw
	}
	queryEnd := len(raw)
	if fragment >= 0 {
		queryEnd = fragment
	}
	query := diagnosticQuery.ReplaceAllStringFunc(raw[queryStart:queryEnd], func(part string) string {
		key, _, _ := strings.Cut(part[1:], "=")
		decoded, err := url.QueryUnescape(key)
		if err == nil && sensitiveDiagnosticKey(decoded) {
			return part[:strings.IndexByte(part, '=')+1] + "REDACTED"
		}
		return part
	})
	return raw[:queryStart] + query + raw[queryEnd:]
}

// Only unambiguous credential/header fields are sensitive outside URL queries.
// Generic token/signature/sig fields may describe application data or functions.
func sensitiveDetailKey(key string) bool {
	switch strings.ToLower(key) {
	case "token", "signature", "sig":
		return false
	default:
		return sensitiveDiagnosticKey(key)
	}
}

func sensitiveDiagnosticKey(key string) bool {
	switch strings.ToLower(key) {
	case "authorization", "proxy-authorization", "cookie", "set-cookie",
		"secretid", "secretkey", "token", "signature", "sig", "access_token",
		"security-token", "x-tc-token", "q-signature", "q-ak",
		"x-amz-signature", "x-amz-credential", "x-amz-security-token",
		"x-goog-signature", "x-goog-credential":
		return true
	default:
		return false
	}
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
	defer debugTunnelLog(err)
	var nodes []error
	remaining := 32
	var visit func(error)
	visit = func(current error) {
		if current == nil || remaining == 0 {
			return
		}
		remaining--
		nodes = append(nodes, current)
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
	for _, current := range nodes {
		message := redactSensitive(current.Error())
		if message != "" && !strings.Contains(strings.Join(fullParts, "\n"), message) {
			fullParts = append(fullParts, fmt.Sprintf("%T: %s", current, message))
		}
		if message != "" && !strings.Contains(strings.Join(parts, "\n"), message) {
			parts = append(parts, truncateDiagnostic(fmt.Sprintf("%T: %s", current, message), limit))
		}
	}
	if len(parts) > 0 {
		writeDebugDiagnostic("Debug: error="+strings.Join(parts, separator)+"\n", "Debug: error="+strings.Join(fullParts, separator)+"\n")
	}
}

// Sanitize a copy, keeping the in-memory cause and classification intact.
func sanitizeFailure(failure *output.Failure) *output.Failure {
	return sanitizeFailureContext(context.Background(), failure)
}

func sanitizeFailureContext(ctx context.Context, failure *output.Failure) *output.Failure {
	if failure == nil {
		return nil
	}
	copy := *failure
	copy.Message = redactSensitiveContext(ctx, copy.Message)
	copy.Hint = redactSensitiveContext(ctx, copy.Hint)
	copy.Fix = redactSensitiveContext(ctx, copy.Fix)
	if failure.Details != nil {
		data, err := json.Marshal(failure.Details)
		if err != nil {
			copy.Details = map[string]any{"Diagnostic": "details could not be encoded"}
			return &copy
		}
		decoder := json.NewDecoder(strings.NewReader(string(data)))
		decoder.UseNumber()
		var details map[string]any
		if decoder.Decode(&details) == nil {
			copy.Details = sanitizeDiagnosticValue(ctx, details).(map[string]any)
		}
	}
	return &copy
}

func sanitizeDiagnosticValue(ctx context.Context, value any) any {
	switch typed := value.(type) {
	case string:
		return redactSensitiveContext(ctx, typed)
	case map[string]any:
		for key, item := range typed {
			if sensitiveDetailKey(key) {
				typed[key] = "[REDACTED]"
			} else {
				typed[key] = sanitizeDiagnosticValue(ctx, item)
			}
		}
	case []any:
		for i, item := range typed {
			typed[i] = sanitizeDiagnosticValue(ctx, item)
		}
	}
	return value
}
