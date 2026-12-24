package a2a_test

// A created peer after the session
// is closed and resumed, and two messages to one conversation in one
// response.

import (
	"context"
	"encoding/json"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// A created peer is the session's, not the process's: a session resumed
// from its record sends to a peer an earlier process created, which has
// the instructions and tools it was created with and the conversation
// as the record holds it, and the conversation goes on in the one child
// session under the one link.
func TestACreatedPeerSurvivesAResume(t *testing.T) {
	store := agentsession.NewMemoryStore()
	dir, userDir := t.TempDir(), t.TempDir()
	create := [2]string{daxa2a.CreateTool, `{"name":"reviewer","description":"reviews","instructions":"You are the ` + peerMarker + ` reviewer.","tools":["read"]}`}
	one := [2]string{daxa2a.SendTool, `{"peer":"reviewer","input":"one"}`}
	two := [2]string{daxa2a.SendTool, `{"peer":"reviewer","input":"two"}`}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	first, err := agent.New(t.Context(), peerOptions(&peerScript{calls: [][2]string{create, one}}, store, dir, userDir))
	if err != nil {
		t.Fatal(err)
	}
	end, err := agent.Drive(ctx, first, agent.Rules{}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		first.Close()
		t.Fatalf("the first session's run: %+v, %v", end, err)
	}
	for i, o := range outputs(end) {
		t.Logf("first session output %d: %q", i, o)
	}
	mainID := first.ID()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	// The resumed main agent's requests hold the first session's two
	// outputs, so its script goes on at the third call: a message to
	// the peer with no peer_create before it, then a peer_create of the
	// name the record holds.
	model := &peerScript{calls: [][2]string{create, one, two, create}}
	resumed, err := agent.Resume(t.Context(), peerOptions(model, store, dir, userDir), mainID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resumed.Close() })
	end, err = agent.Drive(ctx, resumed, agent.Rules{}, openresponses.UserText("go on"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the resumed session's run: %+v, %v", end, err)
	}
	out := outputs(end)
	for i, o := range out {
		t.Logf("resumed session output %d: %q", i, o)
	}
	if len(out) != 2 {
		t.Fatalf("the resumed run has %d call outputs, want 2", len(out))
	}
	if !strings.Contains(out[0], "peer saw 2 user messages: [one | two]; items: [user assistant user]") {
		t.Errorf("the resumed peer_send's answer = %q, want the peer to have seen one, its answer and two", out[0])
	}
	if !strings.Contains(out[1], "a peer named reviewer exists") {
		t.Errorf("peer_create of the recorded name = %q, want it refused as taken", out[1])
	}
	model.mu.Lock()
	tools, instr := slices.Clone(model.peerTools), slices.Clone(model.peerInstr)
	model.mu.Unlock()
	t.Logf("the resumed peer's requests offered the tools %v", tools)
	// Gap two: the task tools come with being a peer, beside its grant.
	if len(tools) != 1 || !slices.Equal(tools[0], []string{"read", "tasks", "task_output", "task_cancel"}) {
		t.Errorf("the resumed peer's requests offered %v, want one request with read and the peer's own task tools", tools)
	}
	if len(instr) != 1 || !strings.Contains(instr[0], "You are the "+peerMarker+" reviewer.") {
		t.Errorf("the resumed peer's instructions = %q, want the ones it was created with", instr)
	}

	main, err := store.Open(ctx, mainID)
	if err != nil {
		t.Fatal(err)
	}
	spawn := daxa2a.SpawnID("reviewer", "main")
	spawns, defs := 0, 0
	for _, e := range main.Path(main.Leaf()) {
		switch e := e.(type) {
		case *agentsession.LinkEntry:
			t.Logf("main link: rel=%q session=%q call_id=%q spawn_id=%q url=%q task=%q context=%q", e.Rel, e.Session, e.CallID, e.SpawnID, e.URL, e.Task, e.Context)
			if e.Rel == agentsession.RelSubsession && e.SpawnID == spawn {
				spawns++
			}
		case *agentsession.CustomEntry:
			if e.NS == daxa2a.PeerNS {
				defs++
				b, err := agentsession.MarshalEntry(e)
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("main definition entry: %s", b)
			}
		}
	}
	if spawns != 1 {
		t.Errorf("the main session has %d subsession links with spawn_id %s, want 1", spawns, spawn)
	}
	if defs != 1 {
		t.Errorf("the main session's path has %d definitions of a peer, want 1", defs)
	}
	if n := verified(t, "main", main, store); n != 0 {
		t.Errorf("the main session: %d verifier findings", n)
	}
	child, err := store.Open(ctx, agentsession.SpawnedSessionID(mainID, spawn))
	if err != nil {
		t.Fatal(err)
	}
	dump(t, "child "+spawn, child)
	if r, l := len(child.Roots()), len(child.Leaves()); r != 1 || l != 1 {
		t.Errorf("the child session has %d roots and %d leaves, want one chain", r, l)
	}
	var users []string
	all := 0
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
	if strings.Join(users, ",") != "one,two" || all != 2 {
		t.Errorf("the child's user messages on the leaf's path = %q, %d in the whole session; want one and two, each once", users, all)
	}
	if n := verified(t, "child "+spawn, child, store); n != 0 {
		t.Errorf("the child session: %d verifier findings", n)
	}
}

// A peer that an earlier dax gave a copy of the session's place is refused with the
// reason, keeps its name until it is closed, which does not build it, and is gone from
// the session once it is.
func TestAnEarlierClonePeerIsRefusedAndClosed(t *testing.T) {
	store := agentsession.NewMemoryStore()
	dir, userDir := t.TempDir(), t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	drive := func(s *agent.Session, text string) []string {
		t.Helper()
		end, err := agent.Drive(ctx, s, agent.Rules{}, openresponses.UserText(text))
		if err != nil || end.Reason != agentturn.ReasonDone {
			t.Fatalf("the run: %+v, %v", end, err)
		}
		return outputs(end)
	}
	first, err := agent.New(t.Context(), peerOptions(&peerScript{}, store, dir, userDir))
	if err != nil {
		t.Fatal(err)
	}
	drive(first, "go")
	// The definition as v0.0.105 wrote it.
	if _, err := first.Kit.Recorder().Annotate(ctx, daxa2a.PeerNS, json.RawMessage(`{"name":"old","description":"copies","model":"","resolved_model":"echo","place":"clone","place_handle":"0123456789ab"}`)); err != nil {
		t.Fatal(err)
	}
	id := first.ID()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	create := [2]string{daxa2a.CreateTool, `{"name":"old","description":"anew"}`}
	calls := [][2]string{{daxa2a.SendTool, `{"peer":"old","input":"one"}`}, create, {daxa2a.CloseTool, `{"name":"old"}`}}
	resumed, err := agent.Resume(t.Context(), peerOptions(&peerScript{calls: calls}, store, dir, userDir), id)
	if err != nil {
		t.Fatal(err)
	}
	out := drive(resumed, "go on")
	if len(out) != 3 {
		t.Fatalf("outputs %q", out)
	}
	for i, want := range []string{"its copy 0123456789ab of the session's place is not opened again", "Close it with peer_close first", "Closed the peer old."} {
		if !strings.Contains(out[i], want) {
			t.Errorf("output %d = %q, want %q", i, out[i], want)
		}
	}
	if err := resumed.Close(); err != nil {
		t.Fatal(err)
	}

	calls = append(calls, [2]string{daxa2a.ListTool, `{}`}, create)
	again, err := agent.Resume(t.Context(), peerOptions(&peerScript{calls: calls}, store, dir, userDir), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { again.Close() })
	out = drive(again, "and again")
	if len(out) != 2 || strings.Contains(out[0], "old") || !strings.Contains(out[1], "Created the peer old") {
		t.Errorf("after a second resume: %q", out)
	}
}

// Two messages to one conversation of a peer in one response are both
// delivered, one after the other: the second waits for the first's
// task to end and is not refused as busy.
func TestTwoSendsToOneConversationRunInOrder(t *testing.T) {
	model := &peerScript{together: 1, calls: [][2]string{
		{daxa2a.CreateTool, `{"name":"reviewer","description":"reviews","instructions":"You are the ` + peerMarker + ` reviewer."}`},
		{daxa2a.SendTool, `{"peer":"reviewer","input":"one"}`},
		{daxa2a.SendTool, `{"peer":"reviewer","input":"two"}`},
	}}
	sess := newSession(t, model, agentsession.NewMemoryStore())
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	end, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	out := outputs(end)
	for i, o := range out {
		t.Logf("output %d: %q", i, o)
	}
	if len(out) != 3 {
		t.Fatalf("the run has %d call outputs, want 3", len(out))
	}
	sends := out[1:]
	first := slices.IndexFunc(sends, func(o string) bool { return strings.Contains(o, "peer saw 1 user messages") })
	second := slices.IndexFunc(sends, func(o string) bool { return strings.Contains(o, "peer saw 2 user messages") })
	if first < 0 || second < 0 {
		t.Fatalf("the two answers = %q, want one that saw one message and one that saw both", sends)
	}
	t.Logf("the message answered first was call %d of the response, the one answered second call %d", first+1, second+1)
	// The response's order holds: its first call is answered first
	// (agenttool's CallResource chains the two by their conversation).
	if first != 0 || second != 1 || !strings.Contains(sends[1], "[one | two]") {
		t.Errorf("the answers = %q, want the response's first message delivered first", sends)
	}
	if !strings.Contains(sends[second], "items: [user assistant user]") {
		t.Errorf("the second answer = %q, want it to have seen the first message and its answer", sends[second])
	}
}

// A peer's conversation cut in a tool call goes on when it is read from the record, also
// where the peer no longer has that tool: a resume with a changed tool set.
func TestACutCallOnTheRecordDoesNotStopTheConversation(t *testing.T) {
	store := agentsession.NewMemoryStore()
	dir, userDir := t.TempDir(), t.TempDir()
	started := make(chan struct{}, 1)
	hold := extension.Extension{Name: "hold", Policy: policy.Rules{Allow: []string{"hold"}},
		Tools: func(extension.ToolEnv) []agenttool.Tool {
			return []agenttool.Tool{agenttool.NewFunc("hold", "Waits.", json.RawMessage(`{"type":"object"}`), func(ctx context.Context, _ agenttool.Call) (agenttool.Result, error) {
				started <- struct{}{}
				<-ctx.Done()
				return agenttool.Result{}, ctx.Err()
			})}
		}}
	model := &teamScript{}
	options := func(more ...extension.Extension) agent.Options {
		o := peerOptions(model, store, dir, userDir)
		o.Policy.User.Allow = append(o.Policy.User.Allow, "task_cancel")
		o.Extensions = append(append(o.Extensions, tasks.New()), more...)
		return o
	}
	first, err := agent.New(t.Context(), options(hold))
	if err != nil {
		t.Fatal(err)
	}
	model.add("main", daxa2a.CreateTool, createPeer("reader", "AAA-MARKER", ""))
	model.add("main", daxa2a.SendTool, `{"peer":"reader","input":"wait","background":true}`)
	model.add("AAA", "hold", `{}`)
	out := drive(t, first, "go")
	_, task, ok := strings.Cut(out[len(out)-1], "running as task ")
	if !ok || len(task) < 32 {
		t.Fatalf("the send answered %q", out)
	}
	select {
	case <-started:
	case <-time.After(30 * time.Second):
		t.Fatal("the peer's call never began")
	}
	mainCall(t, first, model, "task_cancel", `{"id":"`+task[:32]+`"}`)
	id := first.ID()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	resumed, err := agent.Resume(t.Context(), options(), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resumed.Close() })
	if got := mainCall(t, resumed, model, daxa2a.SendTool, `{"peer":"reader","input":"again"}`); got != "ok" {
		t.Errorf("the resumed peer's next message answered %q", got)
	}
}
