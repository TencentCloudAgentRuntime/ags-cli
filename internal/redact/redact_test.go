package redact

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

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
