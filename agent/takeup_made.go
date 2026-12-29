package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"
	tasktools "github.com/ChristopherDavenport/agentturn/tools/tasks"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/extension"
)

// The dax that stopped may have left work running for a made agent, or a
// sub-agent, as well as for the main one: each has a session of its own,
// linked from the session that made it, and agentkit's TakeUp reads the
// kit's own session alone (background.go). takeUpChildren does for theirs
// what that does for the main one's tasks, on a resume: each goes to its
// call's tool, which ends a command whose dax has ended. The main agent,
// which answers for its agents, is told once of all that was lost, in a
// delivery that starts no run.
func (s *Session) takeUpChildren(ctx context.Context) {
	root := s.Kit.Session()
	if s.store == nil || root == nil {
		return
	}
	var lost []string
	var trigger agentturn.Trigger
	seen := map[string]bool{root.ID(): true}
	// A level at a time, agents' agents after them.
	for level := agentLinks(root, seen); len(level) > 0; {
		var next []agentLink
		for i, r := range s.peekAll(ctx, level) {
			l, child := level[i], r.sess
			if r.err != nil {
				// A link written before its session was made has none.
				if !errors.Is(r.err, agentsession.ErrNoSession) {
					s.opts.log("the session %s of an agent could not be read, so what it left running is not taken up: %v", l.Session, r.err)
				}
				continue
			}
			// A fork holds the links of the session it was forked from,
			// whose agents are that one's.
			if child.Header().ParentSession != l.parent {
				continue
			}
			name, _, _, _ := daxa2a.ParseSpawnID(l.SpawnID)
			for _, w := range s.takeUpChild(ctx, child, name) {
				if trigger.Kind == "" {
					trigger = agentturn.CalleeTrigger(w.call, w.task)
				}
				who := "a sub-agent"
				if name != "" {
					who = "the agent " + tasktools.ID(name)
				}
				lost = append(lost, fmt.Sprintf("- %s: its %s call %s, task %s: %s", who, tasktools.ID(w.tool), tasktools.ID(w.call), tasktools.ID(w.task), w.why))
			}
			next = append(next, agentLinks(child, seen)...)
		}
		level = next
	}
	if len(lost) == 0 {
		return
	}
	err := s.deliver(extension.Delivery{
		Trigger:  trigger,
		Header:   "Work your agents had running in the background did not last through a restart of dax.",
		Payload:  strings.Join(lost, "\n"),
		MaxBytes: deliveryMaxBytes,
	})
	if err != nil {
		s.opts.log("telling the main agent of its agents' lost work: %v\n%s", err, strings.Join(lost, "\n"))
	}
}

// agentLink is a link from the session parent to a session of an agent.
type agentLink struct {
	parent string
	*agentsession.LinkEntry
}

// agentLinks are the links of sess, on any branch, to sessions not seen yet.
func agentLinks(sess *agentsession.Session, seen map[string]bool) []agentLink {
	var out []agentLink
	for _, e := range sess.Entries() {
		l, ok := e.(*agentsession.LinkEntry)
		if ok && l.Rel == agentsession.RelSubsession && l.URL == "" && l.Session != "" && !seen[l.Session] {
			seen[l.Session] = true
			out = append(out, agentLink{sess.ID(), l})
		}
	}
	return out
}

// peeked is a session read, or why it was not.
type peeked struct {
	sess *agentsession.Session
	err  error
}

// peekAll reads the sessions links name, several at once: reading one is all
// processor time, a long one's much of it, and a resume waits.
func (s *Session) peekAll(ctx context.Context, links []agentLink) []peeked {
	out := make([]peeked, len(links))
	slots := make(chan struct{}, min(peeks, runtime.GOMAXPROCS(0)))
	var wg sync.WaitGroup
	for i, l := range links {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			out[i].sess, out[i].err = s.peek(ctx, l.Session)
		})
	}
	wg.Wait()
	return out
}

// peeks is the most sessions read at once, which bounds what is held in memory.
const peeks = 16

// peek is the session id read without being held, where the store can, so a
// session nothing is written to stays free.
func (s *Session) peek(ctx context.Context, id string) (*agentsession.Session, error) {
	if r, ok := s.store.(agentsession.Reader); ok {
		return r.Read(ctx, id)
	}
	return s.store.Open(ctx, id)
}

