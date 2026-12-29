package a2a_test

// The terminal client draws the agent tools from what they really return.

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentsession"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/toolrender"
)

func TestTheAgentToolsAreDrawn(t *testing.T) {
	t.Parallel()
	model := &told{hold: make(chan struct{})}
	s, _, _ := watched(t, model, nil)
	beginMain(t, s, daxa2a.CreateTool, makes("scout", "S", `,"tools":["read"]`))
	look := agentCall("scout", "look", "")
	sent, late := tellMain(t, s, daxa2a.AgentSendTool, look)
	about := `{"agent":"scout","task":"` + taskOf(t, sent) + `"}`
	read := beginMain(t, s, daxa2a.AgentReadTool, about)
	list := beginMain(t, s, daxa2a.AgentsTool, `{}`)
	// It refuses new work in a context it works in, and takes more for the task.
	busy := beginMain(t, s, daxa2a.AgentSendTool, agentCall("scout", "wait one", ""))
	again := agentCall("scout", "more", `,"context":"`+contextOf(t, busy)+`"`)
	refused := beginMain(t, s, daxa2a.AgentSendTool, again)
	join := agentCall("scout", "more", `,"task":"`+taskOf(t, busy)+`"`)
	joined := beginMain(t, s, daxa2a.AgentSendTool, join)
	close(model.hold)
	rest(t, s)
	unknown := beginMain(t, s, daxa2a.AgentSendTool, `{"agent":"nobody","input":"x"}`)

	// A made agent asks nothing, so the question is a configured one's.
	up := serve(t, asking{})
	q := agentsSession{model: turnEnding{Streamer: &chaining{calls: [][2]string{{daxa2a.AgentSendTool, agentSend("painter", "paint")}}}},
		remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, rules: allowed("painter")}.open(t)
	asked := run(t, q, agent.Rules{})
	if len(asked) != 1 {
		t.Fatalf("outputs %q", asked)
	}

	rs := toolrender.Agents()
	call := func(name, args, out string) view.Call {
		c := view.Call{Name: name, Args: args, Output: out, State: view.CallEnded}
		tl, ok := s.Kit.LookupTool(name)
		if !ok {
			t.Fatalf("no tool %s", name)
		}
		c.Schema = tl.Parameters()
		return c
	}
	const answer = `S heard ["look"]`
	for _, tc := range []struct {
		c          view.Call
		head, body string
	}{
		{call(daxa2a.AgentSendTool, look, sent), "scout: look", `↗ running as task "` + taskOf(t, sent) + `"`},
		{call(daxa2a.AgentReadTool, about, read), "scout task " + taskOf(t, sent), answer},
		{call(daxa2a.AgentsTool, `{}`, list), "1 agent", "agent scout: you made it; idle; contexts " + strconv.Quote(contextOf(t, sent))},
		{call(daxa2a.AgentSendTool, again, refused), "scout: more", "The message was not taken."},
		{call(daxa2a.AgentSendTool, join, joined), "scout: more", "delivered into its working task"},
		{call(daxa2a.AgentSendTool, `{"agent":"nobody","input":"x"}`, unknown), "nobody: x", `there is no agent "nobody"; the agents are ["scout"]`},
		{call(daxa2a.AgentSendTool, agentSend("painter", "paint"), asked[0]), "painter: paint", "asks: which colour?"},
	} {
		if head, ok := rs[tc.c.Name].Head(tc.c); !ok || head.String() != tc.head {
			t.Errorf("%s: head %q, want %q", tc.c.Name, head.String(), tc.head)
		}
		var body []string
		lines, _ := rs[tc.c.Name].Body(tc.c, false)
		for _, l := range lines {
			body = append(body, l.String())
		}
		if len(body) == 0 || body[0] != tc.body {
			t.Errorf("%s: body %q, want it to begin %q; the output was %q", tc.c.Name, body, tc.body, tc.c.Output)
		}
	}
	c := call(daxa2a.AgentSendTool, look, late)
	c.Late = &view.Late{Status: agentsession.LateCompleted}
	if got, ok := rs[c.Name].(toolview.Answerer).Answer(c); !ok || got != answer {
		t.Errorf("the late answer is drawn %q, %v, want %q; the output was %q", got, ok, answer, late)
	}
}

// The client's list of children finds a made agent's by its link on the record: one
// for a context, after its first message and after a later one, that names the
// agent. The link of each call to it names no session, and by its context, the
// child's spawn ID, the client takes it for the child's.
func TestAMadeAgentsChildIsLinkedForTheClient(t *testing.T) {
	t.Parallel()
	s, _, o := watched(t, &told{}, nil)
	beginMain(t, s, daxa2a.CreateTool, makes("scout", "S", ""))
	check := func(when, at string, calls int) {
		t.Helper()
		v := view.New()
		v.Record(agentsession.Change{Kind: agentsession.Snapshot, Session: opened(t, o.Store, s.ID())})
		all := v.Model().Links
		ofCall := func(l view.Link) bool { return l.CallID != "" && l.Session == "" && l.Context == at }
		ls := slices.DeleteFunc(slices.Clone(all), ofCall)
		if len(ls) != 1 || len(all) != 1+calls {
			t.Fatalf("%s: links %+v, want the child's and one for each of %d calls", when, all, calls)
		}
		if l := ls[0]; l.Rel != agentsession.RelSubsession || l.SpawnID != at || l.URL != "" || l.Session != agentsession.SpawnedSessionID(s.ID(), at) {
			t.Errorf("%s: link %+v, want that of the context %s", when, l, at)
		}
		if name, _, _, ok := daxa2a.ParseSpawnID(ls[0].SpawnID); !ok || name != "scout" {
			t.Errorf("%s: the link names %q, %v", when, name, ok)
		}
	}
	_, one := tellMain(t, s, daxa2a.AgentSendTool, agentCall("scout", "one", ""))
	at := contextOf(t, one)
	check("after the first message", at, 1)
	if _, two := tellMain(t, s, daxa2a.AgentSendTool, agentCall("scout", "two", `,"context":"`+at+`"`)); !strings.Contains(two, `S heard ["one" "two"]`) {
		t.Fatalf("the later message = %q", two)
	}
	check("after a later one", at, 2)
}
