package a2a_test

// A task an agent left waiting for an answer can still run: a cancel of it has
// the agent's conversation settle the calls, on a run of its own. The
// conversation keeps the context of the call that sent to it until then.

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// staysOpen is a hook with which the main agent's run, its message to ay sent,
// goes on until it is interrupted (a session of goesOn's).
func staysOpen(ctx context.Context, role, _ string, outs []string) error {
	if n := len(outs); role == "main" && n > 0 && strings.HasPrefix(outs[n-1], `agent "ay"; `) {
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}

// The person interrupts while a nested agent's question waits: the task is given
// up, and the calls it left are settled in the agent's own session, a child of the
// creating agent's.
func TestANestedPeersCallsAreSettledInItsOwnSessionAfterAnInterrupt(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{
		"main": {makesWith("ay", "A", daxa2a.CreateTool, daxa2a.AgentSendTool, "bash"), sendAgent("ay", "go")},
		"A":    {makesWith("bee", "B", "bash"), sendAgent("bee", "make x")},
		"B":    {{"bash", `{"command":"touch x"}`}},
	})
	model.hook = staysOpen
	s, o, w := rolesSession(t, model, goesOn)
	var once sync.Once
	release := make(chan struct{})
	defer close(release)
	end, err := agent.Drive(t.Context(), s, agent.Rules{Reply: func(agentturn.Question) agenttool.Answer {
		once.Do(s.Abort)
		<-release
		return agenttool.Answer{Action: agenttool.ActionCancel}
	}}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonAborted {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	inA := model.of("A").everRead
	atA, atB := contextOf(t, outputs(end)[1]), contextOf(t, inA[len(inA)-1])
	bID := agentsession.SpawnedSessionID(agentsession.SpawnedSessionID(s.ID(), atA), atB)
	// The settlement is not awaited by the interrupt.
	eventually(t, "the pending call to be settled in bee's session", func() bool {
		b, err := o.Store.Open(t.Context(), bID)
		if err != nil {
			return false
		}
		for _, e := range b.Path(b.Leaf()) {
			if it, ok := e.(*agentsession.ItemEntry); ok {
				if out, ok := it.Item.(*openresponses.FunctionCallOutput); ok && strings.Contains(out.Output.Text, "canceled the task") {
					return true
				}
			}
		}
		return false
	})
	if _, err := o.Store.Open(t.Context(), agentsession.SpawnedSessionID(s.ID(), atB)); err == nil {
		t.Error("bee has a session under the main one too")
	}
	// Settled, the conversations are at rest.
	eventually(t, "the calls' contexts to go", func() bool { return w.Origins() == 0 })
}
