package redact

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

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

func TestScopeIsolationAndClose(t *testing.T) {
	before := output.RuntimeSecrets()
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
	if !slices.Equal(before, output.RuntimeSecrets()) {
		t.Fatal("scoped token escaped into process list")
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
		got := s.Append(r, input[:split]) + s.Append(r, input[split:]) + s.Flush(r)
		if got != "[REDACTED][REDACTED] [REDACTED] tail" {
			t.Fatalf("split %d: %s", split, got)
		}
	}
	var s StreamRedactor
	if got := s.Append(r, "prefix fixed/") + s.Flush(r); strings.Contains(got, "fixed/") {
		t.Fatal("partial credential escaped")
	}
}
