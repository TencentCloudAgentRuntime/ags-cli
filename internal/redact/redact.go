package redact

import (
	"bytes"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

var diagnosticURL = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^\s<>"']+`)

// Only the credential after an explicit scheme is replaced. Real Bearer/Basic
// credentials are long; the length floor keeps prose such as "basic
// authentication failed" intact.
var diagnosticAuthToken = regexp.MustCompile(`(?i)\b((?:Bearer|Basic)\s+["']?)[A-Za-z0-9._~+/-]{16,}=*`)
var diagnosticQuery = regexp.MustCompile(`([?&;])([^=&#;]+)=([^&#;]*)`)

// Redaction replaces credential values only and never removes surrounding
// text: lost failure context defeats the purpose of diagnostics. Text formats
// are not parsed; credentials the CLI holds are replaced by exact value.
func (r Redactor) RedactString(text string) string {
	text = diagnosticURL.ReplaceAllStringFunc(text, redactURL)
	text = diagnosticAuthToken.ReplaceAllString(text, "${1}[REDACTED]")
	return maskSecrets(text, r.secrets())
}

func secretForms(values []string) []string {
	seen := make(map[string]bool)
	var secrets []string
	for _, value := range values {
		for _, form := range []string{value, url.QueryEscape(value)} {
			if form != "" && !seen[form] {
				seen[form] = true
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

// Sanitize a copy, keeping the in-memory cause and classification intact.
func (r Redactor) SanitizeFailure(failure *output.Failure) *output.Failure {
	if failure == nil {
		return nil
	}
	copy := *failure
	copy.Message = r.RedactString(copy.Message)
	copy.Hint = r.RedactString(copy.Hint)
	copy.Fix = r.RedactString(copy.Fix)
	copy.Details = r.SanitizeMetaExtra(failure.Details)
	return &copy
}

func (r Redactor) SanitizeWarnings(warnings []string) []string {
	clean := slices.Clone(warnings)
	for i, w := range clean {
		clean[i] = r.RedactString(w)
	}
	return clean
}

// SanitizeMetaExtra normalizes nested typed objects without mutating them or
// rounding integers through float64.
func (r Redactor) SanitizeMetaExtra(extra map[string]any) map[string]any {
	if extra == nil {
		return nil
	}
	data, err := json.Marshal(extra)
	if err == nil {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		var details map[string]any
		if decoder.Decode(&details) == nil {
			return r.sanitizeDiagnosticValue(details).(map[string]any)
		}
	}
	return map[string]any{"Diagnostic": "details could not be encoded"}
}

func (r Redactor) sanitizeDiagnosticValue(value any) any {
	switch typed := value.(type) {
	case string:
		return r.RedactString(typed)
	case map[string]any:
		for key, item := range typed {
			if sensitiveDetailKey(key) {
				typed[key] = "[REDACTED]"
			} else {
				typed[key] = r.sanitizeDiagnosticValue(item)
			}
		}
	case []any:
		for i, item := range typed {
			typed[i] = r.sanitizeDiagnosticValue(item)
		}
	}
	return value
}
