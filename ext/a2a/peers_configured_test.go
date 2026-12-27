package a2a_test

import (
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// The policy of a message. A message to an agent leaves the session, so it
// claims the peer (peer, by name) and asks unless the user allowed that
// name; the shipped allow of agent_send does not carry it, and neither does a
// rule of the project's. A message to a created peer claims nothing more: the
// peer acts under this session's policy. An agent's name is no created
// peer's.
func TestAMessageToAnAgentAsks(t *testing.T) {
	t.Parallel()
	up := serve(t, echoing{})
	remotes := []daxa2a.Remote{{Name: "painter", URL: up.URL}, {Name: "staging", URL: up.URL}}
	send := func(agent string) [2]string {
		return [2]string{daxa2a.AgentSendTool, agentSend(agent, "hi")}
	}
	for _, tc := range []struct {
		name          string
		user, project []string
		calls         [][2]string
		asked         int
		reason        string // in the question, when asked
		output        string // in the last call's output
	}{
		{"a configured peer asks", nil, nil, [][2]string{send("staging")}, 1, "send a message to the agent staging (" + up.URL + ")", ""},
		{"allowed by name", []string{"peer(staging)"}, nil, [][2]string{send("staging")}, 0, "", "echo: hi"},
		{"another peer still asks", []string{"peer(staging)"}, nil, [][2]string{send("painter")}, 1, "send a message to the agent painter", ""},
		{"allowed by a glob", []string{"peer(*)"}, nil, [][2]string{send("painter")}, 0, "", "echo: hi"},
		{"the user's allow of agent_send does not carry it", []string{daxa2a.AgentSendTool}, nil, [][2]string{send("staging")}, 1, "the agent staging", ""},
		{"the project's rule does not lift it", nil, []string{"peer(staging)"}, [][2]string{send("staging")}, 1, "the agent staging", ""},
		{"a created peer does not ask", nil, nil, [][2]string{
			{daxa2a.CreateTool, `{"name":"scout","description":"looks","instructions":"You are the ` + peerMarker + ` scout."}`},
			{daxa2a.AgentSendTool, agentSend("scout", "hi")},
		}, 0, "", "peer saw 1 user messages: [hi]"},
		{"an unknown agent is refused by the tool", nil, nil, [][2]string{send("nobody")}, 0, "", `there is no agent "nobody"`},
		{"a created peer may not take an agent's name", nil, nil, [][2]string{{daxa2a.CreateTool, `{"name":"painter","description":"another"}`}}, 0, "", "the name painter is an agent the user configured; send to it with agent_send"},
		{"agent in another case is refused", []string{"peer(*)"}, nil, [][2]string{{daxa2a.AgentSendTool, `{"Agent":"staging","input":"hi"}`}}, 0, "", "in another case"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := up.requests()
			s, err := agent.New(t.Context(), agent.Options{
				Model: "scripted", Streamer: turnEnding{Streamer: &peerScript{calls: tc.calls}}, Dir: t.TempDir(), UserDir: t.TempDir(), Store: agentsession.NewMemoryStore(),
				Policy:     &policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: tc.user}, Project: policy.Rules{Allow: tc.project}},
				Extensions: []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub, Remotes: remotes, CardTimeout: patience})},
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { s.Close() })
			carded := up.requests()
			var reasons []string
			end, err := driven(t, t.Context(), s, agent.Rules{Permit: func(c *openresponses.FunctionCall, reason string) agent.PermitAnswer {
				t.Logf("asked about %s %s: %s", c.Name, c.Arguments, reason)
				reasons = append(reasons, c.Name+": "+reason)
				return agent.PermitAnswer{}
			}}, openresponses.UserText("go"))
			if err != nil {
				t.Fatal(err)
			}
			if len(reasons) != tc.asked {
				t.Fatalf("asked %q, want %d questions", reasons, tc.asked)
			}
			if tc.asked > 0 {
				if !strings.HasPrefix(reasons[0], daxa2a.AgentSendTool+": ") || !strings.Contains(reasons[0], tc.reason) {
					t.Errorf("asked %q, want %s asked about with %q", reasons[0], daxa2a.AgentSendTool, tc.reason)
				}
				if up.requests() != carded {
					t.Errorf("a message was sent before the answer (%d requests at start, %d since the cards)", before, up.requests()-carded)
				}
				return
			}
			got := outputs(end)
			if len(got) == 0 || !strings.Contains(got[len(got)-1], tc.output) {
				t.Errorf("outputs %q, want %q in the last", got, tc.output)
			}
		})
	}
}
