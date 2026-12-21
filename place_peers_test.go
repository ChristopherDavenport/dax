package dax

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/openresponses/echo"
	wsbox "github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/ext/boxcheck"
	"github.com/ChristopherDavenport/dax/ext/boxpeer"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/boxplace"
	"github.com/ChristopherDavenport/dax/policy"
)

// messageModel is the peer's model: each message it is sent (a user message) has a
// list of calls of its own, made one after another, then it answers. It keeps the
// text of the messages it was sent.
type messageModel struct {
	perMessage [][][2]string

	mu    sync.Mutex
	texts []string
	outs  []string
}

func (m *messageModel) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	users, step, afterOutput := 0, 0, false
	var last string
	var outs []string
	for _, it := range req.Input {
		switch v := it.(type) {
		case *openresponses.Message:
			switch {
			case v.Role == openresponses.RoleAssistant:
				afterOutput = false
			case v.Role == openresponses.RoleUser && !afterOutput:
				users++
				step = 0
				last = v.Text()
			}
		case *openresponses.FunctionCallOutput:
			step++
			afterOutput = true
			outs = append(outs, v.Output.Text)
		default:
			afterOutput = false
		}
	}
	m.mu.Lock()
	m.outs = outs
	if len(m.texts) < users {
		m.texts = append(m.texts, last)
	}
	m.mu.Unlock()
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	var calls [][2]string
	if users > 0 && users <= len(m.perMessage) {
		calls = m.perMessage[users-1]
	}
	if step < len(calls) {
		call, err := em.FunctionCall("", calls[step][0])
		if err != nil {
			return err
		}
		if err := call.Arguments(calls[step][1]); err != nil {
			return err
		}
		if err := call.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text("did it"); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

func (m *messageModel) sent() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.texts...)
}

// duo is the parent and its peer, told apart by the place the peer's instructions name.
type duo struct {
	echo.Adapter
	parent openresponses.Streamer
	peer   *messageModel
	// inner is a peer the peer creates, which names itself in its instructions.
	inner *messageModel
}

// scriptedCalls makes one call for each tool output since the last user message, then
// answers.
type scriptedCalls struct{ calls [][2]string }

func (m *scriptedCalls) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	return (&steps{parent: m.calls}).CreateStream(ctx, req, sink)
}

func (d *duo) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if d.inner != nil && strings.Contains(req.Instructions, "You are the inner peer") {
		return d.inner.CreateStream(ctx, req, sink)
	}
	if strings.Contains(req.Instructions, "You work in a copy of the main agent's files") {
		return d.peer.CreateStream(ctx, req, sink)
	}
	return d.parent.CreateStream(ctx, req, sink)
}

// seqRand is an injected source of randomness: 32 bytes of a counter and a seed, so a
// test knows each token that is made.
type seqRand struct {
	mu   sync.Mutex
	seed byte
	n    byte
}

func (r *seqRand) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.n++
	for i := range p {
		p[i] = r.seed ^ r.n ^ byte(i*7)
	}
	return len(p), nil
}

// recordingPlaces is PeerPlaces that keeps the tokens it was given (a test's view of
// what the harness holds), for a test to look for in what the model is shown and
// in everything kept.
type recordingPlaces struct {
	agent.PeerPlaces
	mu     sync.Mutex
	tokens []boxplace.Token
}

func (r *recordingPlaces) note(p agent.PeerPlace) {
	if bp, ok := p.(*boxPeer); ok {
		r.mu.Lock()
		r.tokens = append(r.tokens, bp.token)
		r.mu.Unlock()
	}
}

func (r *recordingPlaces) Derive(ctx context.Context) (agent.PeerPlace, error) {
	p, err := r.PeerPlaces.Derive(ctx)
	if err == nil {
		r.note(p)
	}
	return p, err
}

func (r *recordingPlaces) Reopen(ctx context.Context, handle string) (agent.PeerPlace, error) {
	p, err := r.PeerPlaces.Reopen(ctx, handle)
	if err == nil {
		r.note(p)
	}
	return p, err
}

