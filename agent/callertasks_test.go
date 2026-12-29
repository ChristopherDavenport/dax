package agent

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	tasktools "github.com/ChristopherDavenport/agentturn/tools/tasks"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"

	dtasks "github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/extension"
)

// dax-tasks' tools are the session's and its A2A callers' alike: given the
// id of one of the person's tasks, a caller's task_output and task_cancel
// find no such task, and the person's do the same with a caller's. They
// reached each other's until the registry kept the callers apart.
func TestACallerAndThePersonCannotReachEachOthersTasks(t *testing.T) {
	t.Parallel()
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

// A resumed session's tasks lists a task it found again, as its own. It
// is found where the tool's server outlives the session, an executor the
// caller keeps: a local session's server ends with the session.
func TestAResumedSessionListsATaskTakenUpAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	board := &jobBoard{jobs: map[string]chan struct{}{}}
	ex := inMemoryExecutor(t, Workspace{}, inMemoryServe(), func(toolset.Env) (toolset.Set, error) {
		return toolset.Set{ID: "test/jobs", Version: "1", Tools: []agenttool.Tool{board.job()}}, nil
	})
	model := &heard{}
	o := offeredOptions(t, model, ex)
	o.Extensions = append(slices.Clone(o.Extensions), extension.Extension{Name: "jobs", Set: extension.ToolSet{ID: "test/jobs", Version: "1"}, SetTools: []string{"job"}}, dtasks.New())
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	model.script(jobCall("found"))
	// The person allows the call, which the executor's policy asks about.
	if _, err := promptOn(ctx, s, "start it", func(*openresponses.FunctionCall, string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	model.script()
	var task string
	for _, tk := range s.Agent().Tasks() {
		task = tk.ID()
	}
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
	if got := outs[len(outs)-1]; task == "" || !strings.HasPrefix(got, "1 running\n  "+tasktools.Short(task, nil)+"  ") || !strings.Contains(got, ` job "{`) || strings.Contains(got, "started by") {
		t.Errorf("tasks = %q, want the task %q taken up again", got, task)
	}
	board.finish("found")
}
