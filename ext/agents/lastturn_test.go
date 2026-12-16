package agents_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/policy"
)

// busy is a main agent that starts one side unit, which calls ls on
// every turn until told it is on its last, when it answers if it heeds
// the note. It keeps the side unit's requests.
type busy struct {
	parent scripted
	heed   bool
	mu     sync.Mutex
	reqs   []openresponses.Request
}

const lastTurnMark = "This is your last turn"

func (m *busy) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if !isSide(req) {
		return m.parent.CreateStream(ctx, req, sink)
	}
	m.mu.Lock()
	m.reqs = append(m.reqs, req)
	m.mu.Unlock()
	told := false
	for _, it := range req.Input {
		if msg, ok := it.(*openresponses.Message); ok && strings.Contains(msg.Text(), lastTurnMark) {
			told = true
		}
	}
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	if told && m.heed {
		msg, err := em.Message(openresponses.PhaseFinalAnswer)
		if err != nil {
			return err
		}
		if err := msg.Text("found: nothing yet, the search is unfinished"); err != nil {
			return err
		}
		if err := msg.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	call, err := em.FunctionCall("", "ls")
	if err != nil {
		return err
	}
	if err := call.Arguments(`{}`); err != nil {
		return err
	}
	if err := call.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// told is the number of the child's request, from 1, that first carried
// the last-turn note, 0 for none, and how many requests it made.
func (m *busy) told() (first, requests int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, req := range m.reqs {
		for _, it := range req.Input {
			if msg, ok := it.(*openresponses.Message); ok && first == 0 && strings.Contains(msg.Text(), lastTurnMark) {
				first = i + 1
			}
		}
	}
	return first, len(m.reqs)
}

// A side unit that reaches its last turn is told so and answers with
// what it has; one that calls a tool all the same stops with max_turns.
func TestASideUnitOutOfTurnsIsToldToAnswer(t *testing.T) {
	for _, kind := range sideKinds {
		for _, tc := range []struct {
			name  string
			turns int
			heed  bool
			want  string
		}{
			{name: "answers on its last turn", turns: 100, heed: true, want: "found: nothing yet"},
			{name: "calls a tool anyway and stops", turns: 100, want: "stopped (max_turns) without a final answer"},
		} {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				model := &busy{parent: scripted{calls: sideCalls(kind, "look around")}, heed: tc.heed}
				o := withPeers(t, model, &agents.Options{})
				o.Policy = &policy.Settings{Builtin: true, Fallback: "allow"}
				s, err := agent.New(context.Background(), o)
				if err != nil {
					t.Fatal(err)
				}
				defer s.Close()
				if _, err := prompt(context.Background(), s, "go", nil); err != nil {
					t.Fatal(err)
				}
				first, requests := model.told()
				if first != tc.turns || requests != tc.turns {
					t.Errorf("the note first came with request %d of %d; want request %d, the last", first, requests, tc.turns)
				}
				out := outputs(s)
				if len(out) == 0 || !strings.Contains(out[len(out)-1], tc.want) {
					t.Errorf("the main agent read %q; want %q", out, tc.want)
				}
			})
		}
	}
}
