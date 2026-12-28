package redact

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

var diagnosticURL = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^\s<>"']+`)

// Only the credential after an explicit scheme is replaced. Real Bearer/Basic
// credentials are long; the length floor keeps prose such as "basic
// authentication failed" intact.
var diagnosticAuthToken = regexp.MustCompile(`(?i)\b(?:Bearer|Basic)[ \t]+["']?([A-Za-z0-9._~+/%:-]{16,}=*)`)
var querySeparator = regexp.MustCompile(`\\u0026|&amp;|[&;]`)

// Redaction replaces credential values only and never removes surrounding
// text: lost failure context defeats the purpose of diagnostics. Text formats
// are not parsed; credentials the CLI holds are replaced by exact value.
func (r Redactor) RedactString(text string) string {
	// Match against the original text. Replacing a URL or authorization
	// credential first can leave part of an overlapping known secret visible.
	var spans [][2]int
	for _, loc := range diagnosticURL.FindAllStringIndex(text, -1) {
		spans = appendURLRanges(spans, text[loc[0]:loc[1]], loc[0])
	}
	urlStarts := make(map[int]bool, len(spans))
	for _, span := range spans {
		urlStarts[span[0]] = true
	}
	for _, loc := range diagnosticAuthToken.FindAllStringSubmatchIndex(text, -1) {
		spans = append(spans, [2]int{loc[2], loc[3]})
	}
	spans, _ = matchSecrets(text, r.secrets(), spans, false)
	if len(spans) == 0 {
		return text
	}
	var out strings.Builder
	last := 0
	for _, span := range spans {
		out.WriteString(text[last:span[0]])
		if urlStarts[span[0]] {
			out.WriteString("REDACTED")
		} else {
			out.WriteString("[REDACTED]")
		}
		last = span[1]
	}
	out.WriteString(text[last:])
	return out.String()
}

func secretForms(values []string) []string {
	seen := make(map[string]bool)
	var secrets []string
	for _, value := range values {
		if strings.TrimSpace(value) == "" {
			continue
		}
		// Errors can quote a credential by itself or inside a larger string.
		// JSON also escapes HTML characters, unlike Go's %q.
		encoded, _ := json.Marshal(value)
		quoted := strconv.Quote(value)
		for _, form := range []string{value, url.QueryEscape(value), url.PathEscape(value), string(encoded[1 : len(encoded)-1]), quoted[1 : len(quoted)-1]} {
			if form != "" && !seen[form] {
				seen[form] = true
				secrets = append(secrets, form)
			}
		}
	}
	return secrets
}

// Match components in place instead of parsing/re-encoding the whole URL.
// A malformed escape in an unrelated parameter must not hide the whole query.
func appendURLRanges(spans [][2]int, raw string, offset int) [][2]int {
	schemeEnd := strings.Index(raw, "://") + 3
	authorityEnd := len(raw)
	if i := strings.IndexAny(raw[schemeEnd:], "/?#"); i >= 0 {
		authorityEnd = schemeEnd + i
	}
	authority := raw[schemeEnd:authorityEnd]
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		if colon := strings.IndexByte(authority[:at], ':'); colon >= 0 && colon+1 < at {
			spans = append(spans, [2]int{offset + schemeEnd + colon + 1, offset + schemeEnd + at})
		}
	}
	queryStart := strings.IndexByte(raw, '?')
	fragment := strings.IndexByte(raw, '#')
	if queryStart < 0 || (fragment >= 0 && fragment < queryStart) {
		return spans
	}
	queryEnd := len(raw)
	if fragment >= 0 {
		queryEnd = fragment
	}
	for start := queryStart + 1; start < queryEnd; {
		end, next := queryEnd, queryEnd
		if sep := querySeparator.FindStringIndex(raw[start:queryEnd]); sep != nil {
			end, next = start+sep[0], start+sep[1]
		}
		key, value, _ := strings.Cut(raw[start:end], "=")
		decoded, err := url.QueryUnescape(key)
		if err == nil && value != "" && sensitiveDiagnosticKey(decoded) {
			spans = append(spans, [2]int{offset + end - len(value), offset + end})
		}
		start = next
	}
	return spans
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
		"security-token", "x-tc-token", "q-signature", "q-ak", "x-cos-security-token",
		"x-access-token", "x-api-key", "api_key", "refresh_token", "id_token", "client_secret",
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
	copy.Details = r.sanitizeFields(failure.Details, r.sanitizeFailureDetail)
	return &copy
}

