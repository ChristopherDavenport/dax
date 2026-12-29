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
	"github.com/ChristopherDavenport/agentturn/tools/tasks"

	"github.com/ChristopherDavenport/dax/extension"
)

// id is the arguments of the tools that take a task's.
type id struct {
	ID string `json:"id"`
}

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

	got := strings.Split(run(t, r, tasks.ListTool, nil), "\n")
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
	if got := run(t, r, tasks.CancelTool, id{"c1"}); !strings.HasPrefix(got, "own-task  background ") || !strings.HasSuffix(got, "[cancelled; its end comes to you as the call's late result]") {
		t.Errorf("cancelling one's own = %q", got)
	}
	if got := run(t, r, tasks.CancelTool, id{"peer-task"}); !strings.HasSuffix(got, "\n[cancelled]") {
		t.Errorf("cancelling another's = %q", got)
	}
	if got := run(t, r, tasks.OutputTool, id{"peer-task"}); !strings.HasSuffix(got, "\n[this task has ended; its output is no longer read here]") {
		t.Errorf("reading another's ended task = %q", got)
	}
	if got := run(t, r, tasks.OutputTool, id{"own-task"}); !strings.HasSuffix(got, "delivered once, by itself]") {
		t.Errorf("reading one's own ended task = %q", got)
	}
}

// Two conversations of one made agent share its registry. A task's end is told
// to the one whose call started it, so the other is not promised it, and is told
// whose it is. A reader whose session is not known is not taken for another.
func TestATaskOfAnotherConversationPromisesItNoEnd(t *testing.T) {
	r := &registry{}
	for _, name := range []string{"cancelled-here", "cancelled-there", "cancelled-unknown"} {
		r.add(session.ContextWithSessionID(t.Context(), "here"), tasks.Task{CallID: name, Tool: "background", Task: cancellable{name, make(chan struct{})}})
	}
	for name, in := range map[string]string{"cancelled-here": "here", "cancelled-there": "there", "cancelled-unknown": ""} {
		ctx := session.ContextWithSessionID(t.Context(), in)
		for _, tool := range []string{tasks.CancelTool, tasks.OutputTool} {
			got := runOn(ctx, t, r, tool, id{name})
			mine := strings.Contains(got, "comes to you") || strings.HasSuffix(got, "delivered once, by itself]")
			if other := strings.Contains(got, "(started by your other conversation)"); mine != (in != "there") || other == mine {
				t.Errorf("%s from %q: %q", tool, in, got)
			}
		}
	}
}

