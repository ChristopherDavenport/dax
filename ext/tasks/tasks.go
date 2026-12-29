// Package tasks is dax-tasks, the extension that gives the model one set
// of tools for every task its calls start (agenttool RFC 0002, The
// harness's part): tasks lists them, task_output reads one's output
// early, and task_cancel stops one, whichever tool started it: a
// background process, a background sub-agent, an MCP server's tool.
// None waits for one: a model waits by ending its turn, which the
// task's end starts again. The tools are agentturn's (tools/tasks); which
// tasks an agent sees is this extension's.
//
// An agent's tools show the tasks its own calls handed back, and what runs in
// the workspace that another agent started with a tool
// this one holds, from the session's list (extension.Env.SharedTasks): a
// command a peer left running, say. Such a task says whose it is.
//
// A task's end reaches the model by itself, as the late result the
// session delivers; these tools never deliver it. The session, not this
// extension, owns each task: waiting on it, writing its records and
// delivering its end. The extension only learns each task a call hands
// back, from an after-tool hook that sees the call's result while it
// still holds the task, and keeps the handles of the running ones and of
// the last that ended.
//
// It is built only from what package extension offers any extension.
//
// Experimental: it follows agenttool RFC 0002 and changes with it.
package tasks

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"
	"github.com/ChristopherDavenport/agentturn/tools/tasks"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/toolrender"
)

// Name is the extension's name, and so its rules' source:
// extension:dax-tasks.
const Name = "dax-tasks"

const (
	// keepEnded is how many ended tasks the tools still answer for, of
	// each caller's and of the person's.
	keepEnded = 32
	// keepEndedAll is how many they answer for over all of those together,
	// so the callers of a long serve do not add up without end.
	keepEndedAll = 16 * keepEnded
)

// retiredWait is the tool that waited for a task to end, until
// v0.0.69. Waiting is ending the turn (agentturn's tools/tasks).
const retiredWait = "task_wait"

// names are the task tools, in the order they are offered.
var names = []string{tasks.ListTool, tasks.OutputTool, tasks.CancelTool}

// New is dax-tasks. Its rules allow its tools, since they act only on
// tasks the session's own calls started, which the policy already
// decided on. Its tools are the kit's (control): an executor elsewhere
// would see none of the session's tasks.
func New() extension.Extension {
	return extension.Extension{
		Name:   Name,
		Owns:   names,
		Policy: policy.Rules{Allow: names},
		Kit: func(env extension.Env) ([]agentkit.Option, error) {
			// The session's agent, and an A2A caller's, hold every tool
			// the session has.
			r := &registry{env: env, holds: func(tool string) bool { _, ok := env.Tool(tool); return ok }}
			return []agentkit.Option{agentkit.WithTools(tasks.Tools(r.view)...), agentkit.WithAfterToolCall(r.after)}, nil
		},
		// task_wait, which waited for a task until v0.0.69, is still
		// the harness's in the records that hold its calls.
		Origins:   extension.Harness(append(slices.Clone(names), retiredWait)...),
		Renderers: func(string) toolview.Renderers { return toolrender.Tasks() },
	}
}

// ForAgent is the task tools over a registry of their own, and the
// after-tool hook that feeds it, for one more agent of the session's
// that has tasks of its own and is not the session's main agent (a
// created peer of dax-a2a). holds are the names of the tools that agent
// holds. The tools list, read and cancel the tasks that agent's calls
// handed back, which the hook must see: put the tools in the agent's
// configuration and chain the hook into its AfterToolCall. With them are
// the tasks on env's list (extension.Env.SharedTasks) of the tools
// it holds, which other agents started; env reads who the agent is from
// the context of each call of these tools (extension.WithAgentName).
// The shipped rule that allows the three names (New) decides them for
// that agent as for the main one.
func ForAgent(env extension.Env, holds []string) (tools []agenttool.Tool, after func(context.Context, agentturn.ToolResultInfo) (*agentturn.ToolOverride, error)) {
	holds = slices.Clone(holds)
	r := &registry{env: env, holds: func(tool string) bool { return slices.Contains(holds, tool) }}
	return tasks.Tools(r.view), r.after
}

// registry is the tasks one agent's calls handed back.
type registry struct {
	// env is the session, nil for a registry that shows its own tasks
	// alone; holds says which tools the reading agent holds.
	env   extension.Env
	holds func(tool string) bool

	mu   sync.Mutex
	all  []*entry
	byID map[taskKey]*entry
}

// taskKey is a task of one caller's: two callers' tasks may have one ID.
type taskKey struct{ caller, id string }

// entry is a task, and the A2A caller's conversation whose call handed it back
// (extension.Env.Caller), "" the person's: the agents of each see their own alone.
type entry struct {
	tasks.Task
	caller string
	// session is the session of the run whose call it was, which its end is told
	// to: a made agent's conversations share one registry.
	session string
}

