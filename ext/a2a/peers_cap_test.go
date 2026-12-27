package a2a

// What a call of agent_send is told of its task (peerSet.tell) and the consent
// a created peer's agent decides its calls' events by (peerConsent).

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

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
	l := &agentLink{}
	// tell hears one event more, and says whether it was given to a call.
	tell := func(id, task, text string) bool {
		l.unheard = []unheard{{agenttool.EventOccurrence{ID: id, Name: a2amcp.MessageEvent}, agentEvent{Agent: "painter", Task: task, Artifact: "p1", Text: text}, time.Now().Add(time.Minute)}}
		l.hear(c)
		return len(l.unheard) == 0
	}
	if tell("early", "t1", "x") {
		t.Error("an event of a task the loop does not have was told")
	}
	sink := &toldSink{bound: 256 << 10}
	m := &mirror{peer: "painter", task: goingTask{}, rec: t.Context(), link: l, inbox: sink}
	h.track(m, false)
	if tell("other", "t2", "x") || len(sink.events) != 0 {
		t.Error("another task's event was told")
	}
	for round := range 2 {
		for i := range maxReports + 3 {
			id := fmt.Sprintf("%d-%d", round, i)
			if !tell(id, "t1", "x") {
				t.Fatal("an event of the task is not taken")
			}
			h.took(id) // a request holds it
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
	// One too large for the inbox names what has its text.
	sink.events = nil
	tell("large", "t1", strings.Repeat("é", 200<<10))
	h.took("large")
	if len(sink.events) != 1 {
		t.Fatal("a large event was lost")
	}
	for name, want := range map[string]string{
		a2amcp.ArtifactEvent: `the artifact "p1", 409600 bytes, is too large for here: agent_read shows it`,
		a2amcp.MessageEvent:  "what it said, 409600 bytes, is too large for here: the task's result has it",
	} {
		ev := sink.events[0]
		ev.Name = name
		if f, ok := frameReport(AgentSendTool, ev); !ok || !strings.Contains(f.About, want) || f.Text != "" {
			t.Errorf("a large event: %q (%v), %d bytes", f.About, ok, len(f.Text))
		}
	}
	// What no request holds yet is at most what the inbox has room for.
	l.again(m)
	sink.events = nil
	for i := range agentturn.EventBound + 1 {
		if got := tell(fmt.Sprint("busy", i), "t1", "x"); got != (i < agentturn.EventBound) {
			t.Errorf("event %d of a busy agent given: %v", i+1, got)
		}
	}
	h.took("busy3")
	if !tell("busy-more", "t1", "x") || len(sink.events) != agentturn.EventBound+1 {
		t.Errorf("%d events given, want one more once a request held one", len(sink.events))
	}
	h.gone(m)
	// A call with no inbox is told nothing, and the event is not kept for it.
	m.inbox = nil
	if !tell("none", "t1", "x") {
		t.Error("an event for a call with no inbox waits for another")
	}
}
