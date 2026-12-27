//go:build oldroute

package a2a_test

// How many of a created peer's calls one message has the person answer.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	a2atool "github.com/ChristopherDavenport/agentturn/tools/a2a"
	openresponses "github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// manyAsks is a main agent that creates a peer and sends it one message,
// and a peer that makes n bash calls one after another, each asked of
// the person, then answers.
type manyAsks struct{ n int }

func (s *manyAsks) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	outputs := 0
	for _, it := range sentInput(req) {
		if _, ok := it.(*openresponses.FunctionCallOutput); ok {
			outputs++
		}
	}
	call := func(name, args string) error {
		c, err := em.FunctionCall("", name)
		if err != nil {
			return err
		}
		if err := c.Arguments(args); err != nil {
			return err
		}
		if err := c.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	say := func(text string) error {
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
	if strings.Contains(fmt.Sprint(req.Instructions), peerMarker) {
		if outputs < s.n {
			return call("bash", fmt.Sprintf(`{"command":"touch f%d"}`, outputs))
		}
		return say("the peer made its calls")
	}
	switch outputs {
	case 0:
		return call(daxa2a.CreateTool, `{"name":"worker","description":"works","instructions":"You are the `+peerMarker+` worker.","tools":["bash"]}`)
	case 1:
		return call(daxa2a.SendTool, `{"peer":"worker","input":"make the files"}`)
	}
	return say("done")
}

// One message to a created peer has the person answer more of its calls
// than tools/a2a's default allows a remote agent: a peer that waits on a
// check, or edits many files, asks more than eight times, and a ninth
// ask refused ends its turn with the work half done.
func TestOneMessageToACreatedPeerAnswersManyOfItsCalls(t *testing.T) {
	n := 3 * a2atool.DefaultInputRounds
	dir := t.TempDir()
	sess := newSessionIn(t, &manyAsks{n: n}, agentsession.NewMemoryStore(), dir)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	asked := 0
	end, err := driven(t, ctx, sess, agent.Rules{
		Permit: func(*openresponses.FunctionCall, string) agent.PermitAnswer { return agent.PermitAnswer{} },
		Reply: func(agentturn.Question) agenttool.Answer {
			asked++
			return agenttool.Answer{Action: agenttool.ActionAccept}
		},
	}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	out := outputs(end)
	if len(out) != 2 || !strings.Contains(out[1], "the peer made its calls") {
		t.Errorf("the send read %q, want the peer's answer", out)
	}
	if strings.Contains(strings.Join(out, "\n"), "needs input before it can finish") {
		t.Errorf("the peer was left asking: %q", out)
	}
	if asked != n {
		t.Errorf("the person was asked %d questions, want %d", asked, n)
	}
	for i := range n {
		if _, err := os.Stat(filepath.Join(dir, fmt.Sprintf("f%d", i))); err != nil {
			t.Errorf("call %d did not run: %v", i, err)
		}
	}
}