// forms are what a token is looked for as: itself, its verifier, and the other
// encodings of the verifier's bytes.
func forms(t boxplace.Token) []string {
	sum := sha256.Sum256([]byte(t.Reveal()))
	return []string{t.Reveal(), t.Verifier(), base64.StdEncoding.EncodeToString(sum[:]), base64.RawURLEncoding.EncodeToString(sum[:]), base64.RawStdEncoding.EncodeToString(sum[:]), base64.URLEncoding.EncodeToString(sum[:])}
}

// allForms are the forms of every token the rig's places made.
func (r *recordingPlaces) allForms() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, t := range r.tokens {
		out = append(out, forms(t)...)
	}
	return out
}

// peerRig is a session in a box over the fake maker, with peers' places.
type peerRig struct {
	m      *peerFakeMaker
	lc     *boxplace.Lifecycle
	ex     *agent.Executor
	places *recordingPlaces
	reg    *boxpeer.Registry
	parent string // the session's place
	opts   agent.Options
}

func newPeerRig(t *testing.T, model openresponses.Streamer) *peerRig {
	t.Helper()
	return newPeerRigEco(t, model, false)
}

// newPeerRigEco is newPeerRig over a Go module whose ecosystem checks the box derives,
// with the check set offered, when eco.
func newPeerRigEco(t *testing.T, model openresponses.Streamer, eco bool) *peerRig {
	t.Helper()
	ctx := context.Background()
	m := newPeerFakeMaker(t)
	m.eco = eco
	srv := boxOver(t, m)
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, st); err != nil {
		t.Fatal(err)
	}
	xo := agent.ExecutorOptions{Name: "dax", Version: "test", Hide: boxHiddenSets, Sets: boxAskedSets, TrustPlace: true}
	ex, err := agent.ConnectExecutor(ctx, ct, xo)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ex.Close() })
	lc := boxplace.NewLifecycle(ex)
	made, _, err := lc.Make(ctx, "clone", false)
	if err != nil {
		t.Fatal(err)
	}
	ex.Adopt(placeDescriptor(made), "box")
	if !ex.Serves(wsbox.PeerSetID) {
		t.Fatal("the box does not serve the peer set")
	}
	places := &recordingPlaces{PeerPlaces: &boxPeers{srv: srv, parent: lc, xo: xo, rand: &seqRand{seed: 0x5a}}}
	reg := boxpeer.NewRegistry()
	base := t.TempDir()
	sub := agents.Options{Model: "echo"}
	exts := []extension.Extension{coding.New(0), agents.New(sub), a2a.New(a2a.Options{Subagent: sub, Clones: reg}), boxpeer.New(reg)}
	if eco {
		exts = append(exts, boxcheck.New(boxcheck.Options{Offered: true}))
	}
	return &peerRig{m: m, lc: lc, ex: ex, places: places, reg: reg, parent: made.ID, opts: agent.Options{
		Model: "echo", Streamer: model, Dir: m.dirOf(made.ID), Root: filepath.Join(base, "sessions"), UserDir: filepath.Join(base, "user"),
		MCPTrustFile: filepath.Join(base, "user", "mcp-trust.json"),
		Extensions:   exts,
		Policy:       &policy.Settings{Builtin: true, Fallback: "allow"},
		Executor:     ex, PeerPlaces: places,
	}}
}

func (r *peerRig) run(t *testing.T, prompt string) (*agent.Session, []string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s, err := agent.New(ctx, r.opts)
	if err != nil {
		t.Fatal(err)
	}
	end, err := agent.Drive(ctx, s, agent.Rules{}, openresponses.UserText(prompt))
	if err != nil || end.Reason != agentturn.ReasonDone {
		s.Close()
		t.Fatalf("the run: %+v, %v", end, err)
	}
	var outs []string
	for _, it := range end.Items {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			outs = append(outs, o.Output.Text)
		}
	}
	return s, outs
}

func readIn(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return ""
	}
	return string(b)
}

const commitPeer = `git add peer.txt && git -c user.name=t -c user.email=t@t commit -q -m peer-work`

