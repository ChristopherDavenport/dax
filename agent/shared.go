package agent

// The session keeps one list of the tasks that calls of workspace tools
// handed back, whichever of its agents made the call: the main agent,
// created peers at any depth, A2A callers' agents and their peers. What is
// left running in a workspace belongs to the workspace and not to the agent
// that started it, so an agent that holds the tool that started a task can
// list, read and stop it (extension.Env.SharedTasks, dax-tasks), and the
// end of the agent that started it stops nothing.
//
// Two boundaries hold, and fail closed. An A2A caller's tasks are that
// caller's alone, and the person's are never a caller's. An agent in a
// place of its own (extension.PlaceCell) sees the tasks of its place alone,
// and no other agent sees them.
//
// The list takes the tasks of the tools that run through the session's
// executor, the extensions' sets' and those of a set none claims: a kit
// tool's task (peer_send's) and an MCP server's stay with the agent that
// holds them. It keeps a task's handle and no output, and drops an ended one
// after keepEndedShared more of the same caller's have ended (and past
// keepEndedAllShared over all of them), and all of a caller's when the
// caller's task ends. A session's close stops none of them.
//
// A caller's tasks go with the runs attached to its conversation
// (PeerRecord.Attach). A run that lets go of its agent stops what that agent
// left running itself, as front/a2a stops the tasks the agent holds, and
// everything of the caller's when the caller's task is over. A task handed
// back with no run of the caller's attached, by a peer still winding down, is
// cancelled and not listed.

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/extension"
)

const (
	// keepEndedShared is how many ended tasks of one caller's, or of the
	// person's, the list still holds, and keepEndedAllShared how many over
	// all of them together: the bounds dax-tasks keeps its own to.
	keepEndedShared    = 32
	keepEndedAllShared = 16 * keepEndedShared
)

// callerEndedReason is why a task of an A2A caller's is cancelled when the
// caller's own task ends.
const callerEndedReason = "the A2A caller's task ended"

// callerStopWait is how long a caller's detach, and so the caller's final
// status, waits for the tasks it cancels to take their cancel, as front/a2a
// waits for its agent's.
const callerStopWait = 5 * time.Second

// sharedTask is one task in the list.
type sharedTask struct {
	call, tool string
	args       json.RawMessage
	started    time.Time
	task       agenttool.Task
	// caller is the A2A caller's conversation (callerOf), "" the person's;
	// agent the name of the agent that made the call, "" the
	// conversation's own; and place the key of the place it runs in, "" the
	// session's own.
	caller, agent, place string
}

// sharedList is the session's list.
type sharedList struct {
	// tools are the names of the tools whose tasks are taken, set while the
	// session is built and only read once it runs.
	tools map[string]bool

	mu  sync.Mutex
	all []sharedTask
	// attached counts the runs attached to each caller's conversation.
	attached map[string]int
}

// placeOf is the key of the place the agent on ctx works in, "" for the
// session's own; false when it works in a place of its own that is not
// open, so which one cannot be told.
func placeOf(ctx context.Context) (string, bool) {
	cell := extension.PlaceCellFrom(ctx)
	if cell == nil {
		return "", true
	}
	key := cell.Key()
	return key, key != ""
}

// add keeps t for the agent on ctx, when its tool's tasks are taken.
func (l *sharedList) add(ctx context.Context, t sharedTask) {
	place, ok := placeOf(ctx)
	if !ok || !l.tools[t.tool] {
		return
	}
	t.place = place
	t.caller, _ = callerOf(ctx)
	t.agent = extension.AgentNameFrom(ctx)
	l.mu.Lock()
	defer l.mu.Unlock()
	if t.caller != "" && l.attached[t.caller] == 0 {
		// The caller's conversation has been let go of, so nothing of its
		// work goes on; off the hook, which does not wait on a cancel. It
		// rests on a caller's peer running only under a call of its creator
		// that is still held: a peer woken by an event of its own would
		// have to be counted too.
		go func() { _ = stopForCaller(ctx, t.task) }()
		return
	}
	// A task taken up again, after a resume, is the same one.
	id := t.task.ID()
	if i := slices.IndexFunc(l.all, func(o sharedTask) bool {
		return o.task.ID() == id && o.tool == t.tool && o.caller == t.caller && o.place == t.place
	}); i >= 0 {
		l.all[i].task = t.task
		return
	}
	l.all = append(l.all, t)
	l.trim()
}

