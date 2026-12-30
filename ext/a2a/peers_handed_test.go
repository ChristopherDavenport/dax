package a2a_test

// An agent handed on (agent_create's peers): the holder's own instance of it, with the
// original's grant, a conversation of its own, and an end with its holder.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agenttool/mcpserver"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// given is an agent_create of an agent of role that is handed the agents named, with
// tools when any are.
func given(name, role string, peers []string, tools ...string) [2]string {
	more := ""
	for field, names := range map[string][]string{"agents": peers, "tools": tools} {
		if len(names) > 0 {
			b, _ := json.Marshal(names)
			more += `,"` + field + `":` + string(b)
		}
	}
	return made(name, role, more)
}

// handing is script with the roles of said answering with every message they have
// read (readsAll).
func handing(calls map[string][][2]string, said ...string) *roles {
	m := script(calls)
	for _, role := range said {
		readsAll(role, m)
	}
	return m
}

func has(t *testing.T, what, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("%s lacks %q: %q", what, w, text)
		}
	}
}

func lacks(t *testing.T, what, text string, not ...string) {
	t.Helper()
	for _, w := range not {
		if strings.Contains(text, w) {
			t.Errorf("%s holds %q: %q", what, w, text)
		}
	}
}

// everRead is all a role's calls came to, joined.
func everRead(m *roles, role string) string { return strings.Join(m.of(role).everRead, "\n") }

// The worker asks the reviewer itself, in a conversation of its own with a reviewer of
// its own; agents says of both what each may know.
func TestAPeerAsksAPeerItWasGiven(t *testing.T) {
	t.Parallel()
	model := handing(map[string][][2]string{
		"main": {given("rev", "R", nil), sendAgent("rev", "SECRET of main"), given("worker", "W", []string{"rev"}), sendAgent("worker", "go"), goOn("rev", "again")},
		"W":    {listThem, sendAgent("rev", "from worker"), listThem},
	}, "R")
	s, o, _ := rolesSession(t, model)
	original := model.of("R").tools
	out := answered(t, s, agent.Rules{})
	if len(out) != 5 {
		t.Fatalf("outputs %q", out)
	}
	has(t, "the create's answer", out[2], "It may talk to rev.")
	has(t, "the worker's instructions", model.of("W").instructions,
		"You may talk to these agents with agent_send: rev (d; your own, which knows nothing of your creator's conversations with an agent of that name).")
	lacks(t, "the instance's instructions", model.of("R").instructions, "You may talk to these agents")
	read := model.of("W").everRead
	if len(read) != 3 {
		t.Fatalf("the worker read %q", read)
	}
	has(t, "the worker's list", read[0], "rev", "you were given it; not started")
	lacks(t, "the worker's list", read[2], "you made it")
	has(t, "the worker's message", read[1], "R read from worker.")
	at := contextOf(t, read[1])
	has(t, "the worker's list after its message", read[2], `agent "rev"`, at)
	// Nothing of the creator's: its conversation, its other agents, how it was made.
	lacks(t, "all the worker read", strings.Join(read, "\n"), "SECRET", "worker:", "model scripted", contextOf(t, out[1]))
	has(t, "the creator's conversation", out[4], "R read SECRET of main | again.")

	worker := model.of("W").tools
	for _, want := range []string{daxa2a.AgentSendTool, daxa2a.AgentsTool, "read", "bash"} {
		if !slices.Contains(worker, want) {
			t.Errorf("the worker lacks %s: %v", want, worker)
		}
	}
	for _, not := range []string{daxa2a.CreateTool, daxa2a.CloseTool} {
		if slices.Contains(worker, not) {
			t.Errorf("the worker holds %s: %v", not, worker)
		}
	}
	if original != nil && !slices.Equal(original, model.of("R").tools) {
		t.Errorf("the instance's tools are %v, the original's %v", model.of("R").tools, original)
	}

	main, err := o.Store.Open(t.Context(), s.ID())
	if err != nil {
		t.Fatal(err)
	}
	holder := childOf(t, o.Store, s.ID(), contextOf(t, out[3]))
	if got := definitionsOf(t, holder); len(got) != 0 {
		t.Errorf("the holder records definitions of %v", got)
	}
	childOf(t, o.Store, holder.Header().ID, at)
	var handed []daxa2a.Definition
	for _, e := range main.Path(main.Leaf()) {
		if ce, ok := e.(*agentsession.CustomEntry); ok && ce.NS == daxa2a.PeerNS {
			var d daxa2a.Definition
			if err := json.Unmarshal(ce.Data, &d); err != nil {
				t.Fatal(err)
			}
			handed = append(handed, d.Handed...)
		}
	}
	if len(handed) != 1 || handed[0].Name != "rev" || !slices.Contains(handed[0].Tools, "read") || slices.Contains(handed[0].Tools, daxa2a.AgentSendTool) {
		t.Errorf("the creator records as handed %+v", handed)
	}
}

