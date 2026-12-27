package a2a_test

// An agent that holds agent_create and agent_send is a loop of its own: it makes
// agents and converses with them as the main agent does, over one set of agents a
// loop (peers_loops.go).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/ext/plan"
	"github.com/ChristopherDavenport/dax/ext/toolsearch"
	"github.com/ChristopherDavenport/dax/extension"
)

// An agent that makes an agent gets its answer, and the answer travels up to the
// main agent. Three levels deep, the fourth creation is refused with a
// sub-agent's wording.
func TestAPeerCreatesAPeerAndThreeLevelsDeepThenTheDepthIsRefused(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{
		"main": {makesWith("ay", "A", reachTools...), sendAgent("ay", "go")},
		"A":    {makesWith("bee", "B", reachTools...), sendAgent("bee", "from a")},
		"B":    {makesWith("cee", "C", reachTools...), sendAgent("cee", "from b")},
		"C":    {makesWith("dee", "D", reachTools...)},
	})
	s, _, _ := rolesSession(t, model, depth(2))
	out := answered(t, s, agent.Rules{})
	if len(out) != 2 {
		t.Fatalf("outputs = %q", out)
	}
	for _, want := range []string{"A says:", "B says:", "C says:", "sub-agents nest at most 2 deep"} {
		if !strings.Contains(out[1], want) {
			t.Errorf("the answer lacks %q: %q", want, out[1])
		}
	}
}

// Two loops each have an agent of one name, and each lists its own alone.
func TestTwoLoopsMayEachHaveAPeerOfTheSameName(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{
		"main": {
			makesWith("worker", "W1", "read"), makesWith("ay", "A", append(reachTools, "read")...),
			sendAgent("ay", "go"), sendAgent("worker", "main's"), {daxa2a.AgentsTool, `{}`},
		},
		"A": {makesWith("worker", "W2", "read"), sendAgent("worker", "a's"), {daxa2a.AgentsTool, `{}`}},
	})
	s, _, _ := rolesSession(t, model)
	out := answered(t, s, agent.Rules{})
	if len(out) != 5 {
		t.Fatalf("outputs = %q", out)
	}
	inA := model.of("A").everRead
	if got := strings.Join(inA, "\n"); !strings.Contains(got, "W2 says:") || strings.Contains(got, "W1") {
		t.Errorf("A's worker answered: %q", got)
	}
	if !strings.Contains(out[3], "W1 says:") {
		t.Errorf("the main agent's worker answered: %q", out[3])
	}
	if mine := out[4]; !strings.Contains(mine, `agent "worker"`) || !strings.Contains(mine, `agent "ay"`) {
		t.Errorf("the main agent's list: %q", mine)
	}
	if his := inA[len(inA)-1]; !strings.Contains(his, `agent "worker"`) || strings.Contains(his, `agent "ay"`) {
		t.Errorf("A's list: %q", his)
	}
}

// definitionsOf are the names of the agents the session's path defines.
func definitionsOf(t *testing.T, s *agentsession.Session) []string {
	t.Helper()
	var names []string
	for _, e := range s.Path(s.Leaf()) {
		if ce, ok := e.(*agentsession.CustomEntry); ok && ce.NS == daxa2a.PeerNS {
			var d daxa2a.Definition
			if err := json.Unmarshal(ce.Data, &d); err != nil {
				t.Fatal(err)
			}
			names = append(names, d.Name)
		}
	}
	return names
}

