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
