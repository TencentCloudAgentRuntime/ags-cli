package redact

import (
	"net/url"
	"strings"
	"sync"
	"testing"
)

func TestFlushPendingPrefix(t *testing.T) {
	// A prefix alone, a shorter secret inside a prefix, and a prefix
	// overlapping a match that already has a marker.
	for _, prefix := range []string{"ab", "abcd", "xabc"} {
		for _, closeFirst := range []bool{false, true} {
			var scope SecretScope
			ctx := WithScope(t.Context(), &scope)
			for _, value := range []string{"abc", "abcdef", "xabc"} {
				Register(ctx, value)
			}
			r := New(&scope)
			var s StreamRedactor
			got := s.Append(r, prefix)
			if closeFirst {
				scope.Close()
			}
			got += s.Flush()
			if got != "[REDACTED]" || s.PendingLen() != 0 || s.Flush() != "" {
				t.Errorf("prefix %q, closed=%t: got %q", prefix, closeFirst, got)
			}
			scope.Close()
		}
	}
}

func TestLongCredentialOverlaps(t *testing.T) {
	secret := strings.Repeat("abc", 80)
	r := New(nil, secret)
	const want = "before [REDACTED] and [REDACTED]!"
	text := "before " + secret + secret + " and " + secret + "!"
	if got := r.RedactString(text); got != want {
		t.Fatalf("redacted text = %q", got)
	}
	for split := range len(text) + 1 {
		var s StreamRedactor
		got := s.Append(r, text[:split]) + s.Append(r, text[split:]) + s.Flush()
		if got != want {
			t.Fatalf("split %d: %q", split, got)
		}
	}
}

func BenchmarkLongCredential(b *testing.B) {
	for _, ch := range []string{"a", "/"} {
		secret := strings.Repeat(ch, 64<<10)
		r := New(nil, secret)
		form := url.QueryEscape(secret)
		for name, text := range map[string]string{"prefix": form + "b", "overlap": form + form} {
			b.Run(name+"-"+url.QueryEscape(ch), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					var s StreamRedactor
					s.Append(r, text)
					s.Flush()
				}
			})
		}
	}
}

func TestStreamRepeatedOverlapBounded(t *testing.T) {
	var s StreamRedactor
	r := New(nil, "aa")
	var out strings.Builder
	for range 64 {
		out.WriteString(s.Append(r, strings.Repeat("a", 64)))
		if n := s.PendingLen(); n > 2 {
			t.Fatalf("retained %d bytes", n)
		}
	}
	out.WriteString(s.Flush())
	if out.String() != "[REDACTED]" || s.PendingLen() != 0 {
		t.Fatalf("got %q", out.String())
	}
}

func TestStreamConcurrentAppend(t *testing.T) {
	var s StreamRedactor
	r := New(nil, "aa")
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 64 {
				if got := s.Append(r, "aaaa"); strings.Contains(got, "a") {
					t.Errorf("leak: %q", got)
				}
				if n := s.PendingLen(); n > 2 {
					t.Errorf("retained %d bytes", n)
					return
				}
				if got := s.Flush(); strings.Contains(got, "a") {
					t.Errorf("leak: %q", got)
				}
			}
		})
	}
	wg.Wait()
}