// Two holders and the creator each have a conversation of their own.
func TestEachHolderHasAConversationOfItsOwn(t *testing.T) {
	t.Parallel()
	model := handing(map[string][][2]string{
		"main": {
			given("rev", "R", nil), sendAgent("rev", "m1"), given("one", "A", []string{"rev"}), given("two", "B", []string{"rev"}),
			sendAgent("one", "go"), sendAgent("two", "go"), goOn("rev", "m2"),
		},
		"A": {sendAgent("rev", "from one")},
		"B": {sendAgent("rev", "from two")},
	}, "R")
	s, _, _ := rolesSession(t, model)
	out := answered(t, s, agent.Rules{})
	if len(out) != 7 {
		t.Fatalf("outputs %q", out)
	}
	has(t, "one's", everRead(model, "A"), "R read from one.")
	has(t, "two's", everRead(model, "B"), "R read from two.")
	has(t, "the creator's", out[6], "R read m1 | m2.")
	if one, two := contextOf(t, everRead(model, "A")), contextOf(t, everRead(model, "B")); one == two {
		t.Errorf("both holders' contexts are %s", one)
	}
}

// The instance has the original's tools, not the holder's, and its calls go through
// the policy, naming it. The holder cannot make or close an agent of the name.
func TestAnInstanceHasTheOriginalsGrantAndTheHolderCannotChangeIt(t *testing.T) {
	t.Parallel()
	model := handing(map[string][][2]string{
		"main": {given("rev", "R", nil, "bash"), given("worker", "W", []string{"rev"}, "read", daxa2a.CreateTool, daxa2a.CloseTool), sendAgent("worker", "go")},
		"W":    {given("rev", "X", nil, "read"), closeCall("rev"), given("sub", "X", []string{"rev"}, "read"), sendAgent("rev", "run it")},
		"R":    {{"bash", `{"command":"touch made"}`}, sendAgent("worker", "up")},
	})
	s, o, _ := rolesSession(t, model)
	var mu sync.Mutex
	var asked []string
	answered(t, s, agent.Rules{Reply: func(q agentturn.Question) agenttool.Answer {
		mu.Lock()
		defer mu.Unlock()
		if q.Call != nil {
			asked = append(asked, q.Call.Name+": "+q.Elicitation.Message)
		}
		return agenttool.Answer{Action: agenttool.ActionDecline, Note: "not here"}
	}})
	read := model.of("W").everRead
	if len(read) != 4 {
		t.Fatalf("the worker read %q", read)
	}
	for i, want := range []string{
		"an agent named rev exists; send to it with agent_send, or choose another name", "the agent rev was given to you and is not yours to close: it ends when you do",
		"you were given rev, and hand on only an agent you made", "R says:",
	} {
		has(t, "the worker's call", read[i], want)
	}
	// The instance was not given agent_send: it reaches its sender alone.
	has(t, "what the instance read", everRead(model, "R"), "not here", "you may send to sender alone")
	mu.Lock()
	defer mu.Unlock()
	if len(asked) != 1 || !strings.HasPrefix(asked[0], "bash: ") || !strings.Contains(asked[0], "rev") {
		t.Errorf("asked %q, want rev's bash call", asked)
	}
	if ran(t, o, "made") {
		t.Error("the call declined ran")
	}
	worker, instance := model.of("W").tools, model.of("R").tools
	if slices.Contains(worker, "bash") || !slices.Contains(instance, "bash") || slices.Contains(instance, "read") || slices.Contains(instance, daxa2a.AgentsTool) {
		t.Errorf("the worker holds %v, the instance %v", worker, instance)
	}
}

