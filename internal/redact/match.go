package redact

import (
	"regexp"
	"slices"
	"strings"
)

// matchSecrets merges overlapping credential and diagnostic matches. For a
// stream it also returns the longest unfinished prefix at the end of text.
func matchSecrets(text string, secrets []string, spans [][2]int, stream bool) ([][2]int, int) {
	longest := 0
	for _, secret := range secrets {
		if !stream && len(secret) > len(text) {
			continue
		}
		first := len(spans)
		record := func(start int) {
			end := start + len(secret)
			// In complete diagnostics, match short credentials as standalone
			// values so a secret like R does not corrupt RequestId. A stream
			// can split at any byte and always masks the exact sequence.
			if !stream && len(secret) < 4 && !standalone(text, start, end) {
				return
			}
			// Matches of one secret arrive in order. Coalesce repetitions
			// before sorting across different credentials.
			if n := len(spans); n > first && start < spans[n-1][1] {
				spans[n-1][1] = end
				return
			}
			spans = append(spans, [2]int{start, end})
		}
		// Bound the cost of rescanning overlaps for ordinary, short tokens.
		if len(secret) > 128 {
			longest = max(longest, matchLongSecret(text, secret, record))
			continue
		}
		for start := 0; ; start++ {
			i := strings.Index(text[start:], secret)
			if i < 0 {
				break
			}
			start += i
			record(start)
		}
		if stream {
			for n := min(len(secret)-1, len(text)); n > longest; n-- {
				if strings.HasSuffix(text, secret[:n]) {
					longest = n
					break
				}
			}
		}
	}
	slices.SortFunc(spans, func(a, b [2]int) int { return a[0] - b[0] })
	merged := spans[:0]
	for _, span := range spans {
		if n := len(merged); n > 0 && span[0] < merged[n-1][1] {
			merged[n-1][1] = max(merged[n-1][1], span[1])
		} else {
			merged = append(merged, span)
		}
	}
	return merged, longest
}

// A quoted newline or URL-escaped slash is also a value boundary, even
// though its encoded form ends with a letter or digit.
var escapedBoundary = regexp.MustCompile(`(?:%[0-9a-fA-F]{2}|\\(?:[abfnrtv]|x[0-9a-fA-F]{2}|u[0-9a-fA-F]{4}))$`)

func standalone(text string, start, end int) bool {
	return !wordByte(text, end) && (!wordByte(text, start-1) || escapedBoundary.MatchString(text[max(0, start-6):start]))
}

func wordByte(text string, i int) bool {
	if i < 0 || i >= len(text) {
		return false
	}
	c := text[i]
	return c == '_' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
}

// Knuth-Morris-Pratt finds all overlapping matches and the remaining proper
// prefix in one pass. A short write only needs the corresponding table prefix.
func matchLongSecret(text, secret string, record func(int)) int {
	if !strings.Contains(text, secret[:1]) {
		return 0
	}
	if len(text) < len(secret) && strings.HasPrefix(secret, text) {
		return len(text)
	}
	prefix := make([]int, min(len(text), len(secret)))
	advance := func(n int, b byte) int {
		for n > 0 && secret[n] != b {
			n = prefix[n-1]
		}
		if secret[n] == b {
			n++
		}
		return n
	}
	for i := 1; i < len(prefix); i++ {
		prefix[i] = advance(prefix[i-1], secret[i])
	}
	n := 0
	for i := range len(text) {
		n = advance(n, text[i])
		if n == len(secret) {
			record(i + 1 - n)
			n = prefix[n-1]
		}
	}
	return n
}
