package a2a_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// guideLine begins dax-a2a's guide to the peers in the main agent's
// prompt.
const guideLine = "Peers are agents you hold a conversation with"

// A created peer given instructions has them as its own prompt, by
// task's rule: the text, then the line that holds it to its own tools,
// and none of the sub-agent preamble or of the main agent's guides.
// The guide to the peers is the main agent's.
func TestACreatedPeersInstructionsAreItsOwnPrompt(t *testing.T) {
	script := &peerScript{calls: [][2]string{
		{daxa2a.CreateTool, `{"name":"reviewer","description":"reviews","instructions":"You are the ` + peerMarker + ` reviewer."}`},
		{daxa2a.SendTool, `{"peer":"reviewer","input":"one"}`},
	}}
	sess := newSession(t, script, agentsession.NewMemoryStore())
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	end, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	if main := sess.Agent().Config().Instructions; !strings.Contains(main, guideLine) {
		t.Errorf("the main agent's instructions lack the guide to the peers:\n%s", main)
	}
	script.mu.Lock()
	defer script.mu.Unlock()
	if len(script.peerInstr) == 0 {
		t.Fatal("the peer was never asked")
	}
	got := script.peerInstr[0]
	if !strings.HasPrefix(got, "You are the "+peerMarker+" reviewer.") {
		t.Errorf("the peer's instructions do not start with the given text:\n%s", got)
	}
	if !strings.Contains(got, "Use only the tools you were given") {
		t.Errorf("the peer's instructions lack the line that holds it to its tools:\n%s", got)
	}
	for _, not := range []string{"You are a sub-agent of", guideLine} {
		if strings.Contains(got, not) {
			t.Errorf("the peer's instructions carry %q:\n%s", not, got)
		}
	}
}
