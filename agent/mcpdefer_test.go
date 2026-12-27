package agent

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/ext/toolsearch"
)

// sized is a tool whose definition is about n bytes.
func sized(name string, n int) agenttool.Tool {
	return agenttool.New(name, strings.Repeat("d", n), func(context.Context, agenttool.NoArgs) (string, error) { return "", nil })
}

// A server whose config says nothing is held back once its definitions
// pass MCPDeferBytes; one that says defer is held back or not as it
// says, whatever its size; the answer is kept for the session; and
// nothing but an MCP server is ever held.
func TestDeferMCPDecidesBySizeUnlessTheConfigSays(t *testing.T) {
	yes, no := true, false
	s := &Session{servers: []MCPServerInfo{
		{Name: "small"}, {Name: "big"}, {Name: "bigoff", deferSet: &no}, {Name: "smallon", deferSet: &yes},
	}}
	small := []agenttool.Tool{sized("mcp__small__a", 100), sized("mcp__small__b", 100)}
	big := []agenttool.Tool{sized("mcp__big__a", MCPDeferBytes/2), sized("mcp__big__b", MCPDeferBytes/2)}
	for _, tc := range []struct {
		name  string
		tools []agenttool.Tool
		want  bool
	}{
		{"small", small, false},
		{"big", big, true},
		{"bigoff", []agenttool.Tool{sized("mcp__bigoff__a", 2*MCPDeferBytes)}, false},
		{"smallon", []agenttool.Tool{sized("mcp__smallon__a", 10)}, true},
	} {
		if got := s.deferMCP("mcp:#1 x", tc.tools); got != tc.want {
			t.Errorf("%s: deferMCP = %v, want %v (%d bytes)", tc.name, got, tc.want, toolDefinitionBytes(tc.tools))
		}
	}
	// Decided once: the big server's list shrinking leaves it held.
	if !s.deferMCP("mcp:#1 x", big[:1]) {
		t.Error("big moved out of the listing when its list changed")
	}
	if s.deferMCP("WithTools", big) || s.deferMCP("mcp:#9 y", []agenttool.Tool{sized("mcp__unknown__a", 2*MCPDeferBytes)}) {
		t.Error("a source that is no server of the session's was held")
	}
	if !s.deferDecided("big") || s.deferDecided("small") {
		t.Error("deferDecided does not say what deferMCP decided")
	}
}

// requestLog records each request's tool names, before a scripted model
// answers it.
type requestLog struct {
	*scripted
	mu    sync.Mutex
	tools [][]string
}

func (m *requestLog) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	var names []string
	for _, tl := range req.Tools {
		if f, ok := tl.(*openresponses.FunctionTool); ok {
			names = append(names, f.Name)
		}
	}
	m.mu.Lock()
	m.tools = append(m.tools, names)
	m.mu.Unlock()
	return m.scripted.CreateStream(ctx, req, sink)
}

// With dax-toolsearch, a server the config defers is listed to the
// model and not sent; tool_search runs unasked and loads a tool, which
// the next request carries after the tools already sent; and the loaded
// tool's call is still decided by the policy, which asks. Info and the
// listings say which servers are held and what is loaded.
func TestADeferredServersToolIsLoadedAndStillAsks(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	yes := true
	model := &requestLog{scripted: &scripted{calls: [][2]string{
		{agentkit.ToolSearchTool, `{"query":"select:mcp__held__where"}`},
		{"mcp__held__where", `{}`},
	}}}
	o := options(t, model)
	o.Extensions = append(o.Extensions, toolsearch.New())
	o.Policy = confirmPolicy(t)
	o.MCP = []MCPServer{{Name: "sent", Command: os.Args[0]}, {Name: "held", Command: os.Args[0], Defer: &yes}}
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	end, err := s.Prompt(context.Background(), openresponses.UserText("where does it run?"))
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason != agentturn.ReasonInputRequired || len(end.Pending) != 1 || end.Pending[0].Call.Name != "mcp__held__where" {
		t.Fatalf("end = %q, %d pending; want the loaded tool's call asked about", end.Reason, len(end.Pending))
	}
	model.mu.Lock()
	reqs := slices.Clone(model.tools)
	model.mu.Unlock()
	if len(reqs) != 2 {
		t.Fatalf("%d requests, want 2", len(reqs))
	}
	first, second := reqs[0], reqs[1]
	if !slices.Contains(first, "mcp__sent__where") || slices.ContainsFunc(first, func(n string) bool { return strings.HasPrefix(n, "mcp__held__") }) {
		t.Errorf("first request tools %v: want sent's tools and none of held's", first)
	}
	if first[len(first)-1] != agentkit.ToolSearchTool {
		t.Errorf("first request tools %v: want tool_search last", first)
	}
	if want := append(slices.Clone(first), "mcp__held__where"); !slices.Equal(second, want) {
		t.Errorf("second request tools = %v, want the first's then the loaded tool", second)
	}

	info := s.Info()
	if !slices.Equal(info.Loaded, []string{"mcp__held__where"}) {
		t.Errorf("Info.Loaded = %v", info.Loaded)
	}
	for _, m := range info.MCP {
		switch m.Name {
		case "held":
			if m.Deferred == 0 || m.Loaded != 1 {
				t.Errorf("held listed as %+v, want deferred with one loaded", m)
			}
		case "sent":
			if m.Deferred != 0 || m.Loaded != 0 {
				t.Errorf("sent listed as %+v, want nothing deferred", m)
			}
		}
	}
	data, err := json.Marshal(info.MCP)
	if err != nil || !strings.Contains(string(data), `"Deferred"`) {
		t.Errorf("the served info lacks the deferred count: %s %v", data, err)
	}
}

