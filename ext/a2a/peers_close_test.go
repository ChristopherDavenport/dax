//go:build oldroute

package a2a_test

// peer_close: a created peer ends, its name is free, a resumed session does not bring it
// back, and what it claims to the policy is allowed unasked for a plain close and asked
// for drop_work.

import (
	"context"
	"fmt"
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

func reviewerCreate() [2]string {
	return [2]string{daxa2a.CreateTool, `{"name":"reviewer","description":"reviews","instructions":"You are the ` + peerMarker + ` reviewer."}`}
}

// toolSpy keeps the definition of peer_close the model is offered.
type toolSpy struct {
	mu   sync.Mutex
	tool *openresponses.FunctionTool
}

func (s *toolSpy) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	for _, t := range req.Tools {
		if f, ok := t.(*openresponses.FunctionTool); ok && f.Name == daxa2a.CloseTool {
			s.mu.Lock()
			s.tool = f
			s.mu.Unlock()
		}
	}
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text("done"); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// The tool is offered with the two arguments and a description that says what closing
// frees and what drop_work cancels.
func TestPeerCloseIsAToolWithTwoArguments(t *testing.T) {
	spy := &toolSpy{}
	sess := newSession(t, spy, agentsession.NewMemoryStore())
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if end, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("go")); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	spy.mu.Lock()
	f := spy.tool
	spy.mu.Unlock()
	if f == nil {
		t.Fatal("peer_close is not offered")
	}
	schema := string(f.Parameters)
	for _, want := range []string{`"name"`, `"drop_work"`, `"boolean"`} {
		if !strings.Contains(schema, want) {
			t.Errorf("the schema %s lacks %s", schema, want)
		}
	}
	for _, want := range []string{"name is free", "drop_work: true", "cancelling what it does", "the person is asked"} {
		if !strings.Contains(f.Description, want) {
			t.Errorf("the description %q lacks %q", f.Description, want)
		}
	}
}

