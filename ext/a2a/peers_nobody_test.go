package a2a_test

// An agent's call that nobody could approve.

import (
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/agent"
)

// An agent's call that nobody can approve is refused at once, by policy and not in
// the person's name, and the work goes on without it. The conversation stays
// answerable: the next message, sent where a person answers, has the call made again,
// asked and run.
func TestAPeersCallNobodyCouldApproveStaysAnswerable(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{
		"main": {makesWith("reviewer", "R", "bash"), sendAgent("reviewer", "make x")},
		"R":    {{"bash", `{"command":"touch x"}`}},
	})
	s, o, _ := rolesSession(t, model, func(o *agent.Options) { o.OneShot = true })
	out := answered(t, s, agent.Rules{})
	if len(out) != 2 || !strings.Contains(out[1], "R says:") || !strings.Contains(out[1], "nobody can be asked to allow this call, so it was not allowed: go on without it") {
		t.Fatalf("the first message came to %q, want the call refused and the work done", out)
	}
	if ran(t, o, "x") {
		t.Fatal("the command ran with nobody to ask")
	}
	at := contextOf(t, out[1])
	if got := decidedIn(t, s, o.Store, at); !slices.Contains(got, "reject policy") || slices.Contains(got, "reject human") {
		t.Errorf("the agent's decisions are %q, want a refusal by policy", got)
	}

	// The same conversation, a person there to answer.
	model.then(map[string][][2]string{"main": {goOn("reviewer", "try again")}})
	asked := make(chan string, 8)
	out = answered(t, s, agent.Rules{Reply: func(q agentturn.Question) agenttool.Answer {
		asked <- q.Elicitation.Message
		return agenttool.Answer{Action: agenttool.ActionAccept}
	}})
	if len(asked) != 1 {
		t.Errorf("the person was asked %d questions, want 1", len(asked))
	}
	if !ran(t, o, "x") {
		t.Error("the allowed command did not run")
	}
	if len(out) != 1 || !strings.Contains(out[0], "R says:") || contextOf(t, out[0]) != at {
		t.Errorf("the second message came to %q, want the agent's answer in %s", out, at)
	}
}
