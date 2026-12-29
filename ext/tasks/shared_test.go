package tasks

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn/session"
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

// The reader's own tasks and the list's that are not among them come each once,
// the longest waited for first, one of no known start last; another agent's says
// whose it is, its name quoted where not plain, and cancelling or reading its end
// promises no late result.
func TestOtherAgentsTasksFollowTheReadersOwn(t *testing.T) {
	own := cancellable{"own-task", make(chan struct{})}
	peers := cancellable{"peer-task", make(chan struct{})}
	odd := cancellable{"odd-task", make(chan struct{})}
	env := &sharedEnv{shared: []extension.SharedTask{
		{Call: "c1", Tool: "background", Task: own},
		{Call: "c1", Tool: "background", Agent: "bee", Task: peers, Args: json.RawMessage(`{"command": "make"}`), Started: time.Now().Add(-90 * time.Second)},
		{Call: "c3", Tool: "background", Agent: "a b\nc", Task: odd},
	}}
	r := &registry{env: env}
	handBack(r, "c1", "background", own)

	got := strings.Split(run(t, r, taskguide.ListTool, listArgs{}), "\n")
	want := []string{
		"3 running",
		`  eer-task    1m  background "{\"command\":\"make\"}"  (started by the agent bee)`,
		`  own-task    0s  background "{\"n\":1}"`,
		`  odd-task  background  (started by the agent "a b\nc")`,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("tasks = %q, want %q", got, want)
	}
	// A call ID two agents share is the reader's own.
	if got := run(t, r, taskguide.CancelTool, cancelArgs{ID: "c1"}); !strings.HasPrefix(got, "own-task  background ") || !strings.HasSuffix(got, "[cancelled; its end comes to you as the call's late result]") {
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

// Two conversations of one made agent share its registry. A task's end is told
// to the one whose call started it, so the other is not promised it. A reader
// whose session is not known is not taken for another.
func TestATaskOfAnotherConversationPromisesItNoEnd(t *testing.T) {
	r := &registry{}
	tasks := map[string]cancellable{}
	for _, id := range []string{"cancelled-here", "cancelled-there", "cancelled-unknown"} {
		tasks[id] = cancellable{id, make(chan struct{})}
		r.add(session.ContextWithSessionID(t.Context(), "here"), "c1", "background", nil, tasks[id])
	}
	for id, in := range map[string]string{"cancelled-here": "here", "cancelled-there": "there", "cancelled-unknown": ""} {
		ctx := session.ContextWithSessionID(t.Context(), in)
		got, err := r.cancelTool(ctx, cancelArgs{ID: id})
		if err != nil {
			t.Fatal(err)
		}
		if comes := strings.Contains(got, "comes to you"); comes != (in != "there") {
			t.Errorf("cancelled from %s: %q", in, got)
		}
		read, err := r.outputTool(ctx, outputArgs{ID: id})
		if err != nil {
			t.Fatal(err)
		}
		if comes := strings.HasSuffix(read, endedNote); comes != (in != "there") {
			t.Errorf("read from %s: %q", in, read)
		}
	}
}

// The ended tasks of all callers together are bounded, the oldest dropped
// first; a running one stays.
func TestEndedTasksAreBoundedOverAllCallers(t *testing.T) {
	env := &sharedEnv{who: "first"}
	r := &registry{env: env}
	r.add(context.Background(), "call_run", "t", nil, opaque2("running"))
	for c := range keepEndedAll/keepEnded + 1 {
		env.who = fmt.Sprintf("caller-%02d", c)
		for i := range keepEnded {
			r.add(context.Background(), "call", "t", nil, ended(fmt.Sprintf("%02d-%02d", c, i)))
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
	if got := run(t, r, taskguide.ListTool, listArgs{}); !strings.HasPrefix(got, "1 running\n  -persons ") {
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
	if got := run(t, r, taskguide.ListTool, listArgs{}); !strings.HasPrefix(got, "1 running\n  one  background") {
		t.Fatalf("tasks = %q", got)
	}
	close(first.done)
	env.shared[0].Task = second
	if got := run(t, r, taskguide.ListTool, listArgs{}); !strings.HasPrefix(got, "1 running\n  one  background") {
		t.Errorf("tasks = %q, want the new handle's state", got)
	}
}