// caller is the A2A caller's conversation ctx is, "" for the person's.
func (r *registry) caller(ctx context.Context) string {
	if r.env == nil {
		return ""
	}
	who, ok := r.env.Caller(ctx)
	if !ok {
		return ""
	}
	return who
}

// after is the after-tool hook: it keeps each task a call hands back,
// and never changes the result.
func (r *registry) after(ctx context.Context, info agentturn.ToolResultInfo) (*agentturn.ToolOverride, error) {
	if info.Err != nil || info.Result.Task == nil {
		return nil, nil
	}
	t := tasks.Task{Tool: "?", Started: time.Now(), Task: info.Result.Task}
	if info.Call != nil {
		t.CallID, t.Tool, t.Args = info.Call.CallID, info.Call.Name, json.RawMessage(info.Call.Arguments)
	}
	if info.Tool != nil {
		t.Tool = info.Tool.Name()
	}
	r.add(ctx, t)
	return nil, nil
}

// add keeps t, handed back on ctx.
func (r *registry) add(ctx context.Context, t tasks.Task) {
	caller := r.caller(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byID == nil {
		r.byID = map[taskKey]*entry{}
	}
	key := taskKey{caller, t.Task.ID()}
	if had, ok := r.byID[key]; ok {
		if sameTask(had.Task.Task, t.Task) || !had.ended() {
			return
		}
		// The ID is another task's now, whose owner uses it again.
		r.all = slices.DeleteFunc(r.all, func(e *entry) bool { return e == had })
	}
	e := &entry{t, caller, session.SessionIDFromContext(ctx)}
	r.all = append(r.all, e)
	r.byID[key] = e
	r.trim(caller)
}

// trim drops caller's oldest ended tasks past keepEnded, and then anyone's
// past keepEndedAll. The caller holds mu.
func (r *registry) trim(caller string) {
	r.drop(keepEnded, func(e *entry) bool { return e.caller == caller && e.ended() })
	r.drop(keepEndedAll, (*entry).ended)
}

// drop drops the oldest of the entries of admits past most. The caller
// holds mu.
func (r *registry) drop(most int, of func(*entry) bool) {
	ended := 0
	for _, e := range r.all {
		if of(e) {
			ended++
		}
	}
	for ; ended > most; ended-- {
		i := slices.IndexFunc(r.all, of)
		delete(r.byID, taskKey{r.all[i].caller, r.all[i].Task.Task.ID()})
		r.all = slices.Delete(r.all, i, i+1)
	}
}

func (e *entry) ended() bool {
	select {
	case <-e.Task.Task.Done():
		return true
	default:
		return false
	}
}

// view is the tasks the agent on ctx sees: its own, oldest first, those of its
// other conversations saying so, then those of the session's list that are not
// among them, each once.
func (r *registry) view(ctx context.Context) []tasks.Task {
	caller, here := r.caller(ctx), session.SessionIDFromContext(ctx)
	var out []tasks.Task
	// Two tasks may have one ID, two agents' or two owners'. One task has one Done
	// channel, whatever wraps it, as in the session's task IDs.
	seen := map[<-chan struct{}]bool{}
	r.mu.Lock()
	for _, e := range r.all {
		if e.caller == caller {
			t := e.Task
			// A reader whose session is not known is not taken for another.
			if e.session != "" && here != "" && e.session != here {
				t.By = "your other conversation"
			}
			out = append(out, t)
			seen[e.Task.Task.Done()] = true
		}
	}
	r.mu.Unlock()
	if r.env == nil {
		return out
	}
	// Only the conversation's own agent has no name.
	unnamed := extension.AgentNameFrom(ctx) == ""
	// With no lock held: the session asks holds, which asks the kit.
	for _, s := range r.env.SharedTasks(ctx, r.holds) {
		if done := s.Task.Done(); seen[done] {
			continue
		} else {
			seen[done] = true
		}
		t := tasks.Task{CallID: s.Call, Tool: s.Tool, Args: s.Args, Started: s.Started, Task: s.Task}
		// A task with no agent's name is the conversation's own agent's, one
		// taken up again after a resume say: to that agent it is not another's.
		switch {
		case s.Agent != "":
			t.By = "the agent " + tasks.ID(s.Agent)
		case unnamed:
		case caller == "":
			t.By = "the main agent"
		default:
			t.By = "another agent"
		}
		out = append(out, t)
	}
	return out
}

// sameTask says a and b are one handle. One of a type that cannot be
// compared is never told to be.
func sameTask(a, b agenttool.Task) bool {
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	return va.Comparable() && vb.Comparable() && a == b
}
