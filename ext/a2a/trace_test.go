package a2a_test

// Whatever a model was sent that another model wrote can be followed back to
// where that one wrote it. The oracle is the words, not the links: every model
// says words of its own (WORD-, ASK-), and an entry that holds such words of
// another's must lead, by agentsession's Trace, to the entry of the session
// where they were written, or, for an agent elsewhere, to its url, task and
// context.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/a2aproject/a2a-go/a2a"
	"github.com/a2aproject/a2a-go/a2asrv"
	"github.com/a2aproject/a2a-go/a2asrv/eventqueue"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// ownWords are the words by which the tests know who wrote what. They are
// looked for in JSON, where a line's first may stand behind the n of its \n.
var ownWords = regexp.MustCompile(`(?:WORD|ASK)-[A-Za-z0-9]+`)

// traceWords are the words of a record's writer that Trace is given.
var traceWords = agentsession.TraceWords{Claims: []string{"a2a-mcp:reached"}, Callers: []string{"a2a"}}

// trails are the sessions of one main session, itself first, by id.
type trails struct {
	store agentsession.Store
	all   []*agentsession.Session
	names map[string]string
}

// trailsOf reads the main session id and every session a link of the host's
// own leads to.
func trailsOf(t *testing.T, store agentsession.Store, id string) *trails {
	t.Helper()
	tr := &trails{store: store, names: map[string]string{id: "main"}}
	for ids := []string{id}; len(ids) > 0; ids = ids[1:] {
		s, err := store.Open(t.Context(), ids[0])
		if err != nil {
			t.Fatal(err)
		}
		tr.all = append(tr.all, s)
		for _, e := range s.Entries() {
			l, ok := e.(*agentsession.LinkEntry)
			if !ok || l.URL != "" || l.SpawnID == "" || tr.names[l.Session] != "" {
				continue
			}
			name, _, _, ok := daxa2a.ParseSpawnID(l.SpawnID)
			if !ok {
				name = l.SpawnID
			}
			tr.names[l.Session] = name
			ids = append(ids, l.Session)
		}
	}
	return tr
}

func (tr *trails) trace(t *testing.T, s *agentsession.Session, entry string) []agentsession.TraceStep {
	t.Helper()
	steps, err := agentsession.Trace(s, entry, func(id string) (*agentsession.Session, error) {
		s, err := tr.store.Open(t.Context(), id)
		if errors.Is(err, agentsession.ErrNoSession) {
			return nil, nil
		}
		return s, err
	}, traceWords)
	if err != nil {
		t.Fatal(err)
	}
	return steps
}