// A closed peer is no longer listed, a message to it is refused, and its name is free for
// peer_create again. A name no peer has and a configured peer's are errors.
func TestPeerCloseEndsAPeerAndFreesItsName(t *testing.T) {
	up := serve(t, &remembering{})
	model := &peerScript{calls: [][2]string{
		reviewerCreate(),
		{daxa2a.SendTool, `{"peer":"reviewer","input":"one"}`},
		{daxa2a.CloseTool, `{"name":"ghost"}`},
		{daxa2a.CloseTool, `{"name":"painter"}`},
		{daxa2a.CloseTool, `{"name":"reviewer"}`},
		{daxa2a.ListTool, `{}`},
		{daxa2a.SendTool, `{"peer":"reviewer","input":"two"}`},
		reviewerCreate(),
	}}
	opts := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	opts.Policy.User.Allow = append(opts.Policy.User.Allow, "peer(painter)")
	opts.Extensions[1] = daxa2a.New(daxa2a.Options{Subagent: scriptedSub, Remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, CardTimeout: 2 * time.Second})
	sess, err := agent.New(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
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
	if len(out) != 8 {
		t.Fatalf("%d outputs, want 8", len(out))
	}
	if !strings.Contains(out[2], `no peer named "ghost"`) {
		t.Errorf("an unknown name: %q", out[2])
	}
	if !strings.Contains(out[3], "painter is one the user configured") {
		t.Errorf("a configured peer: %q", out[3])
	}
	if !strings.Contains(out[4], "Closed the peer reviewer.") {
		t.Errorf("the close: %q", out[4])
	}
	// The peer started nothing, so the close says nothing of a command.
	if strings.Contains(out[4], "left running") {
		t.Errorf("the close of a peer with no command running: %q", out[4])
	}
	if strings.Contains(out[5], "reviewer") || strings.Contains(out[5], "painter") {
		t.Errorf("peers after the close: %q", out[5])
	}
	if !strings.Contains(out[6], `no peer named "reviewer"`) {
		t.Errorf("a message to a closed peer: %q", out[6])
	}
	if !strings.Contains(out[7], "Created the peer reviewer") {
		t.Errorf("the name was not free: %q", out[7])
	}
}

// A resumed session does not bring a closed peer back, and its name is free there.
func TestAResumedSessionDoesNotReviveAClosedPeer(t *testing.T) {
	store := agentsession.NewMemoryStore()
	dir, userDir := t.TempDir(), t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	first, err := agent.New(t.Context(), peerOptions(&peerScript{calls: [][2]string{
		reviewerCreate(),
		{daxa2a.SendTool, `{"peer":"reviewer","input":"one"}`},
		{daxa2a.CloseTool, `{"name":"reviewer"}`},
	}}, store, dir, userDir))
	if err != nil {
		t.Fatal(err)
	}
	end, err := driven(t, ctx, first, agent.Rules{}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		first.Close()
		t.Fatalf("the first run: %+v, %v", end, err)
	}
	id := first.ID()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	// The resumed model's requests hold the first run's three outputs, so its script goes
	// on at the fourth call.
	model := &peerScript{calls: [][2]string{
		reviewerCreate(),
		{daxa2a.SendTool, `{"peer":"reviewer","input":"one"}`},
		{daxa2a.CloseTool, `{"name":"reviewer"}`},
		{daxa2a.ListTool, `{}`},
		{daxa2a.SendTool, `{"peer":"reviewer","input":"two"}`},
		reviewerCreate(),
	}}
	resumed, err := agent.Resume(t.Context(), peerOptions(model, store, dir, userDir), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resumed.Close() })
	end, err = driven(t, ctx, resumed, agent.Rules{}, openresponses.UserText("go on"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the resumed run: %+v, %v", end, err)
	}
	out := outputs(end)
	for i, o := range out {
		t.Logf("resumed output %d: %q", i, o)
	}
	if len(out) != 3 {
		t.Fatalf("%d outputs, want 3", len(out))
	}
	if strings.Contains(out[0], "reviewer") {
		t.Errorf("peers lists the closed peer: %q", out[0])
	}
	if !strings.Contains(out[1], `no peer named "reviewer"`) {
		t.Errorf("a message to the closed peer: %q", out[1])
	}
	if !strings.Contains(out[2], "Created the peer reviewer") {
		t.Errorf("creating the name again: %q", out[2])
	}
}

// A peer working in the background is not closed unless drop_work says so, which cancels
// what it is doing; the command it left running goes on, listed to the main agent as its,
// which stops it; the name is free after.
func TestPeerCloseRefusesAWorkingPeerUnlessDropWork(t *testing.T) {
	const command = "sleep 31.8147"
	model := &heldScript{command: command}
	model.calls = [][2]string{
		creating(),
		{daxa2a.SendTool, `{"peer":"builder","input":"go"}`},
		{daxa2a.CloseTool, `{"name":"builder"}`},
		{daxa2a.CloseTool, `{"name":"builder","drop_work":true}`},
		creating(),
	}
	o := heldOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	// The close comes once the peer has ended its turn, which its report says.
	o.Streamer = waiting{Streamer: model}
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	q := &questions{}
	end, err := driven(t, ctx, sess, q.rules(), openresponses.UserText("go"))
	t.Logf("asked %q", q.got())
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	out := transcriptOutputs(sess)
	for i, o := range out {
		t.Logf("output %d: %q", i, o)
	}
	if len(out) < 5 {
		t.Fatalf("%d outputs, want at least 5", len(out))
	}
	if !strings.Contains(out[2], "the peer builder is still working: wait for it or cancel its task") {
		t.Errorf("a close of a working peer: %q", out[2])
	}
	if !strings.Contains(out[3], "Closed the peer builder.") || !strings.Contains(out[3], "A command it left running goes on") {
		t.Errorf("a close with drop_work: %q", out[3])
	}
	if !strings.Contains(out[len(out)-1], "Created the peer builder") {
		t.Errorf("the name was not free: %q", out[len(out)-1])
	}
	runsOnAsThePeers(t, sess, "builder", 1, func() bool { return running(command) }, func() bool { return !running(command) })
}

// transcriptOutputs are what every call in the session's transcript came to
// (came), which a run that was asked a question reports only from the answer on.
func transcriptOutputs(sess *agent.Session) []string {
	return outputs(&agentturn.RunEnd{Items: came(sess.Agent().State().Transcript, 0)})
}

// questions counts what the person is asked, and answers yes.
type questions struct {
	mu   sync.Mutex
	asks []string
}

func (q *questions) rules() agent.Rules {
	return agent.Rules{Permit: func(call *openresponses.FunctionCall, reason string) agent.PermitAnswer {
		q.mu.Lock()
		q.asks = append(q.asks, call.Name+": "+reason)
		q.mu.Unlock()
		return agent.PermitAnswer{Allow: true}
	}}
}

func (q *questions) got() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	return slices.Clone(q.asks)
}

