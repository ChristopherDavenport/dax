package a2a

// A message sent in the background, and what the record keeps of a
// conversation's task so a resumed session can say whose it was.
//
// peer_send's background argument is fork's: the call returns at once
// with a task of the main agent's (agenttool.RunAsTaskFunc, as
// dax-agents' dispatch runs a background fork), and the peer's
// answer is the call's late result, in the words every background call
// of dax's ends in (agents.LateResult). The conversation's turn is held
// for the whole run and the conversation has a flight from the start,
// so a message sent to it meanwhile is delivered into the peer's task
// (steer) as into a held one; the task is listed among the main
// agent's work in motion and by peers, and task_cancel ends it, which
// cancels the peer's task. In the task there is no run to hand a held
// task back to, so the call follows the peer's task to its end,
// whatever the peer left running.
//
// The call asks as a background fork does: through the call's
// elicitor, which the task keeps (agenttool RFC 0002, Questions), so a
// call the peer escalates is put to a front that is still attached, and
// with none the message ends naming the call (tools/a2a's
// InputRequiredError, framed by agents.LateResult).
//
// What differs from fork's background: the cap is this tool's own
// (maxBackground messages at once, not counted with forks), and a
// conversation takes one at a time by its turn.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	a2atool "github.com/ChristopherDavenport/agentturn/tools/a2a"
	"github.com/a2aproject/a2a-go/a2a"

	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/workspace-mcp/tools/taskguide"
)

// maxBackground is the most messages that run in the background at
// once, over every peer. It is counted apart from dax-agents' four
// background forks: the two caps bound different spending (a
// fork runs on this session's model; a configured peer spends
// nothing of it), and sharing one would need dax-agents to export its
// count, which no other extension could reach.
const maxBackground = 4

// maxBackgroundAll is the most the person's loops run together (the main
// conversation and the peers below it), and the most every A2A caller's
// loops run together: a caller does not use up the person's share.
const maxBackgroundAll = 16

// steerWait is how long a message to a working conversation waits for
// the peer to name the task it is working on, which a background
// message learns only once the peer answers its first request.
const steerWait = 5 * time.Second

// kept ends every text that says a conversation's task was lost.
const kept = "The conversation itself is kept: send to it again with " + SendTool + " to go on"

// flight is a conversation's task in flight after its call returned:
// the A2A task, which a later message is delivered into, and the main
// agent's task that mirrors it (a held task the call handed back) or
// runs it (a background message).
type flight struct {
	task agenttool.Task

	mu   sync.Mutex
	info a2atool.TaskInfo
	// known is closed once info names the A2A task.
	known chan struct{}
}

// newFlight is a flight of the A2A task info names, if it names one
// yet, under the main agent's task t.
func newFlight(info a2atool.TaskInfo, t agenttool.Task) *flight {
	f := &flight{task: t, info: info, known: make(chan struct{})}
	if info.TaskID != "" {
		close(f.known)
	}
	return f
}

// name gives the flight its A2A task, once.
func (f *flight) name(info a2atool.TaskInfo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.info.TaskID != "" || info.TaskID == "" {
		return
	}
	f.info = info
	close(f.known)
}

