package agents_test

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/policy"
)

// picking is a main agent that makes the given calls and sub-agents
// that answer at once; it keeps the model each sub-agent's request
// named.
type picking struct {
	parent scripted
	mu     sync.Mutex
	asked  []string
	// tools are the tools of the main agent's last request.
	tools []openresponses.Tool
}

func (m *picking) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if !strings.Contains(req.Instructions, "You are a read-only explorer") && !strings.Contains(req.Instructions, "You are a sub-agent of dax") {
		m.mu.Lock()
		m.tools = req.Tools
		m.mu.Unlock()
		return m.parent.CreateStream(ctx, req, sink)
	}
	m.mu.Lock()
	m.asked = append(m.asked, req.Model)
	m.mu.Unlock()
	return (&scripted{}).CreateStream(ctx, req, sink)
}

func (m *picking) models() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.asked)
}

// A sub-agent call names its model: a role, or an id as the provider
// spells it. An id that is not one of the session's two is asked about
// before the sub-agent starts, whatever the fallback, since it can
// raise what the session spends; a user's rule allows a model by name,
// and their deny refuses one. This is the policy test of dax-agents'
// rules: allow explore and task, ask task_model.
func TestASubagentOnAnotherModelAsks(t *testing.T) {
	for _, tc := range []struct {
		name string
		call [2]string
		user policy.Rules
		// approve answers a question; asks is how many are expected.
		approve bool
		asks    int
		// ran is the model the sub-agent ran, "" when none started.
		ran string
	}{
		{name: "the default is the sub-agent model, unasked", call: [2]string{"task", `{"input":"x"}`}, ran: "flash"},
		{name: "the role subagent", call: [2]string{"task", `{"input":"x","model":"subagent"}`}, ran: "flash"},
		{name: "the role main", call: [2]string{"task", `{"input":"x","model":"main"}`}, ran: "pro"},
		{name: "the main model by its name", call: [2]string{"task", `{"input":"x","model":"pro"}`}, ran: "pro"},
		{name: "the sub-agent model by its name", call: [2]string{"explore", `{"input":"x","model":"flash"}`}, ran: "flash"},
		{name: "another model asks, and runs approved", call: [2]string{"task", `{"input":"x","model":"opus-9"}`}, approve: true, asks: 1, ran: "opus-9"},
		{name: "another model refused starts nothing", call: [2]string{"task", `{"input":"x","model":"opus-9"}`}, asks: 1},
		{name: "explore on another model asks too", call: [2]string{"explore", `{"input":"x","model":"opus-9"}`}, approve: true, asks: 1, ran: "opus-9"},
		{name: "a background call is asked about in the main agent's run", call: [2]string{"task", `{"input":"x","model":"opus-9","background":true}`}, asks: 1},
		{name: "a user's rule allows a model by name", call: [2]string{"task", `{"input":"x","model":"opus-9"}`},
			user: policy.Rules{Allow: []string{"task_model(opus-9)"}}, ran: "opus-9"},
		{name: "a user's rule allows models by a glob", call: [2]string{"explore", `{"input":"x","model":"opus-9"}`},
			user: policy.Rules{Allow: []string{"task_model(opus-*)"}}, ran: "opus-9"},
		{name: "a rule for one model does not allow another", call: [2]string{"task", `{"input":"x","model":"opus-10"}`},
			user: policy.Rules{Allow: []string{"task_model(opus-9)"}}, asks: 1},
		{name: "a user's allow of task does not allow a model", call: [2]string{"task", `{"input":"x","model":"opus-9"}`},
			user: policy.Rules{Allow: []string{"task"}}, asks: 1},
		{name: "a user's bare allow, which names no model, lifts nothing", call: [2]string{"task", `{"input":"x","model":"opus-9"}`},
			user: policy.Rules{Allow: []string{"task_model"}}, asks: 1},
		{name: "a user's deny refuses a model without asking", call: [2]string{"task", `{"input":"x","model":"opus-9"}`},
			user: policy.Rules{Deny: []string{"task_model"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := &picking{parent: scripted{calls: [][2]string{tc.call}}}
			o := options(t, model, &agents.Options{})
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
			if len(asked) != tc.asks {
				t.Errorf("asked %q, want %d questions", asked, tc.asks)
			}
			for _, q := range asked {
				if !strings.Contains(q, "opus-") {
					t.Errorf("the question %q does not name the model", q)
				}
			}
			ran := model.models()
			switch {
			case tc.ran == "" && len(ran) != 0:
				t.Errorf("a sub-agent ran on %q, want none started", ran)
			case tc.ran != "" && (len(ran) == 0 || ran[0] != tc.ran):
				t.Errorf("the sub-agent ran on %q, want %q", ran, tc.ran)
			}
		})
	}
}

// Under a cost limit a sub-agent call naming a model with no price is
// refused before it starts: one call to an unpriced model would stop
// every later call of the session.
func TestASubagentOnAnUnpricedModelIsRefused(t *testing.T) {
	model := &picking{parent: scripted{calls: [][2]string{{"task", `{"input":"x","model":"opus-9"}`}}}}
	o := options(t, model, &agents.Options{})
	o.Model, o.SubagentModel = "pro", "flash"
	o.Policy = &policy.Settings{Builtin: true, Fallback: "allow", User: policy.Rules{Allow: []string{"task_model(*)"}}}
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
		t.Errorf("a sub-agent ran on %q", ran)
	}
	// The session goes on: nothing unpriced was called.
	if end == nil || end.Err != nil {
		t.Errorf("the run ended %+v, want it to go on to its answer", end)
	}
}

// Both tools describe the model argument alike, and say how the
// session's models are spelled.
func TestTheSubagentToolsSayHowModelsAreSpelled(t *testing.T) {
	model := &picking{}
	o := options(t, model, &agents.Options{})
	o.Model, o.SubagentModel = "pro", "flash"
	s, err := agent.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := prompt(context.Background(), s, "go", nil); err != nil {
		t.Fatal(err)
	}
	var descs []string
	model.mu.Lock()
	defer model.mu.Unlock()
	for _, rt := range model.tools {
		tl, ok := rt.(*openresponses.FunctionTool)
		if !ok || tl.Name != "task" && tl.Name != "explore" {
			continue
		}
		if !strings.Contains(tl.Description, "as this provider spells pro and flash.") {
			t.Errorf("%s's description does not spell the session's models: %q", tl.Name, tl.Description)
		}
		params := string(tl.Parameters)
		i := strings.Index(params, "subagent (default)")
		if i < 0 {
			t.Fatalf("%s's parameters describe no model: %s", tl.Name, params)
		}
		descs = append(descs, params[i:i+strings.Index(params[i:], `"`)])
	}
	if len(descs) != 2 || descs[0] != descs[1] {
		t.Errorf("the tools describe the model argument differently: %q", descs)
	}
}
