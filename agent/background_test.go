package agent

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/cas"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/openresponses/echo"

	"github.com/ChristopherDavenport/dax/extension"
)

// heard is the echo model, keeping each request's input.
type heard struct {
	echo.Adapter
	mu   sync.Mutex
	seen [][]openresponses.Item
}

func (m *heard) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	m.mu.Lock()
	m.seen = append(m.seen, req.Input)
	m.mu.Unlock()
	return m.Adapter.CreateStream(ctx, req, sink)
}

// requests is how many requests the model has had.
func (m *heard) requests() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.seen)
}

// notes are the background notes in request n's input, in order, and
// whether the input ends with one. The first request of a run is the
// one its input ends.
func (m *heard) notes(n int) (notes []string, last bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	in := m.seen[n]
	for i, it := range in {
		if t := noteText(it); t != "" {
			notes = append(notes, t)
			last = i == len(in)-1
		}
	}
	return notes, last
}

// noteText is it's text when it is a background note.
func noteText(it openresponses.Item) string {
	it, _ = agentturn.Unhide(it)
	if msg, ok := it.(*openresponses.Message); ok && strings.HasPrefix(msg.Text(), noteHead) {
		return msg.Text()
	}
	return ""
}

// moves is a list of work in motion a test sets.
type moves struct {
	mu    sync.Mutex
	items []extension.Moving
}

func (l *moves) set(items ...extension.Moving) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.items = items
}

func (l *moves) list() []extension.Moving {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.items)
}

// What is in motion is told in one hidden note at the end of the input
// that starts a run: none while idle, one when work runs, not again on
// the next run while the set is the same, again once it changes, and on
// a delivery that starts a run. The record keeps each note hidden, and
// the terminal client's view does not show it.
func TestTheModelIsToldWhatItHasRunningWhenItChanges(t *testing.T) {
	ctx := context.Background()
	model := &heard{}
	o := options(t, model)
	procs, subs := &moves{}, &moves{}
	o.Extensions = append(slices.Clone(o.Extensions),
		extension.Extension{Name: "procs", Kit: func(e extension.Env) ([]agentkit.Option, error) {
			e.InMotion(procs.list)
			return nil, nil
		}},
		extension.Extension{Name: "subs", Kit: func(e extension.Env) ([]agentkit.Option, error) {
			e.InMotion(subs.list)
			return nil, nil
		}},
	)
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	prompt := func() ([]string, bool) {
		t.Helper()
		n := model.requests()
		if _, err := promptOn(ctx, s, "hi", nil); err != nil {
			t.Fatal(err)
		}
		return model.notes(n)
	}

	if notes, _ := prompt(); len(notes) != 0 {
		t.Errorf("idle, a note was sent: %q", notes)
	}
	if got := s.InMotion(); got != nil {
		t.Errorf("idle, in motion = %+v", got)
	}

	at := time.Date(2026, 12, 5, 14, 3, 9, 0, time.Local)
	procs.set(extension.Moving{Kind: "process", ID: "1", What: "go test ./...\n  -run X", Started: at, State: "running"})
	subs.set(extension.Moving{Kind: "sub-agent", ID: "task-2", What: "task: find " + strings.Repeat("x", 200), Started: at.Add(time.Minute)})
	notes, last := prompt()
	want := noteHead + "\n" +
		`- process 1 "go test ./... -run X" since 14:03:09` + "\n" +
		`- sub-agent task-2 "task: find ` + strings.Repeat("x", 80-1-len("task: find ")) + `…" since 14:04:09`
	if len(notes) != 1 || notes[0] != want || !last {
		t.Fatalf("with work running, notes = %q (last of the input: %v), want one, last:\n%s", notes, last, want)
	}

	if again, _ := prompt(); len(again) != 1 {
		t.Errorf("nothing changed, yet the note was sent again: %q", again)
	}

	procs.set()
	subs.set(extension.Moving{Kind: "sub-agent", ID: "task-2", What: "task", Started: at, State: "waiting"})
	notes, last = prompt()
	if len(notes) != 2 || notes[1] != noteHead+"\n"+`- sub-agent task-2 "task" since 14:03:09 (waiting)` || !last {
		t.Errorf("after the set changed, notes = %q (last: %v)", notes, last)
	}

	subs.set()
	if notes, _ := prompt(); len(notes) != 2 {
		t.Errorf("after the work ended, notes = %q", notes)
	}

	// A delivery with no run going starts one, and tells a new set.
	procs.set(extension.Moving{Kind: "process", ID: "3", What: "make check", Started: at})
	n := model.requests()
	if _, _, err := s.Deliver(ctx, openresponses.UserText("process 2 exited")); err != nil {
		t.Fatal(err)
	}
	waitCond(t, "the delivered run to end", func() bool { return idle(s) })
	notes, last = model.notes(n)
	if len(notes) != 3 || notes[2] != noteHead+"\n"+`- process 3 "make check" since 14:03:09` || !last {
		t.Errorf("a delivery's run: notes = %q (last: %v)", notes, last)
	}

	id := s.ID()
	s.Close()
	entries := record(t, o, id)
	var recorded int
	for _, e := range entries {
		ie, ok := e.(*agentsession.ItemEntry)
		if !ok || noteText(ie.Item) == "" {
			continue
		}
		recorded++
		if ie.Visible == nil || *ie.Visible {
			t.Errorf("a note is recorded visible: %q", noteText(ie.Item))
		}
	}
	if recorded != 3 {
		t.Errorf("recorded notes = %d, want 3", recorded)
	}
	st, err := cas.Open(o.Root)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	read, err := st.Read(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	shown := func(opts ...view.Option) int {
		v := view.New(opts...)
		v.Record(agentsession.Change{Kind: agentsession.Snapshot, Session: read})
		n := 0
		for _, r := range v.Model().Rows {
			if r.Item != nil && noteText(r.Item) != "" {
				n++
			}
		}
		return n
	}
	if n := shown(); n != 0 {
		t.Errorf("the view shows %d notes", n)
	}
	if n := shown(view.WithHidden()); n != 3 {
		t.Errorf("the view showing hidden items shows %d notes, want 3", n)
	}
}

// A task ID a remote agent chose is quoted in the note, on its one line.
func TestTheBackgroundNoteQuotesARemotesID(t *testing.T) {
	at := time.Date(2026, 12, 5, 14, 3, 9, 0, time.Local)
	got := backgroundText([]extension.Moving{{Kind: "peer", ID: hostileID, What: "painter/main", Started: at}})
	want := noteHead + "\n- peer " + strconv.Quote(hostileID) + ` "painter/main" since 14:03:09`
	if got != want {
		t.Errorf("note = %q, want %q", got, want)
	}
}
