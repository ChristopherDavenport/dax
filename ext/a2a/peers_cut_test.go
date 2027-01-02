package a2a_test

// A made agent whose reply was cut off part way, after calls it had asked for.

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentsession/cas"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
)

// cutting is roles whose agents' replies number cut, counted from one, complete
// two calls and then fail; it keeps what the last request of an agent's held.
type cutting struct {
	*roles
	cut []int
	// hang, when set, is closed once the calls of a cut reply are taken, and the
	// reply goes on until its request is given up, in place of failing.
	hang chan struct{}

	mu    sync.Mutex
	asked int
	read  []string
}

func (m *cutting) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if !roleMark.MatchString(req.Instructions) {
		return m.roles.CreateStream(ctx, req, sink)
	}
	var read []string
	for _, it := range sentInput(req) {
		switch it := it.(type) {
		case *openresponses.Message:
			switch it.Role {
			case openresponses.RoleUser:
				read = append(read, it.Text())
			case openresponses.RoleDeveloper:
				read = append(read, "note: "+it.Text())
			}
		case *openresponses.FunctionCall:
			read = append(read, "call")
		case *openresponses.FunctionCallOutput:
			read = append(read, "output")
		}
	}
	m.mu.Lock()
	m.asked++
	n := m.asked
	m.read = read
	m.mu.Unlock()
	if !slices.Contains(m.cut, n) {
		return m.roles.CreateStream(ctx, req, sink)
	}
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	for range 2 {
		c, err := em.FunctionCall("", "ls")
		if err != nil {
			return err
		}
		if err := c.Arguments(`{}`); err != nil {
			return err
		}
		if err := c.Close(); err != nil {
			return err
		}
	}
	if m.hang != nil {
		// Opening one more item returns once the calls before it have been
		// taken: events are delivered one at a time.
		if _, err := em.FunctionCall("", "ls"); err != nil {
			return err
		}
		close(m.hang)
		<-ctx.Done()
		return ctx.Err()
	}
	return &openresponses.Error{StatusCode: 400, Message: "the stream broke"}
}

func (m *cutting) last() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.read)
}

// cutNote begins the note of a reply cut off, as cutting.read shows it.
const cutNote = "note: The response that made these calls was cut off as it was being written. "

// asNote is read with that note shown as "note".
func asNote(read []string) []string {
	for i, line := range read {
		if strings.HasPrefix(line, cutNote) {
			read[i] = "note"
		}
	}
	return read
}

// A made agent reads, after the outputs of the calls of a reply that was cut off,
// that it may have asked for more: once, at its message after a resume and at
// those after that, also across a second resume, and for each reply that was cut.
func TestAMadeAgentHearsAfterAResumeThatItsReplyWasCut(t *testing.T) {
	t.Parallel()
	// step is a message to the agent, after a resume or without one, and what the
	// agent reads at it: the note is shown as "note".
	type step struct {
		say    string
		resume bool
		reads  []string
	}
	calls := []string{"call", "call", "output", "output", "note"}
	first := append(append([]string{"one"}, calls...), "two")
	for name, tc := range map[string]struct {
		cut   []int
		steps []step
	}{
		"one reply cut": {cut: []int{1}, steps: []step{
			{"two", true, first},
			{"three", false, append(slices.Clone(first), "three")},
			{"four", true, append(slices.Clone(first), "three", "four")},
			{"five", true, append(slices.Clone(first), "three", "four", "five")},
		}},
		"the next reply cut too": {cut: []int{1, 2}, steps: []step{
			{"two", true, first},
			{"three", true, append(append(slices.Clone(first), calls...), "three")},
			{"four", true, append(append(slices.Clone(first), calls...), "three", "four")},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			model := &cutting{roles: script(map[string][][2]string{"main": {made("builder", "B", ""), sendAgent("builder", "one")}}), cut: tc.cut}
			s, o, _ := rolesSession(t, model)
			out := answered(t, s, agent.Rules{})
			if len(out) != 2 || !strings.Contains(out[1], "the stream broke") {
				t.Fatalf("the message to the agent came to %q, want its reply cut", out)
			}
			for _, st := range tc.steps {
				model.then(map[string][][2]string{"main": {goOn("builder", st.say)}})
				if st.resume {
					s = reopened(t, s, o, model)
				}
				answered(t, s, agent.Rules{})
				if got := asNote(model.last()); !slices.Equal(got, st.reads) {
					t.Errorf("at %q the agent read %q, want %q", st.say, got, st.reads)
				}
			}
		})
	}
}

// So it does when the dax that ran it died in the middle of the reply, which left
// the agent's run without an end: its record is resumed before it is read, once,
// and holds what it then says.
func TestAMadeAgentHearsThatDaxDiedInItsReply(t *testing.T) {
	t.Parallel()
	model := &cutting{roles: script(map[string][][2]string{"main": {made("builder", "B", ""), sendAgent("builder", "one")}}), cut: []int{1}, hang: make(chan struct{})}
	dir, left := t.TempDir(), t.TempDir()
	open := func(dir string) *cas.Store {
		store, err := cas.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
	s, o, _ := rolesSession(t, model, func(o *agent.Options) { o.Store = open(dir) })
	begun(t, s)
	next(t, model.hang, "reply of the agent's")
	// What a process killed here leaves.
	if err := os.CopyFS(left, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	o.Store = open(left)
	want := []string{"one", "call", "call", "output", "output", "note"}
	at := ""
	for _, say := range []string{"two", "three"} {
		model.then(map[string][][2]string{"main": {goOn("builder", say)}})
		s = reopened(t, s, o, model)
		out := answered(t, s, agent.Rules{})
		at = contextOf(t, out[len(out)-1])
		want = append(want, say)
		if got := asNote(model.last()); !slices.Equal(got, want) {
			t.Errorf("at %q the agent read %q, want %q", say, got, want)
		}
	}
	child := childOf(t, o.Store, s.ID(), at)
	runs, err := child.Runs(child.Leaf())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range runs {
		if r.End == nil {
			t.Errorf("the run %s of the agent's has no end", r.RunID())
		}
	}
}
