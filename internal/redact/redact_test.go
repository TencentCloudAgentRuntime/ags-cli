package redact

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

func TestEscapedCredentials(t *testing.T) {
	const secret = "first\n\"line\\two&three +/"
	var scope SecretScope
	defer scope.Close()
	Register(WithScope(t.Context(), &scope), secret)
	r := New(&scope)
	encoded, err := json.Marshal(secret)
	if err != nil {
		t.Fatal(err)
	}
	quoted := strconv.Quote(secret)
	for _, form := range []string{secret, string(encoded[1 : len(encoded)-1]), quoted[1 : len(quoted)-1], url.PathEscape(secret), url.QueryEscape(secret)} {
		text := "failure: \"" + form + "\" end"
		const want = "failure: \"[REDACTED]\" end"
		if got := r.RedactString(text); got != want {
			t.Errorf("redaction of %q = %q", text, got)
		}
		for split := range len(text) + 1 {
			var s StreamRedactor
			if got := s.Append(r, text[:split]) + s.Append(r, text[split:]) + s.Flush(); got != want {
				t.Errorf("split %d of %q = %q", split, text, got)
				break
			}
		}
	}
}

func TestDiagnosticURLAndAuth(t *testing.T) {
	r := New(nil)
	for _, sep := range []string{"&", "\\u0026", "&amp;", ";"} {
		raw := "https://host/?start=keep" + sep + "q-ak=fake" + sep + "q-signature=private" + sep + "x-cos-security-token=temporary" + sep + "other=ok"
		want := "https://host/?start=keep" + sep + "q-ak=REDACTED" + sep + "q-signature=REDACTED" + sep + "x-cos-security-token=REDACTED" + sep + "other=ok"
		if got := r.RedactString(raw); got != want {
			t.Errorf("redacted URL = %q, want %q", got, want)
		}
	}
	for _, name := range []string{"X-Cos-Security-Token", "X-Access-Token", "X-API-Key", "api_key", "refresh_token", "id_token", "client_secret"} {
		if got := r.SanitizeMetaExtra(map[string]any{name: "credential"}); got[name] != "[REDACTED]" {
			t.Errorf("unmasked header: %v", got)
		}
	}
	for _, text := range []string{"https://user:@host/?token=&other=keep", "Bearer\n/ordinary/path/to/file"} {
		if got := r.RedactString(text); got != text {
			t.Errorf("altered %q: %q", text, got)
		}
	}
	if got := r.RedactString("Bearer\t0123456789abcdef:tail%20key"); got != "Bearer\t[REDACTED]" {
		t.Errorf("bearer = %q", got)
	}
}

func TestShortCredentialDiagnostics(t *testing.T) {
	var scope SecretScope
	defer scope.Close()
	for _, space := range []string{" ", "\n", "\r\n\t"} {
		Register(t.Context(), space)
		Register(WithScope(t.Context(), &scope), space)
	}
	if len(scope.values) != 0 {
		t.Error("registered whitespace as a credential")
	}
	Register(WithScope(t.Context(), &scope), "R")
	r := New(&scope, " ", "abc", "a")
	f := r.SanitizeFailure(&output.Failure{
		Message: "Rejected \"R\" or abc\ninvalid value: a",
		Details: map[string]any{"RequestId": "abc", "Stage": "read"},
	})
	if f.Message != "Rejected \"[REDACTED]\" or [REDACTED]\ninvalid value: [REDACTED]" || f.Details["RequestId"] != "[REDACTED]" || f.Details["Stage"] != "read" {
		t.Fatalf("short credential diagnostics = %+v", f)
	}
	for _, prefix := range []string{`rejected\n`, `https://host/?value=prefix%2F`, `val\u0026`} {
		if got := r.RedactString(prefix + "abc"); got != prefix+"[REDACTED]" {
			t.Errorf("escaped short credential: %q", got)
		}
	}
	if got := r.RedactString("https://host/path/?value=abc&other=abced"); got != "https://host/path/?value=[REDACTED]&other=abced" {
		t.Errorf("short query value: %q", got)
	}
}

