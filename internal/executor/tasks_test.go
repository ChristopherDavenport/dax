package executor

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/tool"
)

// startBackground is a background start of command over r, under a
// harness that takes tasks, so the call comes back as the task it became
// (agenttool RFC 0002). A call that ran in the call instead fails the test.
func startBackground(t *testing.T, r *Remote, command string) agenttool.Task {
	t.Helper()
	ctx := agenttool.ContextWithTasks(context.Background(), &agenttool.LocalTasks{})
	args, err := json.Marshal(map[string]string{"action": "start", "command": command})
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Call(ctx, Call{Tool: "background", Call: agenttool.Call{ID: "b1", Args: args}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Task == nil {
		t.Fatalf("the call ran in the call, not as a task: %q", res.Output.String())
	}
	return res.Task
}

// endOf waits for task to end, at most 30 seconds, and reads its end.
func endOf(t *testing.T, task agenttool.Task) agenttool.TaskState {
	t.Helper()
	select {
	case <-task.Done():
	case <-time.After(30 * time.Second):
		t.Fatal("the task did not end")
	}
	st, err := task.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// A background call that is still running after its settle is served as
// an MCP task: the call answers with the task, which reads as working
// and says what it runs.
func TestABackgroundCallBecomesAnMCPTask(t *testing.T) {
	s := newServer(t)
	r, _ := s.remote(t)
	task := startBackground(t, r, "sleep 30")
	t.Cleanup(func() { task.Cancel(context.Background()) })
	st, err := task.State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if task.ID() == "" || st.ID != task.ID() || st.Status != agenttool.TaskWorking || !strings.Contains(st.Message, "sleep 30") {
		t.Errorf("state = %+v (id %q); want a working task that runs sleep 30", st, task.ID())
	}
}

// A task the session cancels ends cancelled, and a task whose command
// ends delivers its end: the exit status and the output it printed,
// read over tasks/get once it has ended.
func TestABackgroundTaskEndsAsItIsCancelledOrFinishes(t *testing.T) {
	for _, c := range []struct {
		name, command string
		cancel        bool
		want          agenttool.TaskStatus
		in            []string // in a completed task's result
	}{
		{name: "cancelled", command: "sleep 30", cancel: true, want: agenttool.TaskCancelled},
		{name: "finishes", command: "sleep 2; echo finished", want: agenttool.TaskCompleted, in: []string{"exited 0", "finished"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newServer(t)
			r, _ := s.remote(t)
			task := startBackground(t, r, c.command)
			if c.cancel {
				if err := task.Cancel(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			st := endOf(t, task)
			if st.Status != c.want {
				t.Fatalf("status = %s (%q), want %s", st.Status, st.Message, c.want)
			}
			if c.in == nil {
				return
			}
			if st.Result == nil {
				t.Fatalf("a completed task with no result")
			}
			for _, want := range c.in {
				if got := st.Result.Output.String(); !strings.Contains(got, want) {
					t.Errorf("result %q lacks %q", got, want)
				}
			}
		})
	}
}

// A task is found again on the connection that started it, as the
// in-process path finds a task whose session is still running. A session
// on another connection, or a tool the executor lacks, finds it lost
// (agenttool.ErrTaskLost), as the in-process background tool does once
// the session that started its process has ended.
func TestAResumedBackgroundTaskIsFoundOnItsConnection(t *testing.T) {
	for _, c := range []struct {
		name string
		same bool   // the session that started the task resumes it
		tool string // the tool the record names
		want bool   // found: otherwise lost
	}{
		{name: "the same session finds it", same: true, tool: "background", want: true},
		{name: "another connection finds it lost", tool: "background"},
		{name: "a tool the executor lacks finds it lost", same: true, tool: "gone"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			s := newServer(t)
			r, _ := s.remote(t)
			task := startBackground(t, r, "sleep 30")
			t.Cleanup(func() { task.Cancel(ctx) })
			started := agenttool.Background{Phase: agenttool.BackgroundStarted, Kind: agenttool.BackgroundKindTask, ID: task.ID()}
			resumer := r
			if !c.same {
				resumer, _ = s.remote(t)
			}
			got, err := resumer.ResumeTask(ctx, c.tool, started)
			if !c.want {
				if !errors.Is(err, agenttool.ErrTaskLost) {
					t.Errorf("ResumeTask = %v, %v; want ErrTaskLost", got, err)
				}
				return
			}
			if err != nil || got.ID() != task.ID() {
				t.Fatalf("ResumeTask = %v, %v; want task %s", got, err, task.ID())
			}
			if st, err := got.State(ctx); err != nil || st.Status != agenttool.TaskWorking {
				t.Errorf("the found task's state = %+v, %v; want working", st, err)
			}
		})
	}
}

// The in-process background tool loses a task whose record names no
// process to find again, as the served one does across connections.
func TestTheInProcessBackgroundTaskIsLostOnResume(t *testing.T) {
	x, _ := newInProcess(t, coding.New(tool.DefaultMaxRead))
	r, ok := x.(TaskResumer)
	if !ok {
		t.Fatal("the in-process executor is not a TaskResumer")
	}
	started := agenttool.Background{Phase: agenttool.BackgroundStarted, Kind: agenttool.BackgroundKindTask, ID: "t1"}
	if _, err := r.ResumeTask(context.Background(), "background", started); !errors.Is(err, agenttool.ErrTaskLost) {
		t.Errorf("ResumeTask = %v, want ErrTaskLost", err)
	}
}

// Over the wire the background tool's description says its output is not
// available there; in process it does not.
func TestTheBackgroundDescriptionSaysOutputIsNotAvailableOverTheWire(t *testing.T) {
	ctx := context.Background()
	local, _ := newInProcess(t, coding.New(tool.DefaultMaxRead))
	s := newServer(t)
	served, _ := s.remote(t)
	const note = "Over this connection a task's output is not available yet"
	for _, c := range []struct {
		name string
		x    Executor
		want bool
	}{
		{name: "in process", x: local, want: false},
		{name: "served", x: served, want: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			tools, err := c.x.Tools(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, tl := range tools {
				if tl.Name() != "background" {
					continue
				}
				if got := strings.Contains(tl.Definition.Description, note); got != c.want {
					t.Errorf("the description says the output is not available = %v, want %v:\n%s", got, c.want, tl.Definition.Description)
				}
				return
			}
			t.Fatal("no background tool")
		})
	}
}

// Over HTTP a task is started and cancelled the same way, its requests
// naming the task in Mcp-Name.
func TestABackgroundTaskIsCancelledOverHTTP(t *testing.T) {
	s := newServer(t)
	r := dialHTTP(t, s.serveHTTP(t).URL, KeepAlive)
	task := startBackground(t, r, "sleep 30")
	if err := task.Cancel(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st := endOf(t, task); st.Status != agenttool.TaskCancelled {
		t.Errorf("status = %s (%q), want cancelled", st.Status, st.Message)
	}
}