// A tool loaded by a run that stopped before its next request is still
// loaded in the resumed session (agentkit#132): /mcp and /tools say so
// before the first prompt, and the first request carries it after
// tool_search.
func TestALoadBeforeAStopIsKeptOnResume(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	ctx := context.Background()
	yes := true
	model := &requestLog{scripted: &scripted{calls: [][2]string{
		{agentkit.ToolSearchTool, `{"query":"select:mcp__held__where"}`},
	}}}
	o := options(t, model)
	o.Extensions = append(o.Extensions, toolsearch.New())
	o.Policy = confirmPolicy(t)
	o.MCP = []MCPServer{{Name: "sent", Command: os.Args[0]}, {Name: "held", Command: os.Args[0], Defer: &yes}}
	o.MaxTurns = 1
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	end, err := s.Prompt(ctx, openresponses.UserText("where does it run?"))
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason != agentturn.ReasonStopped {
		t.Fatalf("end = %q, want stopped at the turn limit", end.Reason)
	}
	model.mu.Lock()
	sent := len(model.tools)
	model.mu.Unlock()
	if sent != 1 {
		t.Fatalf("%d requests before the stop, want 1: no request may carry the load", sent)
	}
	id := s.ID()
	s.Close()

	again := &requestLog{scripted: &scripted{}}
	o.Streamer = again
	o.MaxTurns = 0
	r, err := Resume(ctx, o, id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	info := r.Info()
	if !slices.Equal(info.Loaded, []string{"mcp__held__where"}) {
		t.Errorf("resumed Info.Loaded = %v, want the tool the stopped run loaded", info.Loaded)
	}
	for _, m := range info.MCP {
		if m.Name == "held" && (m.Deferred == 0 || m.Loaded != 1) {
			t.Errorf("held listed as %+v after the resume, want deferred with one loaded", m)
		}
	}
	if _, err := r.Prompt(ctx, openresponses.UserText("and now?")); err != nil {
		t.Fatal(err)
	}
	again.mu.Lock()
	reqs := slices.Clone(again.tools)
	again.mu.Unlock()
	if len(reqs) == 0 {
		t.Fatal("no request after the resume")
	}
	first := reqs[0]
	i := slices.Index(first, agentkit.ToolSearchTool)
	if i < 0 || !slices.Equal(first[i+1:], []string{"mcp__held__where"}) {
		t.Errorf("resumed first request tools = %v, want tool_search then the loaded tool", first)
	}
}

// The main agent gives a peer a tool of a deferred server by name,
// without loading it: the peer is sent the tool, its call is
// decided by the policy as the main agent's would be, and the main
// conversation's own tool list, which a load would have changed, stays
// as it was.
func TestADeferredServersToolIsGivenToASubagentUnloaded(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	yes := true
	parent := &requestLog{scripted: &scripted{calls: askPeer("find where it runs", map[string]any{"tools": []string{"read", "mcp__held__where"}})}}
	model := &taskModels{child: scripted{calls: [][2]string{{"mcp__held__where", `{}`}}}}
	o := options(t, nil)
	o.Streamer = splitModels{parent: parent, child: model}
	o = withAgents(o, "")
	o.Extensions = append(o.Extensions, toolsearch.New())
	o.Policy = confirmPolicy(t)
	o.MCP = []MCPServer{{Name: "held", Command: os.Args[0], Defer: &yes}}
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var asked []string
	approve := func(c *openresponses.FunctionCall, _ string) bool {
		asked = append(asked, c.Name)
		return true
	}
	if _, err := promptOn(context.Background(), s, "go", approve); err != nil {
		t.Fatal(err)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if len(model.childReqs) != 2 {
		t.Fatalf("%d peer requests, want 2; the main agent was told %q", len(model.childReqs), itemsOutputsOf(s))
	}
	var sent []string
	for _, tl := range model.childReqs[0].Tools {
		if f, ok := tl.(*openresponses.FunctionTool); ok {
			sent = append(sent, f.Name)
		}
	}
	// Its own task tools and agent_send come with being a peer.
	if !slices.Equal(sent, []string{"read", "mcp__held__where", "tasks", "task_output", "task_cancel", "agent_send"}) {
		t.Errorf("the peer was sent %v, want read, the held tool and its own tools", sent)
	}
	if !slices.Equal(asked, []string{"mcp__held__where"}) {
		t.Errorf("asked about %v, want the peer's call of the held tool", asked)
	}
	parent.mu.Lock()
	defer parent.mu.Unlock()
	// A request for each of the two calls and one that says the message is
	// being worked on; its answer wakes the agent for a fourth, or is in by
	// the third.
	changed := slices.ContainsFunc(parent.tools, func(tools []string) bool { return !slices.Equal(tools, parent.tools[0]) })
	if n := len(parent.tools); n < 3 || n > 4 || changed {
		t.Errorf("the main agent's tools changed across the calls: %v", parent.tools)
	}
	if slices.Contains(parent.tools[1], "mcp__held__where") || len(s.Info().Loaded) != 0 {
		t.Errorf("the held tool was loaded into the main conversation: %v, loaded %v", parent.tools[1], s.Info().Loaded)
	}
}

// splitModels sends a sub-agent's requests to child and the main
// agent's to parent.
type splitModels struct {
	parent, child openresponses.Streamer
}

func (m splitModels) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if isChild(req) {
		return m.child.CreateStream(ctx, req, sink)
	}
	return m.parent.CreateStream(ctx, req, sink)
}

// itemsOutputsOf are the function-call outputs in s's transcript.
func itemsOutputsOf(s *Session) []string {
	var out []string
	for _, it := range s.Agent().State().Transcript {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			out = append(out, o.Output.Text)
		}
	}
	return out
}
