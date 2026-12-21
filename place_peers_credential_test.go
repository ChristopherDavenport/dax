package dax

// A place's credential never reaches a model, and nothing kept holds one: the token a
// harness makes for a peer's place lives in memory, the box is given only its verifier,
// the record names the place by handle alone, and a resumed session has the place
// reissued under a token of its own.

import (
	"bytes"
	"context"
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

	"github.com/ChristopherDavenport/openresponses"
	wsbox "github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/extension"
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
	rig.places.mu.Lock()
	n := len(rig.places.tokens)
	rig.places.mu.Unlock()
	if n != 2 || len(needles) != 2*len(forms(rig.places.tokens[0])) {
		t.Fatalf("%d tokens were made, want 2 (derive, then the resume's reissue)", n)
	}
	if rig.places.tokens[0].Reveal() == rig.places.tokens[1].Reveal() {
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
	if !errors.Is(err, extension.ErrPlaceUnavailable) {
		t.Fatalf("Reopen = %v, want ErrPlaceUnavailable", err)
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

// Through a resume: the two failures give the peer a fresh place, and the peer and the
// main agent are told the old handle.
func TestAResumedPeerWhoseTokenOpensNothingGetsAFreshPlaceAndANote(t *testing.T) {
	rig, id, bp := restingRig(t)
	bp.srv = &flaky{sessionOpener: bp.srv, fails: 2}
	peer := &messageModel{perMessage: [][][2]string{nil, {{"write", `{"path":"fresh.txt","content":"new\n"}`}}}}
	rig.opts.Streamer = &duo{peer: peer, parent: &scriptedCalls{calls: [][2]string{
		{"peer_send", `{"peer":"worker","input":"carry on"}`},
	}}}
	_, outs := rig.resume(t, id, "go on")
	if len(outs) != 1 || !strings.Contains(outs[0], "its place p1 from the earlier session could not be opened again") || !strings.Contains(outs[0], "place p2 (working)") {
		t.Errorf("the send: %q", outs)
	}
	texts := peer.sent()
	if len(texts) == 0 || !strings.Contains(texts[0], "(p1) could not be opened again") {
		t.Errorf("the peer was told %q", texts)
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
