package agents_test

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/policy"
)

// picking is a main agent that makes the given calls and peers that
// answer at once; it keeps the model each peer's request named.
type picking struct {
	parent scripted
	mu     sync.Mutex
	asked  []string
	// efforts are the reasoning efforts the peers' requests named.
	efforts []string
	// tools are the tools of the main agent's last request.
	tools []openresponses.Tool
}

func (m *picking) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if !isSide(req) {
		m.mu.Lock()
		m.tools = req.Tools
		m.mu.Unlock()
		return m.parent.CreateStream(ctx, req, sink)
	}
	m.mu.Lock()
	m.asked = append(m.asked, req.Model)
	m.efforts = append(m.efforts, string(req.Reasoning.Effort))
	m.mu.Unlock()
	return (&scripted{}).CreateStream(ctx, req, sink)
}

func (m *picking) models() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.asked)
}

// onModel are the calls for a peer on the model, with the tools named
// in its creation when there are any, sent x, in the background or not.
func onModel(model string, tools []string, background bool) [][2]string {
	create := map[string]any{}
	if model != "" {
		create["model"] = model
	}
	if tools != nil {
		create["tools"] = tools
	}
	calls := peerCalls("worker", "x", create)
	if background {
		calls[1][1] = `{"peer":"worker","input":"x","background":true}`
	}
	return calls
}

// A peer_create names its model: a role, or an id as the provider spells
// it. An id that is not one of the session's two is asked about before
// the peer is created, whatever the fallback, since it can raise what
// the session spends; a user's rule allows a model by name, and their
// deny refuses one. This is the policy test of dax-a2a's peer_model:
// allow peer_create, ask peer_model.
func TestAPeerOnAnotherModelAsks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		calls [][2]string
		user  policy.Rules
		// approve answers a question; asks is how many are expected.
		approve bool
		asks    int
		// ran is the model the peer ran, "" when none started.
		ran string
	}{
		{name: "the default is the sub-agent model, unasked", calls: onModel("", nil, false), ran: "flash"},
		{name: "the role subagent is refused", calls: onModel("subagent", nil, false)},
		{name: "the role main is refused", calls: onModel("main", nil, false)},
		{name: "the main model by its name asks: it is no side unit's unless listed", calls: onModel("pro", nil, false), approve: true, asks: 1, ran: "pro"},
		{name: "the sub-agent model by its name", calls: onModel("flash", nil, false), ran: "flash"},
		{name: "another model asks, and runs approved", calls: onModel("opus-9", nil, false), approve: true, asks: 1, ran: "opus-9"},
		{name: "another model refused starts nothing", calls: onModel("opus-9", nil, false), asks: 1},
		{name: "a peer given only the tools that look asks too", calls: onModel("opus-9", []string{"read", "glob", "grep", "ls", "bash"}, false), approve: true, asks: 1, ran: "opus-9"},
		{name: "a background message's peer is asked about in the main agent's run", calls: onModel("opus-9", nil, true), asks: 1},
		{name: "a user's rule allows a model by name", calls: onModel("opus-9", nil, false),
			user: policy.Rules{Allow: []string{"peer_model(opus-9)"}}, ran: "opus-9"},
		{name: "a user's rule allows models by a glob", calls: onModel("opus-9", nil, false),
			user: policy.Rules{Allow: []string{"peer_model(opus-*)"}}, ran: "opus-9"},
		{name: "a rule for one model does not allow another", calls: onModel("opus-10", nil, false),
			user: policy.Rules{Allow: []string{"peer_model(opus-9)"}}, asks: 1},
		{name: "a user's allow of peer_create does not allow a model", calls: onModel("opus-9", nil, false),
			user: policy.Rules{Allow: []string{"peer_create"}}, asks: 1},
		{name: "a user's bare allow, which names no model, lifts nothing", calls: onModel("opus-9", nil, false),
			user: policy.Rules{Allow: []string{"peer_model"}}, asks: 1},
		{name: "a user's deny refuses a model without asking", calls: onModel("opus-9", nil, false),
			user: policy.Rules{Deny: []string{"peer_model"}}},
		{name: "a rule written for task_model allows no peer's model", calls: onModel("opus-9", nil, false),
			user: policy.Rules{Allow: []string{"task_model(opus-9)"}}, asks: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			model := &picking{parent: scripted{calls: tc.calls}}
			o := withPeers(t, model, &agents.Options{})
			o.Model, o.SubagentModel = "pro", "flash"
			o.Policy = &policy.Settings{Builtin: true, Fallback: "allow", User: tc.user}
			s, err := agent.New(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			var asked []string
			if _, err := prompt(context.Background(), s, "go", func(c *openresponses.FunctionCall, reason string) bool {
				asked = append(asked, c.Name+": "+reason)
				return tc.approve
			}); err != nil {
				t.Fatal(err)
			}
			if tc.calls[1][1] == `{"peer":"worker","input":"x","background":true}` {
				waitFor(t, "the background message to end", func() bool { return idle(s) })
			}
			if len(asked) != tc.asks {
				t.Errorf("asked %q, want %d questions", asked, tc.asks)
			}
			for _, q := range asked {
				if !strings.Contains(q, "on model ") {
					t.Errorf("the question %q does not name the model", q)
				}
			}
			ran := model.models()
			switch {
			case tc.ran == "" && len(ran) != 0:
				t.Errorf("a peer ran on %q, want none started", ran)
			case tc.ran != "" && (len(ran) == 0 || ran[0] != tc.ran):
				t.Errorf("the peer ran on %q, want %q", ran, tc.ran)
			}
		})
	}
}

