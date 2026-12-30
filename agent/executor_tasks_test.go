package agent

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/openresponses"

	dtasks "github.com/ChristopherDavenport/dax/ext/tasks"
)

// byOutputs is scripted, but a step's arguments are a function of the
// tool outputs so far: a step can name an id that an earlier output gave.
// Each step is one tool call; after the last, the model answers "done".
type byOutputs struct {
	steps []func(outs []string) [2]string
}

func (m *byOutputs) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	var outs []string
	for _, it := range sentInput(req) {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			outs = append(outs, o.Output.Text)
		}
	}
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	if step := len(outs); step < len(m.steps) {
		call := m.steps[step](outs)
		fc, err := em.FunctionCall("", call[0])
		if err != nil {
			return err
		}
		if err := fc.Arguments(call[1]); err != nil {
			return err
		}
		if err := fc.Close(); err != nil {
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

// servedTaskID is the task id a backgrounded call's output names (as
// tasks.Started gives it), or "" when it names none.
func servedTaskID(out string) string {
	_, rest, ok := strings.Cut(out, " is running as task ")
	id, _, ok2 := strings.Cut(rest, ". ")
	if !ok || !ok2 {
		return ""
	}
	return id
}

// A background task the model starts on a served executor is a task of
// the session like any other: the tasks tool lists it, task_cancel stops
// it through the executor, and its end is on the record. The box is an
// executor served in this process over the connection Remote takes.
func TestAServedBackgroundTaskIsListedAndCancelledThroughTheExecutor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	box := newRemoteBox(t)
	ex, _ := box.dial(t)
	model := &byOutputs{steps: []func([]string) [2]string{
		func([]string) [2]string {
			return [2]string{"background", `{"action":"start","command":"sleep 300"}`}
		},
		func([]string) [2]string { return [2]string{"tasks", `{}`} },
		func(outs []string) [2]string {
			return [2]string{"task_cancel", `{"id":"` + servedTaskID(outs[0]) + `"}`}
		},
	}}
	o := remoteOptions(t, model, ex)
	o.Extensions = append(o.Extensions, dtasks.New())
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// The person allows the calls: the background start asks.
	if _, err := promptOn(ctx, s, "start a task, list it, cancel it", func(*openresponses.FunctionCall, string) bool {
		return true
	}); err != nil {
		t.Fatal(err)
	}

	outs := outputs(s)
	if len(outs) != 3 {
		t.Fatalf("outputs %q, want the start, the list and the cancel", outs)
	}
	id := servedTaskID(outs[0])
	if id == "" {
		t.Fatalf("the start names no task: %q", outs[0])
	}
	// How long it has run is the machine's: a second or more under load.
	if listed := regexp.MustCompile(id[len(id)-8:] + ` +\d+s  "`); !listed.MatchString(outs[1]) {
		t.Errorf("tasks lists %q, want task %s", outs[1], id)
	}
	if !strings.Contains(outs[2], "cancelled") {
		t.Errorf("task_cancel says %q, want the task cancelled", outs[2])
	}
	if _, calls := box.sent(); !containsPrefix(calls, "background ") {
		t.Errorf("the executor ran %v, want the background start", calls)
	}

	// The end is recorded once the task has ended: the start, then the
	// end the cancel gave it.
	waitCond(t, "the task's ended record", func() bool {
		recs, _ := backgroundEntries(t, s)
		return len(recs) > 0 && recs[len(recs)-1].Phase == agenttool.BackgroundEnded
	})
	recs, _ := backgroundEntries(t, s)
	first, last := recs[0], recs[len(recs)-1]
	if first.Phase != agenttool.BackgroundStarted || first.ID != id {
		t.Errorf("first record = %+v, want the started task %s", first, id)
	}
	if last.ID != id || !strings.Contains(last.Reason, "cancelled") {
		t.Errorf("ended record = %+v, want task %s ended as cancelled", last, id)
	}
}

// containsPrefix says some of ss starts with prefix.
func containsPrefix(ss []string, prefix string) bool {
	for _, s := range ss {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}
