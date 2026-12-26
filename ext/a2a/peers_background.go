package a2a

// A message to a peer, after it was sent. The call returns once the peer has
// it (tools/a2a's WithHandBack), with the peer's A2A task as a task of the
// main agent's. What the peer says from then on arrives by itself: its
// messages and further answers as events, its end as the call's late result,
// in the words every background call of dax's ends in (agents.LateResult).
// The conversation's turn is held while the task works and the conversation
// has a flight, so a message sent meanwhile is delivered into the task
// (steer). The task is listed among the main agent's work in motion and by
// peers; task_cancel ends it, which cancels the peer's task. An agent that
// answers with no task, and a conversation that keeps none, answer in the
// call.
//
// The record keeps whose a conversation's task is (PeerTask), so a resumed
// session asks that peer for it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	a2atool "github.com/ChristopherDavenport/agentturn/tools/a2a"
	"github.com/a2aproject/a2a-go/a2a"

	"github.com/ChristopherDavenport/dax/internal/foreign"

	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/workspace-mcp/tools/taskguide"
)

// The loops of one class, the person's (the main conversation and the peers
// below it) or the A2A callers', have together at most classShare times what
// one loop may, so a caller does not use up the person's share.
const classShare = 4

// kept ends every text that says a conversation's task was lost.
const kept = "The conversation itself is kept: send to it again with " + SendTool + " to go on"

// flight is a conversation's task in flight after its call returned: the
// main agent's task, and the peer's, which a later message is delivered into.
type flight struct {
	task agenttool.Task
	info a2atool.TaskInfo
}

// endingWait is how long a message the peer refused waits for the task it
// was for to end.
const endingWait = 2 * time.Second

// refused reports whether err, of a message for the flight's task, is the
// peer's refusal because the task was ending, which it knows before its
// caller does. A task cancelled meanwhile ended too: the message starts the
// next. No answer at all is no refusal: the peer may have the message.
func (f *flight) refused(ctx context.Context, err error) bool {
	if said := (*a2a.Error)(nil); !errors.As(err, &said) {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, endingWait)
	defer cancel()
	select {
	case <-f.task.Done():
		return true
	case <-ctx.Done():
		return false
	}
}

// room takes a place for a message of the loop before it is sent, so that
// messages sent at once cannot all find room. The loop's messages being
// worked on, those being sent and those with a task, are at most
// max_subagents, and its class's at most classShare times that. The place is
// given up by unsent, or kept by the task's mirror.
func (c *peerSet) room() error {
	caller := strings.HasPrefix(c.key, callerPrefix)
	c.endMu.Lock()
	defer c.endMu.Unlock()
	n, all := 0, 0
	count := func(loop string, k int) {
		if strings.HasPrefix(loop, callerPrefix) != caller {
			return
		}
		all += k
		if loop == c.key {
			n += k
		}
	}
	for loop, k := range c.sending {
		count(loop, k)
	}
	for m := range c.mirrors {
		count(m.loop, 1)
	}
	most := c.env.MaxSubagents()
	// Divided, so a very large max_subagents does not overflow.
	if n < most && all/classShare < most {
		if c.sending == nil {
			c.sending = map[string]int{}
		}
		c.sending[c.key]++
		return nil
	}
	if n < most {
		n = all
	}
	return fmt.Errorf("%d messages to peers are being worked on, the most there may be (max_subagents); wait for one's answer, or stop one with %s", n, taskguide.CancelTool)
}

// handedText words what the call says of a message the peer has, whose task
// is the main agent's now, in place of the note the library ends the output
// with. Text before that note is kept: what the agent already gave, or that a
// question had stopped waiting.
func handedText(res *agenttool.Result, peer, label string) {
	said := res.Output.Text
	res.Output.Text = taskguide.Started(fmt.Sprintf("The message to the peer %s, conversation %s", peer, label), foreign.ID(res.Task.ID())) +
		" A message you send to this conversation meanwhile is delivered into the work."
	if note := strings.LastIndex(said, "\n["); note > 0 {
		res.Output.Text += "\n\n" + strings.TrimSpace(said[:note])
	}
}

// sentKey is on the context of a message's call: when it was sent.
type sentKey struct{}

// endOf words how the task of a message to the conversation label ended
// (a2atool.WithTaskResult), which is the call's late result. A cancelled task
// is not given to it.
func (p *peer) endOf(label string) a2atool.Option {
	return a2atool.WithTaskResult(func(ctx context.Context, _ a2a.TaskID, res agenttool.Result, err error) (agenttool.Result, error) {
		d := extension.LateDetails{Kind: extension.LatePeerMessage, Name: p.name, Peer: p.name, Conversation: label}
		if err == nil {
			d.Note = p.unwatched(label)
		}
		sent, _ := ctx.Value(sentKey{}).(time.Time)
		return agents.LateResult(d, sent, res, p.c.withLeft(ctx, p.name, err)), nil
	})
}

// TaskNS is the namespace of the custom entry that says which
// conversation a task handed back by a peer_send call belongs to: a
// PeerTask. A record of before v0.0.110 may carry the same as the task's
// started record's Ref.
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
	// Background is on records of before v0.0.110 alone: the task ran a
	// message sent with peer_send's background argument, in that process,
	// and ended with it.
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
// A configured peer's task is asked for at that peer alone, by its
// ID, and found, is a flight of its conversation again: the turn is
// held and a message sent meanwhile is delivered into it. A created
// peer's task cannot outlive the process, nor did an old background
// message's: each ends as lost, with a reason the model reads that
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
	_, configured := c.configured(k.Peer)
	switch {
	case p == nil && configured:
		// A task an earlier dax recorded of a configured peer.
		return nil, fmt.Errorf("%w: the task of %s was cut off when the session restarted, and cannot be asked for: %s is now an agent reached with %s", agenttool.ErrTaskLost, whose, k.Peer, AgentSendTool)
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
	// Its late result says how long it was since the message was sent.
	t, err := agenttool.ResumeTaskOf(context.WithValue(ctx, sentKey{}, started.At), p.conversation(k.Conversation), started)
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
	p.fly(k.Conversation, &flight{task: t, info: info})
	// Found, it takes its place with no room asked.
	m := c.mirror(ctx, p, k.Conversation, t, false)
	go func() {
		<-t.Done()
		p.land(k.Conversation)
		c.forget(m)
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
