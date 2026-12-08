package agent

import (
	"context"
	"encoding/json"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/internal/taskref"
)

// lostReason is the reason of the ended record a resume writes for work
// its record says was started and never ended.
const lostReason = "lost: the session restarted"

// lostWork is one piece of background work a record says was started
// and never ended: the call that started it, its kind and its id.
type lostWork struct {
	call, kind, id string
}

// endLostBackground writes an ended agenttool.Background record, beside
// its call, for each one the resumed session's record says was started
// and never ended: no background work, a process or a sub-agent,
// survives the dax that ran it, so a front that draws the call as
// running until its ended record would draw it so forever otherwise. A
// write that fails is lost, as an annotation is.
func (s *Session) endLostBackground(ctx context.Context) {
	sess := s.Kit.Session()
	rec := s.Kit.Recorder()
	if sess == nil || rec == nil {
		return
	}
	lost := openBackground(sess.Path(sess.Leaf()))
	if len(lost) == 0 {
		return
	}
	fn := rec.RecordFunc()
	refs := startedRefs(sess.Path(sess.Leaf()))
	host := ""
	if s.ws != nil {
		host = s.ws.Descriptor().Host
	}
	for _, w := range lost {
		wctx := agenttool.ContextWithRecorder(agenttool.WithCall(ctx, agenttool.Call{ID: w.call}), fn)
		_ = agenttool.BackgroundEnd(wctx, w.kind, w.id, reapLost(ctx, w, refs[w], host))
	}
}

// reapLost hands lost work's ref back to its producer (round 12, Q4:
// the RFC's TaskResumer given the started record's ref) and says in the
// ended record's reason whether its work was found and ended.
func reapLost(ctx context.Context, w lostWork, ref json.RawMessage, host string) string {
	if len(ref) == 0 {
		return lostReason
	}
	reap, ok := taskref.ReaperOf(w.kind)
	if !ok {
		return lostReason
	}
	what, err := reap(ctx, ref, host)
	if err != nil {
		return lostReason + "; not reaped: " + err.Error()
	}
	return lostReason + "; reaped: " + what
}

// startedRefs is the ref of each piece of work's last started record
// that carries one (taskref.Record.Ref).
func startedRefs(entries []agentsession.Entry) map[lostWork]json.RawMessage {
	out := map[lostWork]json.RawMessage{}
	for _, e := range entries {
		c, ok := e.(*agentsession.CustomEntry)
		if !ok || c.NS != agenttool.BackgroundNS {
			continue
		}
		var r taskref.Record
		if json.Unmarshal(c.Data, &r) != nil || r.Phase != agenttool.BackgroundStarted || len(r.Ref) == 0 {
			continue
		}
		out[lostWork{call: c.CallID, kind: r.Kind, id: r.ID}] = r.Ref
	}
	return out
}

// openBackground is the background work entries start and never end, in
// the order it started: a started agenttool.Background record with no
// ended one of the same call, kind and id after it.
func openBackground(entries []agentsession.Entry) []lostWork {
	var order []lostWork
	open := map[lostWork]bool{}
	for _, e := range entries {
		c, ok := e.(*agentsession.CustomEntry)
		if !ok || c.NS != agenttool.BackgroundNS {
			continue
		}
		var bg agenttool.Background
		if json.Unmarshal(c.Data, &bg) != nil {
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