// Only fixed, top-level Failure.Details names are part of the output contract.
// A credential can equal a field name or a substring of it. Values and dynamic
// keys (including nested keys with these same names) still need redaction.
func (r Redactor) sanitizeFailureDetail(key string, value any) (string, any) {
	switch key {
	case "Stage", "Operation", "Target", "Program", "Path", "Field", "Line", "Column",
		"RequestId", "Endpoint", "HTTPStatus", "StatusCode", "ConnectCode", "TimeoutMs",
		"PlatformCode", "PlatformRequestId", "ExitCode", "LogPath", "Check", "InstanceId",
		"PagesFetched", "ItemsFetched", "TotalPages", "FailedOffset", "FailedBatch",
		"MaxPages", "TotalCount", "FilterHint",
		"ResourceType", "ResourceId", "LastStatus", "StatusReason", "StopReason", "Attempts", "Elapsed",
		"HarnessId", "HarnessEngine", "AvailableVersions", "Created", "Revision",
		"SessionId", "AffinityId", "Reply", "ToolCalls", "DurationMs":
		return key, r.sanitizeDiagnosticValue(value)
	default:
		return r.sanitizeDiagnosticField(key, value)
	}
}

func (r Redactor) SanitizeWarnings(warnings []string) []string {
	clean := slices.Clone(warnings)
	for i, w := range clean {
		clean[i] = r.RedactString(w)
	}
	return clean
}

// SanitizeMetaExtra preserves public API metadata only at the root. Nested
// objects and diagnostic fields can contain credentials in both keys and values.
func (r Redactor) SanitizeMetaExtra(extra map[string]any) map[string]any {
	return r.sanitizeFields(extra, r.sanitizeMetaField)
}

func (r Redactor) sanitizeMetaField(key string, value any) (string, any) {
	switch key {
	case "Action", "RequestType", "ResponseType", "Service", "ApiVersion", "RequestMode", "DryRun", "Skipped", "PageOffset":
		switch value.(type) {
		case string, bool, json.Number, nil:
			return key, value
		}
	case "CloudEndpoint":
		if host, ok := value.(string); ok && !strings.ContainsAny(host, "@?#/") && !strings.ContainsFunc(host, unicode.IsSpace) {
			return key, host
		}
	default:
		return r.sanitizeDiagnosticField(key, value)
	}
	return key, r.sanitizeDiagnosticValue(value)
}

// SanitizeData normalizes typed tool results and redacts values recursively.
// Redaction is value-only. Preserve every API schema key, including keys
// that match a credential or diagnostic header, so clients can rely on a
// stable result shape. Callers must keep secrets out of field names.
func (r Redactor) SanitizeData(value any) (any, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var normalized any
	if err := dec.Decode(&normalized); err != nil {
		return nil, err
	}
	return r.sanitizeDataValue(normalized), nil
}

func (r Redactor) sanitizeDataValue(v any) any {
	switch x := v.(type) {
	case string:
		return r.RedactString(x)
	case map[string]any:
		for k, item := range x {
			x[k] = r.sanitizeDataValue(item)
		}
	case []any:
		for i, item := range x {
			x[i] = r.sanitizeDataValue(item)
		}
	}
	return v
}

type fieldSanitizer func(string, any) (string, any)

// Normalize nested typed objects without mutating them or rounding integers.
func (r Redactor) sanitizeFields(extra map[string]any, sanitize fieldSanitizer) map[string]any {
	if extra == nil {
		return nil
	}
	data, err := json.Marshal(extra)
	if err == nil {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		var details map[string]any
		if decoder.Decode(&details) == nil {
			return r.sanitizeMap(details, sanitize)
		}
	}
	return map[string]any{"Diagnostic": "details could not be encoded"}
}

func (r Redactor) sanitizeMap(fields map[string]any, sanitize fieldSanitizer) map[string]any {
	clean := make(map[string]any, len(fields))
	nextSuffix := make(map[string]int)
	// Reserve original names. Number colliding redacted keys in source
	// key order, resuming each base after its last occupied suffix.
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		name, value := sanitize(key, fields[key])
		if name != key {
			base := name
			for {
				_, reserved := fields[name]
				_, used := clean[name]
				if !reserved && !used {
					break
				}
				n := max(2, nextSuffix[base])
				nextSuffix[base] = n + 1
				name = base + " (" + strconv.Itoa(n) + ")"
			}
		}
		clean[name] = value
	}
	return clean
}

func (r Redactor) sanitizeDiagnosticField(key string, value any) (string, any) {
	name := r.RedactString(key)
	if sensitiveDetailKey(key) {
		return name, "[REDACTED]"
	}
	return name, r.sanitizeDiagnosticValue(value)
}

func (r Redactor) sanitizeDiagnosticValue(value any) any {
	switch typed := value.(type) {
	case string:
		return r.RedactString(typed)
	case map[string]any:
		return r.sanitizeMap(typed, r.sanitizeDiagnosticField)
	case []any:
		for i, item := range typed {
			typed[i] = r.sanitizeDiagnosticValue(item)
		}
	}
	return value
}
