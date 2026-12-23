package redact

import (
	"strings"
	"sync"
	"testing"
)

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
	out.WriteString(s.Flush(r))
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
				if got := s.Flush(r); strings.Contains(got, "a") {
					t.Errorf("leak: %q", got)
				}
			}
		})
	}
	wg.Wait()
}
