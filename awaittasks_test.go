package dax

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/openresponses/echo"
)

// bareControl is an agent as the Control a front drives.
type bareControl struct {
	agentturn.Control
	ag *agentturn.Agent
}

func (c bareControl) Agent() *agentturn.Agent { return c.ag }

// A one-shot run does not wait forever on input queued with nothing to
// take it: a delivery starts no run, so awaitTasks returns once it has
// stayed queued, leaving it on the record for a resume.
// Serial: it bounds how long awaitTasks takes.
func TestAwaitTasksReturnsOnInputNoRunWillTake(t *testing.T) {
	a := agentturn.New(agentturn.Config{Model: &echo.Adapter{}})
	if err := a.Redeliver(context.Background(), openresponses.UserText("a process exited")); err != nil {
		t.Fatal(err)
	}
	if st := a.State(); st.Steering == 0 || st.Running {
		t.Fatalf("state = %+v, want a queued steer and no run", st)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	if _, err := awaitTasks(ctx, bareControl{a, a}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != nil {
		t.Fatal("awaitTasks waited until the timeout")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("awaitTasks took %v", d)
	}
}

// slowEnd is another owner's task that is over, whose state takes a while to
// read: between the two no task is listed and no run has started.
type slowEnd struct{ done chan struct{} }

func (e slowEnd) ID() string                   { return "slow-1" }
func (e slowEnd) Done() <-chan struct{}        { return e.done }
func (e slowEnd) Cancel(context.Context) error { return nil }
func (e slowEnd) State(context.Context) (agenttool.TaskState, error) {
	time.Sleep(time.Second)
	res := agenttool.Text("the late answer")
	return agenttool.TaskState{ID: e.ID(), Status: agenttool.TaskCompleted, Result: &res}, nil
}

// A task's result still on its way when the task has left the agent's list
// is waited for, with the run it starts.
func TestAwaitTasksWaitsForAResultOnItsWay(t *testing.T) {
	t.Parallel()
	model := &flow{steps: []flowStep{{name: "slow", args: `{}`}}}
	done := make(chan struct{})
	close(done)
	a := agentturn.New(agentturn.Config{Model: model, Tasks: true, Tools: []agenttool.Tool{
		agenttool.New("slow", "d", func(context.Context, agenttool.NoArgs) (agenttool.Result, error) {
			res := agenttool.Text("it runs as a task")
			res.Task = slowEnd{done}
			return res, nil
		}),
	}})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	end, err := a.Prompt(ctx, openresponses.UserText("go"))
	if err != nil {
		t.Fatal(err)
	}
	last, err := awaitTasks(ctx, bareControl{a, a}, end, nil)
	if err != nil {
		t.Fatal(err)
	}
	model.mu.Lock()
	saw := strings.Join(model.texts, "\n")
	model.mu.Unlock()
	if !strings.Contains(saw, "the late answer") || last == end {
		t.Errorf("awaitTasks returned before the late result's run; the model saw %q", saw)
	}
}

// A run a late result started that ends asking is answered once the agent is
// idle: its end is told first, and an answer there at once (piped input) was
// refused with ErrRunning.
// Serial: the run stays going 200 ms after its end is told, within which
// awaitTasks has to look.
func TestAwaitTasksAsksOnceTheRunIsOver(t *testing.T) {
	model := &flow{steps: []flowStep{{name: "slow", args: `{}`}, {name: "ask", args: `{}`, after: "the late answer"}}}
	done := make(chan struct{})
	close(done)
	ran := func(context.Context, agenttool.NoArgs) (agenttool.Result, error) { return agenttool.Text("ran"), nil }
	var a *agentturn.Agent
	a = agentturn.New(agentturn.Config{Model: model, Tasks: true,
		Tools: []agenttool.Tool{agenttool.New("ask", "d", ran),
			agenttool.New("slow", "d", func(context.Context, agenttool.NoArgs) (agenttool.Result, error) {
				res := agenttool.Text("it runs as a task")
				res.Task = slowEnd{done}
				return res, nil
			})},
		BeforeToolCall: func(_ context.Context, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
			if info.Call.Name != "ask" {
				return nil, nil
			}
			// Told of the end after awaitTasks, it keeps the run going.
			a.Subscribe(func(_ context.Context, ev agentturn.Event) error {
				if _, ok := ev.(*agentturn.RunEnd); ok {
					time.Sleep(200 * time.Millisecond)
				}
				return nil
			})
			return &agentturn.ToolDecision{Action: agentturn.Defer, Reason: "asks"}, nil
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	end, err := a.Prompt(ctx, openresponses.UserText("go"))
	if err != nil {
		t.Fatal(err)
	}
	asked := 0
	if _, err := awaitTasks(ctx, bareControl{a, a}, end, func(context.Context, *agentturn.RunEnd) (*agentturn.RunEnd, error) {
		asked++
		if a.State().Running {
			t.Error("asked while the run was still going")
		}
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	if asked != 1 {
		t.Errorf("asked %d times, want once", asked)
	}
}
