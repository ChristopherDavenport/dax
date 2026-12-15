package toolrender

import (
	"github.com/ChristopherDavenport/workspace-mcp/tools/taskguide"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentconsole/view"
)

// backgroundStart is the output of a task call started with background
// true, as ext/agents writes it through taskguide.Started.
var backgroundStart = taskguide.Started("The task sub-agent", "task-3")

func TestABackgroundStartReadsAsStartedWithItsID(t *testing.T) {
	rs := SubAgents()
	base := `{"input":"Rename Steer to Nudge.\nKeep the tests passing.","background":true}`
	running := view.Call{Name: "task", State: view.CallRunning, Args: base}
	if got, want := head(rs["task"], running), "Rename Steer to Nudge. (background)"; got != want {
		t.Errorf("head: %q, want %q", got, want)
	}
	if got := drawn(rs["task"].Body(running, false)); got != nil {
		t.Errorf("a running background start has a body: %q", got)
	}
	ended := view.Call{Name: "task", State: view.CallEnded, Args: base, Output: backgroundStart}
	for _, expanded := range []bool{false, true} {
		if got, want := drawn(rs["task"].Body(ended, expanded)), []string{"↗ task-3 in background"}; !slices.Equal(got, want) {
			t.Errorf("expanded %v: body %q, want %q", expanded, got, want)
		}
	}
	// The start's receipt is not a report, so it is never drawn as markdown.
	if got, ok := rs["task"].(toolview.Answerer).Answer(ended); ok {
		t.Errorf("a background start answered %q", got)
	}
	noID := view.Call{Name: "explore", State: view.CallEnded, Args: `{"input":"find it","background":true}`, Output: "started"}
	if got, want := drawn(rs["explore"].Body(noID, false)), []string{"started in the background"}; !slices.Equal(got, want) {
		t.Errorf("no id: body %q, want %q", got, want)
	}
}

func TestAFailedSubAgentCallShowsItsError(t *testing.T) {
	rs := SubAgents()
	for _, c := range []view.Call{
		{Name: "task", State: view.CallEnded, Args: `{"input":"x","background":true}`,
			Output: "Error: 4 background sub-agents are running, the most there are; wait for one's answer, or stop one with task_cancel"},
		{Name: "task", State: view.CallEnded, Args: `{"input":"x"}`, Output: "Error: the sub-agent hit its turn limit"},
	} {
		want := strings.TrimPrefix(c.Output, "Error: ")
		if got := drawn(rs["task"].Body(c, false)); len(got) != 1 || got[0] != want {
			t.Errorf("failure body %q, want %q", got, want)
		}
		if _, ok := rs["task"].(toolview.Answerer).Answer(c); ok {
			t.Errorf("a failed call answered: %+v", c)
		}
	}
}
