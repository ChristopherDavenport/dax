package tasks

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/internal/taskguide"
)

// run calls r's tool name with args and returns its output, or "ERR "
// and its error.
func run(t *testing.T, r *registry, name string, args any) string {
	t.Helper()
	for _, tl := range r.tools() {
		if tl.Name() != name {
			continue
		}
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		res, err := tl.Execute(context.Background(), agenttool.Call{ID: "c", Args: raw})
		if err != nil {
			return "ERR " + err.Error()
		}
		return res.Output.Text
	}
	t.Fatalf("no tool %s", name)
	return ""
}

// step is a task whose work writes what it is sent and tells when it
// wrote it, then runs until cancelled.
type step struct {
	task  agenttool.Task
	write chan string
	wrote chan struct{}
}

func startStep(t *testing.T, owner *agenttool.LocalTasks) *step {
	t.Helper()
	s := &step{write: make(chan string), wrote: make(chan struct{})}
	tk, err := owner.Start(context.Background(), func(ctx context.Context) (agenttool.Result, error) {
		w := agenttool.TaskWriter(ctx)
		for {
			select {
			case text := <-s.write:
				_, _ = io.WriteString(w, text)
				s.wrote <- struct{}{}
			case <-ctx.Done():
				return agenttool.Result{}, ctx.Err()
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tk.Cancel(context.Background()) })
	s.task = tk
	return s
}

func (s *step) print(text string) {
	s.write <- text
	<-s.wrote
}

// handBack hands t to r as the call callID of tool did, through the
// after-tool hook.
func handBack(r *registry, callID, tool string, t agenttool.Task) {
	_, _ = r.after(context.Background(), agentturn.ToolResultInfo{
		Call:   &openresponses.FunctionCall{CallID: callID, Name: tool},
		Result: agenttool.Result{Task: t},
	})
}

// TestTheToolsOverOneTask drives the four tools over one task that
// keeps its output, in order: each step's tool, arguments and what its
// output must hold.
func TestTheToolsOverOneTask(t *testing.T) {
	s := startStep(t, &agenttool.LocalTasks{KeepOutput: 64})
	r := &registry{}
	handBack(r, "call_1", "background", s.task)
	id := s.task.ID()
	steps := []struct {
		name  string
		print string
		tool  string
		args  any
		want  []string
	}{
		{"listed", "", taskguide.ListTool, listArgs{}, []string{"[" + id + "] background (call call_1) working for"}},
		{"read by call id", "line one\n", taskguide.OutputTool, outputArgs{ID: "call_1"}, []string{"working", "\nline one"}},
		{"read again by prefix", "", taskguide.OutputTool, outputArgs{ID: id[:8]}, []string{"[no new output]"}},
		{"only the last kept", strings.Repeat("x", 100), taskguide.OutputTool, outputArgs{ID: id}, []string{"[36 bytes of new output left out; the last 64 follow]\n" + strings.Repeat("x", 64)}},
		{"wait times out", "", taskguide.WaitTool, waitArgs{ID: id, Seconds: 1}, []string{"still running after 1s"}},
		{"wait out of range", "", taskguide.WaitTool, waitArgs{ID: id, Seconds: 121}, []string{"ERR seconds 121: want 1 to 120"}},
		{"cancel", "", taskguide.CancelTool, cancelArgs{ID: id}, []string{"cancelled: by the model", "[cancelled; its end comes to you as a message]"}},
		{"wait after the end", "", taskguide.WaitTool, waitArgs{ID: id, Seconds: 1}, []string{"[ended; its result comes to you as a message]"}},
		{"cancel after the end", "", taskguide.CancelTool, cancelArgs{ID: id}, []string{"[already ended; nothing to cancel]"}},
		{"unknown", "", taskguide.OutputTool, outputArgs{ID: "nope"}, []string{"ERR no task \"nope\"; tasks lists them"}},
	}
	for _, st := range steps {
		if st.print != "" {
			s.print(st.print)
		}
		got := run(t, r, st.tool, st.args)
		for _, w := range st.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %s lacks %q:\n%s", st.name, st.tool, w, got)
			}
		}
	}
}

// opaque is a task whose owner keeps no output: only its message shows.
type opaque struct{ msg string }

func (o opaque) ID() string { return "remote-task-1" }
func (o opaque) State(context.Context) (agenttool.TaskState, error) {
	return agenttool.TaskState{ID: o.ID(), Status: agenttool.TaskWorking, Message: o.msg}, nil
}
func (o opaque) Done() <-chan struct{}        { return nil }
func (o opaque) Cancel(context.Context) error { return nil }

// TestATaskWithoutOutputShowsItsMessage checks task_output on a task
// that keeps no output shows its message on one line, cut.
func TestATaskWithoutOutputShowsItsMessage(t *testing.T) {
	for _, c := range []struct {
		name, msg string
		want      []string
	}{
		{"short", "halfway\n there", []string{": halfway there", "keeps no output"}},
		{"long", strings.Repeat("é", 100), []string{": " + strings.Repeat("é", 60) + "…\n"}},
	} {
		r := &registry{}
		r.add("call_2", "remote_tool", opaque{c.msg})
		got := run(t, r, taskguide.OutputTool, outputArgs{ID: "call_2"})
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: lacks %q:\n%s", c.name, w, got)
			}
		}
	}
}

// TestFind checks the ways a task is named.
func TestFind(t *testing.T) {
	r := &registry{}
	for i, id := range []string{"abcdef-1", "abcdef-2", "zzzzzz-1"} {
		r.add(fmt.Sprintf("call_%d", i), "t", opaque2(id))
	}
	for _, c := range []struct{ name, id, want string }{
		{"whole id", "abcdef-1", "abcdef-1"},
		{"call id", "call_2", "zzzzzz-1"},
		{"unique prefix", "zzzzzz", "zzzzzz-1"},
		{"padded", " zzzzzz-1\n", "zzzzzz-1"},
		{"ambiguous prefix", "abcdef", "ERR is ambiguous"},
		{"prefix too short", "zzzzz", "ERR no task"},
		{"unknown", "nope", "ERR no task"},
	} {
		got := "ERR"
		e, err := r.find(c.id)
		if err != nil {
			got += " " + err.Error()
		} else {
			got = e.id
		}
		if !strings.Contains(got, strings.TrimPrefix(c.want, "ERR ")) || strings.HasPrefix(c.want, "ERR") != strings.HasPrefix(got, "ERR") {
			t.Errorf("%s: find(%q) = %q, want %q", c.name, c.id, got, c.want)
		}
	}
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
		if _, ok := r.byID[c.id]; ok != c.kept {
			t.Errorf("%s kept = %v, want %v", c.id, ok, c.kept)
		}
	}
}

// TestCancelSaysWhenTheTaskHasNotEnded checks task_cancel returns once
// it has waited, saying the end is still to come, for a task that takes
// its cancel but goes on.
func TestCancelSaysWhenTheTaskHasNotEnded(t *testing.T) {
	if testing.Short() {
		t.Skip("waits cancelWait")
	}
	r := &registry{}
	r.add("call_1", "remote_tool", opaque{"slow to stop"})
	start := time.Now()
	got := run(t, r, taskguide.CancelTool, cancelArgs{ID: "call_1"})
	if !strings.Contains(got, "[cancel asked; it has not ended yet") || time.Since(start) < cancelWait {
		t.Errorf("got %s after %v", got, time.Since(start))
	}
}