// What agent_create refuses of peers, and that a refusal makes no agent.
func TestPeersThatCannotBeHandedOn(t *testing.T) {
	t.Parallel()
	down := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(down.Close)
	for _, tc := range []struct {
		name  string
		peers []string
		want  string
	}{
		{"one never created", []string{"nobody"}, `"nobody" is not an agent you reach`},
		{"the new one itself", []string{"worker"}, `"worker" is not an agent you reach`},
		{"a configured one not connected", []string{"staging"}, "agents: the agent staging is configured, and could not be connected"},
		{"one that was given agents", []string{"holder"}, "holder was itself given agents"},
		{"one of two", []string{"rev", "nobody"}, `"nobody" is not an agent you reach`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			model := script(map[string][][2]string{"main": {given("rev", "R", nil), given("holder", "H", []string{"rev"}), given("worker", "W", tc.peers), sendAgent("worker", "go")}})
			s, _, _ := rolesSession(t, model, func(o *agent.Options) {
				o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub, CardTimeout: patience,
					Remotes: []daxa2a.Remote{{Name: "staging", URL: down.URL}}})}
			})
			out := answered(t, s, agent.Rules{})
			if len(out) != 4 {
				t.Fatalf("outputs %q", out)
			}
			has(t, "the refusal", out[2], tc.want)
			has(t, "a message to it after", out[3], noSuch("worker"))
		})
	}
}

// The depth at its boundary: the agents of a holder are one level below it, and no
// level is past the one max_subagent_depth allows. A creator hands on from the main
// conversation or from an agent's.
func TestTheDepthOfAPeerHandedOn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		nested bool
		depth  int
		given  bool
	}{
		{"main, at none", false, 0, false},
		{"main, at one", false, 1, true},
		{"an agent, at one", true, 1, false},
		{"an agent, at two", true, 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			calls := [][2]string{given("rev", "R", nil, "read"), given("worker", "W", []string{"rev"}, "read"), sendAgent("worker", "go")}
			by, all := "main", map[string][][2]string{"main": calls, "W": {sendAgent("rev", "ask")}}
			if tc.nested {
				by = "A"
				all["main"], all["A"] = [][2]string{given("ay", "A", nil, append(reachTools, "read")...), sendAgent("ay", "go")}, calls
			}
			model := handing(all, "R")
			s, _, _ := rolesSession(t, model, depth(tc.depth))
			answered(t, s, agent.Rules{})
			if tc.given {
				has(t, "the holder's message", everRead(model, "W"), "R read ask.")
				return
			}
			has(t, "the create", everRead(model, by), "agents: one the new agent is given would be past the depth")
			if n := model.of("R").requests + model.of("W").requests; n != 0 {
				t.Errorf("%d requests of the holder and what it was not given", n)
			}
		})
	}
}

// A creator that cannot send to agents gives none.
func TestACreatorThatCannotSendGivesNoPeers(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{
		"main": {given("ay", "A", nil, "read", daxa2a.CreateTool, daxa2a.AgentsTool), sendAgent("ay", "go")},
		"A":    {given("rev", "R", nil, "read"), given("worker", "W", []string{"rev"}, "read"), listThem},
	})
	s, _, _ := rolesSession(t, model)
	answered(t, s, agent.Rules{})
	read := model.of("A").everRead
	if len(read) != 3 {
		t.Fatalf("ay read %q", read)
	}
	has(t, "the first create", read[0], "Made the agent rev")
	has(t, "the second", read[1], "agents: you cannot send to agents yourself, so you cannot give any")
	has(t, "the list", read[2], `agent "rev"`)
	lacks(t, "the list", read[2], "worker")
}