// named is the flight's A2A task, waited for up to steerWait, ctx's end
// or the task's; ok is false when the peer has named none.
func (f *flight) named(ctx context.Context) (a2atool.TaskInfo, bool) {
	wait := time.NewTimer(steerWait)
	defer wait.Stop()
	var done <-chan struct{}
	if f.task != nil {
		done = f.task.Done()
	}
	select {
	case <-f.known:
	case <-ctx.Done():
	case <-done:
	case <-wait.C:
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.info, f.info.TaskID != ""
}

// observing is ctx with a recorder that reads the callee record
// tools/a2a writes as soon as the peer names its task, and passes every
// record on: how a background message's flight learns the task a later
// message is delivered into.
func observing(ctx context.Context, f *flight) context.Context {
	next, ok := agenttool.RecorderFrom(ctx)
	return agenttool.ContextWithRecorder(ctx, func(rctx context.Context, r *agenttool.Record) error {
		if r != nil && r.NS == a2atool.CalleeNS {
			var k a2atool.Callee
			if json.Unmarshal(r.Data, &k) == nil && k.Task != "" {
				f.name(a2atool.TaskInfo{TaskID: a2a.TaskID(k.Task), ContextID: k.Context})
			}
		}
		if ok {
			return next(rctx, r)
		}
		return nil
	})
}

// room refuses a background message past maxBackground in the loop, or
// past maxBackgroundAll in the person's loops or the callers'.
func (c *peerSet) room() error {
	caller := strings.HasPrefix(c.key, callerPrefix)
	n, all := 0, 0
	for _, m := range c.mirrored() {
		if m.owned && strings.HasPrefix(m.loop, callerPrefix) == caller {
			all++
			if m.loop == c.key {
				n++
			}
		}
	}
	if n >= maxBackground {
		return fmt.Errorf("%d messages to peers are running in the background, the most there may be; wait for one's answer, or stop one with %s", n, taskguide.CancelTool)
	}
	if all >= maxBackgroundAll && caller {
		return fmt.Errorf("%d messages to peers are running in the background for this session's callers, the most there may be; wait for one's answer", all)
	}
	if all >= maxBackgroundAll {
		return fmt.Errorf("%d messages to peers are running in the background in this session, the most there may be; wait for one's answer", all)
	}
	return nil
}

// background runs the message call carries to the conversation label of
// p as a task of the main agent's. The caller holds the conversation's
// turn, which done gives back when the task has ended, or at once when
// no task is started.
func (c *peerSet) background(ctx context.Context, call agenttool.Call, p *peer, label string, done func()) (agenttool.Result, error) {
	if _, ok := agenttool.TasksFrom(ctx); !ok {
		done()
		return agenttool.Result{}, errors.New("this conversation keeps no background work: send the message without background")
	}
	if err := c.room(); err != nil {
		done()
		return agenttool.Result{}, err
	}
	started := time.Now()
	f := newFlight(a2atool.TaskInfo{}, nil)
	ready := make(chan struct{})
	var m *mirror
	what := fmt.Sprintf("message to the peer %s, conversation %s", p.name, label)
	res, err := agenttool.RunAsTaskFunc(ctx, func(tctx context.Context) (agenttool.Result, error) {
		<-ready
		defer func() {
			p.land(label)
			// A task cut by the session's close is kept for the close to
			// tell the resumed session of (peers_end.go).
			c.forget(m, tctx.Err() != nil)
			done()
		}()
		// What a resumed session reads of a task the process did not see
		// end (resume).
		if ref, rerr := json.Marshal(PeerTask{Peer: p.name, Conversation: label, Background: true}); rerr == nil {
			_ = agenttool.SetTaskRef(tctx, ref)
		}
		// No task is handed back inside a task: the call follows the
		// peer's task to its end. The call's elicitor is on tctx.
		rctx := observing(agenttool.ContextWithTasks(tctx, nil), f)
		res, err := p.conversation(label).Execute(rctx, call)
		var note string
		if !p.learn(tctx, label, res, err) && err == nil {
			note = fmt.Sprintf("%s answered without naming a conversation, so it keeps nothing of this message: the next message to its conversation %s starts anew.", p.name, label)
		}
		if tctx.Err() != nil {
			// Cancelled: tools/a2a stops a subsession's task as it gives
			// the call up and leaves a relation peer's, which task_cancel
			// asked to stop too.
			p.stopTask(tctx, f)
		}
		if tctx.Err() != nil && f.task != nil {
			// A background message cancelled ends the conversation's loop:
			// what the peer created ends with it.
			go func(t agenttool.Task) {
				<-t.Done()
				p.landed(label, t)
			}(f.task)
		}
		if p.closing.Load() {
			// peer_close ended the peer: what it answered, or what the cut left of it, is
			// not the peer's late result, and nothing of it is recorded as that.
			return text(fmt.Sprintf("[The background message to the peer %s, conversation %s, ended after %s closed the peer: its answer was discarded.]", p.name, label, CloseTool)), nil
		}
		return agents.LateResult(extension.LateDetails{
			Kind:           extension.LatePeerMessage,
			Name:           p.name,
			Peer:           p.name,
			Conversation:   label,
			ForegroundHint: "send the message without background",
			Note:           note,
		}, started, res, err), nil
	}, func(t agenttool.Task) agenttool.Result {
		f.task = t
		p.fly(label, f)
		m = c.mirror(ctx, p, label, t, true)
		close(ready)
		return text(taskguide.Started("The "+what, t.ID()) +
			" A message you send to this conversation meanwhile is delivered into the work.")
	})
	if err != nil {
		done()
		return agenttool.Result{}, err
	}
	return res, nil
}

// stopTask sends tasks/cancel for the flight's A2A task of a peer whose
// tasks outlive the session, if the peer named one.
func (p *peer) stopTask(ctx context.Context, f *flight) {
	f.mu.Lock()
	id := f.info.TaskID
	f.mu.Unlock()
	if id == "" || !p.outlives {
		return
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if _, err := p.client.CancelTask(cctx, &a2a.TaskIDParams{ID: id}); err != nil {
		p.c.env.Log("peer %s: cancelling its task %s: %v", p.name, id, err)
	}
}

// TaskNS is the namespace of the custom entry that says which
// conversation a task handed back by a peer_send call belongs to: a
// PeerTask. A background message's task carries the same as its started
// record's Ref.
const TaskNS = PeerNS + ".task"

// PeerTask is what the record keeps of a conversation's task: the peer
// and the conversation, so a resumed session asks that peer alone for
// it, or says whose task was lost. The last entry of a task on the
// session's path is the one in force.
type PeerTask struct {
	// Task is the task's id, the A2A task's for one a call handed back;
	// empty in a Ref, whose record names the task.
	Task         string `json:"task,omitempty"`
	Peer         string `json:"peer"`
	Conversation string `json:"conversation"`
	// Background says the task ran a background message in this
	// process, and ended with it.
	Background bool `json:"background,omitempty"`
}

// noteTask records k in the main session.
func (c *peerSet) noteTask(ctx context.Context, k PeerTask) {
	rec, _ := c.where(ctx)
	if rec == nil {
		return
	}
	if _, err := rec.Annotate(context.WithoutCancel(ctx), TaskNS, k); err != nil {
		c.env.Log("peer %s: recording the task %s of its conversation %s: %v", k.Peer, k.Task, k.Conversation, err)
	}
}

// taskOf is what the record says of the task started names: its Ref,
// else the last PeerTask of its id on the session's path. ok is false
// when the record says nothing of it.
func (c *peerSet) taskOf(ctx context.Context, started agenttool.Background) (k PeerTask, ok bool) {
	if len(started.Ref) > 0 && json.Unmarshal(started.Ref, &k) == nil && k.Peer != "" {
		k.Task = started.ID
		return k, true
	}
	rec, sid := c.where(ctx)
	if rec == nil {
		return k, false
	}
	sess, err := rec.Store().Open(context.WithoutCancel(ctx), sid)
	if err != nil {
		return k, false
	}
	for _, e := range sess.Path(sess.Leaf()) {
		ce, isCustom := e.(*agentsession.CustomEntry)
		if !isCustom || ce.NS != TaskNS {
			continue
		}
		var found PeerTask
		if json.Unmarshal(ce.Data, &found) == nil && found.Task == started.ID && found.Peer != "" {
			k, ok = found, true
		}
	}
	return k, ok
}

// resume is peer_send's agenttool.TaskResumer: a task a call started
// before the process ended, by what the record says of it (taskOf).
//
// A configured peer's held task is asked for at that peer alone, by its
// ID, and found, is a flight of its conversation again: the turn is
// held and a message sent meanwhile is delivered into it. A created
// peer's task cannot outlive the process, and a background message's
// ran in it: each ends as lost, with a reason the model reads that
// names the peer and the conversation, says the session restarted and
// that the conversation is kept. A task the record says nothing of, one
// recorded before dax wrote PeerTask, is asked for at every configured
// peer (resumeAny).
func (c *peerSet) resume(ctx context.Context, started agenttool.Background) (agenttool.Task, error) {
	if kit := c.env.Kit(); kit != nil {
		c.mu.Lock()
		if err := c.restore(ctx, kit); err != nil {
			c.env.Log("peers: reading the session's created peers: %v", err)
		}
		c.mu.Unlock()
	}
	k, ok := c.taskOf(ctx, started)
	if !ok {
		return c.resumeAny(ctx, started)
	}
	c.mu.Lock()
	p, why := c.peers[k.Peer], c.lost[k.Peer]
	_, notBuilt := c.defs[k.Peer]
	c.mu.Unlock()
	whose := fmt.Sprintf("the conversation %s of the peer %s", k.Conversation, k.Peer)
	switch {
	case p == nil && notBuilt:
		// A created peer the record defines and this process has not
		// built: its work did not outlive the session either.
		return nil, fmt.Errorf("%w: the task of %s ended when the session restarted: a created peer's work does not outlive the session, and its answer was not delivered. %s", agenttool.ErrTaskLost, whose, kept)
	case p == nil && why != "":
		return nil, fmt.Errorf("%w: the task of %s was cut off when the session restarted, and cannot be asked for: %s", agenttool.ErrTaskLost, whose, why)
	case p == nil:
		return nil, fmt.Errorf("%w: the task of %s was cut off when the session restarted, and this session has no peer %s now", agenttool.ErrTaskLost, whose, k.Peer)
	case k.Background && p.outlives:
		return nil, fmt.Errorf("%w: the background message to %s was cut off when the session restarted, and its answer was not delivered. The peer runs elsewhere and may have gone on with it. %s, or to ask what it did", agenttool.ErrTaskLost, whose, kept)
	case !p.outlives:
		return nil, fmt.Errorf("%w: the task of %s ended when the session restarted: a created peer's work does not outlive the session, and its answer was not delivered. %s", agenttool.ErrTaskLost, whose, kept)
	}
	t, err := agenttool.ResumeTaskOf(ctx, p.conversation(k.Conversation), started)
	if err != nil {
		if !errors.Is(err, agenttool.ErrTaskLost) {
			err = fmt.Errorf("%w: %w", agenttool.ErrTaskLost, err)
		}
		return nil, fmt.Errorf("%w (the task of %s, asked for at that peer after the session restarted). %s", err, whose, kept)
	}
	// Found: the conversation is working again, as before the restart.
	tctx, cancel := context.WithTimeout(ctx, time.Second)
	done, flown, terr := p.turn(tctx, k.Conversation)
	cancel()
	if terr != nil || flown {
		return t, nil
	}
	p.mu.Lock()
	info := a2atool.TaskInfo{TaskID: a2a.TaskID(started.ID), ContextID: p.contexts[k.Conversation]}
	p.mu.Unlock()
	p.fly(k.Conversation, newFlight(info, t))
	m := c.mirror(ctx, p, k.Conversation, t, false)
	go func() {
		<-t.Done()
		p.land(k.Conversation)
		c.forget(m, false)
		done()
	}()
	return t, nil
}

// resumeAny finds a task the record names no peer of at each peer whose
// tasks outlive the session, in the order of their names.
func (c *peerSet) resumeAny(ctx context.Context, started agenttool.Background) (agenttool.Task, error) {
	c.mu.Lock()
	var ps []*peer
	for _, p := range c.peers {
		if p.outlives {
			ps = append(ps, p)
		}
	}
	c.mu.Unlock()
	sort.Slice(ps, func(i, j int) bool { return ps[i].name < ps[j].name })
	var first error
	for _, p := range ps {
		t, err := agenttool.ResumeTaskOf(ctx, p.build(SendTool, ""), started)
		if err == nil {
			return t, nil
		}
		if first == nil || errors.Is(first, agenttool.ErrTaskLost) {
			first = err
		}
	}
	if first == nil {
		first = fmt.Errorf("%w: no peer of this session keeps a task after it", agenttool.ErrTaskLost)
	}
	return nil, first
}