// An agent's agents are recorded under it: the definition is in its session, the
// conversation a subsession of its own, every session verifies, and a resumed
// session that goes on with the agent finds the agents it had.
func TestAPeersPeersAreRecordedUnderItAndFoundAgainOnAResume(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{
		"main": {makesWith("ay", "A", append(reachTools, "read")...), sendAgent("ay", "go")},
		"A":    {makesWith("bee", "B", "read"), sendAgent("bee", "hello")},
	})
	s, o, _ := rolesSession(t, model)
	out := answered(t, s, agent.Rules{})
	if len(out) != 2 || !strings.Contains(out[1], "B says:") {
		t.Fatalf("the first session's outputs: %q", out)
	}
	mainID, atA, atB := s.ID(), contextOf(t, out[1]), contextOf(t, model.of("A").read)
	aID := agentsession.SpawnedSessionID(mainID, atA)
	model.then(map[string][][2]string{
		"main": {goOn("ay", "again")},
		"A":    {goOn("bee", "again from a")},
	})
	check := func() *agentsession.Session {
		t.Helper()
		main, err := o.Store.Open(t.Context(), mainID)
		if err != nil {
			t.Fatal(err)
		}
		a, b := childOf(t, o.Store, mainID, atA), childOf(t, o.Store, aID, atB)
		if got := definitionsOf(t, main); !slices.Equal(got, []string{"ay"}) {
			t.Errorf("the main session defines %v, want only ay", got)
		}
		if got := definitionsOf(t, a); !slices.Equal(got, []string{"bee"}) {
			t.Errorf("A's session defines %v, want bee", got)
		}
		for name, s := range map[string]*agentsession.Session{"main": main, "A": a, "B": b} {
			verifies(t, name, s, o.Store)
		}
		return b
	}
	again := reopened(t, s, o, model)
	check()
	if out = answered(t, again, agent.Rules{}); len(out) != 1 || !strings.Contains(out[0], "B says:") {
		t.Fatalf("the resumed session's outputs: %q", out)
	}
	// B has seen both messages in its one session.
	users := 0
	b := check()
	for _, e := range b.Path(b.Leaf()) {
		if it, ok := e.(*agentsession.ItemEntry); ok {
			if m, ok := it.Item.(*openresponses.Message); ok && m.Role == openresponses.RoleUser {
				users++
			}
		}
	}
	if users != 2 {
		t.Errorf("B's session holds %d user messages, want 2", users)
	}
}

// nestedChain are the calls of a main agent that makes ay, which makes bee, which
// makes calls.
func nestedChain(calls ...[2]string) *roles {
	m := script(map[string][][2]string{
		"main": {makesWith("ay", "A", append(reachTools, "background")...), sendAgent("ay", "go")},
		"A":    {makesWith("bee", "B", "background"), sendAgent("bee", "start")},
		"B":    calls,
	})
	m.answers = map[string]func([]string) string{"B": func([]string) string { return "B started" }}
	return m
}

// chainBegun runs the main agent's message, and waits until what bee said
// so far has come up, which leaves its task working.
func chainBegun(t *testing.T, s *agent.Session, model *roles) string {
	t.Helper()
	// The person allows the command.
	t.Cleanup(replying(t.Context(), s, accepting(t).Reply))
	out := begun(t, s)
	if len(out) != 2 || !strings.Contains(out[1], handedBack) {
		t.Fatalf("outputs %q, want the message sent", out)
	}
	waitUntil(t, "B's answer so far to come up", func() bool { return model.told("main", `[Event from the agent "ay"`, "B started") })
	return out[1]
}

// A nested agent's command ends after its turn: the agent is woken, answers, and
// the answer travels up as the late result of each message, to the main agent.
func TestANestedPeersProcessWakesItAndTheAnswerTravelsUp(t *testing.T) {
	t.Parallel()
	gate := filepath.Join(t.TempDir(), "gate")
	model := nestedChain(startIn(onceOpen(gate, "NESTED-END")))
	s, _, _ := rolesSession(t, model)
	sent := chainBegun(t, s, model)
	openUp(t, gate)
	rest(t, s)
	out := lateOf(s, sent)
	for _, want := range []string{"B woken:", "NESTED-END"} {
		if !strings.Contains(out, want) {
			t.Errorf("the late result lacks %q: %q", want, out)
		}
	}
}

