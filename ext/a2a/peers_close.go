package a2a

// peer_close: ends a peer the main agent created, so its name is free again. Its
// conversations end and stay on the record; the peer is not brought back by a resume.
// What is claimed to the policy are two subjects, peer:close:<name> and, with
// drop_work, peer:drop:<name>: the first is allowed unasked wherever a message to a
// created peer is, the second is asked of the person, since it cancels the peer's work.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/extension"
)

// CloseTool ends a created peer.
const CloseTool = "peer_close"

// The subjects peer_close claims, which a rule's specifier matches as a prefix when it
// ends in ":*": peer_close(peer:close:*).
const (
	closeSubject = "peer:close:"
	dropSubject  = "peer:drop:"
	// CloseSpec is the specifier of the rule that allows closing a peer, which loses
	// nothing: no rule allows cancelling its work.
	CloseSpec = closeSubject + "*"
)

type closeArgs struct {
	Name     string `json:"name" desc:"The created peer's name, as peers lists it"`
	DropWork bool   `json:"drop_work,omitempty" desc:"Close the peer even while it is working, which cancels its work. The person is asked first. Leave out to close an idle peer"`
}

// closeDescription is the tool's own description.
const closeDescription = "End a peer you created with " + CreateTool + ": its conversations end, and its name is free for " + CreateTool + " again. " +
	"A peer that is still working is not closed: wait for it or cancel its task, or drop_work: true closes it, cancelling what it does, and the person is asked first. " +
	"A command it left running in your workspace is not stopped by the close: it goes on until it is stopped or the session ends, " +
	"and nobody is told of its end; read it in `tasks`. " +
	"A peer the user configured cannot be closed."

// closeRules is the rule the extension ships for peer_close: closing loses nothing.
func closeRules() []string { return []string{CloseTool + "(" + CloseSpec + ")"} }

// closeSubjectMatcher matches a rule's specifier against a claim's subject: a specifier
// that ends in :* is a prefix of it, any other is the whole.
func closeSubjectMatcher(spec string, args json.RawMessage) bool {
	var m struct {
		Subject *string `json:"subject"`
	}
	if err := json.Unmarshal(args, &m); err != nil || m.Subject == nil {
		return false
	}
	if p, ok := strings.CutSuffix(spec, "*"); ok && strings.HasSuffix(p, ":") {
		return strings.HasPrefix(*m.Subject, p)
	}
	return *m.Subject == spec
}

func closeMatchers() map[string]agentpolicy.ToolMatcher {
	return map[string]agentpolicy.ToolMatcher{CloseTool: {Match: closeSubjectMatcher}}
}

