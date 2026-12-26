package a2a

// What a call of agent_send is told of its task (peerSet.tell) and the consent
// a created peer's agent decides its calls' events by (peerConsent).

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	a2amcp "github.com/ChristopherDavenport/a2a-mcp"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/ext/agents"
)

func TestAPeersConsentIsForThePeerToolsAlone(t *testing.T) {
	if peerConsent(nil) != nil {
		t.Error("a session with no consent gives its peers one")
	}
	var asked []string
	consent := peerConsent(func(_ context.Context, call agentturn.ConsentCall) string {
		asked = append(asked, call.Tool)
		return "yes"
	})
	if got := consent(t.Context(), agentturn.ConsentCall{CallID: "1", Tool: "bash"}); got != "" {
		t.Errorf("bash has the consent %q, want none", got)
	}
	for _, tool := range []string{SendTool, AgentSendTool} {
		if got := consent(t.Context(), agentturn.ConsentCall{CallID: "2", Tool: tool}); got != "yes" {
			t.Errorf("%s has the consent %q, want yes", tool, got)
		}
	}
	// The inner func forgets what it kept of a call only when asked.
	if want := []string{"bash", SendTool, AgentSendTool}; !slices.Equal(asked, want) {
		t.Errorf("asked about %q, want %q", asked, want)
	}
}

// toldSink keeps the events it takes, those of at most bound bytes of data.
type toldSink struct {
	events []agenttool.EventOccurrence
	bound  int
}

func (s *toldSink) Emit(_ context.Context, ev agenttool.EventOccurrence) error {
	if len(ev.Data) > s.bound {
		return &agentturn.EventTooLargeError{Size: len(ev.Data), Bound: s.bound}
	}
	s.events = append(s.events, ev)
	return nil
}

func (s *toldSink) Gap(context.Context, string) error { return nil }

// goingTask is a task that goes on.
type goingTask struct{ agenttool.Task }

func (goingTask) ID() string            { return "painter/t1/x" }
func (goingTask) Done() <-chan struct{} { return nil }

func TestWhatACallIsToldOfItsTask(t *testing.T) {
	h := newHub(loopEnv{}, agents.Options{})
	c := h.main()
	event := func(id, task, text string) agenttool.EventOccurrence {
		data, _ := json.Marshal(agentEvent{Agent: "painter", Task: task, Text: text})
		return agenttool.EventOccurrence{ID: id, Name: a2amcp.MessageEvent, Data: data}
	}
	if c.tell(event("early", "t1", "x")) {
		t.Error("an event of a task the loop does not have was told")
	}
	l := &agentLink{}
	sink := &toldSink{bound: 256 << 10}
	m := &mirror{peer: "painter", task: goingTask{}, rec: t.Context(), link: l, inbox: sink}
	h.track(m, false)
	if c.tell(event("other", "t2", "x")) || len(sink.events) != 0 {
		t.Error("another task's event was told")
	}
	for round := range 2 {
		for i := range maxReports + 3 {
			if !c.tell(event(fmt.Sprintf("%d-%d", round, i), "t1", "x")) {
				t.Fatal("an event of the task is not taken")
			}
		}
		if len(sink.events) != maxReports*(round+1) {
			t.Fatalf("round %d: told %d events, want %d a round", round, len(sink.events), maxReports)
		}
		for i, ev := range sink.events[maxReports*round:] {
			f, ok := frameReport(AgentSendTool, ev)
			if last := strings.Contains(f.About, lastReport); !ok || last != (i == maxReports-1) {
				t.Errorf("round %d, event %d: %q", round, i, f.About)
			}
		}
		// The loop sends to the task: the count begins again.
		l.again(m)
	}
	// One too large for the inbox has the start of its text, and says so.
	sink.events = nil
	c.tell(event("large", "t1", strings.Repeat("é", 200<<10)))
	if len(sink.events) != 1 {
		t.Fatal("a large event was lost")
	}
	if f, _ := frameReport(AgentSendTool, sink.events[0]); !strings.Contains(f.About, fmt.Sprintf("its text is cut to %d of %d bytes", reportFrameBytes, 400<<10)) || !strings.HasPrefix(f.Text, "éé") {
		t.Errorf("a large event: %q, %d bytes", f.About, len(f.Text))
	}
	// A call with no inbox is told nothing, and the event is not kept for it.
	m.inbox = nil
	if !c.tell(event("none", "t1", "x")) {
		t.Error("an event for a call with no inbox waits for another")
	}
}
