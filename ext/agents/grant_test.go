package agents_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// byBrief is a scripted main agent and scripted sub-agents, each
// sub-agent known by its brief, the first message it was sent. It keeps
// the first request of each.
type byBrief struct {
	parent scripted
	subs   map[string]scripted
	mu     sync.Mutex
	first  map[string]openresponses.Request
}

func (m *byBrief) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if !strings.Contains(req.Instructions, "You are a sub-agent of dax") && !strings.Contains(req.Instructions, "read-only explorer") {
		return m.parent.CreateStream(ctx, req, sink)
	}
	brief := ""
	if msg, ok := req.Input[0].(*openresponses.Message); ok {
		brief = msg.Text()
	}
	m.mu.Lock()
	if m.first == nil {
		m.first = map[string]openresponses.Request{}
	}
	if _, ok := m.first[brief]; !ok {
		m.first[brief] = req
	}
	m.mu.Unlock()
	sub := m.subs[brief]
	return sub.CreateStream(ctx, req, sink)
}

func (m *byBrief) toolsOf(brief string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	req, ok := m.first[brief]
	if !ok {
		return "(never started)"
	}
	return requestTools(req)
}

// probing is an extension whose tool is the kit's, as an MCP server's
// or a skill's is, and so none of the sub-agents' default tools.
func probing(ran *int) extension.Extension {
	probe := agenttool.New("probe", "Probe the thing.", func(context.Context, agenttool.NoArgs) (string, error) {
		*ran++
		return "probed", nil
	})
	return extension.Extension{
		Name:      "test-probe",
		Owns:      []string{"probe"},
		ForkTools: []string{"probe"},
		Policy:    policy.Rules{Allow: []string{"probe"}},
		Kit: func(extension.Env) ([]agentkit.Option, error) {
			return []agentkit.Option{agentkit.WithTools(probe)}, nil
		},
	}
}

func runGrant(t *testing.T, model *byBrief, ran *int) *agent.Session {
	t.Helper()
	o := options(t, model, &agents.Options{Model: "flash"})
	o.Extensions = append(o.Extensions, probing(ran))
	o.Model = "pro"
	o.Policy = &policy.Settings{Builtin: true, Fallback: "allow"}
	s, err := agent.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if _, err := prompt(context.Background(), s, "go", nil); err != nil {
		t.Fatal(err)
	}
	return s
}

// The main agent gives a sub-agent any of its tools by naming them: the
// sub-agent has exactly those, fewer than the default to hold it to
// less, or a tool of the kit's, which the default does not hold, and
// may call it.
func TestATaskIsGivenTheToolsItsCallNames(t *testing.T) {
	var ran int
	model := &byBrief{
		parent: scripted{calls: [][2]string{
			{"task", `{"input":"look","tools":["read","glob"]}`},
			{"task", `{"input":"probe it","tools":["read","probe"]}`},
			{"task", `{"input":"as ever"}`},
		}},
		subs: map[string]scripted{"probe it": {calls: [][2]string{{"probe", `{}`}}}},
	}
	s := runGrant(t, model, &ran)
	if got := model.toolsOf("look"); got != "read,glob" {
		t.Errorf("a task given read and glob was sent %s", got)
	}
	if got := model.toolsOf("probe it"); got != "read,probe" {
		t.Errorf("a task given read and probe was sent %s", got)
	}
	if ran != 1 {
		t.Errorf("the sub-agent's probe ran %d times, want once", ran)
	}
	def := model.toolsOf("as ever")
	for _, want := range []string{"read", "write", "bash"} {
		if !strings.Contains(","+def+",", ","+want+",") {
			t.Errorf("a task given no tools was sent %s, which lacks %s", def, want)
		}
	}
	if strings.Contains(def, "probe") || strings.Contains(def, "task") {
		t.Errorf("a task given no tools was sent %s, want the default alone", def)
	}
	if out := outputs(s); len(out) != 3 || out[0] != "done" || out[1] != "done" {
		t.Errorf("outputs = %q", out)
	}
}

// What a call may not give: a tool that is the main conversation's own,
// fork, and a name that is no tool of the caller's. Each is refused
// before a sub-agent starts.
func TestATaskIsRefusedToolsThatAreNotItsCallersToGive(t *testing.T) {
	for args, want := range map[string]string{
		`{"input":"x","tools":["read","memory_save"]}`: "tools: memory_save is the main conversation's own and cannot be given to a sub-agent",
		`{"input":"x","tools":["fork"]}`:               "tools: fork is the main conversation's own",
		`{"input":"x","tools":["read","nonesuch"]}`:    "tools: nonesuch is not one of your tools",
		`{"input":"x","tools":[" "]}`:                  "tools: name at least one tool",
	} {
		var ran int
		model := &byBrief{parent: scripted{calls: [][2]string{{"task", args}}}}
		s := runGrant(t, model, &ran)
		if out := outputs(s); len(out) != 1 || !strings.Contains(out[0], want) {
			t.Errorf("%s: outputs %q, want %q", args, out, want)
		}
		if got := model.toolsOf("x"); got != "(never started)" {
			t.Errorf("%s: a sub-agent started with %s", args, got)
		}
	}
}

// A sub-agent given task or explore may start sub-agents of its own,
// and hands on no more than it has: a tool it was not given is refused,
// a task it starts with no tools named has those of the default it
// holds itself, and so has an explore.
func TestASubagentHandsOnNoMoreThanItHas(t *testing.T) {
	var ran int
	model := &byBrief{
		parent: scripted{calls: [][2]string{{"task", `{"input":"outer","tools":["read","glob","task","explore"]}`}}},
		subs: map[string]scripted{"outer": {calls: [][2]string{
			{"task", `{"input":"more","tools":["read","write"]}`},
			{"task", `{"input":"same"}`},
			{"task", `{"input":"less","tools":["glob"]}`},
			{"explore", `{"input":"around"}`},
		}}},
	}
	runGrant(t, model, &ran)
	if got := model.toolsOf("outer"); got != "read,glob,task,explore" {
		t.Fatalf("the outer task was sent %s", got)
	}
	if got := model.toolsOf("more"); got != "(never started)" {
		t.Errorf("a sub-agent gave write, which it does not have: its child was sent %s", got)
	}
	if got := model.toolsOf("same"); got != "read,glob" {
		t.Errorf("a sub-agent's task with no tools named was sent %s, want the default it holds, read and glob", got)
	}
	if got := model.toolsOf("less"); got != "glob" {
		t.Errorf("a sub-agent's task given glob was sent %s", got)
	}
	if got := model.toolsOf("around"); got != "read,glob" {
		t.Errorf("a sub-agent's explore was sent %s, want explore's tools that its caller holds", got)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if out := itemsOutputs(model.first["outer"].Input); out != "" {
		t.Errorf("the outer task's first request holds outputs: %s", out)
	}
}
