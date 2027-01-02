package a2a_test

// A made agent whose reply was cut off part way, after calls it had asked for.

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/cas"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// cutting is roles whose agents' replies number cut, counted from one, complete
// two calls and then fail; it keeps what the last request of an agent's held.
type cutting struct {
	*roles
	cut []int
	// cutRole, when set, is the role whose reply is cut, in place of cut.
	cutRole string
	// hang, when set, is closed once the calls of a cut reply are taken, of the
	// last of hangs such replies where that is more than one, and each goes on
	// until its request is given up, in place of failing.
	hang  chan struct{}
	hangs int

	mu    sync.Mutex
	asked int
	read  []string
	outs  []string
}

func (m *cutting) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	mark := roleMark.FindStringSubmatch(req.Instructions)
	if mark == nil {
		return m.roles.CreateStream(ctx, req, sink)
	}
	var read, outs []string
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
			read, outs = append(read, "output"), append(outs, it.Output.Text)
		}
	}
	m.mu.Lock()
	m.asked++
	n := m.asked
	m.read, m.outs = read, outs
	m.mu.Unlock()
	if m.cutRole != mark[1] && !slices.Contains(m.cut, n) {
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
		m.mu.Lock()
		m.hangs--
		last := m.hangs <= 0
		m.mu.Unlock()
		if last {
			close(m.hang)
		}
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

// outputs are those the last request of an agent's held.
func (m *cutting) outputs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.outs)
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

// The next message in the same dax, after a reply that failed: the agent reads
// that its calls did not run, and then that it may have asked for more, once.
func TestAMadeAgentHearsOfItsCutReplyInTheSameDax(t *testing.T) {
	t.Parallel()
	model := &cutting{roles: script(map[string][][2]string{"main": {made("builder", "B", ""), sendAgent("builder", "one")}}), cut: []int{1}}
	s, o, _ := rolesSession(t, model)
	answered(t, s, agent.Rules{})
	want := []string{"one", "call", "call", "output", "output", "note"}
	for i, say := range []string{"two", "three"} {
		model.then(map[string][][2]string{"main": {goOn("builder", say)}})
		if i == 1 {
			// As after a restart too: the record holds each once.
			s = reopened(t, s, o, model)
		}
		answered(t, s, agent.Rules{})
		want = append(want, say)
		if got := asNote(model.last()); !slices.Equal(got, want) {
			t.Errorf("at %q the agent read %q, want %q", say, got, want)
		}
		for _, out := range model.outputs() {
			if !strings.Contains(out, "did not run") {
				t.Errorf("at %q the agent read of a call %q, want that it did not run", say, out)
			}
		}
	}
}

// The next message in the same dax, after agent_cancel cut a command that had
// written a file: the agent reads of the command that it may have run.
func TestAMadeAgentReadsOfTheCommandACancelCut(t *testing.T) {
	t.Parallel()
	model := &cutting{roles: script(map[string][][2]string{
		"main": {made("worker", "A", ""), sendAgent("worker", "one")},
		"A":    {{"bash", `{"command":"echo done > marker; exec sleep 300"}`}},
	})}
	s, o, _ := rolesSession(t, model, func(o *agent.Options) { o.Policy.User.Allow = append(o.Policy.User.Allow, "bash") })
	begun(t, s)
	waitUntil(t, "the marker file", func() bool {
		b, err := os.ReadFile(filepath.Join(o.Dir, "marker"))
		return err == nil && len(b) > 0
	})
	model.then(map[string][][2]string{"main": {{daxa2a.AgentCancelTool, `{"agent":"worker","task":"$TASK"}`}}, "A": {}})
	answered(t, s, agent.Rules{})
	model.then(map[string][][2]string{"main": {goOn("worker", "two")}})
	answered(t, s, agent.Rules{})
	if got, want := model.last(), []string{"one", "call", "output", "two"}; !slices.Equal(got, want) {
		t.Fatalf("the agent read %q, want %q", got, want)
	}
	if out := model.outputs()[0]; !strings.Contains(out, "may or may not have taken effect") {
		t.Errorf("the agent read of the command %q, want that it may have run", out)
	}
}