// A peer created with place clone works in a place of its own across messages: its
// write lands there and not in the session's place, which cannot read it; an idle peer
// is handed over by bring, which says so and writes the work under the handle; the next
// message starts the peer in a fresh copy. No secret and no place id is anywhere the
// model reads.
func TestAClonePeerWorksInItsOwnPlaceAndIsBroughtIdle(t *testing.T) {
	peer := &messageModel{perMessage: [][][2]string{
		{{"write", `{"path":"peer.txt","content":"from the peer\n"}`}, {"bash", `{"command":"` + commitPeer + `"}`}, {"write", `{"path":"loose.txt","content":"left uncommitted\n"}`}},
		{{"write", `{"path":"second.txt","content":"again\n"}`}},
	}}
	model := &duo{peer: peer, parent: &scriptedCalls{calls: [][2]string{
		{"peer_create", `{"name":"worker","description":"works","place":"clone"}`},
		{"peer_send", `{"peer":"worker","input":"write peer.txt"}`},
		{"bash", `{"command":"test ! -e peer.txt && echo absent"}`},
		{"derived", `{}`},
		{"bring", `{"handle":"p1"}`},
		{"bash", `{"command":"git for-each-ref refs/remotes/derived && git show refs/remotes/derived/p1/main:peer.txt && git show refs/remotes/derived/p1/main:loose.txt"}`},
		{"peer_send", `{"peer":"worker","input":"one more thing"}`},
		{"derived", `{}`},
	}}}
	rig := newPeerRig(t, model)
	s, outs := rig.run(t, "go")
	defer s.Close()
	if len(outs) != 8 {
		t.Fatalf("%d outputs, want 8: %q", len(outs), outs)
	}
	for i, want := range map[int]string{
		0: "Created the peer worker",
		1: "place p1 (working)",
		2: "absent",
		3: `"working"`,
		4: "p1 was idle with its place still open, so its own session returned first",
		5: "refs/remotes/derived/p1/main",
		6: "place p2 (working)",
		7: `"brought"`,
	} {
		if !strings.Contains(outs[i], want) {
			t.Errorf("output %d = %q, want it to hold %q", i, outs[i], want)
		}
	}
	if !strings.Contains(outs[1], "`bring p1` writes its work to refs/remotes/derived/p1/") || !strings.Contains(outs[1], "unbrought work is dropped when this session ends") {
		t.Errorf("the peer's result does not end with the line about bringing: %q", outs[1])
	}
	// What was brought is the peer's commit and what it left uncommitted, committed for it.
	if !strings.Contains(outs[5], "from the peer") || !strings.Contains(outs[5], "left uncommitted") {
		t.Errorf("the brought work: %q", outs[5])
	}
	// The place's own files never held it.
	if got := readIn(t, rig.m.dirOf(rig.parent), "peer.txt"); got != "" {
		t.Errorf("the session's place has peer.txt: %q", got)
	}
	// The second message derived a fresh copy, which holds the second file and none of the first's.
	var second string
	for _, id := range rig.m.order {
		if p := rig.m.places[id]; p.parent == rig.parent && readIn(t, p.dir, "second.txt") != "" {
			second = p.dir
		}
	}
	if second == "" || readIn(t, second, "peer.txt") != "" {
		t.Errorf("the fresh copy: %q (peer.txt there: %q)", second, readIn(t, second, "peer.txt"))
	}
	texts := peer.sent()
	if len(texts) != 2 || !strings.Contains(texts[0], "a copy of the main agent's files as they stood at") ||
		!strings.Contains(texts[1], "Your earlier work was handed over as p1; you are in a fresh copy") {
		t.Errorf("the peer's messages: %q", texts)
	}
	// Nothing the model reads names a secret or a place.
	id := s.ID()
	data := projectedOf(t, rig.opts, s)
	secrets := rig.places.allForms()
	if len(secrets) != 2*len(forms(boxplace.Token{})) {
		t.Fatalf("%d token forms were derived, want 2 tokens", len(secrets))
	}
	var children []string
	for _, pid := range placeIDs(rig.m) {
		if pid != rig.parent {
			children = append(children, pid)
		}
	}
	if len(children) != 2 {
		t.Fatalf("%d derived places, want 2", len(children))
	}
	for _, needle := range append(secrets, children...) {
		if needle != "" && strings.Contains(string(data)+strings.Join(outs, "\n"), needle) {
			t.Errorf("session %s shows %q to the model or its record", id, needle)
		}
	}
}

