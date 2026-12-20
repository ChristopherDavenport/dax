package a2a_test

// A peer made under a closed peer's name is a new peer: its conversations are its own,
// in the session and after a resume, and the first peer of a name keeps the spawn IDs it
// always had.

import (
	"context"
	"fmt"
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

// spawnIDsOf are the spawn IDs of the subsession links on the main session's path.
func spawnIDsOf(t *testing.T, s *agent.Session) []string {
	t.Helper()
	rd := s.Recorder().Store().(agentsession.Reader)
	sess, err := rd.Read(t.Context(), s.ID())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, e := range sess.Path(sess.Leaf()) {
		if l, ok := e.(*agentsession.LinkEntry); ok && l.Rel == agentsession.RelSubsession && l.SpawnID != "" {
			ids = append(ids, l.SpawnID)
		}
	}
	return ids
}

func send(input string) [2]string {
	return [2]string{daxa2a.SendTool, fmt.Sprintf(`{"peer":"reviewer","input":%q}`, input)}
}

// The second peer of a name does not see the first's conversation, and the spawn IDs
// are the plain form for the first and the generation's for the second.
func TestAPeerMadeUnderAClosedNamesIsNotTheClosedOnes(t *testing.T) {
	model := &peerScript{calls: [][2]string{
		reviewerCreate(),
		send("one"),
		{daxa2a.CloseTool, `{"name":"reviewer"}`},
		reviewerCreate(),
		send("two"),
		send("three"),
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
	if len(out) != 6 {
		t.Fatalf("%d outputs, want 6", len(out))
	}
	if !strings.Contains(out[1], "peer saw 1 user messages: [one]") {
		t.Errorf("the first peer's message: %q", out[1])
	}
	if !strings.Contains(out[4], "peer saw 1 user messages: [two]") {
		t.Errorf("the second peer saw the first's conversation: %q", out[4])
	}
	if !strings.Contains(out[5], "peer saw 2 user messages: [two | three]") {
		t.Errorf("the second peer's own conversation: %q", out[5])
	}
	ids := spawnIDsOf(t, sess)
	for _, want := range []string{"peer_reviewer_main", "peer_reviewerG1_main"} {
		found := false
		for _, id := range ids {
			found = found || id == want
		}
		if !found {
			t.Errorf("the record's spawn IDs %q lack %q", ids, want)
		}
	}
}

// After a resume the second peer goes on in its own conversation, and a third made after
// another close is the next generation.
func TestAResumedSessionKeepsASecondPeersOwnConversation(t *testing.T) {
	store := agentsession.NewMemoryStore()
	dir, userDir := t.TempDir(), t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	first := [][2]string{
		reviewerCreate(),
		send("one"),
		{daxa2a.CloseTool, `{"name":"reviewer"}`},
		reviewerCreate(),
		send("two"),
	}
	s1, err := agent.New(t.Context(), peerOptions(&peerScript{calls: first}, store, dir, userDir))
	if err != nil {
		t.Fatal(err)
	}
	end, err := agent.Drive(ctx, s1, agent.Rules{}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		s1.Close()
		t.Fatalf("the first run: %+v, %v", end, err)
	}
	id := s1.ID()
	if err := s1.Close(); err != nil {
		t.Fatal(err)
	}
	model := &peerScript{calls: append(append([][2]string{}, first...),
		send("three"),
		[2]string{daxa2a.CloseTool, `{"name":"reviewer"}`},
		reviewerCreate(),
		send("four"),
	)}
	resumed, err := agent.Resume(t.Context(), peerOptions(model, store, dir, userDir), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resumed.Close() })
	end, err = agent.Drive(ctx, resumed, agent.Rules{}, openresponses.UserText("go on"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the resumed run: %+v, %v", end, err)
	}
	out := outputs(end)
	for i, o := range out {
		t.Logf("resumed output %d: %q", i, o)
	}
	if len(out) != 4 {
		t.Fatalf("%d outputs, want 4", len(out))
	}
	if !strings.Contains(out[0], "peer saw 2 user messages: [two | three]") {
		t.Errorf("the resumed second peer: %q", out[0])
	}
	if !strings.Contains(out[3], "peer saw 1 user messages: [four]") {
		t.Errorf("the third peer: %q", out[3])
	}
	ids := spawnIDsOf(t, resumed)
	found := false
	for _, id := range ids {
		found = found || id == "peer_reviewerG2_main"
	}
	if !found {
		t.Errorf("the record's spawn IDs %q lack peer_reviewerG2_main", ids)
	}
}

// hanging is peerScript with a peer that does not answer a message holding HANG until
// its run is cut, and a main agent that makes the send and the close in one response.
type hanging struct {
	*peerScript
	once    sync.Once
	started chan struct{}
	cut     chan struct{}
}

func (h *hanging) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	hang, outs := false, 0
	for _, it := range sentInput(req) {
		switch it := it.(type) {
		case *openresponses.Message:
			if it.Role == openresponses.RoleUser && strings.Contains(it.Text(), "HANG") {
				hang = true
			}
		case *openresponses.FunctionCallOutput:
			outs++
		}
	}
	isPeer := strings.Contains(fmt.Sprint(req.Instructions), peerMarker)
	switch {
	case isPeer && hang:
		h.once.Do(func() { close(h.started) })
		select {
		case <-ctx.Done():
			close(h.cut)
			return ctx.Err()
		case <-time.After(20 * time.Second):
			return fmt.Errorf("the peer's run was not cut")
		}
	case !isPeer && outs == 1:
		em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
		// A message to another conversation than the close's resource names (closeResource),
		// so the two run at once.
		// The send to the other conversation and the close run at once; a message to the
		// close's own conversation goes before the close (closeResource) and takes the time
		// that the other send needs to reach the peer's model.
		for _, c := range [][2]string{
			{daxa2a.SendTool, `{"peer":"reviewer","input":"HANG","conversation":"other"}`},
			send("settle"),
			{daxa2a.CloseTool, `{"name":"reviewer","drop_work":true}`},
		} {
			fc, err := em.FunctionCall("", c[0])
			if err != nil {
				return err
			}
			if err := fc.Arguments(c[1]); err != nil {
				return err
			}
			if err := fc.Close(); err != nil {
				return err
			}
		}
		return em.Complete()
	}
	return h.peerScript.CreateStream(ctx, req, sink)
}

// A peer_close with drop_work while a synchronous peer_send to the peer is in flight cuts
// the send, which reads that the peer was closed, and closes the peer.
func TestPeerCloseWithDropWorkCutsASendInFlight(t *testing.T) {
	// The script's calls at 1 and 2 are made by hanging, in one response.
	model := &hanging{started: make(chan struct{}), cut: make(chan struct{}), peerScript: &peerScript{calls: [][2]string{
		reviewerCreate(), {}, {}, {}, {daxa2a.ListTool, `{}`},
	}}}
	opts := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	// Dropping work asks the person by default; the test lets it through unasked.
	opts.Policy.User.Allow = append(opts.Policy.User.Allow, daxa2a.CloseTool+"(peer:drop:*)")
	sess, err := agent.New(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	end, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	out := transcriptOutputs(sess)
	for i, o := range out {
		t.Logf("output %d: %q", i, o)
	}
	select {
	case <-model.cut:
	default:
		t.Errorf("the peer's run was never cut")
	}
	if len(out) != 5 {
		t.Fatalf("%d outputs, want 5", len(out))
	}
	if !strings.Contains(strings.ToLower(out[1]), "closed") {
		t.Errorf("the cut send read %q, want it to say the peer was closed", out[1])
	}
	if !strings.Contains(out[3], "Closed the peer reviewer") {
		t.Errorf("the close: %q", out[3])
	}
	if strings.Contains(out[4], "reviewer") {
		t.Errorf("the peer is still listed: %q", out[4])
	}
}
