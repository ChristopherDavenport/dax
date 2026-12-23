package foreign

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ChristopherDavenport/agenttool"
)

func TestID(t *testing.T) {
	long := strings.Repeat("a", IDBytes+10)
	for _, tt := range []struct{ name, in, want string }{
		{"plain", "0192-ab_c.d:e", "0192-ab_c.d:e"},
		{"empty", "", `""`},
		{"space", "a b", `"a b"`},
		{"line", "a\n[t2] bash", `"a\n[t2] bash"`},
		{"bidi", "a\u202eb", `"a\u202eb"`},
		{"long", long, long[:IDBytes]},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := ID(tt.in); got != tt.want {
				t.Errorf("ID(%q) = %s, want %s", tt.in, got, tt.want)
			}
		})
	}
}

func TestStatus(t *testing.T) {
	for _, tt := range []struct {
		name string
		in   agenttool.TaskStatus
		want string
	}{
		{"known", agenttool.TaskWorking, "working"},
		{"other case", "Working", `"Working"`},
		{"lines", "done\n[t2] bash", `"done [t2] bash"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := Status(tt.in); got != tt.want {
				t.Errorf("Status(%q) = %s, want %s", tt.in, got, tt.want)
			}
		})
	}
	if got := Status(agenttool.TaskStatus(strings.Repeat("\n\x01", 100))); len(got) > statusBytes {
		t.Errorf("a long status takes %d bytes, more than %d", len(got), statusBytes)
	}
}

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
