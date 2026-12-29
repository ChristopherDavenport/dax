package a2a_test

import (
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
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
