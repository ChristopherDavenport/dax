package a2a_test

// PROTOTYPE (peer-proto, step 5b): a call of a peer that nobody could
// approve.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	openresponses "github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// askingScript is a main agent that makes its calls up to limit, which
// the test raises between runs, and a peer that calls bash whenever its
// request ends in a message, and answers with the output it read
// otherwise.
type askingScript struct {
	calls [][2]string

	mu       sync.Mutex
	limit    int
	peerRead []string
}

func (s *askingScript) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	outputs, last, lastIsOutput := 0, "", false
	for _, it := range req.Input {
		o, ok := it.(*openresponses.FunctionCallOutput)
		lastIsOutput = ok
		if ok {
			outputs++
			last = o.Output.Text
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
	s.mu.Lock()
	limit := s.limit
	s.mu.Unlock()
	if !strings.Contains(fmt.Sprint(req.Instructions), peerMarker) {
		if outputs < limit && outputs < len(s.calls) {
			return call(s.calls[outputs][0], s.calls[outputs][1])
		}
		return say("done")
	}
	raw, _ := json.Marshal(req.Input)
	s.mu.Lock()
	s.peerRead = append(s.peerRead, string(raw))
	s.mu.Unlock()
	if !lastIsOutput {
		return call("bash", `{"command":"touch x"}`)
	}
	return say("peer read: " + last)
}

// A peer's call that nobody could approve ends the send naming the
// call, nothing refused in the person's place, and the conversation
// stays answerable: the next message, sent where a person answers, runs
// and the peer can make the call again.
func TestAPeersCallNobodyCouldApproveStaysAnswerable(t *testing.T) {
	model := &askingScript{limit: 2, calls: [][2]string{
		{daxa2a.CreateTool, `{"name":"reviewer","description":"reviews","instructions":"You are the ` + peerMarker + ` reviewer.","tools":["bash"]}`},
		{daxa2a.SendTool, `{"peer":"reviewer","input":"make x"}`},
		{daxa2a.SendTool, `{"peer":"reviewer","input":"try again"}`},
	}}
	dir := t.TempDir()
	sess := newSessionIn(t, model, agentsession.NewMemoryStore(), dir)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	permit := func(call *openresponses.FunctionCall, reason string) agent.PermitAnswer {
		t.Logf("permit asked of the main agent's own call %s: %q", call.Name, reason)
		return agent.PermitAnswer{}
	}
	// Nobody answers questions: no Reply.
	end, err := agent.Drive(ctx, sess, agent.Rules{Permit: permit}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the first run: %+v, %v", end, err)
	}
	out := outputs(end)
	for i, o := range out {
		t.Logf("first run, output %d: %q", i, o)
	}
	if len(out) != 2 || !strings.Contains(out[1], "needs input before it can finish: 1 pending tool call(s): bash(") {
		t.Errorf("the first send read %q, want an error naming the pending bash call", out)
	}
	if strings.Contains(strings.Join(out, "\n"), "did not answer whether") {
		t.Errorf("the call was refused in the person's place: %q", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "x")); err == nil {
		t.Fatal("the command ran with nobody to ask")
	}

	// The same conversation, a person there to answer.
	model.mu.Lock()
	model.limit = 3
	model.mu.Unlock()
	asked := 0
	end, err = agent.Drive(ctx, sess, agent.Rules{Permit: permit, Reply: func(q agentturn.Question) agenttool.Answer {
		asked++
		t.Logf("question: %q", q.Elicitation.Message)
		return agenttool.Answer{Action: agenttool.ActionAccept}
	}}, openresponses.UserText("again"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the second run: %+v, %v", end, err)
	}
	out = outputs(end)
	for i, o := range out {
		t.Logf("second run, output %d: %q", i, o)
	}
	model.mu.Lock()
	for i, r := range model.peerRead {
		t.Logf("the peer's request %d read: %s", i, r)
	}
	model.mu.Unlock()
	if asked != 1 {
		t.Errorf("the person was asked %d questions, want 1", asked)
	}
	if _, err := os.Stat(filepath.Join(dir, "x")); err != nil {
		t.Errorf("the allowed command did not run: %v", err)
	}
	if len(out) == 0 || !strings.Contains(out[len(out)-1], "peer read: ") {
		t.Errorf("the second send read %q, want the peer's answer", out)
	}
}
