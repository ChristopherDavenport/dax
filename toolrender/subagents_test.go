package toolrender

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentconsole/view"
)

// backgroundStart is the output of a task call started with background
// true, as ext/agents writes it: the child tool's own text, then the id
// the extension appends.
const backgroundStart = `agent "task" is working on it in the background as run r1; its answer will follow
Background id task-3: its answer is delivered to you as a message when it ends; do not wait for it. background_agents lists and cancels background sub-agents. It ends with the session.`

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
			Output: "Error: 4 background sub-agents are running, the most there are; wait for one's answer, or cancel one with background_agents"},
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

func TestBackgroundAgentsListsAsATable(t *testing.T) {
	rs := SubAgents()
	list := func(out string) view.Call {
		return view.Call{Name: "background_agents", State: view.CallEnded, Args: `{"action":"list"}`, Output: out}
	}
	if got, want := head(rs["background_agents"], list("")), "list"; got != want {
		t.Errorf("head: %q, want %q", got, want)
	}
	c := list("[task-1] running for 12s: Rename the parser\n[explore-2] finished: Find every caller of Steer")
	want := []string{
		"task-1     running for 12s  Rename the parser",
		"explore-2  finished         Find every caller of Steer",
	}
	if got := drawn(rs["background_agents"].Body(c, false)); !slices.Equal(got, want) {
		t.Errorf("table %q, want %q", got, want)
	}
	if got, want := drawn(rs["background_agents"].Body(list("no background sub-agents"), false)), []string{"no background sub-agents"}; !slices.Equal(got, want) {
		t.Errorf("empty: %q, want %q", got, want)
	}
	// Ten jobs: collapsed shows the first eight and a count, expanded all.
	var many []string
	for i := 1; i <= 10; i++ {
		many = append(many, fmt.Sprintf("[task-%d] finished: job %d", i, i))
	}
	long := list(strings.Join(many, "\n"))
	if got := drawn(rs["background_agents"].Body(long, false)); len(got) != collapsedLines+1 || got[len(got)-1] != "… 2 more lines (ctrl+o)" {
		t.Errorf("collapsed %q", got)
	}
	if got := drawn(rs["background_agents"].Body(long, true)); len(got) != 10 {
		t.Errorf("expanded shows %d rows, want 10", len(got))
	}
	// Output that is not the list is the client's to show.
	if got := drawn(rs["background_agents"].Body(list("something else"), false)); got != nil {
		t.Errorf("unknown output drawn: %q", got)
	}
	running := view.Call{Name: "background_agents", State: view.CallRunning, Args: `{"action":"list"}`}
	if got := drawn(rs["background_agents"].Body(running, false)); got != nil {
		t.Errorf("a running list has a body: %q", got)
	}
}

func TestBackgroundAgentsCancelShowsItsOutcome(t *testing.T) {
	rs := SubAgents()
	cancel := func(id, out string) view.Call {
		return view.Call{Name: "background_agents", State: view.CallEnded, Args: `{"action":"cancel","id":"` + id + `"}`, Output: out}
	}
	c := cancel("task-1", "[task-1] cancelled; it reports nothing further")
	if got, want := head(rs["background_agents"], c), "cancel task-1"; got != want {
		t.Errorf("head: %q, want %q", got, want)
	}
	if got, want := drawn(rs["background_agents"].Body(c, false)), []string{"[task-1] cancelled; it reports nothing further"}; !slices.Equal(got, want) {
		t.Errorf("outcome %q, want %q", got, want)
	}
	failed := cancel("nope", `Error: no background sub-agent "nope"; list them with action list`)
	if got := drawn(rs["background_agents"].Body(failed, false)); len(got) != 1 || !strings.HasPrefix(got[0], `no background sub-agent "nope"`) {
		t.Errorf("failure %q", got)
	}
}
