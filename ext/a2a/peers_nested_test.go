package a2a_test

// A peer that holds the peer tools is a loop of its own: it creates
// peers and converses with them as the main agent does, over one set of
// peers a loop (peers_loops.go).

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// roleMark finds the role a request's instructions name: ROLE-<name>.
var roleMark = regexp.MustCompile(`ROLE-([A-Za-z0-9]+)`)

// nestScript is the model of every agent of a nested session. The
// agent's role is the ROLE-<name> its instructions hold ("main" for the
// main agent, which has none); it makes its role's calls, one a
// request, in order, counted after the last user message, and then
// answers "<role> says: <the last output>".
type nestScript struct {
	calls map[string][][2]string
	// answers, by role, replace the closing text: a func of what the
	// calls of the message returned.
	answers map[string]func(outs []string) string

	mu    sync.Mutex
	asked []string
}

func (s *nestScript) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	role := "main"
	if m := roleMark.FindStringSubmatch(fmt.Sprint(req.Instructions)); m != nil {
		role = m[1]
	}
	outputs, last := 0, ""
	var outs []string
	for _, it := range req.Input {
		switch it := it.(type) {
		case *openresponses.Message:
			if it.Role == openresponses.RoleUser {
				outputs, last, outs = 0, "", nil
			}
		case *openresponses.FunctionCallOutput:
			outputs++
			last = it.Output.Text
			outs = append(outs, last)
		}
	}
	s.mu.Lock()
	s.asked = append(s.asked, role)
	s.mu.Unlock()
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	if calls := s.calls[role]; outputs < len(calls) {
		c, err := em.FunctionCall("", calls[outputs][0])
		if err != nil {
			return err
		}
		if err := c.Arguments(calls[outputs][1]); err != nil {
			return err
		}
		if err := c.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	text := role + " says: " + last
	if f := s.answers[role]; f != nil {
		text = f(outs)
	}
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text(text); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// create is the arguments of a peer_create giving the peer the peer
// tools and the role.
func create(name, role string) string {
	return fmt.Sprintf(`{"name":%q,"description":"the peer %s","instructions":"You are ROLE-%s.","tools":["peer_create","peer_send","peers"]}`, name, name, role)
}

// sendTo is the arguments of a peer_send.
func sendTo(peer, input string) string {
	return fmt.Sprintf(`{"peer":%q,"input":%q}`, peer, input)
}

// driveMain runs one message of the main agent and returns the call
// outputs.
func driveMain(t *testing.T, sess *agent.Session, input string) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	end, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText(input))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	return outputs(end)
}

// withDepth is newSession's options with max_subagent_depth set.
func nestedSession(t *testing.T, model openresponses.Streamer, store agentsession.Store, depth int) *agent.Session {
	t.Helper()
	o := peerOptions(model, store, t.TempDir(), t.TempDir())
	o.MaxSubagentDepth = &depth
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess
}

// A peer that creates a peer gets its answer, and the answer travels up
// to the main agent. Three levels deep, the fourth creation is refused
// with a sub-agent's wording.
func TestAPeerCreatesAPeerAndThreeLevelsDeepThenTheDepthIsRefused(t *testing.T) {
	script := &nestScript{calls: map[string][][2]string{
		"main": {{daxa2a.CreateTool, create("ay", "A")}, {daxa2a.SendTool, sendTo("ay", "go")}},
		"A":    {{daxa2a.CreateTool, create("bee", "B")}, {daxa2a.SendTool, sendTo("bee", "from a")}},
		"B":    {{daxa2a.CreateTool, create("cee", "C")}, {daxa2a.SendTool, sendTo("cee", "from b")}},
		"C":    {{daxa2a.CreateTool, create("dee", "D")}},
	}}
	sess := nestedSession(t, script, agentsession.NewMemoryStore(), 2)
	out := driveMain(t, sess, "go")
	if len(out) != 2 {
		t.Fatalf("outputs = %q", out)
	}
	answer := out[1]
	t.Logf("the answer: %s", answer)
	// C's creation of D is refused; C says so, B passes it up, A passes
	// it up, the main agent reads it.
	for _, want := range []string{"A says:", "B says:", "C says:", "sub-agents nest at most 2 deep"} {
		if !strings.Contains(answer, want) {
			t.Errorf("the answer lacks %q: %q", want, answer)
		}
	}
}