// twoPeers is the parent and two clone peers, the peers told apart by a word in
// the first message each was sent.
type twoPeers struct {
	echo.Adapter
	parent openresponses.Streamer
	peers  map[string]*messageModel
}

func (d *twoPeers) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if !strings.Contains(req.Instructions, "You work in a copy of the main agent's files") {
		return d.parent.CreateStream(ctx, req, sink)
	}
	for _, it := range req.Input {
		if m, ok := it.(*openresponses.Message); ok && m.Role == openresponses.RoleUser {
			for word, peer := range d.peers {
				if strings.Contains(m.Text(), word) {
					return peer.CreateStream(ctx, req, sink)
				}
			}
		}
	}
	return d.parent.CreateStream(ctx, req, sink)
}

// Two peers created with place clone each work in their own place, also once
// the other's is open: a peer's later message writes where its first did, and
// neither place holds the other's files. Bringing one leaves the other its place.
func TestTwoClonePeersEachWorkInTheirOwnPlace(t *testing.T) {
	model := &twoPeers{
		peers: map[string]*messageModel{
			"ALPHA": {perMessage: [][][2]string{
				{{"write", `{"path":"alpha1.txt","content":"alpha one\n"}`}},
				{{"write", `{"path":"alpha2.txt","content":"alpha two\n"}`}, {"bash", `{"command":"ls"}`}},
				{{"write", `{"path":"alpha3.txt","content":"alpha three\n"}`}},
			}},
			"BETA": {perMessage: [][][2]string{
				{{"write", `{"path":"beta1.txt","content":"beta one\n"}`}, {"bash", `{"command":"ls"}`}},
			}},
		},
		parent: &scriptedCalls{calls: [][2]string{
			{"peer_create", `{"name":"alpha","description":"works","place":"clone"}`},
			{"peer_create", `{"name":"beta","description":"works","place":"clone"}`},
			{"peer_send", `{"peer":"alpha","input":"ALPHA: write the first file"}`},
			{"peer_send", `{"peer":"beta","input":"BETA: write your file"}`},
			{"peer_send", `{"peer":"alpha","input":"write the second file"}`},
			{"bring", `{"handle":"p2"}`},
			{"peer_send", `{"peer":"alpha","input":"write the third file"}`},
			{"bring", `{"handle":"p1"}`},
			{"bash", `{"command":"echo p1: $(git ls-tree -r --name-only refs/remotes/derived/p1/main) && echo p2: $(git ls-tree -r --name-only refs/remotes/derived/p2/main)"}`},
			{"derived", `{}`},
		}},
	}
	rig := newPeerRig(t, model)
	s, outs := rig.run(t, "go")
	defer s.Close()
	if len(outs) != 10 {
		t.Fatalf("%d outputs, want 10: %q", len(outs), outs)
	}
	for i, want := range map[int]string{
		2: "place p1 (working)",
		3: "place p2 (working)",
		4: "place p1 (working)",
		6: "place p1 (working)",
	} {
		if !strings.Contains(outs[i], want) {
			t.Errorf("output %d = %q, want it to hold %q", i, outs[i], want)
		}
	}
	// What each place returned is its own peer's work alone.
	var p1, p2 string
	for _, line := range strings.Split(outs[8], "\n") {
		if rest, ok := strings.CutPrefix(line, "p1: "); ok {
			p1 = rest
		}
		if rest, ok := strings.CutPrefix(line, "p2: "); ok {
			p2 = rest
		}
	}
	for _, name := range []string{"alpha1.txt", "alpha2.txt", "alpha3.txt"} {
		if !strings.Contains(p1, name) {
			t.Errorf("p1's work lacks %s: %q", name, p1)
		}
		if strings.Contains(p2, name) {
			t.Errorf("p2's work holds the other peer's %s: %q", name, p2)
		}
	}
	if !strings.Contains(p2, "beta1.txt") || strings.Contains(p1, "beta1.txt") {
		t.Errorf("beta1.txt belongs in p2 alone: p1 %q, p2 %q", p1, p2)
	}
	// And what each peer saw in its own tree, while both places were open.
	model.peers["ALPHA"].mu.Lock()
	alphaSaw := strings.Join(model.peers["ALPHA"].outs, "\n")
	model.peers["ALPHA"].mu.Unlock()
	model.peers["BETA"].mu.Lock()
	betaSaw := strings.Join(model.peers["BETA"].outs, "\n")
	model.peers["BETA"].mu.Unlock()
	if strings.Contains(alphaSaw, "beta1.txt") {
		t.Errorf("alpha saw beta's file in its place: %q", alphaSaw)
	}
	if strings.Contains(betaSaw, "alpha1.txt") {
		t.Errorf("beta saw alpha's file in its place: %q", betaSaw)
	}
	if strings.Count(outs[9], `"brought"`) != 2 {
		t.Errorf("derived after both were brought: %q", outs[9])
	}
	// One place a peer: alpha kept its own through beta's bring.
	if n := len(placeIDs(rig.m)) - 1; n != 2 {
		t.Errorf("%d derived places, want 2", n)
	}
}