// What a nested agent says while its task goes on reaches the agent that sent the
// message, as an agent's reaches the main agent: B runs a check beside a
// server, A reads B's report of the check while B's server runs, and A's own
// answer to it is reported to the main agent. No rule names a tool of the
// agents'.
func TestANestedPeersReportReachesThePeerThatSentTheMessage(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pidfile, gate := filepath.Join(dir, "server.pid"), filepath.Join(dir, "gate")
	model := nestedChain(startIn(serving(pidfile)), startIn(onceOpen(gate, "NESTED-CHECK")))
	s, _, _ := rolesSession(t, model, allowing("background"))
	chainBegun(t, s, model)
	pid := pidIn(t, pidfile)
	openUp(t, gate)
	waitUntil(t, "A to read B's report", func() bool { return model.told("A", `[Event from the agent "bee", task "`, "B woken:") })
	if !runs(pid) {
		t.Errorf("B's server (pid %d) is not running: B ended before A read its report", pid)
	}
	waitUntil(t, "the main agent to read A's report", func() bool { return model.told("main", `[Event from the agent "ay", task "`, "A woken:") })
	if !runs(pid) {
		t.Errorf("B's server (pid %d) is not running when the main agent reads A's report", pid)
	}
}

// A nested agent's server dies with the session's close. The task_cancel of the
// main agent's task for the agent that made it leaves it running, listed to the
// main agent as the nested one's, which stops it.
func TestANestedPeersServerDiesWithTheSessionAndOutlivesTheCancelOfItsCreatorsTask(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"task_cancel", "close"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			pidfile := filepath.Join(t.TempDir(), "server.pid")
			model := nestedChain(startIn(serving(pidfile)))
			s, _, _ := rolesSession(t, model)
			chainBegun(t, s, model)
			pid := pidIn(t, pidfile)
			if how == "close" {
				if err := s.Close(); err != nil {
					t.Logf("close: %v", err)
				}
				waitUntil(t, "the server to end with the session", func() bool { return !runs(pid) })
				return
			}
			ids := commandsOf(t, s, "bee")
			if len(ids) != 1 {
				t.Fatalf("the main agent's tasks = %q, want bee's server", toolOf(t, s, "tasks", `{}`))
			}
			for _, task := range s.Agent().Tasks() {
				toolOf(t, s, "task_cancel", `{"id":`+fmt.Sprintf("%q", task.ID())+`}`)
			}
			rest(t, s)
			if !runs(pid) {
				t.Fatal("the server was stopped with the task of the agent that made its agent")
			}
			if ids := commandsOf(t, s, "bee"); len(ids) != 1 {
				t.Fatalf("after the cancel, the main agent's tasks = %q, want bee's server", toolOf(t, s, "tasks", `{}`))
			}
			toolOf(t, s, "task_cancel", `{"id":"`+ids[0]+`"}`)
			waitUntil(t, "the server to be stopped by the main agent", func() bool { return !runs(pid) })
		})
	}
}

