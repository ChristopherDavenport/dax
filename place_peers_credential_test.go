package dax

// A place's credential never reaches a model, and nothing kept holds one: the token a
// harness makes for a peer's place lives in memory, the box is given only its verifier,
// the record names the place by handle alone, and a resumed session has the place
// reissued under a token of its own.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"
	wsbox "github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/tools"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/boxplace"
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

// toolNames are the names of the tools in every request the model was sent.
func (c *capturing) toolNames(t *testing.T) map[string]bool {
	t.Helper()
	names := map[string]bool{}
	for _, raw := range c.all() {
		var req struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Fatal(err)
		}
		for _, tl := range req.Tools {
			names[tl.Name] = true
		}
	}
	return names
}

// holds says which of the needles are in data.
func holds(data []byte, needles []string) []string {
	var found []string
	for _, n := range needles {
		if n != "" && bytes.Contains(data, []byte(n)) {
			found = append(found, n)
		}
	}
	return found
}

// scanTree is every file under dir that holds one of the needles.
func scanTree(t *testing.T, dir string, needles []string) []string {
	t.Helper()
	var hits []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		if len(holds(b, needles)) > 0 {
			hits = append(hits, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return hits
}

// A persistent box session with a clone peer is run, closed and resumed, with tokens
// made from a known source: the resumed peer works in its place and its earlier work
// is there, and no token, no verifier, nor the hash of one in another encoding is in
// the session store, in an export of the session, in anything the model was sent, or in
// the tool definitions it was shown.
func TestAResumedClonePeerLeavesNoCredentialAnywhere(t *testing.T) {
	seen := &capturing{inner: firstModel()}
	rig := newPeerRig(t, seen)
	rig.keepPlaces(true)
	id := firstSession(t, rig)

	peer := &messageModel{perMessage: [][][2]string{nil, {{"bash", `{"command":"cat peer.txt"}`}}}}
	seen.inner = &duo{peer: peer, parent: &scriptedCalls{calls: [][2]string{
		{"peer_send", `{"peer":"worker","input":"read it back"}`},
		{"derived", `{}`},
	}}}
	rig.opts.Streamer = seen
	s, outs := rig.resume(t, id, "go on")
	if len(outs) != 2 || !strings.Contains(outs[0], "place p1 (working)") {
		t.Fatalf("the resumed run: %q", outs)
	}
	if got := peer.outputs(); len(got) == 0 || !strings.Contains(got[len(got)-1], "from the peer") {
		t.Errorf("the resumed peer did not find its earlier work: %q", got)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	needles := rig.places.allForms()
	made := rig.places.rnd.tokens()
	if len(made) != 2 || len(needles) != 2*len(forms(made[0])) {
		t.Fatalf("%d tokens were made, want 2 (derive, then the resume's reissue)", len(made))
	}
	if made[0].Reveal() == made[1].Reveal() {
		t.Fatal("the resume used the first session's token")
	}
	// The box's own copy of what it was given: only verifiers, none the token itself.
	if got := scanTree(t, rig.opts.Root, needles); len(got) > 0 {
		t.Errorf("the session store holds a token or its hash: %v", got)
	}
	dir := t.TempDir()
	path, err := agent.Project(context.Background(), rig.opts.Root, id, dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := scanTree(t, dir, needles); len(got) > 0 {
		t.Errorf("the export %s holds a token or its hash: %v", path, got)
	}
	exported, _ := os.ReadFile(path)
	if !strings.Contains(string(exported), `"place_handle":"p1"`) {
		t.Errorf("the record does not name the place by handle: %s", exported)
	}
	if strings.Contains(string(exported), "place_secret") {
		t.Errorf("the record has a place_secret member")
	}
	for i, req := range seen.all() {
		if got := holds(req, needles); len(got) > 0 {
			t.Errorf("request %d to a model holds a token or its hash", i)
		}
	}
	if len(seen.all()) == 0 {
		t.Fatal("no request was captured")
	}
}

// A box session whose server keeps peers' places shows its model none of the harness's
// tools: not derive or reissue, not sweep, nor any tool of the maker offering.
func TestNoHarnessToolIsShownToAModelInABoxSession(t *testing.T) {
	seen := &capturing{inner: firstModel()}
	rig := newPeerRig(t, seen)
	rig.keepPlaces(true)
	s, _ := rig.run(t, "go")
	s.Close()
	names := seen.toolNames(t)
	if !names["peer_create"] || !names["bring"] {
		t.Fatalf("the model was not shown a box session's tools: %v", names)
	}
	// An unclaimed set's tool is shown as workspace-mcp_<set>__<tool>.
	for name := range names {
		for _, hidden := range []string{"derive", "reissue", "sweep", "make", "return", "abandon", "discards", "status", "drop"} {
			if name == hidden || strings.HasSuffix(name, "__"+hidden) {
				t.Errorf("the model was shown the harness's tool %s", name)
			}
		}
	}
	// The harness asked for the sets and the server served them to it.
	for _, set := range []string{wsbox.PeerPlaceSetID, wsbox.SweepSetID} {
		if !rig.ex.Serves(set) {
			t.Errorf("the box did not serve the harness set %s to the session that asked", set)
		}
	}
	// The peer set and the hidden sets are the two apart.
	if slices.Contains(boxHiddenSets, wsbox.PeerSetID) {
		t.Error("the model's own peer set (bring, derived) is hidden")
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
	ex, err := agent.ConnectExecutor(ctx, ct, agent.ExecutorOptions{Name: "dax", Version: "test", Hide: boxHiddenSets, TrustPlace: true})
	if err != nil {
		t.Fatal(err)
	}
	defer ex.Close()
	for _, set := range []string{wsbox.PeerPlaceSetID, wsbox.SweepSetID} {
		if ex.Serves(set) {
			t.Errorf("the box served %s to a session that did not ask", set)
		}
	}
}

// flaky is a box server whose first fails connections of a derived place say the token
// opens nothing, and which counts the connections it was asked for.
type flaky struct {
	sessionOpener
	mu    sync.Mutex
	fails int
	asked int
	seen  []string
}

func (f *flaky) ConnectDerived(ctx context.Context, tr mcp.Transport, token string) (*mcp.ServerSession, error) {
	f.mu.Lock()
	f.asked++
	f.seen = append(f.seen, token)
	fail := f.fails > 0
	if fail {
		f.fails--
	}
	f.mu.Unlock()
	if fail {
		return nil, wsbox.ErrSecret
	}
	return f.sessionOpener.ConnectDerived(ctx, tr, token)
}

// restingRig is a rig whose first session left a clone peer's place resting, and the
// session's id.
func restingRig(t *testing.T) (*peerRig, string, *boxPeers) {
	t.Helper()
	rig := newPeerRig(t, firstModel())
	rig.keepPlaces(true)
	id := firstSession(t, rig)
	return rig, id, rig.places.PeerPlaces.(*boxPeers)
}

// A first connect that says the token opens nothing (another process reissued in
// between) is followed by exactly one more reissue and connect, with a new token.
func TestAReopenWhoseTokenOpensNothingTriesOnceMoreWithANewToken(t *testing.T) {
	rig, _, bp := restingRig(t)
	f := &flaky{sessionOpener: bp.srv, fails: 1}
	bp.srv = f
	p, err := bp.Reopen(context.Background(), "p1")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if f.asked != 2 || f.seen[0] == f.seen[1] {
		t.Errorf("%d connections with tokens %d distinct, want 2 with 2 new tokens", f.asked, len(f.seen))
	}
	if st := rig.m.place(placeIDs(rig.m)[1]).state; st != "working" {
		t.Errorf("the reopened place is %s", st)
	}
}

// A second failure is the place being unavailable, after exactly two connections.
func TestAReopenWhoseTokenOpensNothingTwiceIsUnavailable(t *testing.T) {
	_, _, bp := restingRig(t)
	f := &flaky{sessionOpener: bp.srv, fails: 5}
	bp.srv = f
	_, err := bp.Reopen(context.Background(), "p1")
	var gone *extension.PlaceUnavailableError
	if !errors.Is(err, extension.ErrPlaceUnavailable) || !errors.As(err, &gone) || gone.State != extension.PlaceStateResting {
		t.Fatalf("Reopen = %v, want ErrPlaceUnavailable with the state resting", err)
	}
	if f.asked != 2 {
		t.Errorf("%d connections, want 2", f.asked)
	}
	if strings.Contains(err.Error(), f.seen[0]) || strings.Contains(err.Error(), f.seen[1]) {
		t.Errorf("the error holds a token: %v", err)
	}
	// The place was left resting, so a later attempt can open it.
	f.mu.Lock()
	f.fails = 0
	f.mu.Unlock()
	p, err := bp.Reopen(context.Background(), "p1")
	if err != nil {
		t.Fatalf("a later Reopen: %v", err)
	}
	p.Close()
}

// Through a resume: two tokens that open nothing leave a place that is still resting. The
// peer is not given a fresh place (that would strand a good one under its slot): the
// message is answered with an error that says to send it again, and the next message
// reissues the place and opens it, with the peer's earlier work in it.
func TestAResumedPeerWhoseTokenOpensNothingKeepsItsRestingPlaceAndRetries(t *testing.T) {
	rig, id, bp := restingRig(t)
	bp.srv = &flaky{sessionOpener: bp.srv, fails: 2}
	peer := &messageModel{perMessage: [][][2]string{nil, {{"bash", `{"command":"cat peer.txt"}`}}}}
	rig.opts.Streamer = &duo{peer: peer, parent: &scriptedCalls{calls: [][2]string{
		{"peer_send", `{"peer":"worker","input":"carry on"}`},
		{"peer_send", `{"peer":"worker","input":"carry on"}`},
	}}}
	_, outs := rig.resume(t, id, "go on")
	if len(outs) != 2 {
		t.Fatalf("%d outputs: %q", len(outs), outs)
	}
	if !strings.Contains(outs[0], "place p1 from the earlier session could not be opened this time; it is kept as it was, so send the message again") || strings.Contains(outs[0], "place p2") {
		t.Errorf("the first send: %q", outs[0])
	}
	if !strings.Contains(outs[1], "place p1 (working)") {
		t.Errorf("the second send did not open the place again: %q", outs[1])
	}
	if got := peer.outputs(); len(got) == 0 || !strings.Contains(got[len(got)-1], "from the peer") {
		t.Errorf("the peer's earlier work is not there: %q", got)
	}
	if n := len(placeIDs(rig.m)); n != 2 {
		t.Errorf("%d places, want the parent and the one child", n)
	}
}

// Past the retry, a place that is not resting is not given back; what the peer and the
// main agent are told depends on what became of it, and the peer is in a fresh place.
func TestAPlaceThatCannotBeReopenedIsToldByWhatBecameOfIt(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state workspace.DerivedState
		peer  string // what the peer is told
		note  string // what the main agent's result says
	}{
		{"held", workspace.StateHeld,
			"[Your earlier work is in p1, which was handed over and waits to be brought; you are in a fresh copy of the main agent's files, taken at ",
			"[Note: its earlier work is in p1, which was handed over and can be brought with `bring p1`, so it works in a fresh copy.]"},
		{"working", workspace.StateWorking,
			"[Your place from the earlier session (p1) is still open in another session; you are in a fresh copy of the main agent's files, taken at ",
			"[Note: its earlier place p1 is still open in another session, so it works in a fresh copy.]"},
		{"brought", workspace.StateBrought,
			"[Your earlier work in p1 was already brought to the main agent; you are in a fresh copy of the main agent's files, taken at ",
			"[Note: its earlier work in p1 was already brought, and there is no handle left to bring, so it works in a fresh copy.]"},
		{"gone", workspace.StateGone,
			"[Your earlier work is gone: p1 no longer exists, so nothing can be brought; you are in a fresh copy of the main agent's files, taken at ",
			"[Note: its earlier work is gone: p1 no longer exists, so there is nothing to bring, so it works in a fresh copy.]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig, id, _ := restingRig(t)
			old := rig.m.place(placeIDs(rig.m)[1])
			rig.m.mu.Lock()
			old.state = tc.state
			rig.m.mu.Unlock()
			peer := &messageModel{perMessage: [][][2]string{nil, {{"write", `{"path":"fresh.txt","content":"new\n"}`}}}}
			rig.opts.Streamer = &duo{peer: peer, parent: &scriptedCalls{calls: [][2]string{
				{"peer_send", `{"peer":"worker","input":"carry on"}`},
			}}}
			_, outs := rig.resume(t, id, "go on")
			if len(outs) != 1 || !strings.Contains(outs[0], tc.note) || !strings.Contains(outs[0], "place p2 (working)") {
				t.Errorf("the send: %q, want it to hold %q and a place p2", outs, tc.note)
			}
			texts := peer.sent()
			if len(texts) == 0 || !strings.Contains(texts[0], tc.peer) {
				t.Errorf("the peer was told %q, want %q", texts, tc.peer)
			}
		})
	}
}

// An old record carries the place's secret: it is not used, not written again, and the
// peer's place is found by its handle, reissued under a token of its own.
func TestAnOldRecordsPlaceSecretIsNeitherUsedNorWrittenAgain(t *testing.T) {
	rig, id, bp := restingRig(t)
	const old = "OLD-PLACE-SECRET-0123456789abcdefghijklmnopqrstuvwxyz"
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s, err := agent.Resume(ctx, rig.opts, id)
	if err != nil {
		t.Fatal(err)
	}
	// The record an older dax wrote: the definition with the secret beside the handle.
	if _, err := s.Recorder().Annotate(ctx, a2a.PeerNS, map[string]any{
		"name": "worker", "description": "works", "model": "", "resolved_model": "echo",
		"instructions": "", "place": "clone", "place_handle": "p1", "place_secret": old,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	f := &flaky{sessionOpener: bp.srv}
	bp.srv = f

	peer := &messageModel{perMessage: [][][2]string{nil, {{"bash", `{"command":"cat peer.txt"}`}}}}
	rig.opts.Streamer = &duo{peer: peer, parent: &scriptedCalls{calls: [][2]string{
		{"peer_send", `{"peer":"worker","input":"read it back"}`},
	}}}
	s2, outs := rig.resume(t, id, "go on")
	if len(outs) != 1 || !strings.Contains(outs[0], "place p1 (working)") {
		t.Fatalf("the send: %q", outs)
	}
	if got := peer.outputs(); len(got) == 0 || !strings.Contains(got[len(got)-1], "from the peer") {
		t.Errorf("the peer's work is not there: %q", got)
	}
	for _, tok := range f.seen {
		if tok == old || strings.Contains(tok, "OLD-PLACE") {
			t.Error("the old secret was presented to the box")
		}
	}
	if err := s2.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err := agent.Project(context.Background(), rig.opts.Root, id, dir); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, id+".jsonl"))
	// The one entry the test wrote is the only one that holds it.
	if c := bytes.Count(b, []byte(old)); c != 1 {
		t.Errorf("the old secret is in the record %d times, want only the entry written as an older dax did", c)
	}
}

// A persistent box left by a v0.0.17-era dax: its kept-peers file is of the old format (no
// version, a hash of the secret the box once gave out). A new process (a new box server over
// the same state directory) finds the parent, drops the old hashes at load, so that the old
// secret opens nothing, allows reissue, and opens the peer's place under a token of the
// harness's own, with the peer's earlier work in it.
func TestAPeerOfAnOlderPersistentBoxIsReissuedAndFound(t *testing.T) {
	ctx := context.Background()
	m := newPeerFakeMaker(t)
	state := t.TempDir()

	// The first process: a persistent parent, a derived place with the peer's work.
	srvA := boxOverIn(t, m, state)
	connectA := func(srv *wsbox.Server) (*agent.Executor, *boxplace.Lifecycle) {
		st, ct := mcp.NewInMemoryTransports()
		if _, err := srv.Connect(ctx, st); err != nil {
			t.Fatal(err)
		}
		ex, err := agent.ConnectExecutor(ctx, ct, agent.ExecutorOptions{Name: "dax", Version: "test", Hide: boxHiddenSets, Sets: boxAskedSets, TrustPlace: true})
		if err != nil {
			t.Fatal(err)
		}
		return ex, boxplace.NewLifecycle(ex)
	}
	exA, lcA := connectA(srvA)
	made, _, err := lcA.Make(ctx, "clone", true)
	if err != nil {
		t.Fatal(err)
	}
	bpA := &boxPeers{srv: srvA, parent: lcA, xo: agent.ExecutorOptions{Name: "dax", Version: "test", Hide: boxHiddenSets, TrustPlace: true}, rand: &seqRand{seed: 0x11}}
	first, err := bpA.Derive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	child := m.dirOf(placeIDs(m)[1])
	if err := os.WriteFile(filepath.Join(child, "peer.txt"), []byte("from the peer\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	exA.Close()
	// The kept file is the newer format; turn it into the older one.
	path := filepath.Join(state, "box-kept", made.ID+".peers.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the persistent parent kept no record of its peers: %v", err)
	}
	var rec map[string]any
	if err := json.Unmarshal(raw, &rec); err != nil {
		t.Fatal(err)
	}
	const oldSecret = "an-old-place-secret-the-box-once-gave-out"
	delete(rec, "version")
	for _, e := range rec["peers"].([]any) {
		e.(map[string]any)["hash"] = hexSHA(oldSecret)
	}
	old, _ := json.Marshal(rec)
	if err := os.WriteFile(path, old, 0o600); err != nil {
		t.Fatal(err)
	}
	srvA.Close()

	// A new process over the same maker and state directory finds the parent again.
	m.found = made.ID
	srvB := boxOverIn(t, m, state)
	exB, lcB := connectA(srvB)
	defer exB.Close()
	again, found, err := lcB.Make(ctx, "clone", true)
	if err != nil || !found || again.ID != made.ID {
		t.Fatalf("the new process did not find the parent: %+v found=%v err=%v", again, found, err)
	}
	bpB := &boxPeers{srv: srvB, parent: lcB, xo: agent.ExecutorOptions{Name: "dax", Version: "test", Hide: boxHiddenSets, TrustPlace: true}, rand: &seqRand{seed: 0x22}}
	// The old secret opens nothing: its hash was dropped at load.
	st, _ := mcp.NewInMemoryTransports()
	if _, err := srvB.ConnectDerived(ctx, st, oldSecret); !errors.Is(err, wsbox.ErrSecret) {
		t.Fatalf("the old secret: %v, want it to open nothing", err)
	}
	p, err := bpB.Reopen(ctx, "p1")
	if err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	defer p.Close()
	if got := readIn(t, child, "peer.txt"); got != "from the peer\n" {
		t.Errorf("the peer's earlier work: %q", got)
	}
	res, err := p.Executor().Call(ctx, connect.Call{Tool: "read", Call: agenttool.Call{Args: json.RawMessage(`{"path":"peer.txt"}`)}})
	if err != nil || !strings.Contains(tools.Text(res), "from the peer") {
		t.Errorf("the reopened place does not show the work: %v %q", err, tools.Text(res))
	}
}

func hexSHA(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// A resting place that is refused again and again does not strand the peer: two
// refusals fail the message and keep the handle, the third gives a fresh place and says so
// once.
func TestARestingPlaceThatNeverOpensGivesAFreshPlaceAtTheThirdRefusal(t *testing.T) {
	rig, id, bp := restingRig(t)
	bp.srv = &flaky{sessionOpener: bp.srv, fails: 6}
	peer := &messageModel{perMessage: [][][2]string{nil, {{"write", `{"path":"fresh.txt","content":"new\n"}`}}}}
	rig.opts.Streamer = &duo{peer: peer, parent: &scriptedCalls{calls: [][2]string{
		{"peer_send", `{"peer":"worker","input":"one"}`},
		{"peer_send", `{"peer":"worker","input":"two"}`},
		{"peer_send", `{"peer":"worker","input":"three"}`},
		{"peer_send", `{"peer":"worker","input":"four"}`},
	}}}
	_, outs := rig.resume(t, id, "go on")
	if len(outs) != 4 {
		t.Fatalf("%d outputs: %q", len(outs), outs)
	}
	for i := 0; i < 2; i++ {
		if !strings.Contains(outs[i], "could not be opened this time; it is kept as it was, so send the message again") || strings.Contains(outs[i], "place p2") {
			t.Errorf("message %d: %q", i+1, outs[i])
		}
	}
	const note = "[Note: its earlier place p1 rests and could not be given back, so it works in a fresh copy. The old place still holds its work and a slot; closing the peer (`peer_close worker` with drop_work: true) drops it, and the present place too, so `bring` that one first.]"
	if !strings.Contains(outs[2], note) || !strings.Contains(outs[2], "place p2 (working)") {
		t.Errorf("the third message: %q", outs[2])
	}
	if strings.Contains(outs[3], "Note:") {
		t.Errorf("the note is said again: %q", outs[3])
	}
	texts := peer.sent()
	if len(texts) == 0 || !strings.Contains(texts[0], "[Your place from the earlier session (p1) rests and could not be opened; you are in a fresh copy of the main agent's files, taken at ") {
		t.Errorf("the peer was told %q", texts)
	}
}

// An open between the refusals resets the count: a place refused once and then opened is
// the peer's again, with no note.
func TestAnOpenBetweenRefusalsResetsTheCount(t *testing.T) {
	rig, id, bp := restingRig(t)
	bp.srv = &flaky{sessionOpener: bp.srv, fails: 2}
	peer := &messageModel{perMessage: [][][2]string{nil, {{"bash", `{"command":"cat peer.txt"}`}}}}
	rig.opts.Streamer = &duo{peer: peer, parent: &scriptedCalls{calls: [][2]string{
		{"peer_send", `{"peer":"worker","input":"one"}`},
		{"peer_send", `{"peer":"worker","input":"two"}`},
	}}}
	_, outs := rig.resume(t, id, "go on")
	if len(outs) != 2 || !strings.Contains(outs[0], "send the message again") || !strings.Contains(outs[1], "place p1 (working)") || strings.Contains(outs[1], "Note:") {
		t.Errorf("outputs: %q", outs)
	}
}
