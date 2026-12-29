// Package foreign cuts and quotes what a remote agent or server chose for a text
// the model reads outside any markers. A task's ID, status and what it is about are
// written by agentturn's tools/tasks.
package foreign

import (
	"strconv"
	"unicode/utf8"
)

// Quote is s quoted, cut at a character until it takes at most n bytes, n
// being at least 2.
func Quote(s string, n int) string {
	q := strconv.Quote(s)
	for c := min(len(s), n); len(q) > n && c > 0; {
		c--
		q = strconv.Quote(Cut(s, c))
	}
	return q
}

// Cut is s cut to at most n bytes at a character.
func Cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
