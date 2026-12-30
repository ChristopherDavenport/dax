package agent

// The ID of a task is its owner's, and the session knows a task by it:
// agentturn's running tasks, the session's list (shared.go), the task tools
// (dax-tasks) and the model all do. Two owners, or one that counts from 1
// in each call, may give two tasks one ID, and the second would take the
// first's place. So a task that a call hands back under the ID of one that
// still runs gets a fresh ID, before anything of the session's sees it.

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"maps"
	"sync"

	"github.com/ChristopherDavenport/agenttool"
	tasktools "github.com/ChristopherDavenport/agentturn/tools/tasks"
)

// taskIDs are the session's running tasks by the ID each has, over every
// agent of the session's.
type taskIDs struct {
	// more are the running tasks no call of this process handed back: the
	// ones a resumed session took up again.
	more func() map[string]agenttool.Task

	mu      sync.Mutex
	running map[string]agenttool.Task
}

// wrap is t with each task it hands back under an ID of its own (own). A
// nil t is nil.
func (ids *taskIDs) wrap(t agenttool.Tool) agenttool.Tool {
	if t == nil {
		return nil
	}
	return agenttool.Wrap(t, func(ctx context.Context, c agenttool.Call) (agenttool.Result, error) {
		res, err := t.Execute(ctx, c)
		if res.Task != nil {
			res.Task = ids.own(res.Task)
		}
		return res, err
	})
}

// own is t, under a fresh ID when another running task has t's. A resumed
// session cannot find a task by a fresh ID, which its owner does not know:
// it is told as lost.
func (ids *taskIDs) own(t agenttool.Task) agenttool.Task {
	ids.mu.Lock()
	defer ids.mu.Unlock()
	maps.DeleteFunc(ids.running, func(_ string, o agenttool.Task) bool { return taskEnded(o) })
	if ids.running == nil {
		ids.running = map[string]agenttool.Task{}
	}
	id := t.ID()
	// One task has one Done channel, whatever wraps it.
	o, taken := ids.running[id]
	taken = taken && o.Done() != t.Done()
	if ids.more != nil {
		for _, o := range ids.more() {
			taken = taken || o.ID() == id && o.Done() != t.Done()
		}
	}
	if taken {
		t = renamed(t, rand.Text())
	}
	ids.running[t.ID()] = t
	return t
}

// renamedTask is a task under another ID.
type renamedTask struct {
	agenttool.Task
	id string
}

func (t renamedTask) ID() string { return t.id }

func (t renamedTask) State(ctx context.Context) (agenttool.TaskState, error) {
	st, err := t.Task.State(ctx)
	st.ID = t.id
	return st, err
}

// About implements agenttool.TaskAbout.
func (t renamedTask) About() string { return agenttool.AboutOf(t.Task) }

// Ref implements agenttool.TaskRef: by it a resumed session ends what the task
// left running, whatever the ID.
func (t renamedTask) Ref() json.RawMessage { return agenttool.TaskRefOf(t.Task) }

// Names implements tasktools.Named.
func (t renamedTask) Names() string {
	if n, ok := t.Task.(tasktools.Named); ok {
		return n.Names()
	}
	return ""
}

// renamed is t under id, taking answers and showing output when t does,
// since what a harness does with a task goes by what it implements. Who
// answers it polls it for its questions (agenttool.TaskNotifier).
func renamed(t agenttool.Task, id string) agenttool.Task {
	r := renamedTask{Task: t, id: id}
	ans, answers := t.(agenttool.TaskAnswerer)
	out, shows := t.(agenttool.TaskOutput)
	switch {
	case answers && shows:
		return struct {
			renamedTask
			agenttool.TaskAnswerer
			agenttool.TaskOutput
		}{r, ans, out}
	case answers:
		return struct {
			renamedTask
			agenttool.TaskAnswerer
		}{r, ans}
	case shows:
		return struct {
			renamedTask
			agenttool.TaskOutput
		}{r, out}
	}
	return r
}
