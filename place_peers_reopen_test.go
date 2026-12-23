package dax

// Opening a peer's place again (refused, gone, an older record's handle, left by a
// dax that died), and what a model is offered of the box: no tool of the places set.

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"
	wsbox "github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/a2a"
)

// capturing is a model that keeps every request it is sent, as the model is shown it:
// the items, the instructions and the tool definitions.
type capturing struct {
	inner openresponses.Streamer
	mu    sync.Mutex
	reqs  [][]byte
}

func (c *capturing) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.reqs = append(c.reqs, b)
	c.mu.Unlock()
	return c.inner.CreateStream(ctx, req, sink)
}

func (c *capturing) all() [][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.reqs)
}

// A box session shows no model, the session's or a peer's, a tool of the place or of
// the places set. bring and derived are dax's own, shown to the session's model and
// to no peer that was not given them.
func TestNoHarnessToolIsShownToAModelInABoxSession(t *testing.T) {
	seen := &capturing{inner: firstModel()}
	rig := newPeerRig(t, seen)
	s, _ := rig.run(t, "go")
	s.Close()
	peers, mains := 0, 0
	for _, raw := range seen.all() {
		var req struct {
			Instructions string `json:"instructions"`
			Tools        []struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				Parameters  json.RawMessage `json:"parameters"`
			} `json:"tools"`
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Fatal(err)
		}
		peer := strings.Contains(req.Instructions, "You work in a copy of the main agent's files")
		var own []string
		for _, tl := range req.Tools {
			name := tl.Name[strings.LastIndex(tl.Name, "__")+1:]
			name = strings.TrimPrefix(name, "_")
			switch name {
			case "derive", "reopen", "land", "drop", "sweep", "make", "return", "abandon", "discards", "status":
				t.Errorf("a model was shown the harness's tool %s", tl.Name)
			case "bring", "derived":
				own = append(own, tl.Name)
				if strings.Contains(string(tl.Parameters), `"from"`) || strings.Contains(string(tl.Parameters), `"of"`) {
					t.Errorf("%s is the box's tool: %s", tl.Name, tl.Parameters)
				}
			}
		}
		slices.Sort(own)
		if peer {
			peers++
			if len(own) != 0 {
				t.Errorf("a peer was given %v", own)
			}
			continue
		}
		mains++
		if !slices.Equal(own, []string{"bring", "derived"}) {
			t.Errorf("the session's model was shown %v", own)
		}
	}
	if peers == 0 || mains == 0 {
		t.Fatalf("%d requests of peers and %d of the session were seen", peers, mains)
	}
	if !rig.ex.Serves(wsbox.PlacesSetID) {
		t.Error("the box did not serve the places set to the session that asked")
	}
}

// A connection that asks for no harness set is served none.
func TestASessionThatAsksForNoHarnessSetIsServedNone(t *testing.T) {
	ctx := context.Background()
	m := newPeerFakeMaker(t)
	srv := boxOver(t, m)
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, st); err != nil {
		t.Fatal(err)
	}
	ex, err := agent.OpenWorkspace(ctx, boxWorkspace(ct, nil), testClient)
	if err != nil {
		t.Fatal(err)
	}
	defer ex.Close()
	if ex.Serves(wsbox.PlacesSetID) {
		t.Error("the box served the places set to a session that did not ask")
	}
}

// restingRig is a rig whose first session left a clone peer's place resting, and the
// session's id.
func restingRig(t *testing.T) (*peerRig, string) {
	t.Helper()
	rig := newPeerRig(t, firstModel())
	rig.keepPlaces(true)
	return rig, firstSession(t, rig)
}

// twoSends resumes id and sends the peer two messages; the peer reads its file at the
// second it gets.
func twoSends(t *testing.T, rig *peerRig, id string, n int) ([]string, *messageModel) {
	t.Helper()
	read := [][2]string{{"bash", `{"command":"cat peer.txt"}`}}
	peer := &messageModel{perMessage: [][][2]string{nil, read, read}}
	var calls [][2]string
	for range n {
		calls = append(calls, sendMore)
	}
	rig.opts.Streamer = &duo{peer: peer, parent: &scriptedCalls{calls: calls}}
	_, outs := rig.resume(t, id, "go on")
	if len(outs) != n {
		t.Fatalf("%d outputs, want %d: %q", len(outs), n, outs)
	}
	return outs, peer
}

