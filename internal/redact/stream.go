package redact

import (
	"strings"
	"sync"
)

// StreamRedactor holds a possible credential prefix between chunks. Use one
// per stream, passing the current redactor so newly acquired tokens are masked.
type StreamRedactor struct {
	mu      sync.Mutex
	pending string
	// masked bytes at the start of pending already have a marker in the output.
	// Keep them only to recognize matches that overlap the previous one.
	masked int
}

func (s *StreamRedactor) PendingLen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pending)
}

func (s *StreamRedactor) Append(r Redactor, text string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	secrets := r.secrets()
	text = s.pending + text
	cut := len(text) - secretPrefixLen(text, secrets)
	return s.emit(text, cut, secretRanges(text, secrets))
}

// Flush masks any incomplete credential prefix before closing the stream.
func (s *StreamRedactor) Flush(r Redactor) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	secrets := r.secrets()
	ranges := secretRanges(s.pending, secrets)
	start := len(s.pending) - secretPrefixLen(s.pending, secrets)
	if n := len(ranges); n > 0 {
		start = max(start, ranges[n-1][1])
	}
	if start < len(s.pending) {
		ranges = append(ranges, [2]int{start, len(s.pending)})
	}
	return s.emit(s.pending, len(s.pending), ranges)
}

// emit writes up to cut, including a marker for a match crossing it. The cut
// never moves back, even if overlapping matches span the entire stream.
func (s *StreamRedactor) emit(text string, cut int, ranges [][2]int) string {
	var out strings.Builder
	pos := s.masked
	for _, span := range ranges {
		if span[0] >= cut {
			break
		}
		if span[0] >= pos {
			out.WriteString(text[pos:span[0]])
			out.WriteString("[REDACTED]")
		}
		pos = max(pos, span[1])
	}
	if pos < cut {
		out.WriteString(text[pos:cut])
	}
	s.masked = max(0, pos-cut)
	s.pending = strings.Clone(text[cut:])
	return out.String()
}

// secretPrefixLen returns the length of the longest suffix of text that is a
// proper prefix of a secret.
func secretPrefixLen(text string, secrets []string) int {
	longest := 0
	for _, secret := range secrets {
		for n := min(len(secret)-1, len(text)); n > longest; n-- {
			if strings.HasSuffix(text, secret[:n]) {
				longest = n
				break
			}
		}
	}
	return longest
}
