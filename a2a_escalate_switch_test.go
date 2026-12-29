package dax

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	"github.com/a2aproject/a2a-go/a2a"

	"github.com/ChristopherDavenport/dax/policy"
)

// A call that waits on its caller's yes is decided by the rules in force when
// the yes comes: a session switched meanwhile to a mode that refuses it does
// not run it.
func TestAnEscalatedCallIsDecidedAgainAfterASwitch(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{policy.ModePlan, policy.ModeDontAsk} {
		t.Run(mode, func(t *testing.T) {
			s := startA2A(t, &steps{parent: [][2]string{{"bash", `{"command":"touch PEER"}`}}}, policy.Rules{}, true)
			alice := s.client(aliceToken)
			task, err := send(t, alice, say("c1", "make it"))
			if err != nil {
				t.Fatal(err)
			}
			esc, _ := task.Status.Message.Metadata[fronta2a.MetaEscalatedCalls].([]any)
			if len(esc) != 1 {
				t.Fatalf("escalated calls = %v", esc)
			}
			if _, err := s.rig.sess.SetMode(t.Context(), mode); err != nil {
				t.Fatal(err)
			}
			yes := fronta2a.ApprovalPart(fronta2a.Approval{CallID: esc[0].(map[string]any)["call_id"].(string), Approve: true})
			done, err := send(t, alice, a2a.NewMessageForTask(a2a.MessageRoleUser, task, yes))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(s.rig.dir, "PEER")); err == nil {
				t.Error("the call ran after the switch")
			}
			if done.Status.State != a2a.TaskStateCompleted {
				t.Errorf("task %s, want it to go on and complete", done.Status.State)
			}
			got := decisions(s.session("c1"))
			if len(got) != 2 || !strings.HasPrefix(got[0], "hold by policy: ") ||
				!strings.HasPrefix(got[1], "reject by policy: The call waited for an answer and did not run.") || !strings.Contains(got[1], "in "+mode+" mode") {
				t.Errorf("decisions %q, want the hold, then the policy's refusal for %s", got, mode)
			}
		})
	}
}
