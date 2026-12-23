package agent

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	dtasks "github.com/ChristopherDavenport/dax/ext/tasks"
)

// dax-tasks' tools are the session's and its A2A callers' alike: given the
// id of one of the person's tasks, a caller's task_output and task_cancel
// find no such task, and the person's do the same with a caller's. They
// reached each other's until the registry kept the callers apart.
func TestACallerAndThePersonCannotReachEachOthersTasks(t *testing.T) {
	ctx := context.Background()
	board := &jobBoard{jobs: map[string]chan struct{}{}}
	model := &heard{}
	o := options(t, model)
	o.Extensions = append(slices.Clone(o.Extensions), board.ext(), dtasks.New())
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	reach := func(id string) [][2]string {
		args := `{"id":` + jsonString(id) + `}`
		return [][2]string{{"task_output", args}, {"task_cancel", args}}
	}
	refused := func(who, id string, outs []string) {
		t.Helper()
		if len(outs) < 2 {
			t.Fatalf("%s has the outputs %q", who, outs)
		}
		for i, out := range outs[len(outs)-2:] {
			if want := "no task " + jsonString(id); !strings.Contains(out, want) {
				t.Errorf("%s's %s of %s = %q, want %q", who, reach(id)[i][0], id, out, want)
			}
		}
	}
	model.script(jobCall("persons-job"))
	if _, err := promptOn(ctx, s, "start it", nil); err != nil {
		t.Fatal(err)
	}

	p, err := s.OpenPeer(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	a := agentturn.New(s.PeerConfig())
	rctx, detach, err := p.Attach(ctx, a, "A2A caller")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		_, _ = a.CloseTasks(wctx)
		// The job takes no cancel: it ends before the detach would wait on it.
		board.finish("callers-job")
		detach()
	}()
	model.script(append([][2]string{jobCall("callers-job")}, reach("persons-job")...)...)
	if _, err := a.Prompt(rctx, openresponses.UserText("start one and reach the person's")); err != nil {
		t.Fatal(err)
	}
	var theirs []string
	for _, it := range a.State().Transcript {
		if out, ok := it.(*openresponses.FunctionCallOutput); ok {
			theirs = append(theirs, out.Output.Text)
		}
	}
	refused("the caller", "persons-job", theirs)

	model.script(reach("callers-job")...)
	if _, err := promptOn(ctx, s, "reach the caller's", nil); err != nil {
		t.Fatal(err)
	}
	refused("the person", "callers-job", outputs(s))
	model.script()
}

// A resumed session's tasks lists a task it found again, as its own.
func TestAResumedSessionListsATaskTakenUpAgain(t *testing.T) {
	ctx := context.Background()
	board := &jobBoard{jobs: map[string]chan struct{}{}}
	model := &heard{}
	o := options(t, model)
	o.Extensions = append(slices.Clone(o.Extensions), board.ext(), dtasks.New())
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	model.script(jobCall("found"))
	if _, err := promptOn(ctx, s, "start it", nil); err != nil {
		t.Fatal(err)
	}
	model.script()
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := Resume(ctx, o, id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	model.script([2]string{"tasks", `{}`})
	if _, err := promptOn(ctx, r, "what runs", nil); err != nil {
		t.Fatal(err)
	}
	model.script()
	outs := outputs(r)
	if got := outs[len(outs)-1]; !strings.HasPrefix(got, "[found] job (call ") || strings.Contains(got, "started by") {
		t.Errorf("tasks = %q, want the task taken up again", got)
	}
	board.finish("found")
}