// closeArgsOf reads peer_close's arguments; a key that is name or drop_work in another
// case is refused, since the tool's decoder would take it and the claim would not.
func closeArgsOf(args json.RawMessage) (closeArgs, error) {
	var a closeArgs
	if len(bytes.TrimSpace(args)) == 0 {
		return a, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(args, &m); err != nil {
		return a, nil // not an object: the tool's decoder refuses it
	}
	for k := range m {
		for _, f := range []string{"name", "drop_work"} {
			if k != f && strings.EqualFold(k, f) {
				return a, fmt.Errorf("argument %q is %q in another case; write it once, as %q", k, f, f)
			}
		}
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return closeArgs{}, fmt.Errorf("arguments: %w", err)
	}
	return a, nil
}

// closeFacts is the claim of a peer_close call: peer:close:<name>, and with drop_work
// peer:drop:<name> too, every subject of which a policy must allow.
func (c *hub) closeFacts(_ context.Context, args json.RawMessage) (agenttool.Facts, error) {
	a, err := closeArgsOf(args)
	if err != nil {
		return agenttool.Facts{}, err
	}
	subjects := []string{closeSubject + a.Name}
	if a.DropWork {
		subjects = append(subjects, dropSubject+a.Name)
	}
	calls := make([]agenttool.FactCall, len(subjects))
	for i, s := range subjects {
		raw, err := json.Marshal(map[string]string{"subject": s})
		if err != nil {
			return agenttool.Facts{}, err
		}
		calls[i] = agenttool.FactCall{Args: raw, Text: s}
	}
	return agenttool.Facts{Calls: calls}, nil
}

func (h *hub) closeCall(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	c, done, err := h.of(ctx)
	if err != nil {
		return agenttool.Result{}, err
	}
	defer done()
	return c.closePeer(ctx, call)
}

// closePeer is peer_close.
func (c *peerSet) closePeer(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	a, err := closeArgsOf(call.Args)
	if err != nil {
		return agenttool.Result{}, err
	}
	kit := c.env.Kit()
	if kit == nil {
		return agenttool.Result{}, errors.New("the session is not built")
	}
	if err := c.ended(); err != nil {
		return agenttool.Result{}, err
	}
	if _, given := c.handed[a.Name]; given {
		return agenttool.Result{}, fmt.Errorf("the peer %s was given to you and is not yours to close: it ends when you do", a.Name)
	}
	c.mu.Lock()
	if err := c.restore(ctx, kit); err != nil {
		c.mu.Unlock()
		return agenttool.Result{}, err
	}
	if _, unbuilt := c.defs[a.Name]; c.peers[a.Name] == nil && (unbuilt || c.failed[a.Name]) {
		return c.closeUnbuilt(ctx, a.Name)
	}
	p, why := c.ensure(ctx, kit, a.Name)
	_, configured := c.configured(a.Name)
	switch {
	case configured:
		c.mu.Unlock()
		return agenttool.Result{}, fmt.Errorf("the peer %s is one the user configured: only a peer you created can be closed", a.Name)
	case p == nil && why != "":
		c.mu.Unlock()
		return agenttool.Result{}, errors.New(why)
	case p == nil:
		c.mu.Unlock()
		return agenttool.Result{}, fmt.Errorf("no peer named %q: %s lists them", a.Name, ListTool)
	case p.outlives || p.choose == nil:
		c.mu.Unlock()
		return agenttool.Result{}, fmt.Errorf("the peer %s is one the user configured: only a peer you created can be closed", a.Name)
	}
	// The busy check and the peer's leaving the set are one step: no send can reach
	// the peer after the check, and one that took its turn before it is seen as busy.
	working, err := p.beginClose(a.DropWork)
	if err != nil {
		c.mu.Unlock()
		return agenttool.Result{}, fmt.Errorf("the peer %s %w", a.Name, err)
	}
	delete(c.peers, a.Name)
	if c.closingNames == nil {
		c.closingNames = map[string]bool{}
	}
	c.closingNames[a.Name] = true
	c.mu.Unlock()
	// A refusal puts the peer back as it was.
	refuse := func(err error) (agenttool.Result, error) {
		c.putBack(p)
		return agenttool.Result{}, err
	}
	if working {
		if !c.cancelWork(ctx, p) {
			return refuse(fmt.Errorf("the peer %s's work did not stop in time; call %s again", a.Name, CloseTool))
		}
	}
	// What it and the peers under it made is brought back first, never dropped.
	back, err := p.holder.Close(ctx)
	if err != nil {
		if back != "" {
			back += "\n"
		}
		return refuse(fmt.Errorf("%sthe peer %s stays: %w\nCall %s again to close it", back, a.Name, err, CloseTool))
	}
	// A task left waiting on the peer's question is cancelled while the
	// peer is still served.
	p.closeTools()
	p.cutRuns()
	c.finishClose(ctx, p)
	c.mu.Lock()
	delete(c.closingNames, a.Name)
	c.mu.Unlock()
	out := fmt.Sprintf("Closed the peer %s.", a.Name)
	if back != "" {
		out += "\n" + back
	}
	if working {
		out += " Its running work was cancelled; what it answers from now on is discarded."
	}
	if note := c.leftNote(ctx, a.Name); note != "" {
		out += " " + note
	}
	return text(out), nil
}

// closeUnbuilt closes the peer name, which the record defines and this process has not
// built, so it has nothing running: a created peer's work does not outlive its process,
// and a task of one is lost on a resume without building it. It is not built for this,
// so one that cannot be is closed too. The caller holds c.mu, which is given back.
func (c *peerSet) closeUnbuilt(ctx context.Context, name string) (agenttool.Result, error) {
	delete(c.defs, name)
	delete(c.failed, name)
	delete(c.lost, name)
	if c.closingNames == nil {
		c.closingNames = map[string]bool{}
	}
	c.closingNames[name] = true
	c.mu.Unlock()
	c.recordClosed(ctx, name)
	c.mu.Lock()
	delete(c.closingNames, name)
	c.mu.Unlock()
	return text(fmt.Sprintf("Closed the peer %s.", name)), nil
}

// leftNote is what is said of the commands the peer called name left
// running, "" for none.
func (c *peerSet) leftNote(ctx context.Context, name string) string {
	if !c.leftRunning(ctx, name) {
		return ""
	}
	return "A command it left running goes on until it is stopped or the session ends, and nobody is told of its end: read it in `tasks`."
}

// withLeft is err, the end of a message to the peer called name, with
// what is said of the commands it left running.
func (c *peerSet) withLeft(ctx context.Context, name string, err error) error {
	if note := c.leftNote(ctx, name); err != nil && note != "" {
		return fmt.Errorf("%w\n%s", err, note)
	}
	return err
}

// leftRunning says whether a command that the peer called name started is
// still running, of a tool the loop holds: one its tasks lists.
func (c *peerSet) leftRunning(ctx context.Context, name string) bool {
	holds := func(tool string) bool { _, ok := c.env.Tool(tool); return ok }
	if nestedKey(c.key) {
		n := c.noteOf()
		held := slices.Concat(n.held, n.holder.Tools())
		holds = func(tool string) bool { return slices.Contains(held, tool) }
	}
	return slices.ContainsFunc(c.env.SharedTasks(ctx, holds), func(t extension.SharedTask) bool {
		if t.Agent != name {
			return false
		}
		select {
		case <-t.Task.Done():
			return false
		default:
			return true
		}
	})
}

// atWork says the peer has a run going, a message on its way to it or a task held.
func (p *peer) atWork() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.live.Load() > 0 || p.talking()
}

