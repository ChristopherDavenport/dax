package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/workspace-mcp/tools/taskguide"

	"github.com/ChristopherDavenport/dax/extension"
)

// work is a task as its owner has it.
type work struct {
	id, about string
	st        agenttool.TaskState
}

func (w work) ID() string                                         { return w.id }
func (w work) About() string                                      { return w.about }
func (w work) State(context.Context) (agenttool.TaskState, error) { return w.st, nil }
func (w work) Cancel(context.Context) error                       { return nil }
func (w work) Done() <-chan struct{} {
	if w.st.Status.Terminal() {
		return closed
	}
	return nil
}

func working(id, about, message string) work {
	return work{id, about, agenttool.TaskState{ID: id, Status: agenttool.TaskWorking, Message: message}}
}

func over(id, about string, status agenttool.TaskStatus, message string) work {
	return work{id, about, agenttool.TaskState{ID: id, Status: status, Message: message}}
}

// The whole text of the list, which a model reads.
func TestTheList(t *testing.T) {
	type task struct {
		work
		ago time.Duration
		// got says the model was sent the task's late result.
		got bool
	}
	const agent = "links-worker/01a2b868-7fd1-7b12-9d0c-4f3a2b1c0d9e/O5ZAZ5TV2OR45DBF9QK2M7TX"
	many := []task{
		{work: working("3f9c2d7e1b4a4f6e8a0c5d2e83de1f02", "make check", "running: make check"), ago: 70 * time.Second},
		{work: working(agent, "links-worker: First land b839717 as you planned and move the rest", `said 40s ago: "make check is green"`), ago: 22 * time.Minute},
		{work: working("dax-worker/01a2/4WZNP0AD", "dax-worker: A small view of what runs", "it waits for an approval"), ago: 65 * time.Minute},
	}
	for i := range 45 {
		many = append(many, task{over(fmt.Sprintf("ended-%08d", i), "go test ./...", agenttool.TaskCompleted, "exit 0"), time.Hour, true})
	}
	for _, c := range []struct {
		name  string
		tasks []task
		other []extension.SharedTask
		want  string
	}{
		{"none", nil, nil, "no tasks"},
		{"one", many[:1], nil, "1 running\n" +
			`  83de1f02    1m  "make check"`},
		{"many", many, nil, "3 running\n" +
			`  4WZNP0AD  1h05m  "dax-worker: A small view of what runs"  "it waits for an approval"` + "\n" +
			`  9QK2M7TX   22m  "links-worker: First land b839717 as you planned and move the rest"  "said 40s ago: 'make check is green'"` + "\n" +
			`  83de1f02    1m  "make check"` + "\n" +
			"45 ended; their results have come to you"},
		{"one that ended a moment ago", []task{
			{work: over("aaaaaaaa1", "make check", agenttool.TaskFailed, "it panicked")},
			{work: over("bbbbbbbb1", "make lint", agenttool.TaskCompleted, ""), got: true},
		}, nil, "nothing is running\n" +
			"just ended\n" +
			`  aaaaaaa1  "make check"  failed  "it panicked"` + "\n" +
			"1 ended; its result has come to you"},
		{"ends that clash", []task{
			{work: working("one-12345678", "a", ""), ago: 2 * time.Second},
			{work: working("two-12345678", "b", "")},
			{work: working("three", "c", "working")},
		}, nil, "3 running\n" +
			`  e-12345678    2s  "a"` + "\n" +
			`  o-12345678    0s  "b"` + "\n" +
			`  three    0s  "c"`},
		{"one that does not say what it is", []task{{work: working("deploy-1", "", "50%")}}, nil,
			"1 running\n" + `  deploy-1    0s  mcp__ci__deploy "{\"env\":\"prod\"}"  "50%"`},
		{"another agent's", nil, []extension.SharedTask{
			{Tool: "background", Agent: "bee", Task: working("theirs-1", "sleep 30", ""), Started: time.Now().Add(-time.Minute)},
			{Tool: "background", Agent: "bee", Task: over("theirs-2", "make", agenttool.TaskCompleted, "exit 2")},
		}, "1 running\n" +
			`  theirs-1    1m  "sleep 30"  (started by the agent bee)` + "\n" +
			"just ended\n" +
			`  theirs-2  "make"  completed  "exit 2"  (started by the agent bee)`},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := &registry{env: &sharedEnv{shared: c.other}}
			var sent agentturn.Transcript
			for i, tk := range c.tasks {
				call := fmt.Sprintf("call_%d", i)
				r.add("", call, "mcp__ci__deploy", json.RawMessage(`{"env": "prod"}`), tk.work)
				r.byID[tk.id].started = time.Now().Add(-tk.ago)
				if tk.got {
					out := &openresponses.FunctionCallOutput{CallID: call, Output: openresponses.FunctionCallOutputData{Text: "done"}}
					out.Extra = map[string]any{agentsession.MemberLate: agentsession.Late{Task: tk.id, Status: agentsession.LateCompleted}}
					sent = append(sent, out)
				}
			}
			if got := r.list(agentturn.ContextWithTranscript(context.Background(), sent)); got != c.want {
				t.Errorf("the list is\n%s\nwant\n%s", got, c.want)
			}
		})
	}
}

// What ended is told once where nothing else tells it: a second list has it in
// the count, or, another agent's, not at all.
func TestAnEndIsListedOnce(t *testing.T) {
	r := &registry{env: &sharedEnv{shared: []extension.SharedTask{{Tool: "background", Agent: "bee", Task: over("theirs-1", "make", agenttool.TaskCompleted, "")}}}}
	r.add("", "c1", "background", nil, over("mine-001", "make", agenttool.TaskCompleted, ""))
	first := r.list(context.Background())
	if want := "nothing is running\njust ended\n  mine-001  \"make\"  completed\n  theirs-1  \"make\"  completed  (started by the agent bee)"; first != want {
		t.Errorf("the first list is\n%s\nwant\n%s", first, want)
	}
	if again, want := r.list(context.Background()), "nothing is running\n1 ended; its result has come to you"; again != want {
		t.Errorf("the second list is\n%s\nwant\n%s", again, want)
	}
	for _, id := range []string{"mine-001", "theirs-1"} {
		if _, err := r.find(context.Background(), id); err != nil {
			t.Errorf("%s is still to be read: %v", id, err)
		}
	}
}

// stubborn is a task whose owner takes no cancel.
type stubborn struct{ work }

func (stubborn) Cancel(context.Context) error { return errors.New("not now") }

// A task whose owner refused the cancel goes on, and says so.
func TestARefusedCancelIsListed(t *testing.T) {
	r := &registry{}
	r.add("", "c1", "agent_send", nil, stubborn{working("theirs-1", "scout: look", "")})
	if got := run(t, r, taskguide.CancelTool, cancelArgs{ID: "theirs-1"}); got != "ERR not now" {
		t.Errorf("the cancel says %q", got)
	}
	if got, want := run(t, r, taskguide.ListTool, listArgs{}), "1 running\n  theirs-1    0s  \"scout: look\"  (its owner refused the cancel)"; got != want {
		t.Errorf("the list is\n%s\nwant\n%s", got, want)
	}
}
