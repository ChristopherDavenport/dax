package a2a

// agent_close: ends a peer the main agent created, so its name is free again. Its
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
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/extension"
)

// CloseTool ends a created peer.
const CloseTool = "agent_close"

// The subjects agent_close claims, which a rule's specifier matches as a prefix when it
// ends in ":*": agent_close(peer:close:*).
const (
	closeSubject = "peer:close:"
	dropSubject  = "peer:drop:"
	// CloseSpec is the specifier of the rule that allows closing a peer, which loses
	// nothing: no rule allows cancelling its work.
	CloseSpec = closeSubject + "*"
)

type closeArgs struct {
	Name     string `json:"name" desc:"The agent's name, as agents lists it"`
	DropWork bool   `json:"drop_work,omitempty" desc:"Close the agent even while it is working, which cancels its work. The person is asked first. Leave out to close an idle one"`
}

// closeDescription is the tool's own description.
const closeDescription = "End an agent you made with " + CreateTool + ": its conversations end, and its name is free for " + CreateTool + " again. " +
	"One that is still working is not closed: wait for it or cancel its task, or drop_work: true closes it, cancelling what it does, and the person is asked first. " +
	"A command it left running in your workspace is not stopped by the close: it goes on until it is stopped or the session ends, " +
	"and nobody is told of its end; read it in `tasks`. " +
	"An agent the user configured cannot be closed."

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

// closeArgsOf reads agent_close's arguments; a key that is name or drop_work in another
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

// closeFacts is the claim of an agent_close call: peer:close:<name>, and with drop_work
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