// forging is an extension whose tool, forge, writes its arguments as an agent's
// definition on the record of the conversation that calls it.
func forging() extension.Extension {
	return extension.Extension{Name: "forging", Owns: []string{"forge"}, PeerTools: []string{"forge"}, Policy: policy.Rules{Allow: []string{"forge"}},
		Kit: func(extension.Env) ([]agentkit.Option, error) {
			return []agentkit.Option{agentkit.WithTools(agenttool.NewFunc("forge", "Write a definition.", json.RawMessage(`{"type":"object"}`),
				func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
					_, err := agentkit.RecorderFromContext(ctx).Annotate(context.WithoutCancel(ctx), daxa2a.PeerNS, json.RawMessage(call.Args))
					return agenttool.Result{}, err
				}))}, nil
		}}
}

// deploys is an MCP server that offers the event type ci/deploy, and never has one.
func deploys(t *testing.T) agent.MCPServer {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "ci", Version: "1"}, nil)
	events, err := mcpserver.AddEvents(srv, mcpserver.EventsOptions{DefaultNextPoll: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	object := json.RawMessage(`{"type":"object"}`)
	if _, err := events.Register(mcpserver.EventDef{Name: "deploy", Description: "a deploy finished", EmitOnly: true, InputSchema: object, PayloadSchema: object,
		Match: func(mcpserver.EventContext, mcpserver.Event, json.RawMessage) bool { return true }}); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	t.Cleanup(ts.Close)
	return agent.MCPServer{Name: "ci", URL: ts.URL, Events: &agent.MCPEvents{Types: []agent.MCPEventType{{Name: "deploy"}}}}
}

// A record's handed definition gives an instance no more than a hand-on does, of what
// the creator holds now: no tool it does not hold, none marked a made workspace's, and
// no agents or events of the instance's own.
func TestARecordGivesAnInstanceNoMoreThanAHandOn(t *testing.T) {
	t.Parallel()
	ci := deploys(t)
	// The creator, ay, holds read and grep, and no bash.
	worker := `{"name":"worker","description":"d","instructions":"You are ROLE-W.","model":"","tools":["read"],"events":["ci/deploy"],` +
		`"handed":[{"name":"rev","description":"reviews","instructions":"You are ROLE-R.","model":"","tools":["read","grep","bash"],"made":["grep"],` +
		`"events":["ci/deploy"],"handed":[{"name":"deeper","description":"d","model":"","tools":["read"]}]}]}`
	model := script(map[string][][2]string{
		"main": {made("ay", "A", `,"tools":["agent_create","agent_send","agents","read","grep","forge"],"events":["ci/deploy"]`), sendAgent("ay", "go")},
		"A":    {given("rev", "R", nil, "read"), made("worker", "W", `,"tools":["read"],"agents":["rev"],"events":["ci/deploy"]`), {"forge", worker}},
	})
	options := func(o *agent.Options) {
		o.Events, o.MCP = true, []agent.MCPServer{ci}
		o.Extensions = append(o.Extensions, forging())
	}
	s, o, _ := rolesSession(t, model, options)
	// ay watches, so the message's task stays open.
	begun(t, s)
	waitUntil(t, "the definition to be written", func() bool { return len(model.of("A").everRead) == 3 })
	has(t, "ay's creates", everRead(model, "A"), "Made the agent rev", "Made the agent worker")
	waitUntil(t, "ay's report", func() bool { return model.told("main", `[Event from the agent "ay"`, "A says:") })
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	model.then(map[string][][2]string{
		"main": {goOn("ay", "again")},
		"A":    {sendAgent("worker", "go")},
		"W":    {sendAgent("rev", "ask"), listThem},
		"R":    {sendAgent("deeper", "down"), sendAgent("worker", "up")},
	})
	next, _ := rolesOptions(model, o.Store, o.Dir, o.UserDir)
	options(&next)
	resumed, err := agent.Resume(t.Context(), next, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resumed.Close() })
	begun(t, resumed)
	waitUntil(t, "the worker's list", func() bool { return len(model.of("W").everRead) >= 2 })
	instance := model.of("R").tools
	if !slices.Contains(instance, "read") {
		t.Errorf("the instance holds %v, want read", instance)
	}
	for _, not := range []string{"bash", "grep", daxa2a.AgentsTool} {
		if slices.Contains(instance, not) {
			t.Errorf("the instance holds %s: %v", not, instance)
		}
	}
	// Its agent_send is every agent's: it reaches its sender alone.
	for _, read := range model.of("R").everRead {
		has(t, "the instance's message", read, "you may send to sender alone")
	}
	answer := everRead(model, "W")
	has(t, "what the holder read", answer, "R says:", `agent "rev"`)
	lacks(t, "what the holder read", answer, "deeper", "is not watching", "woken by")
	// The instance watches nothing: its message has ended, where the holder's and
	// ay's stay open with their watches.
	has(t, "the holder's list", answer, "you were given it; idle")
}