// killed runs the main agent's calls, and then those of each message of later,
// until model hangs in a reply, and is what a dax killed there leaves: the
// session and the options to resume it from a copy of the record, in left.
// Sending to an agent may end the main agent's turn, so a message holds one
// send. The agents of the main agent's first calls are done before the next
// message.
func killed(t *testing.T, model *cutting, later [][][2]string, edit ...func(*agent.Options)) (s *agent.Session, o agent.Options, left string) {
	t.Helper()
	dir, left := t.TempDir(), t.TempDir()
	s, o, _ = rolesSession(t, model, append(edit, func(o *agent.Options) { o.Store = casAt(t, dir) })...)
	begun(t, s)
	if len(later) > 0 {
		rest(t, s)
	}
	for _, calls := range later {
		model.then(map[string][][2]string{"main": calls})
		begun(t, s)
	}
	next(t, model.hang, "reply of the agent's")
	if err := os.CopyFS(left, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	// The sessions may still be written. An entry's objects are written before
	// the log names them, so those are copied once more, after the logs: a log
	// without its objects is nothing a killed dax leaves.
	objects := filepath.Join(left, "objects")
	if err := os.RemoveAll(objects); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(objects, os.DirFS(filepath.Join(dir, "objects"))); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	o.Store = casAt(t, left)
	return s, o, left
}

func casAt(t *testing.T, dir string) *cas.Store {
	t.Helper()
	store, err := cas.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

// agentSessions are the sessions of the agents under the session id, theirs
// among them, by name.
func agentSessions(t *testing.T, store agentsession.Store, id string) map[string]string {
	t.Helper()
	found := map[string]string{}
	var under func(string)
	under = func(id string) {
		for _, e := range readSession(t, store, id).Entries() {
			l, ok := e.(*agentsession.LinkEntry)
			if !ok || l.Rel != agentsession.RelSubsession || l.Session == "" {
				continue
			}
			name, _, _ := strings.Cut(strings.TrimPrefix(l.SpawnID, "peer_"), "_")
			if _, seen := found[name]; !seen {
				found[name] = l.Session
				under(l.Session)
			}
		}
	}
	under(id)
	return found
}

func readSession(t *testing.T, store agentsession.Store, id string) *agentsession.Session {
	t.Helper()
	s, err := store.(agentsession.Reader).Read(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// unended says whether the last run of the session id has no end.
func unended(t *testing.T, store agentsession.Store, id string) bool {
	t.Helper()
	s := readSession(t, store, id)
	run, err := s.OpenRun(s.Leaf())
	if err != nil {
		t.Fatal(err)
	}
	return run != nil
}

// So it does when the dax that ran it died in the middle of the reply, which left
// the agent's run without an end: the resume closes it, before any message to the
// agent, and the record holds what the agent then reads.
func TestAMadeAgentHearsThatDaxDiedInItsReply(t *testing.T) {
	t.Parallel()
	model := &cutting{roles: script(map[string][][2]string{"main": {made("builder", "B", ""), sendAgent("builder", "one")}}), cut: []int{1}, hang: make(chan struct{})}
	s, o, _ := killed(t, model, nil)
	child := agentSessions(t, o.Store, s.ID())["builder"]
	if !unended(t, o.Store, child) {
		t.Fatal("the agent's run had an end before the resume")
	}
	want := []string{"one", "call", "call", "output", "output", "note"}
	for i, say := range []string{"two", "three"} {
		model.then(map[string][][2]string{"main": {goOn("builder", say)}})
		s = reopened(t, s, o, model)
		if i == 0 && unended(t, o.Store, child) {
			t.Error("the resume left the agent's run without an end")
		}
		answered(t, s, agent.Rules{})
		want = append(want, say)
		if got := asNote(model.last()); !slices.Equal(got, want) {
			t.Errorf("at %q the agent read %q, want %q", say, got, want)
		}
	}
}

// A resume closes the run of an agent's agent too. One it cannot resume, held by
// another process, and one whose record does not read are said and passed over:
// the others are closed, and dax starts.
func TestAResumeClosesTheRunsOfAgentsAndPassesOverThoseItCannot(t *testing.T) {
	t.Parallel()
	model := &cutting{roles: script(map[string][][2]string{
		"main": {made("first", "F", ""), sendAgent("first", "hello")},
		"L":    {made("builder", "B", ""), sendAgent("builder", "one")},
	}), cutRole: "B", hang: make(chan struct{}), hangs: 2}
	lead := made("lead", "L", `,"tools":["agent_create","agent_send","ls"]`)
	s, o, left := killed(t, model, [][][2]string{
		{made("held", "B", ""), sendAgent("held", "two")},
		{lead, sendAgent("lead", "go")},
	}, depth(2))
	agents := agentSessions(t, o.Store, s.ID())
	first, held, builder := agents["first"], agents["held"], agents["builder"]
	if !unended(t, o.Store, held) || !unended(t, o.Store, builder) {
		t.Fatalf("the runs of held and builder had ends before the resume: %v", agents)
	}
	// The agents of the main agent are read in the order it made them, theirs
	// after them: first's, then held's, then builder's.
	if err := os.WriteFile(filepath.Join(left, "sessions", first, "header"), []byte("not a header"), 0o600); err != nil {
		t.Fatal(err)
	}
	other := casAt(t, left)
	t.Cleanup(func() { other.Close() })
	if _, err := other.Open(t.Context(), held); err != nil {
		t.Fatal(err)
	}
	log := &logged{}
	o.Log = log.log
	model.then(map[string][][2]string{"main": {}})
	s = reopened(t, s, o, model)
	if unended(t, o.Store, builder) {
		t.Errorf("the run of the agent's agent has no end:\n%s", log)
	}
	if !unended(t, o.Store, held) {
		t.Error("the run of the session another holds was closed")
	}
	for _, want := range []string{
		"the session " + first + " of an agent could not be read",
		"the session " + held + " of an agent was not taken up",
	} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("the person is not told %q:\n%s", want, log)
		}
	}
	if err := other.Close(); err != nil {
		t.Fatal(err)
	}
	reopened(t, s, o, model)
	if unended(t, o.Store, held) {
		t.Errorf("once let go, its run still has no end:\n%s", log)
	}
}

// The same read by the agent of a dax started after the cancel, and of the one
// after that: the command's outcome once each time, and no note, which a run
// that was cancelled has none of.
func TestAMadeAgentReadsAfterARestartOfTheCommandACancelCut(t *testing.T) {
	t.Parallel()
	model := &cutting{roles: script(map[string][][2]string{
		"main": {made("worker", "A", ""), sendAgent("worker", "one")},
		"A":    {{"bash", `{"command":"echo done > marker; exec sleep 300"}`}},
	})}
	s, o, _ := rolesSession(t, model, func(o *agent.Options) {
		o.Store = casAt(t, t.TempDir())
		o.Policy.User.Allow = append(o.Policy.User.Allow, "bash")
	})
	begun(t, s)
	waitUntil(t, "the marker file", func() bool {
		b, err := os.ReadFile(filepath.Join(o.Dir, "marker"))
		return err == nil && len(b) > 0
	})
	model.then(map[string][][2]string{"main": {{daxa2a.AgentCancelTool, `{"agent":"worker","task":"$TASK"}`}}, "A": {}})
	answered(t, s, agent.Rules{})
	want := []string{"one", "call", "output"}
	for _, say := range []string{"two", "three"} {
		s = reopened(t, s, o, model)
		model.then(map[string][][2]string{"main": {goOn("worker", say)}})
		answered(t, s, agent.Rules{})
		want = append(want, say)
		if got := asNote(model.last()); !slices.Equal(got, want) {
			t.Fatalf("the agent read %q, want %q", got, want)
		}
		if outs := model.outputs(); len(outs) != 1 || !strings.Contains(outs[0], "may or may not have taken effect") {
			t.Errorf("the agent read of the command %q, want once that it may have run", outs)
		}
	}
}
