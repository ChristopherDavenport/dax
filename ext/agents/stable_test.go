package agents_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/ext/tasks"
)

// stableModel is a model that does what a real adapter does with a late
// output: it presents the request (openresponses.Present) and reports the
// presentations it made on its response, so the harness records them and
// hands them back. Its parent calls a background fork on "go", a
// foreground fork on "again", and answers anything else; the background
// fork waits for gate and answers lateAnswer.
type stableModel struct {
	gate chan struct{}

	mu   sync.Mutex
	sent []sentLate
}

type sentLate struct {
	fork bool
	text string
}

const lateAnswer = "FLAG-IN-MAIN-GO"

func (m *stableModel) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	out, ps, err := openresponses.Present(req, "stable")
	if err != nil {
		return err
	}
	resp := openresponses.NewResponse(req)
	openresponses.SetResponsePresentations(resp, ps)
	em := openresponses.NewEmitter(sink, resp)

	var lastUser string
	var truth openresponses.Item
	for _, it := range req.Input {
		if v, ok := it.(*openresponses.Message); ok && v.Role == openresponses.RoleUser {
			lastUser = v.Text()
		}
		truth = it
	}
	fork := isFork(req)
	secondFork := false
	for _, it := range req.Input {
		if v, ok := it.(*openresponses.Message); ok && v.Role == openresponses.RoleUser && strings.Contains(v.Text(), "second thing") {
			secondFork = true
		}
	}
	// What the model reads of the late output.
	for _, it := range out.Input {
		if v, ok := it.(*openresponses.Message); ok && strings.Contains(v.Text(), lateAnswer) {
			m.mu.Lock()
			m.sent = append(m.sent, sentLate{fork: fork, text: v.Text()})
			m.mu.Unlock()
		}
	}

	var call [2]string
	text := "ok"
	switch {
	case fork && !secondFork:
		if m.gate != nil {
			select {
			case <-m.gate:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		text = lateAnswer
	case fork:
		text = "second done"
	default:
		if o, ok := truth.(*openresponses.FunctionCallOutput); ok {
			if _, late := openresponses.ItemLate(o); late {
				text = "noted"
				break
			}
		}
		switch {
		case lastUser == "go" && truth == lastItemOf(req, "go"):
			call = [2]string{agents.ForkTool, `{"input":"find the flag","background":true}`}
		case lastUser == "again" && truth == lastItemOf(req, "again"):
			call = [2]string{agents.ForkTool, `{"input":"second thing"}`}
		}
	}
	if call[0] != "" {
		c, err := em.FunctionCall("", call[0])
		if err != nil {
			return err
		}
		if err := c.Arguments(call[1]); err != nil {
			return err
		}
		if err := c.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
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

// lastItemOf is the last user message of req when its text is text, so a
// parent answers a fresh prompt and not the outputs that follow it.
func lastItemOf(req openresponses.Request, text string) openresponses.Item {
	last := req.Input[len(req.Input)-1]
	if v, ok := last.(*openresponses.Message); ok && v.Role == openresponses.RoleUser && v.Text() == text {
		return last
	}
	return nil
}

func (m *stableModel) late() []sentLate {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]sentLate(nil), m.sent...)
}

// What the model is sent for a late output does not change after the
// first request it was made for: the parent's next request, a new fork's
// first request and a request after a resume send the same bytes, the
// recorded presentation winning over the plainer offer a fork builds.
func TestALateOutputIsSentTheSameBytesEveryTime(t *testing.T) {
	m := &stableModel{gate: make(chan struct{})}
	o := options(t, m, &agents.Options{Model: "flash"})
	o.Extensions = append(o.Extensions, tasks.New())
	s, err := agent.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if end, err := prompt(ctx, s, "go", nil); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("go: %v, %v", end, err)
	}
	close(m.gate)
	waitFor(t, "the late output's first request", func() bool {
		return len(m.late()) >= 1 && idle(s)
	})
	first := m.late()[0]
	if first.fork || !strings.Contains(first.text, "It was the fork sub-agent, and it finished after ") {
		t.Fatalf("the first request's frame = %+v", first)
	}

	// (a) the parent's next request, and (b) a new fork's first request.
	n := len(m.late())
	if end, err := prompt(ctx, s, "again", nil); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("again: %v, %v", end, err)
	}
	var forkSaw bool
	for _, got := range m.late()[n:] {
		if got.text != first.text {
			t.Errorf("fork=%v was sent\n%s\nwant the first request's bytes\n%s", got.fork, got.text, first.text)
		}
		forkSaw = forkSaw || got.fork
	}
	if len(m.late()) == n || !forkSaw {
		t.Fatalf("no later request of the parent or the fork held the late output: %+v", m.late())
	}

	// (c) after a resume from the store.
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	n = len(m.late())
	r, err := agent.Resume(ctx, o, id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if end, err := prompt(ctx, r, "third", nil); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("third: %v, %v", end, err)
	}
	if len(m.late()) == n {
		t.Fatal("the resumed request held no late output")
	}
	for _, got := range m.late()[n:] {
		if got.text != first.text {
			t.Errorf("after a resume the model was sent\n%s\nwant\n%s", got.text, first.text)
		}
	}
}
