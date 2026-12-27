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
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// byBrief is a scripted main agent and scripted peers, each peer known
// by its brief, the first message it was sent. It keeps the first
// request of each.
type byBrief struct {
	parent scripted
	subs   map[string]scripted
	mu     sync.Mutex
	first  map[string]openresponses.Request
}

func (m *byBrief) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if !strings.Contains(req.Instructions, "You are a sub-agent of dax") {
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
// or a skill's is, and so none of a peer's default tools.
func probing(ran *int) extension.Extension {
	probe := agenttool.New("probe", "Probe the thing.", func(context.Context, agenttool.NoArgs) (string, error) {
		*ran++
		return "probed", nil
	})
	return extension.Extension{
		Name:      "test-probe",
		Owns:      []string{"probe"},
		PeerTools: []string{"probe"},
		Policy:    policy.Rules{Allow: []string{"probe"}},
		Kit: func(extension.Env) ([]agentkit.Option, error) {
			return []agentkit.Option{agentkit.WithTools(probe)}, nil
		},
	}
}

func runGrant(t *testing.T, model *byBrief, ran *int) *agent.Session {
	t.Helper()
	o := withPeers(t, model, &agents.Options{Model: "flash"})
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

// The main agent gives a peer any of its tools by naming them: the peer
// has exactly those, beside its own task tools, fewer than the default
// to hold it to less, or a tool of the kit's, which the default does not
// hold, and may call it.
func TestAPeerIsGivenTheToolsItsCreationNames(t *testing.T) {
	t.Parallel()
	var ran int
	calls := peerCalls("one", "look", map[string]any{"tools": []string{"read", "glob"}})
	calls = append(calls, peerCalls("two", "probe it", map[string]any{"tools": []string{"read", "probe"}})...)
	calls = append(calls, peerCalls("three", "as ever", nil)...)
	model := &byBrief{
		parent: scripted{calls: calls},
		subs:   map[string]scripted{"probe it": {calls: [][2]string{{"probe", `{}`}}}},
	}
	s := runGrant(t, model, &ran)
	if got := model.toolsOf("look"); got != "read,glob,tasks,task_output,task_cancel,agent_send" {
		t.Errorf("a peer given read and glob was sent %s", got)
	}
	if got := model.toolsOf("probe it"); got != "read,probe,tasks,task_output,task_cancel,agent_send" {
		t.Errorf("a peer given read and probe was sent %s", got)
	}
	if ran != 1 {
		t.Errorf("the peer's probe ran %d times, want once", ran)
	}
	def := model.toolsOf("as ever")
	if def != "read,write,edit,glob,grep,ls,bash,background,tasks,task_output,task_cancel,agent_send" {
		t.Errorf("a peer given no tools was sent %s, want the default alone", def)
	}
	if out := outputs(s); len(out) != 6 || !strings.HasSuffix(out[1], "\n  | done") || !strings.HasSuffix(out[3], "\n  | done") {
		t.Errorf("outputs = %q", out)
	}
}

// A tools list sent as a string holding the array is the array, and tools
// left out, or null, is the default set.
func TestAPeerIsGivenToolsSentAsAStringHoldingTheList(t *testing.T) {
	t.Parallel()
	var ran int
	calls := peerCalls("one", "look", map[string]any{"tools": `["read"]`})
	calls = append(calls, peerCalls("two", "as ever", nil)...)
	calls = append(calls, peerCalls("three", "by null", map[string]any{"tools": nil})...)
	model := &byBrief{parent: scripted{calls: calls}}
	runGrant(t, model, &ran)
	if got := model.toolsOf("look"); got != "read,tasks,task_output,task_cancel,agent_send" {
		t.Errorf("a peer given the string [\"read\"] was sent %s", got)
	}
	const def = "read,write,edit,glob,grep,ls,bash,background,tasks,task_output,task_cancel,agent_send"
	for _, brief := range []string{"as ever", "by null"} {
		if got := model.toolsOf(brief); got != def {
			t.Errorf("%s: a peer given no tools was sent %s, want the default", brief, got)
		}
	}
}

// What a creation may not give: a tool that is the main conversation's
// own, and a name that is no tool of the caller's, a removed tool's among
// them. Each is refused and no peer of the name is there to send to.
func TestAPeerIsRefusedToolsThatAreNotItsCreatorsToGive(t *testing.T) {
	t.Parallel()
	for tools, want := range map[string]string{
		`["read","memory_save"]`: "tools: memory_save is the main conversation's own and cannot be given to an agent you make",
		`["fork"]`:               "tools: fork is not one of your tools",
		`["read","nonesuch"]`:    "tools: nonesuch is not one of your tools",
		`["read","explore"]`:     "tools: explore is not one of your tools",
		`[" "]`:                  "tools: name at least one tool",
		`[]`:                     "tools: name at least one tool",
		`"[]"`:                   "tools: name at least one tool",
	} {
		var ran int
		model := &byBrief{parent: scripted{calls: [][2]string{
			{daxa2a.CreateTool, `{"name":"x","description":"d","tools":` + tools + `}`},
			{daxa2a.AgentSendTool, `{"agent":"x","input":"x"}`},
		}}}
		s := runGrant(t, model, &ran)
		if out := outputs(s); len(out) != 2 || !strings.Contains(out[0], want) || !strings.Contains(out[1], `there is no agent "x"`) {
			t.Errorf("%s: outputs %q, want %q and no peer to send to", tools, out, want)
		}
		if got := model.toolsOf("x"); got != "(never started)" {
			t.Errorf("%s: a peer started with %s", tools, got)
		}
	}
}

// A peer given the peer tools may create peers of its own, and hands on
// no more than it has: a tool it was not given is refused, and a peer it
// creates with no tools named has those of the default it holds itself.
func TestAPeerHandsOnNoMoreThanItHas(t *testing.T) {
	t.Parallel()
	var ran int
	outer := peerCalls("more", "more", map[string]any{"tools": []string{"read", "write"}})
	outer = append(outer, peerCalls("same", "same", nil)...)
	outer = append(outer, peerCalls("less", "less", map[string]any{"tools": []string{"glob"}})...)
	model := &byBrief{
		parent: scripted{calls: peerCalls("outer", "outer", map[string]any{"tools": []string{"read", "glob", daxa2a.CreateTool, daxa2a.AgentSendTool}})},
		subs:   map[string]scripted{"outer": {calls: outer}},
	}
	runGrant(t, model, &ran)
	if got := model.toolsOf("outer"); got != "read,glob,agent_create,agent_send,tasks,task_output,task_cancel" {
		t.Fatalf("the outer peer was sent %s", got)
	}
	if got := model.toolsOf("more"); got != "(never started)" {
		t.Errorf("a peer gave write, which it does not have: its peer was sent %s", got)
	}
	if got := model.toolsOf("same"); got != "read,glob,tasks,task_output,task_cancel,agent_send" {
		t.Errorf("a peer's peer with no tools named was sent %s, want the default it holds, read and glob", got)
	}
	if got := model.toolsOf("less"); got != "glob,tasks,task_output,task_cancel,agent_send" {
		t.Errorf("a peer's peer given glob was sent %s", got)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if out := itemsOutputs(model.first["outer"].Input); out != "" {
		t.Errorf("the outer peer's first request holds outputs: %s", out)
	}
}

// An extension gives a created agent only tools it owns.
func TestPeerToolsAreTheExtensionsOwn(t *testing.T) {
	t.Parallel()
	o := withPeers(t, &byBrief{}, &agents.Options{})
	o.Extensions = append(o.Extensions, extension.Extension{Name: "test-stray", Owns: []string{"mine"}, PeerTools: []string{"read"}})
	s, err := agent.New(context.Background(), o)
	if err == nil {
		s.Close()
		t.Fatal("a peer was given a tool its extension does not own")
	}
	if !strings.Contains(err.Error(), `gives a created agent "read"`) {
		t.Errorf("the error does not say which: %v", err)
	}
}