// gated blocks an agent of role W until the gate its message names is opened.
func gatedAt(gates map[string]chan struct{}) func(context.Context, string, string, []string) error {
	return func(ctx context.Context, role, last string, _ []string) error {
		if gate := gates[last]; role == "W" && gate != nil {
			select {
			case <-gate:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}
}

// goesOn is a session whose main agent goes on with its calls without the answers.
func goesOn(o *agent.Options) { o.Streamer = o.Streamer.(waiting).Streamer }

// A conversation has max_subagents messages being worked on at once, 8 when not
// set: the one past it is refused, naming the setting.
func TestMessagesAtOnce(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		set, most int
	}{
		{"the default", 0, 8},
		{"a set value", 2, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gates := map[string]chan struct{}{}
			calls := [][2]string{makesWith("mine", "W", "read")}
			for i := 0; i <= tc.most+1; i++ {
				gates[fmt.Sprintf("hold-%d", i)] = make(chan struct{})
				if i <= tc.most {
					calls = append(calls, sendAgent("mine", fmt.Sprintf("hold-%d", i)))
				}
			}
			model := script(map[string][][2]string{"main": calls})
			model.hook = gatedAt(gates)
			s, _, _ := rolesSession(t, model, goesOn, func(o *agent.Options) { o.MaxSubagents = tc.set })
			out := begun(t, s)
			if len(out) != tc.most+2 {
				t.Fatalf("outputs %q", out)
			}
			if n := strings.Count(strings.Join(out[1:tc.most+1], "\n"), handedBack); n != tc.most {
				t.Errorf("%d messages sent, want %d: %q", n, tc.most, out)
			}
			full := fmt.Sprintf("%d messages to agents are being worked on, the most there may be (max_subagents)", tc.most)
			if last := out[tc.most+1]; !strings.Contains(last, full) {
				t.Errorf("one more = %q, want %q", last, full)
			}

			// One that ends frees its place, and no more than it: the refused
			// message is taken, the one after it refused.
			close(gates["hold-0"])
			// Its late result starts a run of its own, which is over too: the task
			// is gone a moment before that run is there to be seen.
			waitUntil(t, "the first message's end", func() bool {
				return len(s.Agent().Tasks()) == tc.most-1 && lateOf(s, out[1]) != out[1] && !s.Agent().State().Running
			})
			model.then(map[string][][2]string{"main": {sendAgent("mine", fmt.Sprintf("hold-%d", tc.most)), sendAgent("mine", fmt.Sprintf("hold-%d", tc.most+1))}})
			if out = begun(t, s); len(out) != 2 {
				t.Fatalf("outputs %q", out)
			}
			if !strings.Contains(out[0], handedBack) {
				t.Errorf("after one ended, the message refused = %q, want it sent", out[0])
			}
			if !strings.Contains(out[1], full) {
				t.Errorf("the message after it = %q, want %q", out[1], full)
			}
		})
	}
}

// A loop has its own max_subagents messages, here 4: the main agent's and a
// nested agent's are counted apart, and the fifth of one loop is refused.
func TestMessagesAreCountedALoop(t *testing.T) {
	t.Parallel()
	gates := map[string]chan struct{}{"hold-main": make(chan struct{})}
	var inA [][2]string
	for i := 1; i <= 5; i++ {
		name, input := fmt.Sprintf("w%d", i), fmt.Sprintf("hold-%d", i)
		gates[input] = make(chan struct{})
		inA = append(inA, makesWith(name, "W", "read"), sendAgent(name, input))
	}
	fromA := make(chan string, 8)
	model := script(map[string][][2]string{
		// The main agent's own message, beside A's four.
		"main": {makesWith("mine", "W", "read"), sendAgent("mine", "hold-main"), makesWith("ay", "A", append(reachTools, "read")...), sendAgent("ay", "go")},
		"A":    inA,
	})
	model.hook = gatedAt(gates)
	model.answers = map[string]func([]string) string{"A": func(outs []string) string {
		fromA <- strings.Join(outs, " || ")
		return "sent"
	}}
	s, _, _ := rolesSession(t, model, goesOn, func(o *agent.Options) { o.MaxSubagents = 4 })
	if out := begun(t, s); len(out) != 4 || !strings.Contains(out[1], handedBack) || !strings.Contains(out[3], handedBack) {
		t.Fatalf("outputs %q", out)
	}
	got := next(t, fromA, "report of A's messages")
	if n := strings.Count(got, "4 messages to agents are being worked on"); n != 1 {
		t.Errorf("A's fifth message was refused %d times, want once: %q", n, got)
	}
}

// What a made agent may be given: the tools that make and reach agents, which act
// on the loop that calls them, and not what acts on the person's session or on the
// main conversation's tasks, nor a tool that is gone.
func TestACreatedPeerMayBeGivenThePeerToolsAndNotWhatActsOnThePersonsSession(t *testing.T) {
	t.Parallel()
	grants := []struct {
		tool  string
		given bool
	}{
		{daxa2a.CreateTool, true}, {daxa2a.CloseTool, true}, {daxa2a.AgentSendTool, true}, {daxa2a.AgentReadTool, true}, {daxa2a.AgentCancelTool, true},
		{daxa2a.AgentsTool, true}, {"read_output", true},
		{"tasks", false}, {"task_output", false}, {"task_cancel", false},
		{"exit_plan_mode", false}, {"tool_search", false}, {"peer", false}, {"peer_model", false},
	}
	var calls [][2]string
	for i, g := range grants {
		calls = append(calls, makesWith(fmt.Sprintf("p%d", i), "X", g.tool))
	}
	s, _, _ := rolesSession(t, script(map[string][][2]string{"main": calls}), func(o *agent.Options) {
		o.Extensions = append(o.Extensions, plan.New(), toolsearch.New())
	})
	out := answered(t, s, agent.Rules{})
	if len(out) != len(grants) {
		t.Fatalf("outputs %q", out)
	}
	for i, g := range grants {
		if refused := strings.Contains(out[i], "cannot be given to an agent you make"); refused == g.given || g.given != strings.Contains(out[i], "Created the agent") {
			t.Errorf("%s: given = %v, want %v: %q", g.tool, !refused, g.given, out[i])
		}
	}
}

