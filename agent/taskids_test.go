package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	tasktools "github.com/ChristopherDavenport/agentturn/tools/tasks"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
)

// sameIDs are tasks that all have the ID "same", by what each was asked to do.
type sameIDs struct {
	mu   sync.Mutex
	jobs map[string]jobTask
}

// sameTask is a job under the ID "same".
type sameTask struct{ jobTask }

func (sameTask) ID() string { return "same" }

func (b *sameIDs) tool(name string) agenttool.Tool {
	return agenttool.New(name, "Start.", func(_ context.Context, in jobArgs) (agenttool.Result, error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.jobs[in.ID] = jobTask{id: in.ID, done: make(chan struct{})}
		res := agenttool.Text("queued as task same")
		res.Task = sameTask{b.jobs[in.ID]}
		return res, nil
	})
}

// lateOf are the late results of s, by the tool call each is of.
func lateOf(s *Session) map[string]string {
	calls, late := map[string]string{}, map[string]string{}
	for _, it := range s.State().Transcript {
		switch v := it.(type) {
		case *openresponses.FunctionCall:
			calls[v.CallID] = v.Name + v.Arguments
		case *openresponses.FunctionCallOutput:
			if _, ok := agentsession.LateOf(v); ok {
				late[calls[v.CallID]] += v.Output.Text
			}
		}
	}
	return late
}

// Tasks handed back under one ID, by a tool of the session's or a served
// one, are each a task of the session's: the later has a fresh ID, which the
// model is told, and the late result of each is its own call's.
func TestTasksHandedBackUnderOneID(t *testing.T) {
	t.Parallel()
	for _, tools := range [][]string{{"served", "kit"}, {"kit", "served"}, {"kit", "kit"}, {"served", "served"}} {
		t.Run(strings.Join(tools, " then "), func(t *testing.T) {
			t.Parallel()
			board := &sameIDs{jobs: map[string]jobTask{}}
			var calls [][2]string
			for i, name := range tools {
				calls = append(calls, [2]string{name, fmt.Sprintf(`{"id":"%d"}`, i)})
			}
			o := options(t, &callsInTurn{calls: calls})
			o.Extensions = append(o.Extensions, kitTool("kits", board.tool("kit")),
				extension.Extension{Name: "serveds", Tools: func(extension.ToolEnv) []agenttool.Tool { return []agenttool.Tool{board.tool("served")} }})
			s, err := New(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if _, err := promptOn(t.Context(), s, "start", nil); err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, task := range s.Agent().Tasks() {
				ids = append(ids, task.ID())
			}
			if len(ids) != 2 || ids[0] == ids[1] || !slices.Contains(ids, "same") {
				t.Fatalf("the tasks listed are %q, want two, one under the tool's own ID", ids)
			}
			said := strings.Join(outputs(s), "\n")
			for _, id := range ids {
				if !strings.Contains(said, id) {
					t.Errorf("the model was not told of the task %s:\n%s", id, said)
				}
			}
			for i := range calls {
				// The later first, whose end must not be taken for the other's.
				i = len(calls) - 1 - i
				board.mu.Lock()
				close(board.jobs[fmt.Sprint(i)].done)
				board.mu.Unlock()
				key, want := calls[i][0]+calls[i][1], fmt.Sprintf("job-%d-finished", i)
				waitCond(t, "the late result of "+key, func() bool { return strings.Contains(lateOf(s)[key], want) })
			}
			if n := len(s.Agent().Tasks()); n != 0 {
				t.Errorf("%d tasks are left", n)
			}
		})
	}
}

type answeredTask struct{ jobTask }

func (answeredTask) Answer(context.Context, string, agenttool.Answer) error { return nil }

type printingTask struct{ jobTask }

func (printingTask) Output(context.Context, int64) ([]byte, int64, error) { return nil, 0, nil }

type fullTask struct {
	answeredTask
	printing printingTask
}

func (t fullTask) Output(ctx context.Context, since int64) ([]byte, int64, error) {
	return t.printing.Output(ctx, since)
}
func (fullTask) About() string { return "the work" }
func (fullTask) Names() string { return "its names" }
func (fullTask) Ref() json.RawMessage {
	return json.RawMessage(`{"kind":"k"}`)
}

// A task has its owner's ID unless a running task has it: one that ended
// holds none, one a resumed session took up again does, and a task handed
// back twice is one. A renamed task is all that it was.
func TestATaskKeepsItsIDUnlessARunningTaskHasIt(t *testing.T) {
	t.Parallel()
	running := func() jobTask { return jobTask{id: "same", done: make(chan struct{})} }
	ended := running()
	close(ended.done)
	one, resumed := running(), running()
	for _, tc := range []struct {
		name   string
		had    []agenttool.Task
		more   map[string]agenttool.Task
		task   agenttool.Task
		renews bool
	}{
		{name: "the first", task: running()},
		{name: "after one that ended", had: []agenttool.Task{ended}, task: running()},
		{name: "handed back twice", had: []agenttool.Task{one}, task: one},
		{name: "beside one that runs", had: []agenttool.Task{running()}, task: running(), renews: true},
		{name: "beside one taken up again", more: map[string]agenttool.Task{"c1": resumed}, task: running(), renews: true},
		{name: "one that is answered", had: []agenttool.Task{running()}, task: answeredTask{running()}, renews: true},
		{name: "one that prints", had: []agenttool.Task{running()}, task: printingTask{running()}, renews: true},
		{name: "one that does all", had: []agenttool.Task{running()}, task: fullTask{answeredTask: answeredTask{running()}}, renews: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ids := &taskIDs{more: func() map[string]agenttool.Task { return tc.more }}
			for _, had := range tc.had {
				ids.own(had)
			}
			got := ids.own(tc.task)
			if (got.ID() != "same") != tc.renews {
				t.Errorf("the ID is %q, want a fresh one: %v", got.ID(), tc.renews)
			}
			if st, err := got.State(t.Context()); err != nil || st.ID != got.ID() {
				t.Errorf("the state is of %q, %v; want %q", st.ID, err, got.ID())
			}
			for what, is := range map[string]func(agenttool.Task) bool{
				"answered": func(t agenttool.Task) bool { _, ok := t.(agenttool.TaskAnswerer); return ok },
				"printing": func(t agenttool.Task) bool { _, ok := t.(agenttool.TaskOutput); return ok },
			} {
				if is(got) != is(tc.task) {
					t.Errorf("%s: %v, want %v", what, is(got), is(tc.task))
				}
			}
			if a, b := agenttool.AboutOf(got), agenttool.AboutOf(tc.task); a != b {
				t.Errorf("about %q, want %q", a, b)
			}
			if a, b := agenttool.TaskRefOf(got), agenttool.TaskRefOf(tc.task); string(a) != string(b) {
				t.Errorf("ref %s, want %s", a, b)
			}
			if n, ok := tc.task.(tasktools.Named); ok && got.(tasktools.Named).Names() != n.Names() {
				t.Error("the names its owner knows it by are lost")
			}
		})
	}
}