func TestFailureDetailKeys(t *testing.T) {
	// Only fixed names at the root of Failure.Details are part of the contract.
	// The same strings in values, nested keys or metadata remain credentials.
	for _, key := range []string{"Field", "Stage", "RequestId", "Operation", "Target", "StatusCode", "HTTPStatus", "LogPath", "ResourceId", "StatusReason", "StopReason", "PlatformRequestId"} {
		r := New(nil, key)
		details := map[string]any{
			key:              key,
			"dynamic-" + key: []map[string]string{{key: key}},
		}
		want := map[string]any{
			key:                  "[REDACTED]",
			"dynamic-[REDACTED]": []any{map[string]any{"[REDACTED]": "[REDACTED]"}},
		}
		f := r.SanitizeFailure(&output.Failure{Details: details})
		if !reflect.DeepEqual(f.Details, want) || details[key] != key {
			t.Errorf("sanitizing %q: got %#v, original %#v", key, f.Details, details)
		}
		if got := r.SanitizeMetaExtra(map[string]any{key: key}); got["[REDACTED]"] != "[REDACTED]" {
			t.Errorf("unmasked metadata: %#v", got)
		}
	}
	f := New(nil, "Request").SanitizeFailure(&output.Failure{Details: map[string]any{"RequestId": "Request"}})
	if f.Details["RequestId"] != "[REDACTED]" {
		t.Errorf("partial match changed the field name: %#v", f.Details)
	}
}

func TestSanitizeMetaExtraPublicAPIFields(t *testing.T) {
	public := map[string]any{
		"Action":       "DescribeSandboxInstances",
		"RequestType":  "DescribeSandboxInstancesRequest",
		"ResponseType": "DescribeSandboxInstancesResponse",
		"Service":      "Sandbox", "ApiVersion": "2026-01-01", "RequestMode": "raw_action_call",
		"DryRun": true, "Skipped": nil,
		"CloudEndpoint": "Sandbox.example.test:443",
	}
	secrets := []string{"Sandbox", "2026-01-01", "raw_action_call"}
	for key := range public {
		secrets = append(secrets, key)
	}
	if got := New(nil, secrets...).SanitizeMetaExtra(public); !reflect.DeepEqual(got, public) {
		t.Fatalf("public metadata changed: %#v", got)
	}
	extra := map[string]any{"PageOffset": "Sandbox"}
	if got := New(nil, "PageOffset", "Sandbox").SanitizeMetaExtra(extra); got["[REDACTED]"] != "[REDACTED]" {
		t.Fatalf("unexpected public metadata exemption: %#v", got)
	}
}

func TestSanitizeMetaExtraDiagnostics(t *testing.T) {
	r := New(nil, "Action", "Sandbox", "CloudEndpoint", "secret")
	input := map[string]any{
		"Action":        map[string]string{"secret": "secret"},
		"RequestType":   []string{"Sandbox"},
		"CloudEndpoint": "https://user:pass@host/?Signature=x",
		"url":           "https://user:pass@host/?token=Sandbox",
		"Authorization": "private header",
		"nested":        []map[string]string{{"Action": "Sandbox", "CloudEndpoint": "Sandbox.example"}},
		"secret":        "Sandbox", "[REDACTED]": "reserved",
	}
	want := map[string]any{
		"Action":         map[string]any{"[REDACTED]": "[REDACTED]"},
		"RequestType":    []any{"[REDACTED]"},
		"CloudEndpoint":  "https://user:REDACTED@host/?Signature=REDACTED",
		"url":            "https://user:REDACTED@host/?token=REDACTED",
		"Authorization":  "[REDACTED]",
		"nested":         []any{map[string]any{"[REDACTED]": "[REDACTED]", "[REDACTED] (2)": "[REDACTED].example"}},
		"[REDACTED] (2)": "[REDACTED]", "[REDACTED]": "reserved",
	}
	if got := r.SanitizeMetaExtra(input); !reflect.DeepEqual(got, want) {
		t.Fatalf("sanitized metadata = %#v, want %#v", got, want)
	}
	for _, endpoint := range []string{"https://Sandbox.example", "Sandbox@host", "host?Sandbox", "host#Sandbox", "host/Sandbox", "host\u2003Sandbox"} {
		got := r.SanitizeMetaExtra(map[string]any{"CloudEndpoint": endpoint})
		if got["CloudEndpoint"] != strings.ReplaceAll(endpoint, "Sandbox", "[REDACTED]") {
			t.Errorf("unexpected endpoint redaction: %#v", got)
		}
	}
}