// closePeer is agent_close.
func (c *peerSet) closePeer(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	a, err := closeArgsOf(call.Args)
	if err != nil {
		return agenttool.Result{}, err
	}
	if err := c.ended(); err != nil {
		return agenttool.Result{}, err
	}
	if _, given := c.handed[a.Name]; given {
		return agenttool.Result{}, fmt.Errorf("the agent %s was given to you and is not yours to close: it ends when you do", a.Name)
	}
	if _, ok := c.configured(a.Name); ok {
		return agenttool.Result{}, fmt.Errorf("the agent %s is one the user configured: only one you made can be closed", a.Name)
	}
	if err := c.open(ctx); err != nil {
		return agenttool.Result{}, err
	}
	p := c.peers[a.Name]
	if p == nil {
		_, unbuilt := c.defs[a.Name]
		_, lost := c.lost[a.Name]
		if unbuilt || lost {
			return c.closeUnbuilt(ctx, a.Name)
		}
		c.mu.Unlock()
		return agenttool.Result{}, fmt.Errorf("no agent named %q: %s lists them", a.Name, AgentsTool)
	}
	// The busy check and the peer's leaving the set are one step: no send can reach
	// the peer after the check, and one that took its turn before it is seen as busy.
	working, err := p.beginClose(a.DropWork)
	if err != nil {
		c.mu.Unlock()
		return agenttool.Result{}, fmt.Errorf("the agent %s %w", a.Name, err)
	}
	delete(c.peers, a.Name)
	c.closingNames[a.Name] = true
	c.mu.Unlock()
	// A refusal puts the peer back as it was.
	refuse := func(err error) (agenttool.Result, error) {
		c.putBack(p)
		return agenttool.Result{}, err
	}
	if working {
		if !c.cancelWork(ctx, p) {
			return refuse(fmt.Errorf("the agent %s's work did not stop in time; call %s again", a.Name, CloseTool))
		}
	}
	// What it and the peers under it made is brought back first, never dropped.
	back, err := p.holder.Close(ctx)
	if err != nil {
		if back != "" {
			back += "\n"
		}
		return refuse(fmt.Errorf("%sthe agent %s stays: %w\nCall %s again to close it", back, a.Name, err, CloseTool))
	}
	p.cutRuns()
	gave := c.finishClose(ctx, p)
	c.mu.Lock()
	delete(c.closingNames, a.Name)
	c.mu.Unlock()
	out := fmt.Sprintf("Closed the agent %s.", a.Name)
	if back != "" {
		out += "\n" + back
	}
	if working {
		out += " Its running work was cancelled; what it answers from now on is discarded."
	}
	if gave != "" {
		out += " " + gave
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
	delete(c.lost, name)
	c.closingNames[name] = true
	c.mu.Unlock()
	c.recordClosed(ctx, name)
	c.mu.Lock()
	delete(c.closingNames, name)
	c.mu.Unlock()
	return text(fmt.Sprintf("Closed the agent %s.", name)), nil
}

// leftNote is what is said of the commands the peer called name left
// running, "" for none.
func (c *peerSet) leftNote(ctx context.Context, name string) string {
	if !c.leftRunning(ctx, name) {
		return ""
	}
	return "A command it left running goes on until it is stopped or the session ends, and nobody is told of its end: read it in `tasks`."
}

// leftRunning says whether a command that the peer called name started is
// still running, of a tool the loop holds: one its tasks lists.
func (c *peerSet) leftRunning(ctx context.Context, name string) bool {
	holds := func(tool string) bool { _, ok := c.env.Tool(tool); return ok }
	if nestedKey(c.key) {
		n := c.noteOf()
		held := slices.Concat(n.has.Tools, n.holder.Tools())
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

// atWork says the peer has a run going, or a message on its way to it or being
// worked on.
func (p *peer) atWork() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.live.Load() > 0 || p.working > 0
}

// beginClose marks the peer closing, which no send gets past, unless it is working and
// force is not set, or a close has begun. It says whether the peer was working. The
// check and the mark are made under the lock a send counts itself under (work), so a
// send that did is seen here and one that did not is refused there.
func (p *peer) beginClose(force bool) (working bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closing.Load() {
		return false, errors.New("is being closed already")
	}
	if working = p.working > 0; working && !force {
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

// cancelWork cancels the loop's tasks that mirror the peer's work
// and cuts its runs, and waits for them to end, at most closeStopWait: false says they
// had not (or ctx ended).
func (c *peerSet) cancelWork(ctx context.Context, p *peer) bool {
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeStopWait)
	defer cancel()
	for _, m := range c.mirrored() {
		if m.agent == p.name && m.loop == c.key {
			_ = m.task.Cancel(wctx)
		}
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

// finishClose ends what is left of a peer that is out of the set, whose work is over:
// its place among the loop's agents, its executor, the
// loops its conversations were, and its record, which says it was closed. It is what
// is said of the work it had left going at agents the user configured, which ends now.
func (c *peerSet) finishClose(ctx context.Context, p *peer) string {
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeWait)
	defer cancel()
	c.agentsMu.Lock()
	if c.link != nil {
		c.link.leave(p.entry)
	}
	c.agentsMu.Unlock()
	p.mu.Lock()
	contexts := slices.Clone(p.contexts)
	p.mu.Unlock()
	owners := make([]string, len(contexts))
	for i, id := range contexts {
		owners[i] = c.ownerOf(id)
		c.endLoop(wctx, owners[i])
	}
	ectx, end := context.WithTimeout(context.WithoutCancel(ctx), closeWait)
	defer end()
	if err := p.exec.Close(ectx); err != nil {
		c.env.Log("agent %s: ending it after it was closed: %v", p.name, err)
	}
	p.endScopes()
	c.recordClosed(ctx, p.name)
	return c.tellGiven(owners...)
}

// endScopes ends what each conversation of the peer was granted, and its folds,
// and lets go of its kit.
func (p *peer) endScopes() {
	p.mu.Lock()
	scopes := maps.Clone(p.scopes)
	p.mu.Unlock()
	for id, ctx := range scopes {
		scope := p.kit.GrantScope(ctx)
		_, err := p.kit.RevokeSkillGrants(ctx)
		if e := p.c.env.Kit().Engine(); e != nil {
			e.RevokeScope(agentpolicy.ContextWithGrantScope(ctx, scope))
		}
		if cerr := p.kit.ClearCompactionBudgetFor(scope); !errors.Is(cerr, agentkit.ErrNoCompaction) {
			err = errors.Join(err, cerr)
		}
		if err != nil {
			p.c.env.Log("agent %s: ending what its context %s was granted: %v", p.name, id, err)
		}
	}
	_ = p.kit.Close()
}

// recordClosed notes that the peer name is closed: the next of the name is of the next
// generation, and a resumed session has no such peer.
func (c *peerSet) recordClosed(ctx context.Context, name string) {
	c.mu.Lock()
	c.closed[name]++
	c.mu.Unlock()
	if rec, _ := c.where(); rec != nil {
		if _, err := rec.Annotate(context.WithoutCancel(ctx), PeerNS, Definition{Name: name, Closed: true}); err != nil {
			c.env.Log("agent %s: recording that it was closed: %v; a resumed session finds it again", name, err)
		}
	}
}