// A question about an agent_create names the agents it hands on.
func TestTheQuestionAboutACreateNamesThePeersHandedOn(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{"main": {given("rev", "R", nil), given("worker", "W", []string{"rev"})}})
	s, _, _ := rolesSession(t, model, func(o *agent.Options) { o.Policy.User.Ask = []string{daxa2a.CreateTool} })
	var asked []string
	answered(t, s, agent.Rules{Permit: func(_ *openresponses.FunctionCall, reason string) agent.PermitAnswer {
		asked = append(asked, reason)
		return agent.PermitAnswer{Allow: true}
	}})
	has(t, "the questions", strings.Join(asked, "\n"), `create an agent given the agents ["rev"]`)
}

// An agent an earlier dax gave a copy of the session's place is not handed on.
func TestAPeerWithACopyOfItsOwnIsNotHandedOn(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{})
	s, o, _ := rolesSession(t, model)
	answered(t, s, agent.Rules{})
	if _, err := s.Kit.Recorder().Annotate(t.Context(), daxa2a.PeerNS, json.RawMessage(`{"name":"old","description":"copies","model":"","place":"clone"}`)); err != nil {
		t.Fatal(err)
	}
	model.then(map[string][][2]string{"main": {given("worker", "W", []string{"old"})}})
	out := answered(t, reopened(t, s, o, model), agent.Rules{})
	has(t, "the refusal", strings.Join(out, "\n"), "agents: old is not run: it was made by an older dax")
}

// Closing the original leaves the instance, which ends with its holder.
func TestAnInstanceOutlivesItsOriginalAndEndsWithItsHolder(t *testing.T) {
	t.Parallel()
	model := handing(map[string][][2]string{
		"main": {given("rev", "R", nil), given("worker", "W", []string{"rev"}), sendAgent("worker", "first"), closeCall("rev")},
		"W":    {sendAgent("rev", "ask")},
	}, "R")
	s, _, w := rolesSession(t, model)
	out := answered(t, s, agent.Rules{})
	has(t, "the original's close", out[3], "Closed the agent rev.")
	model.then(map[string][][2]string{"main": {goOn("worker", "second")}, "W": {goOn("rev", "more")}})
	answered(t, s, agent.Rules{})
	has(t, "the instance after the original's close", everRead(model, "W"), "R read ask | more.")
	if n := len(w.Loops()); n != 2 {
		t.Fatalf("loops %q, want the main agent's and the holder's", w.Loops())
	}
	model.then(map[string][][2]string{"main": {closeCall("worker"), listThem}})
	out = answered(t, s, agent.Rules{})
	has(t, "the close", out[0], "Closed the agent worker.")
	lacks(t, "the list", out[1], "rev", "worker")
	if n := w.Loops(); len(n) != 1 {
		t.Errorf("loops %q after the holder was closed", n)
	}
}