func TestWithScope(t *testing.T) {
	var scope SecretScope
	defer scope.Close()
	bg := context.Background()
	for _, ctx := range []context.Context{nil, bg} {
		if got := WithScope(ctx, nil); got != bg || Scope(got) != nil {
			t.Errorf("WithScope(%v, nil) = %v, want unscoped background", ctx, got)
		}
		got := WithScope(ctx, &scope)
		if Scope(got) != &scope || WithScope(got, &scope) != got || WithScope(got, nil) != got {
			t.Errorf("WithScope(%v, scope) did not retain the scope", ctx)
		}
	}
}

func TestNilScope(t *testing.T) {
	var ctx context.Context
	if Scope(ctx) != nil {
		t.Error("unexpected scope")
	}
	var scope *SecretScope
	scope.Close()
}

func TestRedactStringMergesCredentialsWithDiagnosticPatterns(t *testing.T) {
	for _, tc := range []struct{ input, secret, want string }{
		{"Bearer abcdefghijklmnop:private tail", "abcdefghijklmnop:private", "Bearer [REDACTED] tail"},
		{"Basic abcdefghijklmnop==:private tail", "mnop==:private", "Basic [REDACTED] tail"},
		{"https://user:private@host/path tail", "user:private", "https://[REDACTED]@host/path tail"},
		{"https://host/?token=private&more=secret&ok=yes", "private&more=secret", "https://host/?token=REDACTED&ok=yes"},
		{"https://host/?token=private;ok=yes", "priv", "https://host/?token=REDACTED;ok=yes"},
	} {
		if got := New(nil, tc.secret).RedactString(tc.input); got != tc.want {
			t.Errorf("RedactString(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestSanitizeNestedDiagnosticKeys(t *testing.T) {
	keys := map[string]string{
		"key-first/secret": "one", "key-second%2Fsecret": "two",
		"key-[REDACTED]": "keep", "key-[REDACTED] (2)": "also keep",
		"Authorization": "private header",
	}
	details := map[string]any{"nested": []map[string]string{keys}}
	got := New(nil, "first/secret", "second/secret").SanitizeMetaExtra(details)
	want := map[string]any{"nested": []any{map[string]any{
		"key-[REDACTED]": "keep", "key-[REDACTED] (2)": "also keep",
		"key-[REDACTED] (3)": "one", "key-[REDACTED] (4)": "two",
		"Authorization": "[REDACTED]",
	}}}
	if !reflect.DeepEqual(got, want) || keys["key-first/secret"] != "one" || keys["Authorization"] != "private header" {
		t.Fatalf("sanitized details = %#v, source = %#v", got, keys)
	}
}

func TestSanitizeDiagnosticKeyCollisionGroups(t *testing.T) {
	// The two groups interleave in source order and have different gaps.
	input := map[string]any{
		"FIRST/left": "l1", "FIRST/right": "r1",
		"SECOND/left": "l2", "SECOND/right": "r2",
		"THIRD/left": "l3", "THIRD/right": "r3",
		"[REDACTED]/left (2)": nil, "[REDACTED]/left (4)": "keep",
		"[REDACTED]/right": "original", "[REDACTED]/right (3)": "keep",
	}
	want := map[string]any{
		"[REDACTED]/left": "l1", "[REDACTED]/left (2)": nil,
		"[REDACTED]/left (3)": "l2", "[REDACTED]/left (4)": "keep", "[REDACTED]/left (5)": "l3",
		"[REDACTED]/right": "original", "[REDACTED]/right (2)": "r1",
		"[REDACTED]/right (3)": "keep", "[REDACTED]/right (4)": "r2", "[REDACTED]/right (5)": "r3",
	}
	r := New(nil, "FIRST", "SECOND", "THIRD")
	if got := r.SanitizeMetaExtra(input); !reflect.DeepEqual(got, want) {
		t.Fatalf("sanitized keys = %#v, want %#v", got, want)
	}
}

func TestScopeIsolationAndClose(t *testing.T) {
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			var scope SecretScope
			ctx := WithScope(t.Context(), &scope)
			r := New(&scope, "fixed/value")
			own, other := fmt.Sprintf("dynamic-%02d", i), fmt.Sprintf("dynamic-%02d", (i+1)%32)
			Register(ctx, own)
			Register(ctx, own)
			if got := r.RedactString("fixed%2Fvalue " + own + " " + other); got != "[REDACTED] [REDACTED] "+other {
				t.Errorf("unexpected masking: %s", got)
			}
			scope.Close()
			Register(ctx, own)
			if got := r.RedactString("fixed/value " + own); got != "[REDACTED] "+own || scope.values != nil {
				t.Errorf("retained closed scope: %s", got)
			}
		})
	}
	wg.Wait()
}

