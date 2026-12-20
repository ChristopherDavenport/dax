package agent

import (
	"bytes"
	"io"
	"os"
	"sync"

	"github.com/ChristopherDavenport/agentsession/cas"

	"github.com/ChristopherDavenport/dax/internal/private"
)

// stderr is where dax warns, swapped by CaptureWarnings under
// stderrMu; dax writes to it through warnings. The same mutex holds the
// state of the line being written (lineOpen, lineBy), so each write lands
// whole and a line never continues across writers.
var (
	stderrMu sync.Mutex
	stderr   io.Writer = os.Stderr
	// lineOpen says a line was started and not ended with a newline, and
	// lineBy who started it: a label, or "" for an unlabelled write.
	lineOpen bool
	lineBy   string
)

// warnings writes to where dax warns at the time of each write, not
// where it warned when the writer was made: the standard error of a
// process started before a front took the screen (the executor's
// launcher) is then held with the front's other warnings.
//
// With a label, every line it writes starts with the label and ": ",
// whoever wrote the text: the person reads who a line comes from, and a
// process cannot start a line without ours. Its text must be cleaned
// first (render.CleanWriter), so a carriage return or an escape cannot
// make a line start of its own. A line one writer left open is ended
// before another writer's text, and the continuation, if there is one,
// starts with its label again. The zero value writes as it is.
type warnings struct{ label string }

func (l warnings) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	stderrMu.Lock()
	defer stderrMu.Unlock()
	var out []byte
	// An unlabelled line that was left open goes on as it always did.
	if lineOpen && l.label != lineBy {
		out = append(out, '\n')
		lineOpen = false
	}
	if l.label == "" {
		out = append(out, p...)
		lineOpen, lineBy = p[len(p)-1] != '\n', ""
	} else {
		rest := p
		for len(rest) > 0 {
			if !lineOpen {
				out = append(out, l.label...)
				out = append(out, ':', ' ')
			}
			n := bytes.IndexByte(rest, '\n') + 1
			if n == 0 {
				n = len(rest)
			}
			out = append(out, rest[:n]...)
			lineOpen = rest[n-1] != '\n'
			rest = rest[n:]
		}
		lineBy = l.label
	}
	if _, err := stderr.Write(out); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Warnings is where dax warns, at the time of each write: standard
// error, or what CaptureWarnings sends them to while a front has the
// screen. A program warns there about what it runs beside a session
// (dax's own: the hub a session hosts for its workspace, whose
// connects, drops and refusals it reports), so its lines are held and
// shown with the session's and never written under a front.
func Warnings() io.Writer { return warnings{} }

// LabelledWarnings is Warnings with every line it writes starting with
// label and ": ", so the person reads who wrote it. It is exported for
// the root package's own processes and notes (the box server, the
// hub's log, the checks notes), which are labelled as the session's MCP
// servers and executor are: nothing a process writes starts a line
// without a label of ours. What it writes is not cleaned; give it text
// that is, or wrap it in render.CleanWriter, and clean the label
// (view.CleanLine) when it is not a constant.
func LabelledWarnings(label string) io.Writer { return warnings{label: label} }

// endLine ends the line left open, on w, the writer that took it, so a
// line never continues on another one. The caller holds stderrMu.
func endLine(w io.Writer) {
	if lineOpen {
		_, _ = w.Write([]byte{'\n'})
		lineOpen, lineBy = false, ""
	}
}

// CaptureWarnings sends the warnings dax writes to w instead of
// standard error until what it returns is called. A front that takes
// the screen (the terminal client) collects them while it opens the
// session, to show before it does, and while it has the screen, to
// show after. They are what dax notes about the store and the session,
// what the extensions dax ships warn about, and what the executor's
// launcher and the MCP servers write to their standard error, cleaned
// and labelled. w may be written to from several goroutines at once,
// and must not write to the warnings itself. A line left unfinished
// when the writer changes is ended on the old one.
func CaptureWarnings(w io.Writer) (restore func()) {
	stderrMu.Lock()
	old := stderr
	endLine(old)
	stderr = w
	stderrMu.Unlock()
	undo := private.Capture(w)
	return func() {
		undo()
		stderrMu.Lock()
		endLine(stderr)
		stderr = old
		stderrMu.Unlock()
	}
}

// openStore opens the session store for writing, creating its root
// private.
func openStore(root string, opts ...cas.Option) (*cas.Store, error) {
	if err := private.SecureDir(root); err != nil {
		return nil, err
	}
	return cas.Open(root, opts...)
}