// A resting place that the maker says is in use is kept: the message is answered with
// its words, and the next opens it.
func TestAResumedPeersRestingPlaceThatIsRefusedIsKeptAndRetried(t *testing.T) {
	rig, id := restingRig(t)
	rig.m.refuse = 1
	outs, peer := twoSends(t, rig, id, 2)
	if !strings.Contains(outs[0], "place "+p1+" from the earlier session could not be opened again: ") || !strings.Contains(outs[0], "not yet") || !strings.Contains(outs[0], "; its work is kept, and a later `dax --box` run lands it as a branch if nothing opens it") || strings.Contains(outs[0], p2) {
		t.Errorf("the first send: %q", outs[0])
	}
	if !strings.Contains(outs[1], "place "+p1+" (working)") || strings.Contains(outs[1], "Note:") {
		t.Errorf("the second send did not open the place again: %q", outs[1])
	}
	if got := peer.outputs(); len(got) == 0 || !strings.Contains(got[len(got)-1], "from the peer") {
		t.Errorf("the peer's earlier work is not there: %q", got)
	}
	if n := len(placeIDs(rig.m)); n != 2 {
		t.Errorf("%d places, want the session's and the peer's one", n)
	}
}

// A place that is not resting is not opened again: what the peer and the main agent
// are told depends on what became of it, and the peer is in a fresh place.
func TestAPlaceThatCannotBeReopenedIsToldByWhatBecameOfIt(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state workspace.DerivedState
		peer  string // what the peer is told
		note  string // what the main agent's result says
	}{
		{"held", workspace.StateHeld,
			"[Your earlier work is in " + p1 + ", which was handed over and waits to be brought; you are in a fresh copy of the main agent's files, taken at ",
			"[Note: its earlier work is in " + p1 + ", which was handed over and can be brought with `bring " + p1 + "`, so it works in a fresh copy.]"},
		{"working", workspace.StateWorking,
			"[Your place from the earlier session (" + p1 + ") is still open in another session; you are in a fresh copy of the main agent's files, taken at ",
			"[Note: its earlier place " + p1 + " is still open in another session, so it works in a fresh copy.]"},
		{"gone", workspace.StateGone,
			"[Your place from the earlier session (" + p1 + ") is not one of this session's any more, so it cannot be opened or brought here",
			"[Note: its earlier place " + p1 + " is not one of this session's any more, so it cannot be opened or brought here"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig, id := restingRig(t)
			setState(rig, p1, tc.state)
			outs, peer := twoSends(t, rig, id, 1)
			if !strings.Contains(outs[0], tc.note) || !strings.Contains(outs[0], "place "+p2+" (working)") {
				t.Errorf("the send: %q, want it to hold %q and a fresh place", outs, tc.note)
			}
			if texts := peer.sent(); len(texts) == 0 || !strings.Contains(texts[0], tc.peer) {
				t.Errorf("the peer was told %q, want %q", texts, tc.peer)
			}
		})
	}
}

// A handle that is not of the session's places is a place that is gone: an older
// record's (p1), whose secret is not written again, and a place at rest that was
// derived from another session's, which the server would open.
func TestAHandleThatIsNotTheSessionsIsAPlaceThatIsGone(t *testing.T) {
	for _, handle := range []string{"p1", "another session's"} {
		t.Run(handle, func(t *testing.T) { goneHandle(t, handle) })
	}
}

