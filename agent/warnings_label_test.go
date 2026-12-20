package agent

import (
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/dax/internal/render"
)

// The tests here share the package's one line state, so none runs in
// parallel with another.

// captureWarnings sends the warnings to a buffer until the test ends.
func captureWarnings(t *testing.T) *syncBuffer {
	t.Helper()
	var b syncBuffer
	t.Cleanup(CaptureWarnings(&b))
	return &b
}

// A write is one writer's, labelled or not.
type say struct {
	label string // "" is unlabelled
	text  string
	clean bool // through render.CleanWriter, as a process's text is
}

func TestWarningsLabelsEveryLineItWrites(t *testing.T) {
	for _, tc := range []struct {
		name  string
		steps []say
		want  string
	}{
		{"one line", []say{{"mcp a", "hello\n", false}}, "mcp a: hello\n"},
		{"several writes", []say{{"mcp a", "one\n", false}, {"mcp a", "two\n", false}}, "mcp a: one\nmcp a: two\n"},
		{"several lines in a write", []say{{"mcp a", "one\ntwo\nthree\n", false}}, "mcp a: one\nmcp a: two\nmcp a: three\n"},
		{"a blank line is labelled", []say{{"mcp a", "one\n\ntwo\n", false}}, "mcp a: one\nmcp a: \nmcp a: two\n"},
		{"a partial line continued by its writer", []say{{"mcp a", "par", false}, {"mcp a", "tial\nnext\n", false}}, "mcp a: partial\nmcp a: next\n"},
		{"a partial line then a newline alone", []say{{"mcp a", "par", false}, {"mcp a", "\n", false}}, "mcp a: par\n"},
		{"another writer after an open line", []say{{"mcp a", "par", false}, {"mcp b", "other\n", false}, {"mcp a", "tial\n", false}}, "mcp a: par\nmcp b: other\nmcp a: tial\n"},
		{"two writers' partial lines", []say{{"mcp a", "x", false}, {"mcp b", "y", false}, {"mcp a", "z\n", false}}, "mcp a: x\nmcp b: y\nmcp a: z\n"},
		{"an unlabelled write ends an open line", []say{{"mcp a", "par", false}, {"", "dax: note\n", false}, {"mcp a", "tial\n", false}}, "mcp a: par\ndax: note\nmcp a: tial\n"},
		{"an unlabelled write is as it is", []say{{"", "dax: note\n", false}, {"", "again", false}, {"", " and on\n", false}}, "dax: note\nagain and on\n"},
		{"a labelled write after an unlabelled open line", []say{{"", "dax: par", false}, {"mcp a", "x\n", false}}, "dax: par\nmcp a: x\n"},
		{"an empty write writes nothing", []say{{"mcp a", "", false}, {"", "", false}}, ""},
		{"a carriage return cannot start an unlabelled line", []say{{"mcp a", "ok\rfake: line\n", true}}, "mcp a: okfake: line\n"},
		{"an escape cannot move the cursor", []say{{"mcp a", "\x1b[2K\x1b[1Gfake: line\n", true}}, "mcp a: [2K[1Gfake: line\n"},
		{"a bidi override is dropped", []say{{"mcp a", "a\u202eb\n", true}}, "mcp a: ab\n"},
		{"a tab stays", []say{{"mcp a", "a\tb\n", true}}, "mcp a: a\tb\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := captureWarnings(t)
			// A writer of its own for each label, as each process has.
			writers := map[string]io.Writer{}
			for _, s := range tc.steps {
				key := fmt.Sprintf("%s/%v", s.label, s.clean)
				w, ok := writers[key]
				if !ok {
					w = warnings{label: s.label}
					if s.clean {
						w = render.CleanWriter(w)
					}
					writers[key] = w
				}
				if _, err := io.WriteString(w, s.text); err != nil {
					t.Fatal(err)
				}
			}
			if got.String() != tc.want {
				t.Errorf("held %q, want %q", got.String(), tc.want)
			}
		})
	}
}

// LabelledWarnings is the exported writer of the same kind.
func TestLabelledWarningsLabelsWhatItWrites(t *testing.T) {
	got := captureWarnings(t)
	fmt.Fprintln(LabelledWarnings("box"), "a")
	fmt.Fprintf(Warnings(), "dax: b\n")
	if got.String() != "box: a\ndax: b\n" {
		t.Errorf("held %q", got.String())
	}
}

// A line a writer left open is ended on the writer that took it when the
// writers change, and never continues on the next.
func TestCaptureWarningsEndsAnOpenLineOnTheOldWriter(t *testing.T) {
	var old, next syncBuffer
	restore := CaptureWarnings(&old)
	t.Cleanup(restore)
	fmt.Fprint(warnings{label: "mcp a"}, "par")
	restore2 := CaptureWarnings(&next)
	fmt.Fprint(warnings{label: "mcp a"}, "tial\n")
	if old.String() != "mcp a: par\n" {
		t.Errorf("the old writer got %q", old.String())
	}
	if next.String() != "mcp a: tial\n" {
		t.Errorf("the new writer got %q", next.String())
	}
	// And back: an open line on the new writer ends there.
	fmt.Fprint(warnings{label: "mcp b"}, "open")
	restore2()
	if next.String() != "mcp a: tial\nmcp b: open\n" {
		t.Errorf("the new writer got %q", next.String())
	}
	fmt.Fprint(warnings{label: "mcp b"}, "more\n")
	if !strings.HasSuffix(old.String(), "mcp b: more\n") {
		t.Errorf("after the restore the old writer got %q", old.String())
	}
}