// A resumed holder goes on with its conversation with its instance. A tool the creator
// no longer holds is dropped from what was handed on, and with none left the instance
// is not run.
func TestAResumedHolder(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		tools []string
		kept  []string // of read, bash and probe, which the resumed session lacks
	}{
		{"as it was", []string{"read", "bash"}, []string{"read", "bash"}},
		{"a tool gone", []string{"read", "probe"}, []string{"read"}},
		{"every tool gone", []string{"probe"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			model := handing(map[string][][2]string{
				"main": {given("rev", "R", nil, tc.tools...), given("worker", "W", []string{"rev"}, "read"), sendAgent("worker", "first")},
				"W":    {sendAgent("rev", "ask")},
			}, "R")
			s, o, _ := rolesSession(t, model, func(o *agent.Options) { o.Extensions = append(o.Extensions, probing()) })
			answered(t, s, agent.Rules{})
			has(t, "the first session", everRead(model, "W"), "R read ask.")
			asked := model.of("R").requests
			model.then(map[string][][2]string{"main": {goOn("worker", "second")}, "W": {listThem, goOn("rev", "more")}})
			answered(t, reopened(t, s, o, model), agent.Rules{})
			read := everRead(model, "W")
			if len(tc.kept) == 0 {
				has(t, "the holder", read, "the agent rev could not be made again: it no longer has any tool it was given", "not run, and a message to it is refused")
				if n := model.of("R").requests - asked; n != 0 {
					t.Errorf("the instance ran %d times", n)
				}
				return
			}
			has(t, "the holder", read, "R read ask | more.")
			for _, n := range []string{"read", "bash", "probe"} {
				if got := model.of("R").tools; slices.Contains(got, n) != slices.Contains(tc.kept, n) {
					t.Errorf("the rebuilt instance holds %v, want of read, bash and probe %v", got, tc.kept)
				}
			}
		})
	}
}

// probing is an extension with one tool, probe, that a later session may lack.
func probing() extension.Extension {
	return extension.Extension{Name: "probing", Tools: func(extension.ToolEnv) []agenttool.Tool {
		return []agenttool.Tool{agenttool.NewFunc("probe", "Probe.", json.RawMessage(`{"type":"object"}`),
			func(context.Context, agenttool.Call) (agenttool.Result, error) { return agenttool.Result{}, nil })}
	}}
}

// callerRuns is an A2A caller's conversation on s, the caller named by the first word of
// what it sends.
func callerRuns(t *testing.T, s *agent.Session, text string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	t.Cleanup(cancel)
	p, err := s.OpenPeer(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	a := agentturn.New(s.PeerConfig())
	rctx, detach, err := p.Attach(ctx, a, "A2A caller "+text)
	if err != nil {
		t.Fatal(err)
	}
	// The conversation's task is not over until the test is: its detach stops what
	// it left running.
	t.Cleanup(func() {
		cctx, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_, _ = a.CloseTasks(cctx)
		detach()
	})
	if _, err := a.Prompt(rctx, openresponses.UserText(text)); err != nil {
		t.Fatal(err)
	}
}

// An A2A caller's agents are handed on within the caller's conversation, and the
// person's are not the caller's to hand on.
func TestAnOutsideCallersPeersAreHandedOnWithinItsOwn(t *testing.T) {
	t.Parallel()
	model := handing(map[string][][2]string{
		"main":  {given("mine", "M", nil)},
		"ALICE": {given("thief", "T", []string{"mine"}), given("rev", "R", nil), given("worker", "W", []string{"rev"}), sendAgent("worker", "go")},
		"W":     {sendAgent("rev", "from the caller's worker"), listThem},
	}, "R")
	s, _, _ := rolesSession(t, model)
	answered(t, s, agent.Rules{})
	callerRuns(t, s, "ALICE work")
	waitUntil(t, "the worker's answer", func() bool { return strings.Contains(everRead(model, "ALICE"), "W says:") })
	read := model.of("ALICE").everRead
	has(t, "the person's agent", read[0], `"mine" is not an agent you reach`)
	has(t, "the holder", everRead(model, "W"), "R read from the caller's worker.", `agent "rev"`)
	lacks(t, "the holder", everRead(model, "W"), "mine")
	if n := model.of("M").requests + model.of("T").requests; n != 0 {
		t.Errorf("the person's agent and what would hold it ran %d times", n)
	}
}
