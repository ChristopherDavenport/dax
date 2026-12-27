package agent

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// A problem a checkout read reports can carry the box's git stderr, which
// a hostile box writes at will. What the log gets is cleaned: an escape
// sequence (an OSC 52 clipboard write, say) reaches it without its ESC or
// BEL, and the text around it is kept.
func TestACheckoutProblemIsCleanedBeforeItIsLogged(t *testing.T) {
	t.Parallel()
	const osc52 = "\x1b]52;c;ZXZpbA==\x07"
	cases := []struct {
		name   string
		format string
		args   []any
		keeps  []string
	}{
		{
			name:   "git's stderr in a read's error",
			format: "dax: could not read the checkout at %s: %v",
			args:   []any{"repo", errors.New("fatal: " + osc52 + "bad object")},
			keeps:  []string{"dax: could not read the checkout at repo: fatal:", "bad object"},
		},
		{
			name:   "a plain problem is logged as it was",
			format: "dax: git is not installed in the workspace, so the record follows no checkouts",
			args:   nil,
			keeps:  []string{"dax: git is not installed in the workspace, so the record follows no checkouts"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			s := &Session{opts: Options{Log: func(format string, args ...any) {
				got = append(got, fmt.Sprintf(format, args...))
			}}}
			s.checkoutSay("key", tc.format, tc.args...)
			if len(got) != 1 {
				t.Fatalf("logged %q, want one line", got)
			}
			line := got[0]
			if strings.ContainsAny(line, "\x1b\x07") {
				t.Errorf("the log got a control byte: %q", line)
			}
			for _, want := range tc.keeps {
				if !strings.Contains(line, want) {
					t.Errorf("the log %q lost %q", line, want)
				}
			}
		})
	}
}