func goneHandle(t *testing.T, handle string) {
	rig, id := restingRig(t)
	fresh := p2
	if handle != "p1" {
		rig.m.mu.Lock()
		theirs := rig.m.newPlace("ffffffffffff", rig.m.places[p1].dir)
		theirs.state = workspace.StateResting
		rig.m.mu.Unlock()
		handle, fresh = theirs.id, "00000000b003"
	}
	const secret = "OLD-PLACE-SECRET-0123456789abcdefghijklmnopqrstuvwxyz"
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s, err := agent.Resume(ctx, rig.opts, id)
	if err != nil {
		t.Fatal(err)
	}
	// The record an older dax wrote: the definition with a counted handle.
	if _, err := s.Recorder().Annotate(ctx, a2a.PeerNS, map[string]any{
		"name": "worker", "description": "works", "model": "", "resolved_model": "echo",
		"instructions": "", "place": "clone", "place_handle": handle, "place_secret": secret,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	outs, peer := twoSends(t, rig, id, 1)
	if !strings.Contains(outs[0], "its earlier place "+handle+" is not one of this session's any more") || !strings.Contains(outs[0], "place "+fresh+" (working)") {
		t.Errorf("the send: %q", outs[0])
	}
	if texts := peer.sent(); len(texts) == 0 || !strings.Contains(texts[0], "("+handle+") is not one of this session's any more") || strings.Contains(texts[0], secret) {
		t.Errorf("the peer was told %q", texts)
	}
}

// A dax that dies closes nothing: its peer's place is left working, held by nobody.
// The next dax's sweep, at its start, has it rest, and the resumed session's message
// opens it with the peer's work in it.
func TestAPlaceLeftByADaxThatDiedIsReopened(t *testing.T) {
	m := newPeerFakeMaker(t)
	state := t.TempDir()
	rig := newPeerRigOn(t, firstModel(), m, state)
	rig.keepPlaces(true)
	s, outs := rig.run(t, "go")
	if len(outs) != 2 || !strings.Contains(outs[1], "place "+p1+" (working)") {
		t.Fatalf("the first session: %q", outs)
	}
	id := s.ID()
	// As where dax is exiting: no peer's connection is closed.
	atExit.exiting.Store(true)
	err := s.Close()
	atExit.exiting.Store(false)
	if err != nil {
		t.Fatal(err)
	}
	if st := stateOf(rig, p1); st != workspace.StateWorking {
		t.Fatalf("the place is %s, want working", st)
	}
	m.mu.Lock()
	m.dead[p1], m.found = true, mainPlace
	m.mu.Unlock()

	next := newPeerRigOn(t, firstModel(), m, state)
	next.keepPlaces(true)
	next.opts.Root, next.opts.UserDir = rig.opts.Root, rig.opts.UserDir
	got, peer := twoSends(t, next, id, 1)
	if !strings.Contains(got[0], "place "+p1+" (working)") {
		t.Errorf("the send: %q", got[0])
	}
	if texts := peer.sent(); len(texts) == 0 || !strings.Contains(texts[len(texts)-1], "You are back in your place, "+p1) {
		t.Errorf("the peer was told %q", texts)
	}
}

// bring takes a place derived from the session's alone: the held work of another
// session's is not brought, though the server would bring it.
func TestBringOfAPlaceThatIsNotTheSessionsIsRefused(t *testing.T) {
	steps := &scriptedCalls{}
	rig := newPeerRig(t, &duo{peer: &messageModel{}, parent: steps})
	rig.m.mu.Lock()
	theirs := rig.m.newPlace("ffffffffffff", rig.m.places[mainPlace].dir)
	theirs.state = workspace.StateHeld
	rig.m.mu.Unlock()
	steps.calls = [][2]string{{"bring", `{"handle":"` + theirs.id + `"}`}}
	s, outs := rig.run(t, "go")
	defer s.Close()
	if want := "the place " + theirs.id + " is over, or not one of this session's, not held, so nothing is brought"; len(outs) != 1 || !strings.Contains(outs[0], want) {
		t.Errorf("bring: %q, want %q", outs, want)
	}
	if st := stateOf(rig, theirs.id); st != workspace.StateHeld {
		t.Errorf("the other session's place is %s", st)
	}
}

// Opening a place again is refused for the cap in the words a derive is, and the
// place is kept.
func TestAReopenAtTheCapIsSaidInTheModelsWords(t *testing.T) {
	m := newPeerFakeMaker(t)
	m.slots = 1
	rig := newPeerRigOn(t, firstModel(), m, "")
	rig.keepPlaces(true)
	id := firstSession(t, rig)
	other, err := rig.places.Derive(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	outs, _ := twoSends(t, rig, id, 1)
	for _, want := range []string{"place " + p1 + " from the earlier session could not be opened again: no place for this peer:", "close a peer with peer_close", "its work is kept"} {
		if !strings.Contains(outs[0], want) {
			t.Errorf("the send: %q lacks %q", outs[0], want)
		}
	}
	if strings.Contains(outs[0], "this server holds") {
		t.Errorf("the send holds the server's words: %q", outs[0])
	}
}

// A hand-over that fails leaves the peer's place open without its tools: the next
// message is refused, saying so, until bring hands it over.
func TestAFailedHandOverStopsThePeerUntilItIsBrought(t *testing.T) {
	bring := [2]string{"bring", `{"handle":"` + p1 + `"}`}
	steps := &scriptedCalls{calls: [][2]string{createWorker, sendWorker}}
	rig := newPeerRig(t, &duo{peer: workerModel(), parent: steps})
	s, _ := rig.run(t, "go")
	defer s.Close()
	rig.m.mu.Lock()
	rig.m.failReturn = 1
	rig.m.mu.Unlock()
	outs := callAll(t, s, steps, bring, sendMore, bring, sendMore)
	holdsAll(t, "the failed bring", outs[0], "handing over "+p1, "the work tree is busy")
	holdsAll(t, "the send after it", outs[1], "ending its place "+p1+" failed", "`bring "+p1+"` hands its work over", "drop_work: true ends it")
	holdsAll(t, "bring again", outs[2], "was idle with its place still open", "refs/heads/brought/"+p1+"/main")
	holdsAll(t, "the send after that", outs[3], "place "+p2+" (working)")
}