// The ended tasks of all callers together are bounded, the oldest dropped
// first; a running one stays.
func TestEndedTasksAreBoundedOverAllCallers(t *testing.T) {
	env := &sharedEnv{who: "first"}
	r := &registry{env: env}
	r.add(t.Context(), tasks.Task{Task: opaque2("running")})
	for c := range keepEndedAll/keepEnded + 1 {
		env.who = fmt.Sprintf("caller-%02d", c)
		for i := range keepEnded {
			r.add(t.Context(), tasks.Task{Task: ended(fmt.Sprintf("%02d-%02d", c, i))})
		}
	}
	if len(r.all) != keepEndedAll+1 {
		t.Fatalf("kept %d, want %d", len(r.all), keepEndedAll+1)
	}
	for key, kept := range map[taskKey]bool{{"first", "running"}: true, {"caller-00", "00-31"}: false, {"caller-01", "01-00"}: true} {
		if _, ok := r.byID[key]; ok != kept {
			t.Errorf("%s kept = %v, want %v", key.id, ok, kept)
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
	if got := run(t, r, tasks.ListTool, nil); got != "no tasks" {
		t.Errorf("a caller reads %q, want none of the person's", got)
	}
	handBack(r, "c2", "remote", opaque2("alices"))
	env.who = ""
	if got := run(t, r, tasks.ListTool, nil); !strings.HasPrefix(got, "1 running\n  -persons ") {
		t.Errorf("the person reads %q, want the person's alone", got)
	}
	if got := run(t, r, tasks.CancelTool, id{"alices"}); !strings.HasPrefix(got, "ERR no task") {
		t.Errorf("cancelling a caller's = %q, want no such task", got)
	}
}

// A task the session gives another handle for, after a resume, is read
// through that one.
func TestAnotherHandleOfATaskIsReadFromThen(t *testing.T) {
	first, second := cancellable{"one", make(chan struct{})}, cancellable{"one", make(chan struct{})}
	env := &sharedEnv{shared: []extension.SharedTask{{Call: "c1", Tool: "background", Agent: "bee", Task: first}}}
	r := &registry{env: env}
	if got := run(t, r, tasks.ListTool, nil); !strings.HasPrefix(got, "1 running\n  one  background") {
		t.Fatalf("tasks = %q", got)
	}
	close(first.done)
	env.shared[0].Task = second
	if got := run(t, r, tasks.ListTool, nil); !strings.HasPrefix(got, "1 running\n  one  background") {
		t.Errorf("tasks = %q, want the new handle's state", got)
	}
}

// printed is a running task that has printed text.
type printed struct {
	cancellable
	text string
}

func (p printed) Output(_ context.Context, since int64) ([]byte, int64, error) {
	return []byte(p.text[min(since, int64(len(p.text))):]), int64(len(p.text)), nil
}

// The session's agent and the A2A callers' hold one set of tools, and two
// callers' calls and tasks can have the same IDs: each is kept, and each caller
// reads its own from the start and on from where it had got to.
func TestCallersReadApartThroughOneToolSet(t *testing.T) {
	env := &sharedEnv{}
	r := &registry{env: env}
	tools := tasks.Tools(r.view)
	for who, text := range map[string]string{"alice": "said for alice", "bob": "said for bob, which is longer"} {
		env.who = who
		handBack(r, "c1", "background", printed{cancellable{"one", make(chan struct{})}, text})
	}
	for i, read := range []struct{ who, want string }{
		{"alice", "\nsaid for alice"},
		{"bob", "\nsaid for bob, which is longer"},
		{"alice", "\n[no new output]"},
		{"bob", "\n[no new output]"},
	} {
		env.who = read.who
		at := slices.IndexFunc(tools, func(tl agenttool.Tool) bool { return tl.Name() == tasks.OutputTool })
		res, err := tools[at].Execute(t.Context(), agenttool.Call{ID: "c", Args: json.RawMessage(`{"id":"c1"}`)})
		if err != nil || !strings.HasSuffix(res.Output.Text, read.want) {
			t.Errorf("read %d, %s = %q, %v, want it to end %q", i, read.who, res.Output.Text, err, read.want)
		}
	}
}

// wrapped is a task in another's clothes: its ID and its Done channel.
type wrapped struct{ agenttool.Task }

// Another agent's task is listed though its ID is one of the reader's own, and
// the reader's own on the session's list, in whatever wraps it, is listed once.
// The ID the two share names neither; their calls name each.
func TestAnotherAgentsTaskOfAnIDTheReaderHas(t *testing.T) {
	mine := cancellable{"same-task", make(chan struct{})}
	theirs := cancellable{"same-task", make(chan struct{})}
	r := &registry{env: &sharedEnv{shared: []extension.SharedTask{
		{Call: "call_mine", Tool: "background", Task: wrapped{mine}},
		{Call: "call_theirs", Tool: "background", Agent: "bee", Task: theirs},
	}}}
	handBack(r, "call_mine", "background", mine)
	got := run(t, r, tasks.ListTool, nil)
	if !strings.HasPrefix(got, "2 running\n") || strings.Count(got, "(call call_mine)") != 1 || !strings.Contains(got, "(call call_theirs)  (started by the agent bee)") {
		t.Fatalf("tasks = %q, want one of each, told apart by their calls", got)
	}
	for _, tool := range []string{tasks.OutputTool, tasks.CancelTool} {
		if got := run(t, r, tool, id{"same-task"}); !strings.HasPrefix(got, `ERR "same-task" fits 2 tasks`) || !strings.HasSuffix(got, "give the id of its call") {
			t.Errorf("%s of the ID both have = %q", tool, got)
		}
	}
	if got := run(t, r, tasks.OutputTool, id{"call_theirs"}); !strings.Contains(got, "(started by the agent bee)") {
		t.Errorf("task_output of the other's call = %q", got)
	}
	run(t, r, tasks.CancelTool, id{"call_theirs"})
	select {
	case <-mine.done:
		t.Error("the reader's own was cancelled for the other's")
	case <-theirs.done:
	default:
		t.Error("the other's was not cancelled")
	}
}