// Two loops each have a peer of one name, and each lists its own alone.
func TestTwoLoopsMayEachHaveAPeerOfTheSameName(t *testing.T) {
	script := &nestScript{calls: map[string][][2]string{
		"main": {
			{daxa2a.CreateTool, create("worker", "W1")},
			{daxa2a.CreateTool, create("ay", "A")},
			{daxa2a.SendTool, sendTo("ay", "go")},
			{daxa2a.SendTool, sendTo("worker", "main's")},
			{daxa2a.ListTool, `{}`},
		},
		"A": {
			{daxa2a.CreateTool, create("worker", "W2")},
			{daxa2a.SendTool, sendTo("worker", "a's")},
			{daxa2a.ListTool, `{}`},
		},
	}, answers: map[string]func([]string) string{
		"A": func(outs []string) string { return "A: " + strings.Join(outs, " || ") },
	}}
	sess := nestedSession(t, script, agentsession.NewMemoryStore(), 3)
	out := driveMain(t, sess, "go")
	if len(out) != 5 {
		t.Fatalf("outputs = %q", out)
	}
	fromA := out[2]
	if !strings.Contains(fromA, "W2 says:") || strings.Contains(fromA, "W1") || strings.Count(fromA, "1 peer.") != 1 {
		t.Errorf("A's worker answered: %q", fromA)
	}
	if !strings.Contains(out[3], "W1 says:") {
		t.Errorf("the main agent's worker answered: %q", out[3])
	}
	// The main agent lists its own two peers; A's list has its worker.
	if !strings.Contains(out[4], "worker") || !strings.Contains(out[4], "ay") || strings.Contains(out[4], "2 peers.") == false {
		t.Errorf("the main agent's list: %q", out[4])
	}
}

// definitionsOf are the created peers' names the session's path defines.
func definitionsOf(t *testing.T, s *agentsession.Session) []string {
	t.Helper()
	var names []string
	for _, e := range s.Path(s.Leaf()) {
		if ce, ok := e.(*agentsession.CustomEntry); ok && ce.NS == daxa2a.PeerNS {
			var d daxa2a.Definition
			if err := json.Unmarshal(ce.Data, &d); err != nil {
				t.Fatal(err)
			}
			names = append(names, d.Name)
		}
	}
	return names
}

// A peer's peers are recorded under the peer: the definition is in the
// peer's session, its conversation a subsession of the peer's, every
// session verifies, and a resumed session that sends to the peer again
// finds the peers the peer had.
func TestAPeersPeersAreRecordedUnderItAndFoundAgainOnAResume(t *testing.T) {
	store := agentsession.NewMemoryStore()
	dir, userDir := t.TempDir(), t.TempDir()
	first := &nestScript{calls: map[string][][2]string{
		"main": {{daxa2a.CreateTool, create("ay", "A")}, {daxa2a.SendTool, sendTo("ay", "go")}},
		"A":    {{daxa2a.CreateTool, create("bee", "B")}, {daxa2a.SendTool, sendTo("bee", "hello")}},
	}}
	one, err := agent.New(t.Context(), peerOptions(first, store, dir, userDir))
	if err != nil {
		t.Fatal(err)
	}
	out := driveMain(t, one, "go")
	if len(out) != 2 || !strings.Contains(out[1], "B says:") {
		t.Fatalf("the first session's outputs: %q", out)
	}
	mainID := one.ID()
	if err := one.Close(); err != nil {
		t.Fatal(err)
	}

	ctx := t.Context()
	main, err := store.Open(ctx, mainID)
	if err != nil {
		t.Fatal(err)
	}
	aID := agentsession.SpawnedSessionID(mainID, daxa2a.SpawnID("ay", "main"))
	a, err := store.Open(ctx, aID)
	if err != nil {
		t.Fatalf("A's session %s: %v", aID, err)
	}
	bID := agentsession.SpawnedSessionID(aID, daxa2a.SpawnID("bee", "main"))
	b, err := store.Open(ctx, bID)
	if err != nil {
		t.Fatalf("B's session %s, a child of A's: %v", bID, err)
	}
	if got := definitionsOf(t, main); !slices.Equal(got, []string{"ay"}) {
		t.Errorf("the main session defines %v, want only ay", got)
	}
	if got := definitionsOf(t, a); !slices.Equal(got, []string{"bee"}) {
		t.Errorf("A's session defines %v, want bee", got)
	}
	for name, s := range map[string]*agentsession.Session{"main": main, "A": a, "B": b} {
		if n := verified(t, name, s, store); n != 0 {
			t.Errorf("%s: %d verifier findings", name, n)
		}
	}

	// The resumed session sends to A, which sends to the peer it had.
	second := &nestScript{calls: map[string][][2]string{
		"main": {{daxa2a.SendTool, sendTo("ay", "again")}},
		"A":    {{daxa2a.SendTool, sendTo("bee", "again from a")}},
	}}
	two, err := agent.Resume(t.Context(), peerOptions(second, store, dir, userDir), mainID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { two.Close() })
	out = driveMain(t, two, "go on")
	if len(out) != 1 || !strings.Contains(out[0], "B says:") {
		t.Fatalf("the resumed session's outputs: %q", out)
	}
	a, err = store.Open(ctx, aID)
	if err != nil {
		t.Fatal(err)
	}
	if n := verified(t, "A resumed", a, store); n != 0 {
		t.Errorf("A resumed: %d verifier findings", n)
	}
	b, err = store.Open(ctx, bID)
	if err != nil {
		t.Fatal(err)
	}
	// B has seen both messages in its one session.
	users := 0
	for _, e := range b.Path(b.Leaf()) {
		if it, ok := e.(*agentsession.ItemEntry); ok {
			if m, ok := it.Item.(*openresponses.Message); ok && m.Role == openresponses.RoleUser {
				users++
			}
		}
	}
	if users != 2 {
		t.Errorf("B's session holds %d user messages, want 2", users)
	}
}