func TestSecretScopeRegisterAndHasSecrets(t *testing.T) {
	var scope SecretScope
	if scope.HasSecrets() {
		t.Fatal("empty scope")
	}
	scope.Register("   ")
	if scope.HasSecrets() {
		t.Fatal("whitespace secret")
	}
	scope.Register("tok-a")
	if !scope.HasSecrets() {
		t.Fatal("expected secrets after register")
	}
	scope.Close()
	if scope.HasSecrets() {
		t.Fatal("closed scope must not report secrets")
	}
}

func TestRegisterNoScopeIsNoOp(t *testing.T) {
	const secret = "must-not-leak-globally"
	var scope, otherScope SecretScope
	defer scope.Close()
	defer otherScope.Close()
	Register(t.Context(), secret)
	if New(nil).RedactString(secret) != secret || otherScope.HasSecrets() || New(&otherScope).RedactString(secret) != secret {
		t.Fatal("bare registration leaked into another scope")
	}
	if Scope(t.Context()) != nil {
		t.Fatal("unexpected scope on bare context")
	}
	Register(WithScope(t.Context(), &scope), secret)
	if New(&scope).RedactString(secret) != "[REDACTED]" || New(&otherScope).RedactString(secret) != secret {
		t.Fatal("scoped registration should affect only its own scope")
	}
}

func TestConcurrentClose(t *testing.T) {
	var scope SecretScope
	ctx := WithScope(t.Context(), &scope)
	r := New(&scope, "fixed")
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() { Register(ctx, "dynamic"); _ = r.RedactString("dynamic") })
	}
	wg.Go(scope.Close)
	wg.Wait()
	if len(scope.values) > 0 {
		t.Fatal("scope reopened")
	}
}

func TestStreamEverySplit(t *testing.T) {
	var scope SecretScope
	defer scope.Close()
	r := New(&scope, "fixed/value", "abcdef")
	Register(WithScope(t.Context(), &scope), "defghi")
	const input = "abcdeffixed%2Fvalue abcdefghi tail"
	for split := 0; split <= len(input); split++ {
		var s StreamRedactor
		got := s.Append(r, input[:split]) + s.Append(r, input[split:]) + s.Flush()
		if got != "[REDACTED][REDACTED] [REDACTED] tail" {
			t.Fatalf("split %d: %s", split, got)
		}
	}
	var s StreamRedactor
	if got := s.Append(r, "prefix fixed/") + s.Flush(); strings.Contains(got, "fixed/") {
		t.Fatal("partial credential escaped")
	}
}

// Distinct bearer tokens all redact to the same key, forcing suffix allocation.
func BenchmarkSanitizeDiagnosticKeyCollisions(b *testing.B) {
	for _, n := range []int{64, 512, 2048} {
		b.Run(fmt.Sprintf("keys=%d", n), func(b *testing.B) {
			details := make(map[string]any, n)
			for i := range n {
				details[fmt.Sprintf("Bearer %016x", i)] = i
			}
			r := New(nil)
			b.ReportAllocs()
			for b.Loop() {
				r.sanitizeDiagnosticValue(details)
			}
		})
	}
}

func TestSanitizeDataPreservesBusinessFields(t *testing.T) {
	r := New(nil, "ID", "InstanceId")
	src := map[string]any{"ID": []any{map[string]any{"InstanceId": "ID", "Cookie": "counter", "value": json.Number("9007199254740993")}}}
	got, err := r.SanitizeData(src)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(got)
	if err != nil || string(b) != `{"ID":[{"Cookie":"counter","InstanceId":"[REDACTED]","value":9007199254740993}]}` {
		t.Fatalf("%s: %v", b, err)
	}
	if _, err := r.SanitizeData(make(chan int)); err == nil {
		t.Fatal("failed to report encoding error")
	}
}