func placeIDs(m *peerFakeMaker) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.order...)
}

func projectedOf(t *testing.T, o agent.Options, s *agent.Session) []byte {
	t.Helper()
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	path, err := agent.Project(context.Background(), o.Root, id, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A session that ends with a peer's work unbrought: the box refuses the place's return and
// lists what would be lost; with nobody to ask the place is kept, with the peer's work on
// the box's one-hour timer, said so; answered yes, the place ends with the peers dropped.
func TestTheEndOfASessionWithAClonePeerAsksBeforeDroppingItsWork(t *testing.T) {
	peer := &messageModel{perMessage: [][][2]string{{{"write", `{"path":"peer.txt","content":"x\n"}`}}}}
	model := &duo{peer: peer, parent: &scriptedCalls{calls: [][2]string{
		{"peer_create", `{"name":"worker","description":"works","place":"clone"}`},
		{"peer_send", `{"peer":"worker","input":"write peer.txt"}`},
	}}}
	rig := newPeerRig(t, model)
	s, _ := rig.run(t, "go")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var out bytes.Buffer
	endPlaceWith(ctx, rig.lc, rig.parent, &placeEnd{}, false, &out, nil)
	for _, want := range []string{"still holds peers' places that would be lost", "p1 is resting", "one-hour timer"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("with nobody to ask: %q lacks %q", out.String(), want)
		}
	}
	if strings.Contains(out.String(), "returned:") {
		t.Errorf("the place was returned with nobody's yes: %q", out.String())
	}
	var asked []string
	out.Reset()
	endPlaceWith(ctx, rig.lc, rig.parent, &placeEnd{}, false, &out, func(list string) bool { asked = append(asked, list); return true })
	if len(asked) != 1 || !strings.Contains(asked[0], "p1 is resting") {
		t.Errorf("asked with %q", asked)
	}
	if !strings.Contains(out.String(), "returned:") || !strings.Contains(out.String(), "p1") {
		t.Errorf("after yes: %q", out.String())
	}
}

func (m *messageModel) outputs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.outs...)
}

// A peer in a place of its own may create only shared peers, which share its place:
// a peer it creates writes there, not in the session's place, and a clone of its own
// is refused in plain words.
func TestAClonePeerCreatesOnlySharedPeersAndTheyShareItsPlace(t *testing.T) {
	inner := &messageModel{perMessage: [][][2]string{{{"write", `{"path":"nested.txt","content":"nested\n"}`}}}}
	peer := &messageModel{perMessage: [][][2]string{{
		{"peer_create", `{"name":"inner","description":"inner","place":"clone","instructions":"You are the inner peer."}`},
		{"peer_create", `{"name":"inner","description":"inner","instructions":"You are the inner peer.","tools":["write"]}`},
		{"peer_send", `{"peer":"inner","input":"write nested.txt"}`},
	}}}
	model := &duo{inner: inner, peer: peer, parent: &scriptedCalls{calls: [][2]string{
		{"peer_create", `{"name":"worker","description":"works","place":"clone","tools":["peer_create","peer_send","peers","write"]}`},
		{"peer_send", `{"peer":"worker","input":"make a helper"}`},
	}}}
	rig := newPeerRig(t, model)
	s, _ := rig.run(t, "go")
	defer s.Close()
	outs := peer.outputs()
	if len(outs) != 3 || !strings.Contains(outs[0], "may create only shared peers") {
		t.Fatalf("the peer's outputs: %q", outs)
	}
	var theirs string
	for _, id := range rig.m.order {
		if p := rig.m.places[id]; p.parent == rig.parent {
			theirs = p.dir
		}
	}
	if readIn(t, theirs, "nested.txt") != "nested\n" {
		t.Errorf("the nested peer did not write in the peer's place (%s)", theirs)
	}
	if readIn(t, rig.m.dirOf(rig.parent), "nested.txt") != "" {
		t.Error("the nested peer wrote in the session's place")
	}
}

