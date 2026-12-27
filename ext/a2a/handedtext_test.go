//go:build oldroute

package a2a

import (
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
)

// The call's words stand in place of the library's note, and what the library
// says ahead of it is kept.
func TestHandedTextKeepsWhatIsAheadOfTheNote(t *testing.T) {
	const note = "[agent \"p\" has the message; cancelling this call's task stops it.]"
	const lost = "[the question agent \"p\" asked earlier is no longer waiting (it expired): this message started a new exchange.]"
	for _, tc := range []struct{ said, kept string }{
		{note, ""},
		{"mixing\n\n" + note, "mixing"},
		{lost + "\n" + note, lost},
		{lost + "\n" + "mixing\n\n" + note, lost + "\nmixing"},
	} {
		res := agenttool.Result{Task: namedTask{id: "t1"}}
		res.Output.Text = tc.said
		handedText(&res, "p", "main")
		words, kept, _ := strings.Cut(res.Output.Text, "\n\n")
		if !strings.HasPrefix(words, "The message to the peer p, conversation main") || kept != tc.kept {
			t.Errorf("of %q: kept %q, want %q (%q)", tc.said, kept, tc.kept, words)
		}
	}
}