func wordsIn(t *testing.T, it openresponses.Item) (out []string) {
	t.Helper()
	b, err := json.Marshal(it)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range ownWords.FindAllString(string(b), -1) {
		if !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

// kindOf is how an item came to a session over path: an output names its tool.
func kindOf(path []agentsession.Entry, it openresponses.Item) string {
	if _, ok := agenttool.EventOf(it); ok {
		return "event"
	}
	o, ok := it.(*openresponses.FunctionCallOutput)
	if !ok {
		return "message"
	}
	of := ""
	for _, e := range path {
		if c, ok := e.(*agentsession.ItemEntry); ok {
			if c, ok := c.Item.(*openresponses.FunctionCall); ok && c.CallID == o.CallID {
				of = c.Name
			}
		}
	}
	if _, late := agentsession.LateOf(it); late {
		return "late output of " + of
	}
	if _, interim := agentsession.InterimOf(it); interim {
		return "interim output of " + of
	}
	return "output of " + of
}

// follow is what came to the sessions of another model's words, each as "who:
// kind: words", and each place where the trail back breaks, with why.
func (tr *trails) follow(t *testing.T) (came, broken []string) {
	t.Helper()
	add := func(to *[]string, format string, args ...any) {
		if s := fmt.Sprintf(format, args...); !slices.Contains(*to, s) {
			*to = append(*to, s)
		}
	}
	// wrote says whether a session's own model wrote the words at an entry.
	wrote := func(e agentsession.Entry, word string) bool {
		it, ok := e.(*agentsession.ItemEntry)
		return ok && it.ResponseID != "" && slices.Contains(wordsIn(t, it.Item), word)
	}
	for _, s := range tr.all {
		who := tr.names[s.ID()]
		path := s.Path(s.Leaf())
		for i, e := range path {
			it, ok := e.(*agentsession.ItemEntry)
			if !ok || it.ResponseID != "" {
				continue
			}
			for _, word := range wordsIn(t, it.Item) {
				if slices.ContainsFunc(path[:i], func(e agentsession.Entry) bool { return wrote(e, word) }) {
					continue // the session's own, come back to it
				}
				place := fmt.Sprintf("%s: %s: %s", who, kindOf(path, it.Item), word)
				add(&came, "%s", place)
				here := slices.ContainsFunc(tr.all, func(s *agentsession.Session) bool {
					return slices.ContainsFunc(s.Entries(), func(e agentsession.Entry) bool { return wrote(e, word) })
				})
				if !slices.ContainsFunc(tr.trace(t, s, it.ID), func(st agentsession.TraceStep) bool {
					if !here {
						// An event names its call, whose link says where.
						return st.From == s.ID() && elsewhere(st) && (st.Entry == it.ID || it.Source != nil && it.Source.Ref == st.CallID)
					}
					if st.From != s.ID() || st.Entry != it.ID {
						return false
					}
					to := slices.IndexFunc(tr.all, func(s *agentsession.Session) bool { return s.ID() == st.Session })
					if st.Err != nil || to < 0 {
						return false
					}
					at, ok := tr.all[to].Entry(st.Point)
					return ok && wrote(at, word)
				}) {
					add(&broken, "%s: nothing names where it was written", place)
				}
			}
		}
		for _, st := range tr.trace(t, s, s.Leaf()) {
			// Work left running with no callee named is a command's here: that
			// of an agent has words, which are looked for above.
			if st.Err == nil || elsewhere(st) || errors.Is(st.Err, agentsession.ErrNoCallee) {
				continue
			}
			kind := "header"
			if from, err := tr.store.Open(t.Context(), st.From); err == nil {
				if e, ok := from.Entry(st.Entry); ok {
					kind = e.EntryType()
					if it, ok := e.(*agentsession.ItemEntry); ok {
						kind = kindOf(from.Path(it.ID), it.Item)
					}
				}
			}
			add(&broken, "%s: %s: %s: %s", tr.names[st.From], kind, st.Edge, strings.TrimPrefix(st.Err.Error(), "agentsession: "))
		}
	}
	return came, broken
}

// elsewhere says the step ends at an agent of another system, and says which
// by all three of its names.
func elsewhere(st agentsession.TraceStep) bool {
	return errors.Is(st.Err, agentsession.ErrChildElsewhere) && st.Link != nil && st.Link.URL != "" && st.Link.Task != "" && st.Link.Context != ""
}

// speaking is script whose agents each answer WORD-<role><n>, n counting what
// they were told.
func speaking(calls map[string][][2]string) *roles {
	m := script(calls)
	m.answers = map[string]func([]string) string{"main": func([]string) string { return "done" }}
	for role := range calls {
		if role != "main" {
			m.answers[role] = func([]string) string { return fmt.Sprintf("WORD-%s%d", role, len(m.of(role).users)) }
		}
	}
	return m
}

// painted is an agent elsewhere that answers each message at once.
type painted struct{}

func (painted) Execute(ctx context.Context, reqCtx *a2asrv.RequestContext, q eventqueue.Queue) error {
	return q.Write(ctx, &a2a.Task{ID: reqCtx.TaskID, ContextID: reqCtx.ContextID, Status: a2a.TaskStatus{State: a2a.TaskStateCompleted},
		Artifacts: []*a2a.Artifact{{ID: "a1", Parts: a2a.ContentParts{a2a.TextPart{Text: "WORD-painter"}}}}})
}

func (painted) Cancel(context.Context, *a2asrv.RequestContext, eventqueue.Queue) error { return nil }

// heldAt is a session over model whose requests of role wait for free, once
// they have what ready asks for.
func heldAt(t *testing.T, model *roles, role string, ready func(outs []string) bool, edit ...func(*agent.Options)) (s *agent.Session, o agent.Options, free func()) {
	t.Helper()
	release := make(chan struct{})
	free = sync.OnceFunc(func() { close(release) })
	hold := until(role, release)
	model.hook = func(ctx context.Context, r, last string, outs []string) error {
		if !ready(outs) {
			return nil
		}
		return hold(ctx, r, last, outs)
	}
	s, o, _ = rolesSession(t, model, edit...)
	t.Cleanup(free)
	return s, o, free
}

func always([]string) bool { return true }

// TestEveryWordIsTracedToItsWriter runs a session with each way another model's
// words come into one, and walks back from each.
func TestEveryWordIsTracedToItsWriter(t *testing.T) {
	t.Parallel()
	const read, cancel = daxa2a.AgentReadTool, daxa2a.AgentCancelTool
	const scoutTask = `{"agent":"scout","task":"$TASK"}`
	remote := func(t *testing.T, exec a2asrv.AgentExecutor, model openresponses.Streamer) (*agent.Session, agentsSession) {
		t.Helper()
		up := serve(t, exec)
		a := agentsSession{model: turnEnding{Streamer: model}, remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, rules: allowed("painter"),
			store: agentsession.NewMemoryStore(), dir: t.TempDir(), udir: t.TempDir()}
		return a.open(t), a
	}
	for _, tc := range []struct {
		name string
		// run makes the session, and returns it at rest and the store.
		run func(t *testing.T) (*agent.Session, agentsession.Store)
		// came is what must have come in, so that the case shows something:
		// "answer" is an output of agent_send, late or not.
		came []string
		// broken is what is known not to be traced yet.
		broken []string
	}{
		{
			name: "a late answer",
			run: func(t *testing.T) (*agent.Session, agentsession.Store) {
				s, o, free := heldAt(t, speaking(map[string][][2]string{"main": {made("scout", "S", ""), sendAgent("scout", "ASK-1")}, "S": nil}), "S", always)
				begun(t, s)
				free()
				rest(t, s)
				return s, o.Store
			},
			came: []string{"scout: message: ASK-1", "main: late output of agent_send: WORD-S1"},
		},
		{
			name: "an event with a message",
			run: func(t *testing.T) (*agent.Session, agentsession.Store) {
				m := speaking(map[string][][2]string{"main": {made("scout", "S", ""), sendAgent("scout", "ASK-1")}, "S": {sendAgent("sender", "WORD-aside")}})
				s, o, free := heldAt(t, m, "S", func(outs []string) bool { return len(outs) > 0 })
				begun(t, s)
				waitUntil(t, "the message", func() bool { return m.told("main", "WORD-aside") })
				free()
				rest(t, s)
				return s, o.Store
			},
			came: []string{"scout: message: ASK-1", "main: event: WORD-aside", "main: late output of agent_send: WORD-S1"},
		},
		{
			name: "an event with an artifact",
			run: func(t *testing.T) (*agent.Session, agentsession.Store) {
				gate := filepath.Join(t.TempDir(), "gate")
				m := speaking(map[string][][2]string{"main": {makesWith("scout", "S", "background"), sendAgent("scout", "ASK-1")}, "S": {startIn(onceOpen(gate, "WORD-end"))}})
				s, o, _ := rolesSession(t, m)
				t.Cleanup(replying(t.Context(), s, accepting(t).Reply))
				begun(t, s)
				waitUntil(t, "the answer so far", func() bool { return m.told("main", `[Event from the agent "scout"`, "WORD-S1") })
				openUp(t, gate)
				rest(t, s)
				return s, o.Store
			},
			came: []string{"scout: message: ASK-1", "main: event: WORD-S1", "main: late output of agent_send: WORD-end"},
		},
		{
			name: "agent_read of a task",
			run: func(t *testing.T) (*agent.Session, agentsession.Store) {
				m := speaking(map[string][][2]string{"main": {made("scout", "S", ""), sendAgent("scout", "ASK-1"), {read, scoutTask}}, "S": nil})
				s, o, _ := rolesSession(t, m)
				answered(t, s, agent.Rules{})
				return s, o.Store
			},
			came: []string{"scout: message: ASK-1", "main: output of agent_read: WORD-S1", "main: answer: WORD-S1"},
		},
		{
			name: "agent_cancel",
			run: func(t *testing.T) (*agent.Session, agentsession.Store) {
				m := speaking(map[string][][2]string{"main": {made("scout", "S", ""), sendAgent("scout", "ASK-1")}, "S": {sendAgent("sender", "WORD-aside")}})
				s, o, _ := heldAt(t, m, "S", func(outs []string) bool { return len(outs) > 0 })
				begun(t, s)
				waitUntil(t, "the message", func() bool { return m.told("main", "WORD-aside") })
				if err := s.Agent().WaitForIdle(t.Context()); err != nil {
					t.Fatal(err)
				}
				m.then(map[string][][2]string{"main": {{cancel, scoutTask}}})
				answered(t, s, agent.Rules{})
				return s, o.Store
			},
			came: []string{"scout: message: ASK-1", "main: event: WORD-aside"},
		},
		{
			name: "a call of an agent's that the person allows",
			run: func(t *testing.T) (*agent.Session, agentsession.Store) {
				m := speaking(map[string][][2]string{"main": {makesWith("scout", "S", "bash"), sendAgent("scout", "ASK-1")}, "S": {{"bash", `{"command":"touch made"}`}}})
				s, o, _ := rolesSession(t, m)
				answered(t, s, accepting(t))
				if !ran(t, o, "made") {
					t.Error("the call did not run")
				}
				return s, o.Store
			},
			came: []string{"scout: message: ASK-1", "main: answer: WORD-S1"},
		},
		{
			name: "an agent's agent",
			run: func(t *testing.T) (*agent.Session, agentsession.Store) {
				m := speaking(map[string][][2]string{
					"main": {makesWith("lead", "L", append(reachTools, "read")...), sendAgent("lead", "ASK-1")},
					"L":    {makesWith("scout", "S", "read"), sendAgent("scout", "ASK-2")}, "S": nil,
				})
				delete(m.answers, "L") // it answers with what it was told
				s, o, _ := rolesSession(t, m)
				answered(t, s, agent.Rules{})
				return s, o.Store
			},
			came: []string{"lead: message: ASK-1", "scout: message: ASK-2", "lead: answer: WORD-S1", "main: answer: WORD-S1"},
		},
		{
			name: "an agent handed on",
			run: func(t *testing.T) (*agent.Session, agentsession.Store) {
				m := speaking(map[string][][2]string{
					"main": {given("rev", "R", nil), sendAgent("rev", "ASK-1"), given("lead", "L", []string{"rev"}), sendAgent("lead", "ASK-2")},
					"L":    {sendAgent("rev", "ASK-3")}, "R": nil,
				})
				delete(m.answers, "L")
				s, o, _ := rolesSession(t, m)
				answered(t, s, agent.Rules{})
				return s, o.Store
			},
			came: []string{"rev: message: ASK-1", "main: answer: WORD-R1", "lead: message: ASK-2", "rev: message: ASK-3", "lead: answer: WORD-R1"},
		},
		{
			name: "two calls in one conversation",
			run: func(t *testing.T) (*agent.Session, agentsession.Store) {
				m := speaking(map[string][][2]string{"main": {made("scout", "S", ""), sendAgent("scout", "ASK-1"), goOn("scout", "ASK-2")}, "S": nil})
				s, o, _ := rolesSession(t, m)
				answered(t, s, agent.Rules{})
				return s, o.Store
			},
			came: []string{"scout: message: ASK-1", "main: answer: WORD-S1", "scout: message: ASK-2", "main: answer: WORD-S2"},
		},
		{
			name: "a message into work that goes on",
			run: func(t *testing.T) (*agent.Session, agentsession.Store) {
				m := speaking(map[string][][2]string{"main": {made("scout", "S", ""), sendAgent("scout", "ASK-1")}, "S": nil})
				s, o, free := heldAt(t, m, "S", always)
				begun(t, s)
				m.then(map[string][][2]string{"main": {{daxa2a.AgentSendTool, agentCall("scout", "ASK-2", `,"task":"$TASK"`)}}})
				begun(t, s)
				free()
				rest(t, s)
				return s, o.Store
			},
			came: []string{"scout: message: ASK-1", "scout: message: ASK-2", "main: late output of agent_send: WORD-S2"},
		},
		{
			name: "an agent used again after a restart",
			run: func(t *testing.T) (*agent.Session, agentsession.Store) {
				m := speaking(map[string][][2]string{"main": {made("scout", "S", ""), sendAgent("scout", "ASK-1")}, "S": nil})
				s, o, _ := rolesSession(t, m)
				answered(t, s, agent.Rules{})
				m.then(map[string][][2]string{"main": {goOn("scout", "ASK-2")}})
				again := reopened(t, s, o, m)
				answered(t, again, agent.Rules{})
				return again, o.Store
			},
			came: []string{"scout: message: ASK-1", "main: answer: WORD-S1", "scout: message: ASK-2", "main: answer: WORD-S2"},
		},
		{
			name: "an agent elsewhere, within the call",
			run: func(t *testing.T) (*agent.Session, agentsession.Store) {
				s, a := remote(t, painted{}, &chaining{calls: [][2]string{sendAgent("painter", "go")}})
				run(t, s, agent.Rules{})
				return s, a.store
			},
			came: []string{"main: output of agent_send: WORD-painter"},
		},
		{
			name: "an agent elsewhere, while it works and late",
			run: func(t *testing.T) (*agent.Session, agentsession.Store) {
				r := make(reporting, 4)
				finish := sync.OnceFunc(func() { close(r) })
				t.Cleanup(finish)
				s, a := remote(t, r, &chaining{calls: [][2]string{sendAgent("painter", "go")}})
				begun(t, s)
				r <- "WORD-half"
				waitUntil(t, "the artifact", func() bool { return holds(s, "WORD-half") })
				r <- "WORD-whole"
				finish()
				rest(t, s)
				return s, a.store
			},
			came: []string{"main: event: WORD-half", "main: late output of agent_send: WORD-whole"},
		},
		{
			name: "agent_read of an agent elsewhere",
			run: func(t *testing.T) (*agent.Session, agentsession.Store) {
				s, a := remote(t, painted{}, &chaining{calls: [][2]string{sendAgent("painter", "go"), {read, `{"agent":"painter","task":"$TASK"}`}}})
				run(t, s, agent.Rules{})
				return s, a.store
			},
			came: []string{"main: output of agent_send: WORD-painter", "main: output of agent_read: WORD-painter"},
			// a2a-mcp puts a record beside a read's words only when the agent
			// gave their origin, which one elsewhere does not, so nothing but the
			// call's own arguments says whose they are.
			broken: []string{"main: output of agent_read: WORD-painter: nothing names where it was written"},
		},
		{
			name: "an agent elsewhere whose task is found again after a restart",
			run: func(t *testing.T) (*agent.Session, agentsession.Store) {
				r := make(reporting, 4)
				finish := sync.OnceFunc(func() { close(r) })
				t.Cleanup(finish)
				s, a := remote(t, r, &chaining{calls: [][2]string{sendAgent("painter", "go")}})
				begun(t, s)
				id := s.ID()
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
				again, err := agent.Resume(t.Context(), a.options(t), id)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { again.Close() })
				r <- "WORD-whole"
				finish()
				rest(t, again)
				return again, a.store
			},
			came: []string{"main: late output of agent_send: WORD-whole"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, store := tc.run(t)
			tr := trailsOf(t, store, s.ID())
			came, broken := tr.follow(t)
			for _, want := range tc.came {
				if !slices.ContainsFunc(came, func(c string) bool {
					return c == want || strings.Replace(strings.Replace(c, ": late output of agent_send: ", ": answer: ", 1), ": output of agent_send: ", ": answer: ", 1) == want
				}) {
					t.Errorf("%q did not come in; what did: %q", want, came)
				}
			}
			for _, b := range broken {
				if !slices.Contains(tc.broken, b) {
					t.Errorf("the trail breaks at %s", b)
				}
			}
			for _, b := range tc.broken {
				if !slices.Contains(broken, b) {
					t.Errorf("the trail no longer breaks at %s: take the mark away", b)
				}
			}
			for _, one := range tr.all {
				verifies(t, tr.names[one.ID()], one, store)
			}
		})
	}
}