// The shipped rules allow a plain close unasked wherever a message to a created peer is,
// and ask the person about drop_work: no rule allows dropping work.
func TestPeerCloseAsksOnlyForDropWork(t *testing.T) {
	model := &peerScript{calls: [][2]string{
		reviewerCreate(),
		{daxa2a.CloseTool, `{"name":"reviewer"}`},
		reviewerCreate(),
		{daxa2a.CloseTool, `{"name":"reviewer","drop_work":true}`},
	}}
	sess := newSession(t, model, agentsession.NewMemoryStore())
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	q := &questions{}
	end, err := driven(t, ctx, sess, q.rules(), openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	out := transcriptOutputs(sess)
	t.Logf("asked %q", q.got())
	if len(out) != 4 || !strings.Contains(out[1], "Closed the peer reviewer.") || !strings.Contains(out[3], "Closed the peer reviewer.") {
		t.Fatalf("outputs %q", out)
	}
	asks := q.got()
	if len(asks) != 1 || !strings.Contains(asks[0], "peer:drop:reviewer") {
		t.Errorf("the person was asked %q, want one question, about peer:drop:reviewer", asks)
	}
}

// A message to a peer that is closed while it works ends cancelled, with nothing of the
// peer's answer, and the close says its work was cancelled.
func TestALateResultOfAClosedPeerIsDiscarded(t *testing.T) {
	const command = "sleep 31.6619"
	model := &heldScript{command: command}
	model.calls = [][2]string{
		creating(),
		{daxa2a.SendTool, `{"peer":"builder","input":"go"}`},
		{daxa2a.CloseTool, `{"name":"builder","drop_work":true}`},
	}
	sess := heldSession(t, model, agentsession.NewMemoryStore())
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	q := &questions{}
	end, err := agent.Drive(ctx, sess, q.rules(), openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	var seen string
	var late *openresponses.FunctionCallOutput
	for wait := time.Now().Add(15 * time.Second); time.Now().Before(wait) && late == nil; time.Sleep(100 * time.Millisecond) {
		seen = ""
		for _, it := range sess.Agent().State().Transcript {
			seen += fmt.Sprintf("%+v\n", it)
			if o, ok := it.(*openresponses.FunctionCallOutput); ok && o.Extra["openresponses-experimental.late"] != nil {
				late = o
			}
		}
	}
	if late == nil {
		t.Fatalf("the background message has no late result:\n%s", seen)
	}
	if late.Output.Text != "" || strings.Contains(seen, "PINEAPPLE") {
		t.Errorf("the closed peer's answer was delivered as its late result: %q", late.Output.Text)
	}
	if !strings.Contains(seen, "Its running work was cancelled; what it answers from now on is discarded.") {
		t.Errorf("the close did not say its work was cancelled:\n%s", seen)
	}
}

// A session branched at a point before a peer was closed, and resumed there, has the
// peer: the close is not on the branch's path.
func TestABranchBeforeAClosedPeerHasThePeer(t *testing.T) {
	store := agentsession.NewMemoryStore()
	dir, userDir := t.TempDir(), t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	first, err := agent.New(t.Context(), peerOptions(&peerScript{calls: [][2]string{
		reviewerCreate(),
		{daxa2a.SendTool, `{"peer":"reviewer","input":"one"}`},
		{daxa2a.CloseTool, `{"name":"reviewer"}`},
	}}, store, dir, userDir))
	if err != nil {
		t.Fatal(err)
	}
	end, err := driven(t, ctx, first, agent.Rules{}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		first.Close()
		t.Fatalf("the first run: %+v, %v", end, err)
	}
	id := first.ID()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	// The branch point is the last entry before the close's own call.
	whole, err := store.Open(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	var base string
	path := whole.Path(whole.Leaf())
	for i, e := range path {
		ce, ok := e.(*agentsession.CustomEntry)
		if !ok || ce.NS != daxa2a.PeerNS || !strings.Contains(string(ce.Data), `"closed":true`) {
			continue
		}
		// The response that made the close call, and the entry before it.
		for j := i - 1; j > 0; j-- {
			if _, ok := path[j].(*agentsession.ResponseEntry); ok {
				base = path[j-1].Base().ID
				break
			}
		}
	}
	if base == "" {
		t.Fatal("no close on the path")
	}
	branch, err := store.Create(ctx, agentsession.Header{Base: base, ParentSession: id})
	if err != nil {
		t.Fatal(err)
	}
	// The branch holds the create and the send, so the script goes on at the third call.
	model := &peerScript{calls: [][2]string{
		reviewerCreate(),
		{daxa2a.SendTool, `{"peer":"reviewer","input":"one"}`},
		{daxa2a.ListTool, `{}`},
		{daxa2a.SendTool, `{"peer":"reviewer","input":"two"}`},
	}}
	resumed, err := agent.Resume(t.Context(), peerOptions(model, store, dir, userDir), branch.Header().ID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resumed.Close() })
	end, err = driven(t, ctx, resumed, agent.Rules{}, openresponses.UserText("go on"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the branch's run: %+v, %v", end, err)
	}
	out := outputs(end)
	t.Logf("branch outputs: %q", out)
	// The branch point is inside the response that called the close, so its first output
	// is that call cut off; what matters is the message to the peer, which is answered.
	if len(out) == 0 || !strings.Contains(out[len(out)-1], "peer saw") || slices.ContainsFunc(out, func(o string) bool { return strings.Contains(o, "no peer named") }) {
		t.Errorf("the branch before the close has no live peer: %q", out)
	}
}

// A created peer that holds peer_close closes only the peers it created: neither itself
// nor another peer of its parent is one it can name.
func TestAPeerCannotCloseItselfOrItsParentsOtherPeers(t *testing.T) {
	model := &nestScript{calls: map[string][][2]string{
		"main": {
			{daxa2a.CreateTool, `{"name":"bee","description":"d","instructions":"You are ROLE-B.","tools":["read"]}`},
			{daxa2a.CreateTool, `{"name":"ay","description":"d","instructions":"You are ROLE-A.","tools":["peer_create","peer_send","peer_close","peers"]}`},
			{daxa2a.SendTool, sendTo("ay", "go")},
			{daxa2a.ListTool, `{}`},
		},
		"A": {
			{daxa2a.CloseTool, `{"name":"ay"}`},
			{daxa2a.CloseTool, `{"name":"bee"}`},
		},
	}, answers: map[string]func([]string) string{
		"A": func(outs []string) string { return "A read: " + strings.Join(outs, " || ") },
	}}
	sess := newSessionFor(t, model)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	end, err := driven(t, ctx, sess, agent.Rules{}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	out := outputs(end)
	t.Logf("outputs: %q", out)
	if len(out) != 4 {
		t.Fatalf("%d outputs, want 4", len(out))
	}
	if n := strings.Count(out[2], `no peer named`); n != 2 || !strings.Contains(out[2], `"ay"`) || !strings.Contains(out[2], `"bee"`) {
		t.Errorf("A's closes of itself and of its parent's other peer: %q", out[2])
	}
	if !strings.Contains(out[3], "ay") || !strings.Contains(out[3], "bee") || strings.Contains(out[3], "closed") {
		t.Errorf("the main agent's peers after: %q", out[3])
	}
}
