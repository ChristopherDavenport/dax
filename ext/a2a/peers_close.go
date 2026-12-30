package a2a

// agent_close: ends a peer the main agent created, so its name is free again. Its
// conversations end and stay on the record; the peer is not brought back by a resume.
// What is claimed to the policy are two subjects, peer:close:<name> and, with
// drop_work, peer:drop:<name>: the first is allowed unasked wherever a message to a
// created peer is, the second is asked of the person, since it cancels the peer's work.

import (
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

// dropField is the argument that has the agent's work cancelled.
const dropField = "drop_work"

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

// closeFacts is the claim of an agent_close call: peer:close:<name>, and with drop_work
// peer:drop:<name> too, every subject of which a policy must allow.
func (c *hub) closeFacts(_ context.Context, args json.RawMessage) (agenttool.Facts, error) {
	name, err := namedArg(args, nameField, dropField)
	var a struct {
		DropWork bool `json:"drop_work"`
	}
	if err = errors.Join(err, json.Unmarshal(args, &a)); err != nil {
		return agenttool.Facts{}, err
	}
	subjects := []string{closeSubject + name}
	if a.DropWork {
		subjects = append(subjects, dropSubject+name)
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

// closePeer is agent_close, which a2a-mcp carries out (end).
func (c *peerSet) closePeer(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	name, err := namedArg(call.Args, nameField, dropField)
	if err != nil {
		return agenttool.Result{}, err
	}
	t, err := c.agentTool(ctx, CloseTool)
	if err != nil {
		return agenttool.Result{}, err
	}
	on, done := c.at(ctx, &agentCall{ctx: ctx, name: name, closing: true})
	defer done()
	// A close that is begun is waited for: its end reads the call's own context.
	return t.Execute(context.WithoutCancel(on), call)
}

// def is the definition of the loop's made agent name, one with no name for none.
func (c *peerSet) def(name string) Definition {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.defs[name]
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
	p.c.mu.Lock()
	coming := slices.ContainsFunc(slices.Collect(maps.Values(p.c.calling)), func(w *agentCall) bool { return w.message && w.name == p.name })
	p.c.mu.Unlock()
	return p.live.Load() > 0 || coming ||
		slices.ContainsFunc(p.c.mirrored(), func(m *mirror) bool { return m.agent == p.name && m.loop == p.c.key })
}

// halt cuts the runs of p that go on after its tasks were cancelled, and waits for
// them, at most closeStopWait. One that does not end then leaves the peer as it was.
func (p *peer) halt(ctx context.Context) error {
	for until := time.Now().Add(closeStopWait); p.live.Load() > 0; time.Sleep(20 * time.Millisecond) {
		p.cutRuns()
		if ctx.Err() != nil || time.Now().After(until) {
			p.goesOn()
			return errors.New("its work did not stop in time")
		}
	}
	return nil
}

// goesOn has the runs of p start again after a close that did not come about.
func (p *peer) goesOn() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stop.Err() != nil {
		p.stop, p.endRuns = context.WithCancel(context.Background())
	}
}

// end is a2amcp.Made's End: a2a-mcp has cancelled the peer's tasks, waited for them,
// and lets no message to it. For agent_close it ends what is left of the peer: what
// it and the peers under it made is brought back first, never dropped, and one whose
// close fails has the peer stay; then its runs, the loops its conversations were
// and its executor. What it returns is what is to be said of that. With no call it is
// the loop or the session that ends, which ended the runs; whatever other call of the
// loop's is at the peer then. With any other call it is one that had the peer made and
// was given up before it was there: nothing ran, and what was before it is again.
func (p *peer) end(ctx context.Context) (string, error) {
	c, w := p.c, callOf(ctx)
	if w == nil || !w.closing {
		p.closeExec(ctx)
		if w != nil {
			p.cutRuns()
			p.endScopes()
			c.mu.Lock()
			defer c.mu.Unlock()
			delete(c.peers, p.name)
			if c.defs[p.name] = p.was; p.was.Name == "" {
				delete(c.defs, p.name)
			}
		}
		return "", nil
	}
	if err := p.halt(w.ctx); err != nil {
		return "", err
	}
	back, err := p.holder.Close(w.ctx)
	if err != nil {
		p.goesOn()
		if back != "" {
			back += "\n"
		}
		return "", fmt.Errorf("%s%w", back, err)
	}
	p.cutRuns()
	wctx, cancel := context.WithTimeout(ctx, closeWait)
	defer cancel()
	p.mu.Lock()
	contexts := slices.Collect(maps.Keys(p.scopes))
	p.mu.Unlock()
	owners := make([]string, len(contexts))
	for i, id := range contexts {
		owners[i] = c.ownerOf(id)
		c.endLoop(wctx, owners[i])
	}
	p.closeExec(ctx)
	p.endScopes()
	c.mu.Lock()
	delete(c.peers, p.name)
	delete(c.defs, p.name)
	c.mu.Unlock()
	said := slices.DeleteFunc([]string{back, c.tellGiven(owners...), c.leftNote(w.ctx, p.name)}, func(s string) bool { return s == "" })
	return strings.Join(said, "\n"), nil
}

// closeExec ends the peer's executor.
func (p *peer) closeExec(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, closeWait)
	defer cancel()
	if err := p.exec.Close(ctx); err != nil {
		p.c.env.Log("agent %s: ending it after it was closed: %v", p.name, err)
	}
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
