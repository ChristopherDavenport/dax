package a2a_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/policy"
)

// The user's yes to a made agent's call is held to the mode the session is in
// when it comes.
func TestAMadeAgentsApprovalIsHeldToTheModeOfNow(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		mode string
		ran  bool
	}{{policy.ModeDefault, true}, {policy.ModePlan, false}, {policy.ModeDontAsk, false}} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			model := script(map[string][][2]string{
				"main": {makesWith("reviewer", "R", "bash"), sendAgent("reviewer", "make x")},
				"R":    {{"bash", `{"command":"touch x"}`}},
			})
			s, o, _ := rolesSession(t, turnEnding{Streamer: model})
			asked, _ := asks(t, s)
			if _, err := agent.Drive(t.Context(), s, agent.Rules{}, openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			q := next(t, asked, "question")
			if later, err := s.SetMode(t.Context(), tc.mode); err != nil || later {
				t.Fatalf("later %v, %v", later, err)
			}
			if err := s.Reply(t.Context(), q.ID, agenttool.Answer{Action: agenttool.ActionAccept}); err != nil {
				t.Fatal(err)
			}
			if err := s.Agent().WaitForTasks(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := ran(t, o, "x"); got != tc.ran {
				t.Errorf("the command ran: %v, want %v", got, tc.ran)
			}
		})
	}
}

// In plan mode a call that would ask is refused and nobody is asked, a made agent's as
// the main agent's own, whether the mode was plan when the agent was made or came later.
func TestPlanModeAsksNobodyOfAMadeAgentsCall(t *testing.T) {
	t.Parallel()
	for _, tool := range [][2]string{{"write", `{"path":"x","content":"y"}`}, {"bash", `{"command":"touch x"}`}} {
		for _, who := range []string{"main", "R"} {
			for _, later := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s of %s, later %v", tool[0], who, later), func(t *testing.T) {
					t.Parallel()
					before, calls := [][2]string{makesWith("reviewer", "R", "bash", "write"), sendAgent("reviewer", "hi")}, map[string][][2]string{}
					model := script(map[string][][2]string{"main": before})
					s, o, _ := rolesSession(t, model, allowing(daxa2a.CreateTool, daxa2a.AgentSendTool), func(o *agent.Options) {
						if !later {
							o.Policy.Mode = policy.ModePlan
						}
					})
					answered(t, s, agent.Rules{})
					if _, err := s.SetMode(t.Context(), policy.ModePlan); err != nil {
						t.Fatal(err)
					}
					calls["main"] = [][2]string{sendAgent("reviewer", "make x")}
					calls[who] = [][2]string{tool}
					model.then(calls)
					answered(t, s, agent.Rules{Reply: func(q agentturn.Question) agenttool.Answer {
						t.Errorf("asked %q", q.Elicitation.Message)
						return agenttool.Answer{Action: agenttool.ActionAccept}
					}})
					if read := everRead(model, who); !strings.Contains(read, "plan") && !strings.Contains(read, "denied by") {
						t.Errorf("%s read %q", who, read)
					}
					if ran(t, o, "x") {
						t.Error("the call ran")
					}
				})
			}
		}
	}
}
