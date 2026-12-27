//go:build oldroute

package a2a_test

// What a created peer does, seen from
// a whole session: peer_create and peer_send called by a peerScript main
// agent, the peer served in process and peerScript by the same streamer.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// conversing is the main agent's script of the first two tests: a peer,
// two messages of its default conversation and one of another.
func conversing() *peerScript {
	return &peerScript{calls: [][2]string{
		{daxa2a.CreateTool, `{"name":"reviewer","description":"reviews","instructions":"You are the ` + peerMarker + ` reviewer."}`},
		{daxa2a.SendTool, `{"peer":"reviewer","input":"one"}`},
		{daxa2a.SendTool, `{"peer":"reviewer","input":"two"}`},
		{daxa2a.SendTool, `{"peer":"reviewer","input":"three","conversation":"other"}`},
	}}
}

// newSession is a session over model with the coding tools and the
// created peers' tools, the peer tools allowed by the user's rules.
func newSession(t *testing.T, model openresponses.Streamer, store agentsession.Store) *agent.Session {
	t.Helper()
	return newSessionIn(t, model, store, t.TempDir())
}

// newSessionIn is newSession with its tools acting in dir.
func newSessionIn(t *testing.T, model openresponses.Streamer, store agentsession.Store, dir string) *agent.Session {
	t.Helper()
	sess, err := agent.New(t.Context(), peerOptions(model, store, dir, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess
}

// heard waits until the session is idle and each message a call of its
// handed to a task has been heard from, by its late result or by a report. It
// is for a peer whose task stays open, which driven waits for without end.
func heard(t *testing.T, ctx context.Context, sess *agent.Session) {
	t.Helper()
	for {
		if err := sess.Agent().WaitForIdle(ctx); err != nil {
			t.Fatal(err)
		}
		held := sess.Agent().State().Transcript
		if allHeard(held) {
			time.Sleep(50 * time.Millisecond)
			if len(sess.Agent().State().Transcript) == len(held) && !sess.Agent().State().Running {
				return
			}
			continue
		}
		select {
		case <-ctx.Done():
			b, _ := json.Marshal(held)
			t.Fatalf("a message was never heard from: %s", b)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func allHeard(transcript agentturn.Transcript) bool {
	late, reported := map[string]bool{}, map[string]bool{}
	for _, it := range transcript {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			if _, is := openresponses.ItemLate(o); is {
				late[o.CallID] = true
			}
		}
		if ev, ok := agenttool.EventOf(it); ok {
			task, _, _ := strings.Cut(ev.ID, "/")
			reported[task] = true
		}
	}
	for _, it := range transcript {
		o, ok := it.(*openresponses.FunctionCallOutput)
		if !ok || !strings.HasPrefix(o.Output.Text, "The message to the peer ") {
			continue
		}
		if m := startedTask.FindStringSubmatch(o.Output.Text); m != nil && !late[o.CallID] && !reported[m[1]] {
			return false
		}
	}
	return true
}

// A peer's conversation keeps what was said in it: a second message of
// one conversation is seen after the first and its answer, and a
// message of another conversation sees neither.
func TestAPeerKeepsItsConversation(t *testing.T) {
	sess := newSession(t, conversing(), agentsession.NewMemoryStore())
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	end, err := driven(t, ctx, sess, agent.Rules{}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	out := outputs(end)
	for i, o := range out {
		t.Logf("output %d: %q", i, o)
	}
	if len(out) != 4 {
		t.Fatalf("the run has %d call outputs, want 4", len(out))
	}
	if !strings.Contains(out[0], "Created the peer reviewer") {
		t.Errorf("peer_create's output = %q", out[0])
	}
	if !strings.Contains(out[1], "peer saw 1 user messages: [one]; items: [user]") {
		t.Errorf("the first answer = %q, want it to have seen one alone", out[1])
	}
	if !strings.Contains(out[2], "peer saw 2 user messages: [one | two]; items: [user assistant user]") {
		t.Errorf("the second answer = %q, want it to have seen one, its answer and two", out[2])
	}
	if !strings.Contains(out[3], "peer saw 1 user messages: [three]; items: [user]") {
		t.Errorf("the third answer = %q, want it to have seen three alone", out[3])
	}
}

// dump logs a session's header and entries: a line an entry, and the
// count of each type.
func dump(t *testing.T, name string, s *agentsession.Session) {
	t.Helper()
	h := s.Header()
	t.Logf("%s: session %s parent_session=%q spawned_by=%q base=%q roots=%d leaves=%d leaf=%s", name, h.ID, h.ParentSession, h.SpawnedBy, h.Base, len(s.Roots()), len(s.Leaves()), short(s.Leaf()))
	counts := map[string]int{}
	for _, e := range s.Entries() {
		counts[e.EntryType()]++
		b, err := agentsession.MarshalEntry(e)
		if err != nil {
			t.Fatal(err)
		}
		line := string(b)
		if it, ok := e.(*agentsession.ItemEntry); ok {
			switch i := it.Item.(type) {
			case *openresponses.Message:
				line = fmt.Sprintf("item message %s %q", i.Role, i.Text())
			case *openresponses.FunctionCall:
				line = fmt.Sprintf("item function_call %s %s %s", i.Name, i.CallID, i.Arguments)
			case *openresponses.FunctionCallOutput:
				line = fmt.Sprintf("item function_call_output %s %q", i.CallID, i.Output.Text)
			}
		} else if len(line) > 420 {
			line = line[:420] + "..."
		}
		t.Logf("%s:   %s <- %s  %s", name, short(e.Base().ID), short(e.Base().Parent), line)
	}
	t.Logf("%s: entries by type: %v", name, counts)
}

func short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// verified logs every finding of the format's checks of s (the ones
// `agentsession verify` runs: each response's hash, the records to each
// leaf, the links against the sessions they name) and reports how many
// failed.
func verified(t *testing.T, name string, s *agentsession.Session, store agentsession.Store) int {
	t.Helper()
	failed := 0
	for _, e := range s.Entries() {
		if r, ok := e.(*agentsession.ResponseEntry); ok {
			if err := s.Verify(r.Base().ID); err != nil {
				failed++
				t.Logf("%s: verify response %s: %v", name, short(r.Base().ID), err)
			}
		}
	}
	for _, leaf := range s.Leaves() {
		if un, _ := s.UnresolvedOf(leaf); len(un) > 0 {
			t.Logf("%s: leaf %s has %d unresolved calls", name, short(leaf), len(un))
		}
		if err := s.VerifyRecords(leaf); err != nil {
			failed++
			t.Logf("%s: records to %s: %v", name, short(leaf), err)
		}
	}
	if err := s.VerifyLinks(func(id string) (*agentsession.Session, error) { return store.Open(t.Context(), id) }); err != nil {
		failed++
		t.Logf("%s: links: %v", name, err)
	}
	t.Logf("%s: verifier findings: %d", name, failed)
	return failed
}

// Each conversation of a created peer is one subsession of the main
// session: one link for the conversation, however many messages it
// has, and one child session holding its runs in order.
func TestAPeersConversationsAreSubsessions(t *testing.T) {
	store := agentsession.NewMemoryStore()
	sess := newSession(t, conversing(), store)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if end, err := driven(t, ctx, sess, agent.Rules{}, openresponses.UserText("go")); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	mainID := sess.ID()
	main, err := store.Open(ctx, mainID)
	if err != nil {
		t.Fatal(err)
	}
	dump(t, "main", main)
	spawns := map[string]int{}
	for _, e := range main.Entries() {
		if l, ok := e.(*agentsession.LinkEntry); ok {
			t.Logf("main link: rel=%q session=%q call_id=%q spawn_id=%q url=%q task=%q context=%q", l.Rel, l.Session, l.CallID, l.SpawnID, l.URL, l.Task, l.Context)
			if l.Rel == agentsession.RelSubsession && l.SpawnID != "" {
				spawns[l.SpawnID]++
			}
		}
	}
	for _, id := range []string{daxa2a.SpawnIDGen("reviewer", 0, "main"), daxa2a.SpawnIDGen("reviewer", 0, "other")} {
		if spawns[id] != 1 {
			t.Errorf("the main session has %d subsession links with spawn_id %s, want 1", spawns[id], id)
		}
	}
	if n := verified(t, "main", main, store); n != 0 {
		t.Errorf("the main session: %d verifier findings", n)
	}
	want := map[string][]string{"main": {"one", "two"}, "other": {"three"}}
	for _, label := range []string{"main", "other"} {
		spawn := daxa2a.SpawnIDGen("reviewer", 0, label)
		child, err := store.Open(ctx, agentsession.SpawnedSessionID(mainID, spawn))
		if err != nil {
			t.Errorf("the child session of %s: %v", spawn, err)
			continue
		}
		dump(t, "child "+spawn, child)
		if h := child.Header(); h.ParentSession != mainID || h.SpawnedBy != spawn {
			t.Errorf("%s: header parent_session=%q spawned_by=%q, want %q and %q", label, h.ParentSession, h.SpawnedBy, mainID, spawn)
		}
		if n := len(child.Roots()); n != 1 {
			t.Errorf("%s: %d roots, want 1", label, n)
		}
		var users []string
		var all int
		for _, e := range child.Path(child.Leaf()) {
			if it, ok := e.(*agentsession.ItemEntry); ok {
				if m, ok := it.Item.(*openresponses.Message); ok && m.Role == openresponses.RoleUser {
					users = append(users, m.Text())
				}
			}
		}
		for _, e := range child.Entries() {
			if it, ok := e.(*agentsession.ItemEntry); ok {
				if m, ok := it.Item.(*openresponses.Message); ok && m.Role == openresponses.RoleUser {
					all++
				}
			}
		}
		if strings.Join(users, ",") != strings.Join(want[label], ",") || all != len(want[label]) {
			t.Errorf("%s: user messages on the leaf's path = %q, %d in the whole session; want %q, each once", label, users, all, want[label])
		}
		if n := verified(t, "child "+spawn, child, store); n != 0 {
			t.Errorf("%s: %d verifier findings", label, n)
		}
	}
}

// A created peer has exactly the tools it was created with, and a call
// of its that the policy asks about is put to the person at the
// session: allowed, it runs; declined, it does not, and the peer reads
// that it was declined.
func TestAPeersAskedCallReachesThePerson(t *testing.T) {
	for _, allow := range []bool{true, false} {
		name := "declined"
		if allow {
			name = "allowed"
		}
		t.Run(name, func(t *testing.T) {
			model := &peerScript{
				calls: [][2]string{
					{daxa2a.CreateTool, `{"name":"reviewer","description":"reviews","instructions":"You are the ` + peerMarker + ` reviewer.","tools":["bash"]}`},
					{daxa2a.SendTool, `{"peer":"reviewer","input":"make x"}`},
				},
				peerCall: [2]string{"bash", `{"command":"touch x"}`},
			}
			dir := t.TempDir()
			sess := newSessionIn(t, model, agentsession.NewMemoryStore(), dir)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			var mu sync.Mutex
			var asked []agentturn.Question
			end, err := driven(t, ctx, sess, agent.Rules{
				Permit: func(call *openresponses.FunctionCall, reason string) agent.PermitAnswer {
					t.Logf("permit asked of the main agent's own call %s: %q", call.Name, reason)
					return agent.PermitAnswer{}
				},
				Reply: func(q agentturn.Question) agenttool.Answer {
					mu.Lock()
					asked = append(asked, q)
					mu.Unlock()
					if allow {
						return agenttool.Answer{Action: agenttool.ActionAccept}
					}
					return agenttool.Answer{Action: agenttool.ActionDecline, Note: "not now"}
				},
			}, openresponses.UserText("go"))
			if err != nil || end.Reason != agentturn.ReasonDone {
				t.Fatalf("the run: %+v, %v", end, err)
			}
			out := outputs(end)
			for i, o := range out {
				t.Logf("output %d: %q", i, o)
			}
			mu.Lock()
			defer mu.Unlock()
			for _, q := range asked {
				t.Logf("question: run=%q call_id=%q message=%q", q.RunID, q.CallID, q.Elicitation.Message)
				if q.Call != nil {
					reason := ""
					if q.Call.Decision != nil {
						reason = q.Call.Decision.Reason
					}
					t.Logf("question's call: parent=%q call_id=%q name=%q args=%s callee=%q reason=%q", q.Call.Parent, q.Call.CallID, q.Call.Name, q.Call.Args, q.Call.Callee, reason)
				}
			}
			model.mu.Lock()
			tools := slices.Clone(model.peerTools)
			model.mu.Unlock()
			t.Logf("the tools each of the peer's requests offered: %v", tools)
			// Gap two: the task tools come with being a peer, beside its grant.
			if len(tools) == 0 || !slices.Equal(tools[0], []string{"bash", "tasks", "task_output", "task_cancel", "peer_send"}) {
				t.Errorf("the peer's request offered %v, want bash and the peer's own tools", tools)
			}
			if len(asked) != 1 {
				t.Errorf("the person was asked %d questions, want 1", len(asked))
			} else if q := asked[0]; q.Call == nil || q.Call.Name != "bash" || !strings.Contains(q.Elicitation.Message, "reviewer") {
				t.Errorf("the question = %+v, want one about the reviewer's bash call", q)
			}
			_, statErr := os.Stat(filepath.Join(dir, "x"))
			if allow && statErr != nil {
				t.Errorf("the allowed command did not run: %v", statErr)
			}
			if !allow && statErr == nil {
				t.Errorf("the declined command ran")
			}
			if len(out) != 2 || !strings.Contains(out[1], "peer read: ") {
				t.Errorf("the outputs = %q, want peer_send's to hold what the peer read of its call", out)
			}
		})
	}
}