// A session whose place cannot derive refuses place clone in plain words, and any other
// value of place.
func TestPlaceCloneNeedsABoxSession(t *testing.T) {
	for place, want := range map[string]string{"clone": "needs a box session", "elsewhere": "want shared or clone"} {
		base := t.TempDir()
		sub := agents.Options{Model: "echo"}
		o := agent.Options{
			Model: "echo", Dir: base, Root: filepath.Join(base, "sessions"), UserDir: filepath.Join(base, "user"),
			Streamer:   &steps{parent: [][2]string{{"peer_create", `{"name":"w","description":"d","place":"` + place + `"}`}}},
			Extensions: []extension.Extension{coding.New(0), agents.New(sub), a2a.New(a2a.Options{Subagent: sub})},
			Policy:     &policy.Settings{Builtin: true, Fallback: "allow"},
		}
		s, err := agent.New(context.Background(), o)
		if err != nil {
			t.Fatal(err)
		}
		end, err := agent.Drive(context.Background(), s, agent.Rules{}, openresponses.UserText("go"))
		if err != nil || end.Reason != agentturn.ReasonDone {
			s.Close()
			t.Fatalf("%v %+v", err, end)
		}
		var out string
		for _, it := range end.Items {
			if o, ok := it.(*openresponses.FunctionCallOutput); ok {
				out += o.Output.Text
			}
		}
		s.Close()
		if !strings.Contains(out, want) {
			t.Errorf("place %q: %q, want %q", place, out, want)
		}
	}
}

// toolLister is a model that answers at once and keeps the names of the tools its
// first request offered.
type toolLister struct {
	echo.Adapter
	mu    sync.Mutex
	names []string
}

func (m *toolLister) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	m.mu.Lock()
	if m.names == nil {
		for _, tl := range req.Tools {
			if f, ok := tl.(*openresponses.FunctionTool); ok {
				m.names = append(m.names, f.Name)
			}
		}
	}
	m.mu.Unlock()
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text("ok"); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// peer_create is offered only when the session has a sub-agent model: a run with --model
// alone offers peers and send but not create, so a run that means to create peers (a docker
// test of a peer in a place of its own) names --subagent-model.
func TestPeerCreateNeedsASubagentModel(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want bool
	}{
		{"a model alone", nil, false},
		{"with a sub-agent model", []string{"--subagent-model", "m"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home(t)
			here, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Chdir(here)
			model := &toolLister{}
			server := httptest.NewServer(http.StripPrefix("/v1", openresponses.NewHandler(model)))
			defer server.Close()
			args := append([]string{"--provider", "openresponses", "--base-url", server.URL + "/v1", "--model", "m",
				"--sessions", filepath.Join(t.TempDir(), "sessions"), "--mode", "bypassPermissions"}, tc.args...)
			if err := run(context.Background(), append(args, "-p", "hi"), program{name: "dax", version: "test"}); err != nil {
				t.Fatal(err)
			}
			model.mu.Lock()
			names := model.names
			model.mu.Unlock()
			if got := slices.Contains(names, "peer_create"); got != tc.want {
				t.Errorf("peer_create offered: %v, want %v (tools %v)", got, tc.want, names)
			}
		})
	}
}
