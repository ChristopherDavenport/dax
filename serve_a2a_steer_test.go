package dax

import (
	"context"
	"slices"
	"strings"
	"testing"

	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/a2aproject/a2a-go/a2a"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/policy"
)

// heldModel answers a request once let is given a value, with the error when it is
// one, a request without a call's output with a call of bash when calls is set, and says what each request
// held of the user's.
type heldModel struct {
	calls bool
	saw   chan []string
	let   chan error
}

func (m heldModel) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	var said []string
	called := false
	for _, it := range sentInput(req) {
		switch it := it.(type) {
		case *openresponses.Message:
			if it.Role == openresponses.RoleUser {
				said = append(said, it.Text())
			}
		case *openresponses.FunctionCallOutput:
			called = true
		}
	}
	m.saw <- said
	select {
	case err := <-m.let:
		if err != nil {
			return err
		}
	case <-ctx.Done():
		return ctx.Err()
	}
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	if m.calls && !called {
		call, err := em.FunctionCall("", "bash")
		if err != nil {
			return err
		}
		if err := call.Arguments(`{"command":"touch MADE"}`); err != nil {
			return err
		}
		if err := call.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text("done"); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// A message sent into a working task is the agent's to read, once, also when dax
// serve ends before it has: the conversation's next run reads it. One sent into a
// task that its caller then cancels, or that fails, goes with the task, after a
// restart too.
func TestAMessageIntoAWorkingTaskOutlivesServe(t *testing.T) {
	t.Parallel()
	const steer = "also PINEAPPLE"
	for _, tc := range []struct {
		name     string
		escalate bool
		// then is what happens after the message was taken; it returns the served
		// session to go on with and the message to go on with.
		then func(t *testing.T, s *a2aServed, m heldModel, task *a2a.Task) (*a2aServed, *a2a.Message)
		want int // how often the next request holds the message
	}{
		{"serve ends", false, func(t *testing.T, s *a2aServed, _ heldModel, _ *a2a.Task) (*a2aServed, *a2a.Message) {
			s.close()
			return serveA2A(t, s.rig, false, s.dir), say("c1", "again")
		}, 1},
		{"canceled", false, func(t *testing.T, s *a2aServed, _ heldModel, task *a2a.Task) (*a2aServed, *a2a.Message) {
			cancelTask(t, s, task)
			return s, say("c1", "again")
		}, 0},
		{"canceled, then serve ends", false, func(t *testing.T, s *a2aServed, _ heldModel, task *a2a.Task) (*a2aServed, *a2a.Message) {
			cancelTask(t, s, task)
			s.close()
			return serveA2A(t, s.rig, false, s.dir), say("c1", "again")
		}, 0},
		{"the task fails", false, func(t *testing.T, s *a2aServed, m heldModel, task *a2a.Task) (*a2aServed, *a2a.Message) {
			m.let <- openresponses.InvalidRequest("", "no", "")
			if got := settled(t, s, task); got.Status.State != a2a.TaskStateFailed {
				t.Fatalf("the task is %s, want failed", got.Status.State)
			}
			s.close()
			return serveA2A(t, s.rig, false, s.dir), say("c1", "again")
		}, 0},
		{"the task asks", true, func(t *testing.T, s *a2aServed, m heldModel, task *a2a.Task) (*a2aServed, *a2a.Message) {
			return s, approval(t, asks(t, s, m, task))
		}, 1},
		{"the task asks and is canceled", true, func(t *testing.T, s *a2aServed, m heldModel, task *a2a.Task) (*a2aServed, *a2a.Message) {
			cancelTask(t, s, asks(t, s, m, task))
			s.close()
			return serveA2A(t, s.rig, true, s.dir), say("c1", "again")
		}, 0},
		{"the task asks, then serve ends", true, func(t *testing.T, s *a2aServed, m heldModel, task *a2a.Task) (*a2aServed, *a2a.Message) {
			asks(t, s, m, task)
			s.close()
			return serveA2A(t, s.rig, true, s.dir), say("c1", "again")
		}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := heldModel{calls: tc.escalate, saw: make(chan []string, 8), let: make(chan error, 8)}
			rig := startRig(t, &steps{}, policy.Rules{}, func(o *agent.Options) { o.Streamer = m }, nil, false)
			s := serveA2A(t, rig, tc.escalate, t.TempDir())
			task := start(t, s, say("c1", "go"))
			if got := <-m.saw; !slices.Equal(got, []string{"go"}) {
				t.Fatalf("the first request holds %q", got)
			}
			start(t, s, a2a.NewMessageForTask(a2a.MessageRoleUser, task, a2a.TextPart{Text: steer}))
			s, msg := tc.then(t, s, m, task)
			start(t, s, msg)
			got := <-m.saw
			if n := strings.Count(strings.Join(got, "\n"), steer); n != tc.want {
				t.Errorf("the next request holds %q, the message %d times, want %d", got, n, tc.want)
			}
			m.let <- nil
		})
	}
}

// start sends msg as alice and does not wait for the task.
func start(t *testing.T, s *a2aServed, msg *a2a.Message) *a2a.Task {
	t.Helper()
	res, err := s.client(aliceToken).SendMessage(t.Context(), &a2a.MessageSendParams{Message: msg, Config: &a2a.MessageSendConfig{Blocking: new(bool)}})
	if err != nil {
		t.Fatal(err)
	}
	return res.(*a2a.Task)
}

func cancelTask(t *testing.T, s *a2aServed, task *a2a.Task) {
	t.Helper()
	if _, err := s.client(aliceToken).CancelTask(t.Context(), &a2a.TaskIDParams{ID: task.ID}); err != nil {
		t.Fatal(err)
	}
}

// asks lets the model make its call, and is the task once it waits on the caller.
func asks(t *testing.T, s *a2aServed, m heldModel, task *a2a.Task) *a2a.Task {
	t.Helper()
	m.let <- nil
	got := settled(t, s, task)
	if got.Status.State != a2a.TaskStateInputRequired {
		t.Fatalf("the task = %+v; want it waiting on its caller", got)
	}
	return got
}

// settled is the task once its run is over.
func settled(t *testing.T, s *a2aServed, task *a2a.Task) *a2a.Task {
	t.Helper()
	for ev, err := range s.client(aliceToken).ResubscribeToTask(t.Context(), &a2a.TaskIDParams{ID: task.ID}) {
		if err != nil {
			break
		}
		if up, ok := ev.(*a2a.TaskStatusUpdateEvent); ok && up.Final {
			break
		}
	}
	got, err := s.client(aliceToken).GetTask(t.Context(), &a2a.TaskQueryParams{ID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// approval approves the call task waits on.
func approval(t *testing.T, task *a2a.Task) *a2a.Message {
	t.Helper()
	for _, p := range task.Status.Message.Parts {
		if d, ok := p.(a2a.DataPart); ok && d.Data["type"] == "function_call" {
			return a2a.NewMessageForTask(a2a.MessageRoleUser, task, fronta2a.ApprovalPart(fronta2a.Approval{CallID: d.Data["call_id"].(string), Approve: true}))
		}
	}
	t.Fatalf("the task lists no call: %+v", task.Status)
	return nil
}