// trim drops each caller's oldest ended tasks past keepEndedShared, and
// then anyone's past keepEndedAllShared. The caller holds mu.
func (l *sharedList) trim() {
	ended, total := map[string]int{}, 0
	for _, t := range l.all {
		if taskEnded(t.task) {
			ended[t.caller]++
			total++
		}
	}
	l.all = slices.DeleteFunc(l.all, func(t sharedTask) bool {
		if ended[t.caller] <= keepEndedShared || !taskEnded(t.task) {
			return false
		}
		ended[t.caller]--
		total--
		return true
	})
	l.all = slices.DeleteFunc(l.all, func(t sharedTask) bool {
		if total <= keepEndedAllShared || !taskEnded(t.task) {
			return false
		}
		total--
		return true
	})
}

// visible is the tasks the agent on ctx may see, those of the tools holds
// admits, oldest first.
func (l *sharedList) visible(ctx context.Context, holds func(string) bool) []sharedTask {
	place, ok := placeOf(ctx)
	if !ok || holds == nil {
		return nil
	}
	caller, _ := callerOf(ctx)
	l.mu.Lock()
	l.trim()
	var out []sharedTask
	for _, t := range l.all {
		if t.caller == caller && t.place == place {
			out = append(out, t)
		}
	}
	l.mu.Unlock()
	// holds is the extension's, called with no lock held.
	return slices.DeleteFunc(out, func(t sharedTask) bool { return !holds(t.tool) })
}

// stopForCaller cancels t, a caller's, saying why, and waits at most
// callerStopWait for it to end.
func stopForCaller(ctx context.Context, t agenttool.Task) error {
	ctx, done := context.WithTimeout(context.WithoutCancel(ctx), callerStopWait)
	defer done()
	if err := t.Cancel(agenttool.ContextWithCancelReason(ctx, callerEndedReason)); err != nil {
		return err
	}
	select {
	case <-t.Done():
	case <-ctx.Done():
	}
	return nil
}

// attach counts a run attached to the caller's conversation, until detach.
func (l *sharedList) attach(caller string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.attached == nil {
		l.attached = map[string]int{}
	}
	l.attached[caller]++
}

// detach is a run of the caller's letting go of its agent. It cancels the
// tasks still running that the caller's own agent started, in no other's
// name. With over, the caller's task has ended: it cancels every task of the
// caller's, whichever agent and place, and drops them from the list, but one
// whose cancel failed, which may still run.
func (l *sharedList) detach(ctx context.Context, caller string, over bool) {
	l.mu.Lock()
	if l.attached[caller] > 1 {
		l.attached[caller]--
	} else {
		delete(l.attached, caller)
	}
	var running []agenttool.Task
	drop := map[string]bool{} // by task ID
	for _, t := range l.all {
		if t.caller != caller || !over && t.agent != "" {
			continue
		}
		drop[t.task.ID()] = over
		if !taskEnded(t.task) {
			running = append(running, t.task)
		}
	}
	l.mu.Unlock()
	var wg sync.WaitGroup
	for _, t := range running {
		wg.Go(func() {
			if err := stopForCaller(ctx, t); err != nil {
				l.mu.Lock()
				defer l.mu.Unlock()
				delete(drop, t.ID())
			}
		})
	}
	wg.Wait()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.all = slices.DeleteFunc(l.all, func(t sharedTask) bool { return t.caller == caller && drop[t.task.ID()] })
}

// SharedTasks implements extension.Env (shared.go).
func (e *sessionEnv) SharedTasks(ctx context.Context, holds func(tool string) bool) []extension.SharedTask {
	list := e.s.shared.visible(ctx, holds)
	out := make([]extension.SharedTask, len(list))
	for i, t := range list {
		out[i] = extension.SharedTask{Call: t.call, Tool: t.tool, Agent: t.agent, Started: t.started, Task: t.task}
	}
	return out
}

// callerTaskOver says a run of an A2A caller's agent a, which was made on
// ctx and is over, leaves the caller's task ended or cancelled: one that
// waits on an answer, its calls pending or held, has not ended. A task still
// held for its background work has not let go of its run yet.
func callerTaskOver(ctx context.Context, a *agentturn.Agent) bool {
	if ctx.Err() != nil {
		return true
	}
	st := a.State()
	return len(st.Pending) == 0 && !st.Held
}