// An agent hands on only the tools it holds, and its default set holds none that
// make or reach agents: one named that it does not hold is refused, and so is the
// default set of one that holds none of it.
func TestAPeerHandsOnOnlyWhatItHoldsAndTheDefaultHoldsNoPeerTool(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{
		"main": {
			makesWith("ay", "A", reachTools...), sendAgent("ay", "go"),
			made("plain", "P", ""), sendAgent("plain", "go"), {daxa2a.AgentsTool, `{}`},
		},
		"A": {makesWith("bee", "B", "read"), makesWith("cee", "B", daxa2a.AgentsTool), made("dee", "B", "")},
	})
	s, _, _ := rolesSession(t, model)
	out := answered(t, s, agent.Rules{})
	got := model.of("A").everRead
	if len(out) != 5 || len(got) != 3 {
		t.Fatalf("outputs %q; A's %q", out, got)
	}
	for i, want := range []string{"read is not one of your tools", "Created the agent cee", "you hold none of the default tools, so name the tools"} {
		if !strings.Contains(got[i], want) {
			t.Errorf("A's creation %d = %q, want %q", i, got[i], want)
		}
	}
	// agent_send is every agent's own, for its sender alone, once.
	tools := model.of("P").tools
	if n := len(slices.DeleteFunc(slices.Clone(tools), func(n string) bool { return n != daxa2a.AgentSendTool })); n != 1 {
		t.Errorf("an agent made with no tools has agent_send %d times: %v", n, tools)
	}
	for _, not := range []string{daxa2a.CreateTool, daxa2a.CloseTool, daxa2a.AgentsTool, daxa2a.AgentReadTool, daxa2a.AgentCancelTool} {
		if slices.Contains(tools, not) {
			t.Errorf("an agent made with no tools has %s: %v", not, tools)
		}
	}
	if _, list, _ := strings.Cut(out[4], `agent "plain"`); strings.Contains(list, daxa2a.CreateTool) {
		t.Errorf("agents lists it with agent_create: %q", out[4])
	}
}