// talking says a message to the peer holds its turn, is in flight or has a task of it
// held. The caller holds p.mu.
func (p *peer) talking() bool {
	for _, ch := range p.turns {
		if len(ch) > 0 {
			return true
		}
	}
	return len(p.flights) > 0 || len(p.since) > 0
}

// beginClose marks the peer closing, which no send gets past, unless it is working and
// force is not set, or a close has begun. It says whether the peer was working. The
// check and the mark are made under the lock a send takes its turn under (turn), so a
// send that took its turn is seen here and one that did not is refused there.
func (p *peer) beginClose(force bool) (working bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closing.Load() {
		return false, errors.New("is being closed already")
	}
	if working = p.talking(); working && !force {
		return false, errors.New("is still working: wait for it or cancel its task")
	}
	p.closing.Store(true)
	return working, nil
}

// putBack returns a peer whose close was refused to the set as it was: it takes
// messages again, and its runs may start.
func (c *peerSet) putBack(p *peer) {
	p.mu.Lock()
	if p.stop.Err() != nil {
		p.stop, p.endRuns = context.WithCancel(context.Background())
	}
	p.mu.Unlock()
	p.closing.Store(false)
	c.mu.Lock()
	delete(c.closingNames, p.name)
	if c.peers[p.name] == nil {
		c.peers[p.name] = p
	}
	c.mu.Unlock()
}

// stopCtx is the context that ends the peer's runs.
func (p *peer) stopCtx() context.Context {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stop
}

// cutRuns cuts the peer's runs.
func (p *peer) cutRuns() {
	p.mu.Lock()
	end := p.endRuns
	p.mu.Unlock()
	end()
}

// closeStopWait is how long a close waits for the peer's runs and tasks to end after
// it cancelled them.
var closeStopWait = 5 * time.Second

// cancelWork cancels the tasks of the main agent's that mirror the peer's work
// and cuts its runs, and waits for them to end, at most closeStopWait: false says they
// had not (or ctx ended).
func (c *peerSet) cancelWork(ctx context.Context, p *peer) bool {
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeStopWait)
	defer cancel()
	for _, m := range c.mirrored() {
		if m.peer == p.name && m.loop == c.key {
			_ = m.task.Cancel(wctx)
		}
	}
	p.mu.Lock()
	flights := make([]*flight, 0, len(p.flights))
	for _, f := range p.flights {
		flights = append(flights, f)
	}
	p.mu.Unlock()
	for _, f := range flights {
		_ = f.task.Cancel(wctx)
	}
	p.cutRuns()
	for p.atWork() {
		select {
		case <-wctx.Done():
			return false
		case <-time.After(20 * time.Millisecond):
		case <-ctx.Done():
			return false
		}
	}
	return true
}

// finishClose ends what is left of a peer that is out of the set: its executor, the
// loops its conversations were, and its record, which says it was closed.
func (c *peerSet) finishClose(ctx context.Context, p *peer) {
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeWait)
	defer cancel()
	p.mu.Lock()
	labels := make([]string, 0, len(p.contexts))
	for l := range p.contexts {
		labels = append(labels, l)
	}
	p.mu.Unlock()
	for _, l := range labels {
		c.endLoop(wctx, c.ownerOf(p.choose(l)))
	}
	if p.exec != nil {
		wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeWait)
		defer cancel()
		if err := p.exec.Close(wctx); err != nil {
			c.env.Log("peer %s: ending it after it was closed: %v", p.name, err)
		}
	}
	c.recordClosed(ctx, p.name)
}

// recordClosed notes that the peer name is closed: the next of the name is of the next
// generation, and a resumed session has no such peer.
func (c *peerSet) recordClosed(ctx context.Context, name string) {
	c.mu.Lock()
	if c.closed == nil {
		c.closed = map[string]int{}
	}
	c.closed[name]++
	c.mu.Unlock()
	if rec, _ := c.where(ctx); rec != nil {
		if _, err := rec.Annotate(context.WithoutCancel(ctx), PeerNS, Definition{Name: name, Closed: true}); err != nil {
			c.env.Log("peer %s: recording that it was closed: %v; a resumed session finds it again", name, err)
		}
	}
}
