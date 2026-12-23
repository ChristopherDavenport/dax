package agent

import (
	"context"
	"encoding/json"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn/session"
)

// lostReason is the reason of the ended record a resume writes for work
// its record says was started and never ended.
const lostReason = "lost: the session restarted"

// lostWork is one piece of background work a record says was started
// and never ended: the call that started it, its kind and its id.
type lostWork struct {
	call, kind, id string
}

// endLostBackground settles, on resume, the background work the
// session's record says was started and never ended, so that no front
// draws a call as running forever and no call waits for a result that
// will never come.
//
// A task (agenttool RFC 0002, Replay and resume) is the agent's to
// resume: each one the record leaves open is handed, with its started
// record, to the call's tool (Agent.ResumeTaskNamed), which finds it
// again or reads it as lost. A task found goes on and its end is
// delivered as the call's late result; a lost one gets its ended record
// from the agent, and its late result, failed, is queued durably for
// the next run.
//
// A watched source (an MCP server's subscription) ends with the process
// that watched it: session.EndLostSources writes its ended record, and
// watchEvents watches it again after.
//
// Other background work, as a process or sub-agent recorded before dax
// took tasks, survives no dax that ran it: it gets an ended record
// beside its call saying it was lost, and so does any work, a task
// included, left open on a branch off the path (session.OpenOffPath). A write that fails is lost, as an
// annotation is.
func (s *Session) endLostBackground(ctx context.Context) {
	sess := s.Kit.Session()
	rec := s.Kit.Recorder()
	if sess == nil || rec == nil || sess.Leaf() == "" {
		return
	}
	fn := rec.RecordFunc()
	tasks, _ := session.OpenTasks(sess, rec.ReadOptions()...)
	path := sess.Path(sess.Leaf())
	for _, t := range tasks {
		// The kit's run context: a run the resumed task's events start
		// takes its values from it, as a prompted run does.
		if s.ag != nil && s.ag.ResumeTaskNamed(agenttool.ContextWithRecorder(s.ctl.RunContext(ctx), fn), t.CallID, t.Tool, t.Started) == nil {
			// What the background note says of it, off the record.
			s.keepResumed(t.CallID, recordedTaskCall(path, t.CallID, t.Tool, t.Started.ID))
			continue
		}
		// Only a closed agent refuses: the task reads as lost.
		wctx := agenttool.ContextWithRecorder(agenttool.WithCall(ctx, agenttool.Call{ID: t.CallID}), fn)
		_ = agenttool.BackgroundEnd(wctx, agenttool.BackgroundKindTask, t.Started.ID, lostReason)
	}
	// A source watched by the process before is no longer watched: its
	// ended record goes before the new started one watchEvents writes.
	if _, err := session.EndLostSources(ctx, sess, fn, rec.ReadOptions()...); err != nil {
		s.opts.log("ending the sources the session watched before: %v", err)
	}
	for _, w := range openBackground(sess.Path(sess.Leaf())) {
		wctx := agenttool.ContextWithRecorder(agenttool.WithCall(ctx, agenttool.Call{ID: w.call}), fn)
		_ = agenttool.BackgroundEnd(wctx, w.kind, w.id, lostReason)
	}
	// Work started on a branch the person has since left ran until the
	// process stopped, and is ended too, so the record and a client
	// reading the whole session agree that nothing of it is open.
	if _, err := rec.EndOffPath(ctx, sess, lostReason, rec.ReadOptions()...); err != nil {
		s.opts.log("ending the work left open off the path: %v", err)
	}
}

// openBackground is the background work other than tasks and watched
// sources that entries
// start and never end, in the order it started: a started
// agenttool.Background record with no ended one of the same call, kind
// and id after it. Tasks are session.OpenTasks', sources
// session.OpenSources'.
func openBackground(entries []agentsession.Entry) []lostWork {
	var order []lostWork
	open := map[lostWork]bool{}
	for _, e := range entries {
		c, ok := e.(*agentsession.CustomEntry)
		if !ok || c.NS != agenttool.BackgroundNS {
			continue
		}
		var bg agenttool.Background
		if json.Unmarshal(c.Data, &bg) != nil || bg.Kind == agenttool.BackgroundKindTask || bg.Kind == agenttool.BackgroundKindSource {
			continue
		}
		w := lostWork{call: c.CallID, kind: bg.Kind, id: bg.ID}
		switch bg.Phase {
		case agenttool.BackgroundStarted:
			if !open[w] {
				order = append(order, w)
			}
			open[w] = true
		case agenttool.BackgroundEnded:
			delete(open, w)
		}
	}
	var out []lostWork
	for _, w := range order {
		if open[w] {
			out = append(out, w)
			// Once, however many times it was started.
			delete(open, w)
		}
	}
	return out
}
