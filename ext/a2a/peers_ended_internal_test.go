package a2a

import (
	"context"
	"errors"
	"testing"

	"github.com/ChristopherDavenport/agentturn"
)

// refusing is a task whose agent does not take a cancel.
type refusing struct{ goingTask }

func (refusing) ID() string                   { return "painter/refused/x" }
func (refusing) Cancel(context.Context) error { return errors.New("no") }

// What is said of the work an agent had given on names each agent once, tells what was
// cancelled from what goes on, a cancel its agent refused among that, and is said once.
func TestTellGiven(t *testing.T) {
	t.Parallel()
	h := &hub{}
	on := func(loop, name, id string, kept bool) *mirror {
		m := &mirror{loop: loop, agent: name, task: namedTask{id: id}, kept: kept}
		h.track(m, false)
		return m
	}
	on("a", "scout", "scout/1/x", false)
	on("a", "scout", "scout/2/x", false)
	on("a", "bee", "bee/1/x", false)
	left := on("a", "painter", "painter/1/x", true)
	on("a", "idle", "idle/1/x", false) // over before the agent that gave it
	on("b", "other", "other/1/x", false)
	for _, id := range []string{"scout/1/x", "scout/2/x", "bee/1/x", "painter/1/x", "painter/1/x"} {
		if got, want := h.endsWith(agentturn.KeptTask{Tool: AgentSendTool, TaskID: id}), id != "painter/1/x"; got != want {
			t.Errorf("%s ends with the agent that gave it: %v, want %v", id, got, want)
		}
	}
	if h.endsWith(agentturn.KeptTask{Tool: "background", TaskID: "scout/1/x"}) {
		t.Error("a command ends with the agent that left it running")
	}
	if got, want := h.tellGiven("a"), "The work it had given bee, scout was cancelled with it. The work it had given painter goes on there, and nobody is told of its end."; got != want {
		t.Errorf("said %q, want %q", got, want)
	}
	if got := h.tellGiven("a"); got != "" {
		t.Errorf("said again: %q", got)
	}
	// It is cancelled after all, and then no more is said of it.
	for _, want := range []string{"The work it had given painter was cancelled with it.", ""} {
		h.outlived(left, true)
		if got := h.tellGiven("a"); got != want {
			t.Errorf("said %q, want %q", got, want)
		}
	}
	h.track(&mirror{loop: "c", agent: "painter", task: refusing{}, kept: true}, false)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	h.cancelUnder(ctx, "c")
	if got, want := h.tellGiven("c"), "The work it had given painter goes on there, and nobody is told of its end."; got != want {
		t.Errorf("of a refused cancel: %q, want %q", got, want)
	}
}
