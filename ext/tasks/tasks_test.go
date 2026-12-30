package tasks

import (
	"context"
	"fmt"
	"testing"

	"encoding/json"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/agentturn/tools/tasks"
)

// run calls r's tool name with args and returns its output, or "ERR "
// and its error.
func run(t *testing.T, r *registry, name string, args any) string {
	t.Helper()
	return runOn(t.Context(), t, r, name, args)
}

func runOn(ctx context.Context, t *testing.T, r *registry, name string, args any) string {
	t.Helper()
	for _, tl := range tasks.Tools(r.view) {
		if tl.Name() != name {
			continue
		}
		if args == nil {
			args = struct{}{}
		}
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		res, err := tl.Execute(ctx, agenttool.Call{ID: "c", Args: raw})
		if err != nil {
			return "ERR " + err.Error()
		}
		return res.Output.Text
	}
	t.Fatalf("no tool %s", name)
	return ""
}

// handBack hands t to r as the call callID of tool did, through the
// after-tool hook.
func handBack(r *registry, callID, tool string, t agenttool.Task) {
	_, _ = r.after(context.Background(), agentturn.ToolResultInfo{
		Call:   &openresponses.FunctionCall{CallID: callID, Name: tool, Arguments: `{"n": 1}`},
		Result: agenttool.Result{Task: t},
	})
}

// opaque2 is a running task with the given id.
type opaque2 string

func (o opaque2) ID() string { return string(o) }
func (o opaque2) State(context.Context) (agenttool.TaskState, error) {
	return agenttool.TaskState{ID: string(o), Status: agenttool.TaskWorking}, nil
}
func (o opaque2) Done() <-chan struct{}        { return nil }
func (o opaque2) Cancel(context.Context) error { return nil }

// ended is a task that has ended.
type ended string

var closed = func() chan struct{} { c := make(chan struct{}); close(c); return c }()

func (e ended) ID() string { return string(e) }
func (e ended) State(context.Context) (agenttool.TaskState, error) {
	return agenttool.TaskState{ID: string(e), Status: agenttool.TaskCompleted}, nil
}
func (e ended) Done() <-chan struct{}        { return closed }
func (e ended) Cancel(context.Context) error { return nil }

// TestEndedTasksAreTrimmed checks the registry keeps every running task
// and only the last keepEnded ended ones, and the hook keeps only what a
// call handed back.
func TestEndedTasksAreTrimmed(t *testing.T) {
	r := &registry{}
	handBack(r, "call_run", "t", opaque2("running"))
	for i := range keepEnded + 5 {
		handBack(r, fmt.Sprintf("call_%d", i), "t", ended(fmt.Sprintf("ended-%02d", i)))
	}
	handBack(r, "call_run", "t", opaque2("running")) // the same task again is kept once
	_, _ = r.after(context.Background(), agentturn.ToolResultInfo{Result: agenttool.Text("no task")})
	_, _ = r.after(context.Background(), agentturn.ToolResultInfo{Result: agenttool.Result{Task: opaque2("failed")}, Err: fmt.Errorf("boom")})
	if len(r.all) != keepEnded+1 {
		t.Fatalf("kept %d, want %d", len(r.all), keepEnded+1)
	}
	for _, c := range []struct {
		id   string
		kept bool
	}{{"running", true}, {"ended-04", false}, {"ended-05", true}, {"failed", false}} {
		if _, ok := r.byID[taskKey{id: c.id}]; ok != c.kept {
			t.Errorf("%s kept = %v, want %v", c.id, ok, c.kept)
		}
	}
}

// An owner may use an ID again once its task has ended: the ID is then the
// new task's in the list, which shows it once.
func TestAnIDUsedAgainIsTheNewTasks(t *testing.T) {
	r := &registry{}
	first := cancellable{"same", make(chan struct{})}
	handBack(r, "c1", "job", first)
	second := opaque2("same")
	handBack(r, "c2", "job", second)
	if all := r.view(t.Context()); len(all) != 1 || all[0].CallID != "c1" {
		t.Fatalf("same is %+v while the first runs, want the first", all)
	}
	close(first.done)
	handBack(r, "c2", "job", second)
	if all := r.view(t.Context()); len(all) != 1 || all[0].CallID != "c2" {
		t.Errorf("same is %+v, want the second alone", all)
	}
}
