package foreign

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestQuoteAndCut(t *testing.T) {
	for _, s := range []string{"", "plain", strings.Repeat("é", 50), strings.Repeat("\x01", 50), strings.Repeat(`"`, 50)} {
		for n := 2; n < 70; n++ {
			q := Quote(s, n)
			if len(q) > n || !strings.HasPrefix(q, `"`) || !strings.HasSuffix(q, `"`) || !utf8.ValidString(q) {
				t.Fatalf("Quote(%q, %d) = %s", s, n, q)
			}
			if c := Cut(s, n); len(c) > n || !strings.HasPrefix(s, c) || !utf8.ValidString(c) {
				t.Fatalf("Cut(%q, %d) = %q", s, n, c)
			}
		}
	}
}
