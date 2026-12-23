package tasks

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/workspace-mcp/tools/taskguide"

	"github.com/ChristopherDavenport/dax/extension"
)

// sharedEnv is a session whose list holds shared, read by a caller's
// agent when who names one.
type sharedEnv struct {
	extension.Env
	shared []extension.SharedTask
	who    string
}

func (e *sharedEnv) SharedTasks(context.Context, func(string) bool) []extension.SharedTask {
	return e.shared
}

func (e *sharedEnv) Caller(context.Context) (string, bool) { return e.who, e.who != "" }

// cancellable runs until cancelled.
type cancellable struct {
	id   string
	done chan struct{}
}

func (c cancellable) ID() string            { return c.id }
func (c cancellable) Done() <-chan struct{} { return c.done }

func (c cancellable) State(context.Context) (agenttool.TaskState, error) {
	select {
	case <-c.done:
		return agenttool.TaskState{ID: c.id, Status: agenttool.TaskCancelled}, nil
	default:
		return agenttool.TaskState{ID: c.id, Status: agenttool.TaskWorking}, nil
	}
}

func (c cancellable) Cancel(context.Context) error { close(c.done); return nil }

// The reader's own tasks come first, then the list's that are not among
// them, each once; another agent's says whose it is, its name quoted where
// not plain, and cancelling or reading its end promises no late result.
func TestOtherAgentsTasksFollowTheReadersOwn(t *testing.T) {
	own := cancellable{"own-task", make(chan struct{})}
	peers := cancellable{"peer-task", make(chan struct{})}
	odd := cancellable{"odd-task", make(chan struct{})}
	env := &sharedEnv{shared: []extension.SharedTask{
		{Call: "c1", Tool: "background", Task: own},
		{Call: "c1", Tool: "background", Agent: "bee", Task: peers},
		{Call: "c3", Tool: "background", Agent: "a b\nc", Task: odd},
	}}
	r := &registry{env: env}
	handBack(r, "c1", "background", own)

	got := strings.Split(run(t, r, taskguide.ListTool, listArgs{}), "\n")
	want := []string{"[own-task] background (call c1) working", "[peer-task] background (call c1) (started by the peer bee) working", `[odd-task] background (call c3) (started by the peer "a b\nc") working`}
	if len(got) != len(want) {
		t.Fatalf("tasks = %q, want %d lines", got, len(want))
	}
	for i, w := range want {
		if !strings.HasPrefix(got[i], w) {
			t.Errorf("line %d = %q, want it to start %q", i, got[i], w)
		}
	}
	// A call ID two agents share is the reader's own.
	if got := run(t, r, taskguide.CancelTool, cancelArgs{ID: "c1"}); !strings.Contains(got, "[own-task]") || !strings.HasSuffix(got, "[cancelled; its end comes to you as the call's late result]") {
		t.Errorf("cancelling one's own = %q", got)
	}
	if got := run(t, r, taskguide.CancelTool, cancelArgs{ID: "peer-task"}); !strings.HasSuffix(got, "\n[cancelled]") {
		t.Errorf("cancelling another's = %q", got)
	}
	if got := run(t, r, taskguide.OutputTool, outputArgs{ID: "peer-task"}); !strings.HasSuffix(got, "\n"+endedOtherNote) {
		t.Errorf("reading another's ended task = %q", got)
	}
	if got := run(t, r, taskguide.OutputTool, outputArgs{ID: "own-task"}); !strings.HasSuffix(got, "\n"+endedNote) {
		t.Errorf("reading one's own ended task = %q", got)
	}
}

// The ended tasks of all callers together are bounded, the oldest dropped
// first; a running one stays.
func TestEndedTasksAreBoundedOverAllCallers(t *testing.T) {
	r := &registry{}
	r.add("first", "call_run", "t", opaque2("running"))
	for c := range keepEndedAll/keepEnded + 1 {
		for i := range keepEnded {
			r.add(fmt.Sprintf("caller-%02d", c), "call", "t", ended(fmt.Sprintf("%02d-%02d", c, i)))
		}
	}
	if len(r.all) != keepEndedAll+1 {
		t.Fatalf("kept %d, want %d", len(r.all), keepEndedAll+1)
	}
	for id, kept := range map[string]bool{"running": true, "00-31": false, "01-00": true} {
		if _, ok := r.byID[id]; ok != kept {
			t.Errorf("%s kept = %v, want %v", id, ok, kept)
		}
	}
}

// One registry feeds the session's agent and the A2A callers', who see
// their own calls' tasks alone.
func TestARegistryKeepsCallersApart(t *testing.T) {
	env := &sharedEnv{}
	r := &registry{env: env}
	handBack(r, "c1", "remote", opaque2("the-persons"))
	env.who = "alice"
	if got := run(t, r, taskguide.ListTool, listArgs{}); got != "no tasks" {
		t.Errorf("a caller reads %q, want none of the person's", got)
	}
	handBack(r, "c2", "remote", opaque2("alices"))
	env.who = ""
	if got := run(t, r, taskguide.ListTool, listArgs{}); strings.Contains(got, "alices") || !strings.Contains(got, "the-persons") {
		t.Errorf("the person reads %q, want the person's alone", got)
	}
	if got := run(t, r, taskguide.CancelTool, cancelArgs{ID: "alices"}); !strings.HasPrefix(got, "ERR no task") {
		t.Errorf("cancelling a caller's = %q, want no such task", got)
	}
}

// A task the session gives another handle for, after a resume, is read
// through that one.
func TestAnotherHandleOfATaskIsReadFromThen(t *testing.T) {
	first, second := cancellable{"one", make(chan struct{})}, cancellable{"one", make(chan struct{})}
	env := &sharedEnv{shared: []extension.SharedTask{{Call: "c1", Tool: "background", Agent: "bee", Task: first}}}
	r := &registry{env: env}
	if got := run(t, r, taskguide.ListTool, listArgs{}); !strings.Contains(got, " working") {
		t.Fatalf("tasks = %q", got)
	}
	close(first.done)
	env.shared[0].Task = second
	if got := run(t, r, taskguide.ListTool, listArgs{}); !strings.Contains(got, " working") {
		t.Errorf("tasks = %q, want the new handle's state", got)
	}
}

// Cancelling another agent's task says who did it, which a task that keeps
// its reason tells its own agent; one's own is the model's.
func TestCancellingAnothersTaskSaysWhoDid(t *testing.T) {
	for _, tc := range []struct {
		name, reader, caller, starter, want string
	}{
		{"a peer", "bee", "", "", "by the peer bee"},
		{"the main agent", "", "", "bee", "by the main agent"},
		{"a caller's agent", "", "alice", "bee", "by another agent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := startStep(t, &agenttool.LocalTasks{})
			env := &sharedEnv{who: tc.caller, shared: []extension.SharedTask{{Call: "c1", Tool: "background", Agent: tc.starter, Task: s.task}}}
			tools := (&registry{env: env}).tools()
			ctx := extension.WithAgentName(context.Background(), tc.reader)
			if _, err := tools[2].Execute(ctx, agenttool.Call{ID: "c", Args: []byte(`{"id":"` + s.task.ID() + `"}`)}); err != nil {
				t.Fatal(err)
			}
			<-s.task.Done()
			if st, err := s.task.State(context.Background()); err != nil || !strings.Contains(st.Message, tc.want) {
				t.Errorf("the task says %q (%v), want %q in it", st.Message, err, tc.want)
			}
		})
	}
}