// A call of a nested agent is decided by the session's policy, and a question it
// asks is put to the person through each level, naming the agent that asks:
// allowed, it runs; declined, it does not, and the nested agent reads the refusal;
// "yes, always" is the grant of the call that asked, so its second asks nothing.
func TestANestedPeersAskedCallReachesThePersonNamingThePeer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		how   string
		asked int // B makes two calls of one command
	}{{"allowed", 2}, {"declined", 2}, {"always", 1}} {
		t.Run(tc.how, func(t *testing.T) {
			t.Parallel()
			touch := [2]string{"bash", `{"command":"touch x"}`}
			model := script(map[string][][2]string{
				"main": {makesWith("ay", "A", daxa2a.CreateTool, daxa2a.AgentSendTool, "bash"), sendAgent("ay", "go")},
				"A":    {makesWith("bee", "B", "bash"), sendAgent("bee", "make x")},
				"B":    {touch, touch},
			})
			s, o, _ := rolesSession(t, model)
			var mu sync.Mutex
			var asked []agentturn.Question
			out := answered(t, s, agent.Rules{Reply: func(q agentturn.Question) agenttool.Answer {
				mu.Lock()
				asked = append(asked, q)
				mu.Unlock()
				switch tc.how {
				case "declined":
					return agenttool.Answer{Action: agenttool.ActionDecline, Note: "not now"}
				case "always":
					if err := s.GrantQuestion(t.Context(), q, s.QuestionOffer(t.Context(), q).Rule); err != nil {
						t.Errorf("granting it: %v", err)
					}
				}
				return agenttool.Answer{Action: agenttool.ActionAccept}
			}})
			mu.Lock()
			defer mu.Unlock()
			if len(asked) != tc.asked {
				t.Errorf("the person was asked %d questions, want %d", len(asked), tc.asked)
			}
			for _, q := range asked {
				if q.Call == nil || q.Call.Name != "bash" || !strings.Contains(q.Elicitation.Message, "bee") {
					t.Errorf("the question = %q (call %+v), want one about bee's bash call", q.Elicitation.Message, q.Call)
				}
			}
			_, err := os.Stat(filepath.Join(o.Dir, "x"))
			if ran := !errors.Is(err, os.ErrNotExist); ran != (tc.how != "declined") {
				t.Errorf("the command ran: %v", ran)
			}
			if tc.how == "declined" && !strings.Contains(strings.Join(model.of("B").everRead, "\n"), "not now") {
				t.Errorf("the nested agent read %q, want the refusal's note; the outputs %q", model.of("B").everRead, out)
			}
		})
	}
}

// The rules of the session decide a nested agent's calls as the main agent's: a
// message to a configured agent it was handed asks the person unless peer(<name>)
// allows it, and an agent made on a model outside the session's asks unless
// peer_model(<glob>) allows it.
func TestARuleOfThePersonDecidesANestedPeersCalls(t *testing.T) {
	t.Parallel()
	far := [2]string{daxa2a.CreateTool, `{"name":"far","description":"d","model":"other-model"}`}
	for _, tc := range []struct {
		name   string
		allow  []string
		call   [2]string
		reason string // of the one question, "" for none
		output string
	}{
		{"a configured agent asks", nil, sendAgent("staging", "hi"), "approval required by peer", ""},
		{"peer(name) allows it", []string{"peer(staging)"}, sendAgent("staging", "hi"), "", "echo: hi"},
		{"a model outside the session's asks", nil, far, "approval required by peer_model", ""},
		{"peer_model(glob) allows it", []string{"peer_model(other-*)"}, far, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			up := frontAgent(t, modelFunc(func(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
				return agentSays(req, sink, "echo: "+lastSaid(req))
			}))
			b, _ := json.Marshal(append(reachTools, "read"))
			model := script(map[string][][2]string{
				"main": {made("ay", "A", `,"tools":`+string(b)+`,"agents":["staging"]`), sendAgent("ay", "go")},
				"A":    {tc.call},
			})
			s, _, _ := rolesSession(t, model, func(o *agent.Options) {
				o.Policy.User.Allow = append(o.Policy.User.Allow, tc.allow...)
				o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub, CardTimeout: patience,
					Remotes: []daxa2a.Remote{{Name: "staging", URL: up.URL}}})}
			})
			var mu sync.Mutex
			var asked []string
			sent := up.sent()
			answered(t, s, agent.Rules{Reply: func(q agentturn.Question) agenttool.Answer {
				mu.Lock()
				defer mu.Unlock()
				asked = append(asked, q.Elicitation.Message)
				return agenttool.Answer{Action: agenttool.ActionDecline, Note: "no"}
			}})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case tc.reason == "" && len(asked) != 0 || tc.reason != "" && len(asked) != 1:
				t.Fatalf("the person was asked %q", asked)
			case tc.reason != "" && (!strings.Contains(asked[0], tc.reason) || !strings.Contains(asked[0], "ay")):
				t.Errorf("the question %q lacks %q or the agent that asks", asked[0], tc.reason)
			case tc.reason != "" && up.sent() != sent:
				t.Error("the message refused was sent")
			}
			if got := model.of("A").read; !strings.Contains(got, tc.output) {
				t.Errorf("A read %q, want %q", got, tc.output)
			}
		})
	}
}
