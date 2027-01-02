package agent

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"
	tasktools "github.com/ChristopherDavenport/agentturn/tools/tasks"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/liverun"
)

// The dax that stopped may have left work running for a made agent, or a
// sub-agent, as well as for the main one: each has a session of its own,
// linked from the session that made it, and agentkit's TakeUp reads the
// kit's own session alone (background.go). takeUpChildren does for theirs
// what that does for the main one's tasks, on a resume: a task of a tool
// served in this process goes to its tool, which ends a command whose dax
// has ended. The main agent, which answers for its agents, is told once of
// all that was lost, in a delivery that starts no run. A run that dax left
// open in one, as dying in its agent's reply does, is closed too, which puts on
// the record what that cut: the agent reads it with its next message.
func (s *Session) takeUpChildren(ctx context.Context) {
	root := s.Kit.Session()
	if s.store == nil || root == nil {
		return
	}
	var lost []string
	var trigger agentturn.Trigger
	served := s.servedHere()
	seen := map[string]bool{root.ID(): true}
	// A level at a time, agents' agents after them.
	for level := agentLinks(root, seen); len(level) > 0; {
		var next []agentLink
		read, errs := s.peekAll(ctx, level)
		for i, l := range level {
			child := read[i]
			if errs[i] != nil {
				// A link written before its session was made has none.
				if !errors.Is(errs[i], agentsession.ErrNoSession) {
					s.opts.log("the session %s of an agent could not be read, so what it left running is not taken up: %v", l.Session, errs[i])
				}
				continue
			}
			// A fork holds the links of the session it was forked from,
			// whose agents are that one's.
			if child.Header().ParentSession != l.parent {
				continue
			}
			who := "a sub-agent"
			// A made agent's name follows "peer_" in its spawn ID, before a
			// generation's "G" (ext/a2a's SpawnIDGen).
			if id, ok := strings.CutPrefix(l.SpawnID, "peer_"); ok {
				name, _, _ := strings.Cut(id, "_")
				name, _, _ = strings.Cut(name, "G")
				who = "the agent " + tasktools.ID(name)
			}
			s.takeUpChild(ctx, child, served, func(t session.OpenTask, why string) {
				if trigger.Kind == "" {
					trigger = agentturn.CalleeTrigger(t.CallID, t.Started.ID)
				}
				lost = append(lost, fmt.Sprintf("- %s: its %s call %s, task %s: %s", who, tasktools.ID(t.Tool), tasktools.ID(t.CallID), tasktools.ID(t.Started.ID), why))
			})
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

// peekAll reads the sessions links name, several at once: reading one is all
// processor time, a long one's much of it, and a resume waits.
func (s *Session) peekAll(ctx context.Context, links []agentLink) ([]*agentsession.Session, []error) {
	read, errs := make([]*agentsession.Session, len(links)), make([]error, len(links))
	slots := make(chan struct{}, min(peeks, runtime.GOMAXPROCS(0)))
	var wg sync.WaitGroup
	for i, l := range links {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			read[i], errs[i] = s.peek(ctx, l.Session)
		})
	}
	wg.Wait()
	return read, errs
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

// takeUpChild closes the run of child, the session of an agent, that has no end,
// takes up the tasks open in it, and gives lost those that are. Only a task of a
// tool served here (served) is given to its tool: it cannot have survived, where
// another's may, and a handle on one still running would follow it for nobody.
// Any other ends on the record as not followed, so it is told once. A tool's word
// that it could not look is not that the task is lost: it is left open. A session
// with neither is left alone, and one that is written to is let go before the
// return, for the agent's next message. One that cannot be resumed, as one
// another process holds, is logged and left as it is.
func (s *Session) takeUpChild(ctx context.Context, child *agentsession.Session, served func(string) bool, lost func(session.OpenTask, string)) {
	skip := func(err error) {
		s.opts.log("the session %s of an agent was not taken up: %v", child.ID(), err)
	}
	var read []session.ReadOption
	if rec := s.Kit.Recorder(); rec != nil {
		read = rec.ReadOptions()
	}
	tasks, err := session.OpenTasks(child, read...)
	if err != nil {
		skip(err)
		return
	}
	cut, err := cutShort(child)
	if err != nil {
		skip(err)
		return
	}
	if !cut && len(tasks) == 0 {
		return
	}
	// A session that closed before an agent's run ended, and is taken up again
	// by this process, finds that run still being written: Resume would close
	// it under the run, and the store's hold, being this process's, lets it.
	// The run's own end is still to come, and it follows its own tasks.
	release, ok := liverun.Claim(child.ID())
	if !ok {
		s.opts.log("the session %s of an agent still has a run going here, and is left for the next resume; it is held until that run ends or dax restarts", child.ID())
		return
	}
	// Deferred before the store's own release, so run after it: the claim
	// ends once the session is let go.
	defer release()
	rec, _, err := session.Resume(ctx, s.store, child.ID(), s.recorderOptions()...)
	if err != nil {
		skip(err)
		return
	}
	if r, ok := s.store.(agentsession.Releaser); ok {
		defer func() {
			if err := r.Release(child.ID()); err != nil {
				s.opts.log("letting go of the session %s: %v", child.ID(), err)
			}
		}()
	}
	// Resolving the tools may start a server.
	if len(tasks) == 0 {
		return
	}
	tools := agenttool.Set(s.ag.Config().ResolveTools(ctx))
	for _, t := range tasks {
		tctx := agenttool.ContextWithRecorder(agenttool.WithCall(ctx, agenttool.Call{ID: t.CallID}), rec.RecordFunc())
		err := fmt.Errorf("%w: not followed after a restart of dax; if it went to another program, it may still be running there", agenttool.ErrTaskLost)
		if tool, ok := tools.Lookup(t.Tool); ok && served(t.Tool) {
			// One found again after all is left open on the record.
			if _, err = agenttool.ResumeTaskOf(tctx, tool, t.Started); err == nil {
				continue
			}
			// One that could not be looked for is not gone, and stays open for
			// the next resume.
			if !errors.Is(err, agenttool.ErrTaskLost) {
				s.opts.log("the task %s of the session %s of an agent could not be looked for, and is left for the next resume: %v", tasktools.ID(t.Started.ID), child.ID(), err)
				continue
			}
		}
		why := "lost"
		if what := strings.TrimPrefix(strings.TrimPrefix(err.Error(), agenttool.ErrTaskLost.Error()), ": "); what != "" {
			why += ": " + what
		}
		if err := agenttool.BackgroundEnd(tctx, t.Started.Kind, t.Started.ID, why); err != nil {
			s.opts.log("recording that the task %s of the session %s was lost: %v", tasktools.ID(t.Started.ID), child.ID(), err)
		}
		lost(t, why)
	}
}

// cutShort reports whether the last run of sess has no end.
func cutShort(sess *agentsession.Session) (bool, error) {
	if sess.Leaf() == "" {
		return false, nil
	}
	open, err := sess.OpenRun(sess.Leaf())
	return open != nil, err
}

// agentsRunning are the tasks of the session's list that a made agent has
// running and that ends says end with the session.
func (s *Session) agentsRunning(ends func(agentturn.KeptTask) bool) []sharedTask {
	all := s.shared.visible(context.Background(), func(string) bool { return true })
	return slices.DeleteFunc(all, func(t sharedTask) bool {
		return t.agent == "" || t.session == "" || taskEnded(t.task) || !ends(agentturn.KeptTask{Tool: t.tool, TaskID: t.task.ID()})
	})
}

// recordAgentEnds writes, on the session of each agent whose task of left
// has now ended, that the close ended it: the agent leaves a command running
// as its own task ends, and nothing else records what becomes of it, so a
// resume would tell the main agent it was lost. It is called once the tools
// are closed, so no end is written for what may still run, and it writes
// none where the record has one already.
func (s *Session) recordAgentEnds(left []sharedTask) {
	rec := s.Kit.Recorder()
	if rec == nil {
		return
	}
	ctx := context.Background()
	for _, t := range left {
		if !taskEnded(t.task) {
			continue
		}
		var open []session.OpenTask
		child, err := s.peek(ctx, t.session)
		if err == nil {
			open, err = session.OpenTasks(child, rec.ReadOptions()...)
		}
		if err != nil || !slices.ContainsFunc(open, func(o session.OpenTask) bool { return o.Started.ID == t.task.ID() }) {
			continue
		}
		on := agenttool.ContextWithRecorder(agenttool.WithCall(session.ContextWithSessionID(ctx, t.session), agenttool.Call{ID: t.call}), rec.RecordFunc())
		if err := agenttool.BackgroundEnd(on, agenttool.BackgroundKindTask, t.task.ID(), "cancelled: "+agentturn.CancelReasonSessionClosed); err != nil {
			s.opts.log("recording that the close ended the task %s of the agent %s: %v", tasktools.ID(t.task.ID()), tasktools.ID(t.agent), err)
		}
	}
}
