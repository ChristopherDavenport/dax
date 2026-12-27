//go:build oldroute

package a2a_test

// A task a peer left input-required can still run: a cancel of it has
// the peer's conversation settle the calls, on a run of its own. The
// conversation keeps the context of the call that sent to it until then.

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// The person interrupts while a nested peer's question waits: the send
// gives the peer's task up, and the calls it left are settled in the
// peer's own session, a child of the creating peer's.
func TestANestedPeersCallsAreSettledInItsOwnSessionAfterAnInterrupt(t *testing.T) {
	model := loopScripted(map[string][][2]string{
		"main": {{"peer_create", `{"name":"ay","description":"d","instructions":"You are ROLE-A.","tools":["peer_create","peer_send","bash"]}`}, {"peer_send", sendTo("ay", "go")}},
		"A":    {{"peer_create", `{"name":"bee","description":"d","instructions":"You are ROLE-B.","tools":["bash"]}`}, {"peer_send", sendTo("bee", "make x")}},
		"B":    {{"bash", `{"command":"touch x"}`}},
	})
	w := new(daxa2a.Watch)
	store := agentsession.NewMemoryStore()
	o := loopOptions(model, store, t.TempDir(), t.TempDir(), 3, w)
	o.Streamer = heldOpen{model} // the run that sent is still going
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var once sync.Once
	release := make(chan struct{})
	defer close(release)
	end, err := agent.Drive(ctx, sess, agent.Rules{Reply: func(agentturn.Question) agenttool.Answer {
		once.Do(sess.Abort)
		<-release
		return agenttool.Answer{Action: agenttool.ActionCancel}
	}}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonAborted {
		t.Fatalf("the run: %+v, %v", end, err)
	}

	mainID := sess.ID()
	aID := agentsession.SpawnedSessionID(mainID, daxa2a.SpawnIDGen("ay", 0, "main"))
	bID := agentsession.SpawnedSessionID(aID, daxa2a.SpawnIDGen("bee", 0, "main"))
	// The settlement is not awaited by the send.
	settled := func(id string) bool {
		s, err := store.Open(ctx, id)
		if err != nil {
			return false
		}
		for _, e := range s.Path(s.Leaf()) {
			if it, ok := e.(*agentsession.ItemEntry); ok {
				if o, ok := it.Item.(*openresponses.FunctionCallOutput); ok && strings.Contains(o.Output.Text, "canceled the task") {
					return true
				}
			}
		}
		return false
	}
	stray := agentsession.SpawnedSessionID(mainID, daxa2a.SpawnIDGen("bee", 0, "main"))
	for !settled(bID) && !settled(stray) {
		if ctx.Err() != nil {
			t.Fatal("the pending call was not settled")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !settled(bID) {
		t.Errorf("the call was not settled in bee's session")
	}
	if _, err := store.Open(ctx, stray); err == nil {
		t.Errorf("bee has a session under the main one too")
	}
	// Settled, the conversations are at rest.
	for w.Origins() > 0 {
		if ctx.Err() != nil {
			t.Fatalf("%d calls' contexts are kept, want none", w.Origins())
		}
		time.Sleep(10 * time.Millisecond)
	}
}
