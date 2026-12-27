package a2a_test

// The terminal client draws the agent tools from what they really return.

import (
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentsession"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/toolrender"
)

func TestTheAgentToolsAreDrawn(t *testing.T) {
	s, _, _ := watched(t, &told{}, nil)
	beginMain(t, s, daxa2a.CreateTool, makes("scout", "S", `,"tools":["read"]`))
	sent, late := tellMain(t, s, daxa2a.AgentSendTool, agentCall("scout", "look", ""))
	about := `{"agent":"scout","task":"` + taskOf(t, sent) + `"}`
	rs := toolrender.Peers()
	call := func(name, args, out string) view.Call {
		c := view.Call{Name: name, Args: args, Output: out, State: view.CallEnded}
		tl, ok := s.Kit.LookupTool(name)
		if !ok {
			t.Fatalf("no tool %s", name)
		}
		c.Schema = tl.Parameters()
		return c
	}
	drawn := func(ls []toolview.Line, _ bool) (out []string) {
		for _, l := range ls {
			out = append(out, l.String())
		}
		return out
	}
	const answer = `S heard ["look"]`
	for _, tc := range []struct {
		c          view.Call
		head, body string
	}{
		{call(daxa2a.AgentSendTool, agentCall("scout", "look", ""), sent), "scout: look", `↗ running as task "` + taskOf(t, sent) + `"`},
		{call(daxa2a.AgentReadTool, about, beginMain(t, s, daxa2a.AgentReadTool, about)), "scout task " + taskOf(t, sent), answer},
		{call(daxa2a.AgentsTool, `{}`, beginMain(t, s, daxa2a.AgentsTool, `{}`)), "1 agent", "agent scout"},
	} {
		if head, ok := rs[tc.c.Name].Head(tc.c); !ok || head.String() != tc.head {
			t.Errorf("%s: head %q, want %q", tc.c.Name, head.String(), tc.head)
		}
		if body := drawn(rs[tc.c.Name].Body(tc.c, false)); !slices.Contains(body, tc.body) {
			t.Errorf("%s: body %q, want %q in it; the output was %q", tc.c.Name, body, tc.body, tc.c.Output)
		}
	}
	c := call(daxa2a.AgentSendTool, agentCall("scout", "look", ""), late)
	c.Late = &view.Late{Status: agentsession.LateCompleted}
	if got, ok := rs[c.Name].(toolview.Answerer).Answer(c); !ok || got != answer {
		t.Errorf("the late answer is drawn %q, %v, want %q; the output was %q", got, ok, answer, late)
	}
}

// The client's list of children finds a made agent's by its link on the record: one
// for a context, after its first message and after a later one, that names the
// agent.
func TestAMadeAgentsChildIsLinkedForTheClient(t *testing.T) {
	s, _, o := watched(t, &told{}, nil)
	beginMain(t, s, daxa2a.CreateTool, makes("scout", "S", ""))
	check := func(when, at string) {
		t.Helper()
		v := view.New()
		v.Record(agentsession.Change{Kind: agentsession.Snapshot, Session: opened(t, o.Store, s.ID())})
		ls := v.Model().Links
		if len(ls) != 1 {
			t.Fatalf("%s: links %+v, want the child's alone", when, ls)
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
	check("after the first message", at)
	if _, two := tellMain(t, s, daxa2a.AgentSendTool, agentCall("scout", "two", `,"context":"`+at+`"`)); !strings.Contains(two, `S heard ["one" "two"]`) {
		t.Fatalf("the later message = %q", two)
	}
	check("after a later one", at)
}