// Under a cost limit a peer_create naming a model with no price is
// refused before it starts: one call to an unpriced model would stop
// every later call of the session.
func TestAPeerOnAnUnpricedModelIsRefused(t *testing.T) {
	t.Parallel()
	model := &picking{parent: scripted{calls: onModel("opus-9", nil, false)}}
	o := withPeers(t, model, &agents.Options{})
	o.Model, o.SubagentModel = "pro", "flash"
	o.Policy = &policy.Settings{Builtin: true, Fallback: "allow", User: policy.Rules{Allow: []string{"peer_model(*)"}}}
	o.MaxCost = 1
	o.Price = func(m string, _ openresponses.Usage) (float64, bool) { return 0, m == "pro" || m == "flash" }
	o.PricedModels = []string{"flash"}
	s, err := agent.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	end, err := prompt(context.Background(), s, "go", nil)
	if err != nil {
		t.Fatal(err)
	}
	if out := outputs(s); len(out) == 0 || !strings.Contains(out[0], "no price for model opus-9") {
		t.Errorf("the main agent read %q, want the price error", out)
	}
	if ran := model.models(); len(ran) != 0 {
		t.Errorf("a peer ran on %q", ran)
	}
	// The session goes on: nothing unpriced was called.
	if end == nil || end.Err != nil {
		t.Errorf("the run ended %+v, want it to go on to its answer", end)
	}
}

// peer_create describes its model argument: with no catalogue, the
// session's sub-agent model as the default, then any other id.
func TestPeerCreateSaysHowModelsAreSpelled(t *testing.T) {
	t.Parallel()
	model := &picking{}
	o := withPeers(t, model, &agents.Options{})
	o.Model, o.SubagentModel = "pro", "flash"
	s, err := agent.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := prompt(context.Background(), s, "go", nil); err != nil {
		t.Fatal(err)
	}
	const want = "The model the peer runs: flash (default), the sub-agent model. Or a model id as the provider spells it, which asks the user first"
	if got := modelArgDesc(t, model.lastTools(), daxa2a.CreateTool); got != want {
		t.Errorf("peer_create's model argument says %q, want %q", got, want)
	}
}
