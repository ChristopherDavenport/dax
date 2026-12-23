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
// hands them back. Its parent sends a peer a message in the background on
// "go" and answers anything else; the peer waits for gate and answers
// lateAnswer.
type stableModel struct {
	gate chan struct{}

	mu   sync.Mutex
	sent []string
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

	var call [2]string
	text := "ok"
	if isSide(req) {
		select {
		case <-m.gate:
		case <-ctx.Done():
			return ctx.Err()
		}
		text = lateAnswer
	} else {
		// What the model reads of the late output.
		for _, it := range out.Input {
			if v, ok := it.(*openresponses.Message); ok && strings.Contains(v.Text(), lateAnswer) {
				m.mu.Lock()
				m.sent = append(m.sent, v.Text())
				m.mu.Unlock()
			}
		}
		var lastUser string
		outputs := 0
		for _, it := range req.Input {
			switch v := it.(type) {
			case *openresponses.Message:
				if v.Role == openresponses.RoleUser {
					lastUser = v.Text()
				}
			case *openresponses.FunctionCallOutput:
				outputs++
			}
		}
		if calls := inBackground("find the flag"); lastUser == "go" && outputs < len(calls) {
			call = calls[outputs]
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

func (m *stableModel) late() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.sent...)
}

// What the model is sent for a late output does not change after the
// first request it was made for: the parent's next request and a request
// after a resume send the same bytes.
func TestALateOutputIsSentTheSameBytesEveryTime(t *testing.T) {
	m := &stableModel{gate: make(chan struct{})}
	o := withPeers(t, m, &agents.Options{Model: "flash"})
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
	if !strings.Contains(first, "It was a message to the peer worker, conversation main, and it finished after ") {
		t.Fatalf("the first request's frame = %q", first)
	}
	// same checks each request made since the n-th.
	same := func(what string, n int) {
		t.Helper()
		if len(m.late()) == n {
			t.Fatalf("%s held no late output", what)
		}
		for _, got := range m.late()[n:] {
			if got != first {
				t.Errorf("%s was sent\n%s\nwant the first request's bytes\n%s", what, got, first)
			}
		}
	}

	// (a) the parent's next request.
	n := len(m.late())
	if end, err := prompt(ctx, s, "again", nil); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("again: %v, %v", end, err)
	}
	same("the next request", n)

	// (b) after a resume from the store.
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
	same("the resumed request", n)
}
