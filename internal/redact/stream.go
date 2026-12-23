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
	text = s.pending + text
	spans, pending := matchSecrets(text, r.secrets(), nil, true)
	return s.emit(text, len(text)-pending, spans)
}

// Flush masks the prefix retained by Append even if its scope has closed.
func (s *StreamRedactor) Flush() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	needsMarker := s.pending != "" && s.masked == 0
	s.pending, s.masked = "", 0
	if needsMarker {
		return "[REDACTED]"
	}
	return ""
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