// lostWork is a task of a child session that ended as lost.
type lostWork struct{ call, tool, task, why string }

// takeUpChild takes up the tasks open in child, the session of the agent
// named name, "" for a sub-agent with none, and returns those lost. A task
// its tool finds again goes on, on the session's list under the agent's
// name. A session with no open task is left alone, and one that is written
// to is let go before the return, for the agent's next message.
func (s *Session) takeUpChild(ctx context.Context, child *agentsession.Session, name string) []lostWork {
	skip := func(err error) []lostWork {
		s.opts.log("the session %s of an agent was not taken up: %v", child.ID(), err)
		return nil
	}
	var read []session.ReadOption
	if rec := s.Kit.Recorder(); rec != nil {
		read = rec.ReadOptions()
	}
	tasks, err := session.OpenTasks(child, read...)
	if err != nil {
		return skip(err)
	}
	if len(tasks) == 0 {
		return nil
	}
	rec, sess, err := session.Resume(ctx, s.store, child.ID(), s.recorderOptions()...)
	if err != nil {
		return skip(err)
	}
	if r, ok := s.store.(agentsession.Releaser); ok {
		defer func() {
			if err := r.Release(child.ID()); err != nil {
				s.opts.log("letting go of the session %s: %v", child.ID(), err)
			}
		}()
	}
	tools := agenttool.Set(s.ag.Config().ResolveTools(ctx))
	path := sess.Path(sess.Leaf())
	var lost []lostWork
	for _, t := range tasks {
		tctx := agenttool.ContextWithRecorder(agenttool.WithCall(ctx, agenttool.Call{ID: t.CallID}), rec.RecordFunc())
		var task agenttool.Task
		err := fmt.Errorf("%w: the session has no tool %q", agenttool.ErrTaskLost, t.Tool)
		if tool, ok := tools.Lookup(t.Tool); ok {
			task, err = agenttool.ResumeTaskOf(tctx, tool, t.Started)
		}
		if err == nil {
			c := recordedTaskCall(path, t.CallID, task.ID())
			c.task = task
			s.shared.add(extension.WithAgentName(ctx, cmp.Or(name, "sub-agent")), c.shared(t.CallID))
			continue
		}
		why := "lost"
		if what := strings.TrimPrefix(strings.TrimPrefix(err.Error(), agenttool.ErrTaskLost.Error()), ": "); what != "" {
			why += ": " + what
		}
		if err := agenttool.BackgroundEnd(tctx, t.Started.Kind, t.Started.ID, why); err != nil {
			s.opts.log("recording that the task %s of the session %s was lost: %v", tasktools.ID(t.Started.ID), child.ID(), err)
		}
		// What an agent asked of its own agent went with the two of them, and
		// the walk tells what that one left running.
		if t.Tool != daxa2a.AgentSendTool {
			lost = append(lost, lostWork{call: t.CallID, tool: t.Tool, task: t.Started.ID, why: why})
		}
	}
	return lost
}

// recordAgentEnds writes, on the session of each agent that has a command
// still running as the session closes, that the close ended it: ends says
// which tasks do end with the session (tasksEnding), a command in this
// process's workspace among them. The agent leaves such a command running as
// its own task ends, and nothing records what the close then does to it, so a
// resume would find it still open and tell the main agent it was lost.
func (s *Session) recordAgentEnds(ends func(agentturn.KeptTask) bool) {
	rec := s.Kit.Recorder()
	if rec == nil {
		return
	}
	ctx := context.Background()
	for _, t := range s.shared.visible(ctx, func(string) bool { return true }) {
		if t.agent == "" || t.session == "" || taskEnded(t.task) || !ends(agentturn.KeptTask{Tool: t.tool, TaskID: t.task.ID()}) {
			continue
		}
		on := agenttool.ContextWithRecorder(agenttool.WithCall(session.ContextWithSessionID(ctx, t.session), agenttool.Call{ID: t.call}), rec.RecordFunc())
		if err := agenttool.BackgroundEnd(on, agenttool.BackgroundKindTask, t.task.ID(), "cancelled: "+agentturn.CancelReasonSessionClosed); err != nil {
			s.opts.log("recording that the close ended the task %s of the agent %s: %v", tasktools.ID(t.task.ID()), tasktools.ID(t.agent), err)
		}
	}
}
