package a2a

// agents, the one list of what a loop reaches: the server's words for each agent
// that is there to be used, and of each what dax knows beside them.

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agenttool"
)

const (
	// maxListed is how many created peers that are not built agents describes
	// before it names the rest alone.
	maxListed = 20
	// maxContexts is how many contexts it gives of a created peer.
	maxContexts = 5
)

// list is agents. It builds no peer.
func (c *peerSet) list(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	t, err := c.agentTool(AgentsTool)
	if err != nil {
		return agenttool.Result{}, err
	}
	there, more, err := c.listed(ctx)
	if err != nil {
		return agenttool.Result{}, err
	}
	there = slices.DeleteFunc(there, func(e *entry) bool {
		err := c.join(e)
		if err != nil {
			more = append(more, e.name+": "+err.Error())
		}
		return err != nil
	})
	res, err := t.Execute(ctx, call)
	if err != nil {
		return res, err
	}
	if len(there) == 0 && len(more) > 0 {
		res = text("") // the server's words for an empty set
	}
	for _, s := range more {
		appendText(&res, s)
	}
	return res, nil
}

// listed are the agents the loop reaches that are there to be used, and what is
// to be said beside the server's words: of a created peer, what it is at and the
// contexts to go on with, and why each other cannot be reached or that it is not
// built yet.
func (c *peerSet) listed(ctx context.Context) (there []*entry, more []string, err error) {
	for _, e := range c.reaches {
		if e.err != nil {
			more = append(more, e.notConnected())
			continue
		}
		there = append(there, e)
	}
	if err := c.open(ctx); err != nil {
		return nil, nil, err
	}
	defer c.mu.Unlock()
	for _, name := range slices.Sorted(maps.Keys(c.peers)) {
		p := c.peers[name]
		there = append(there, p.entry)
		more = append(more, p.state())
	}
	var unbuilt []Definition
	for name, d := range c.handed {
		if c.peers[name] == nil {
			unbuilt = append(unbuilt, d)
		}
	}
	unbuilt = slices.AppendSeq(unbuilt, maps.Values(c.defs))
	slices.SortFunc(unbuilt, func(a, b Definition) int { return cmp.Or(b.order-a.order, strings.Compare(a.Name, b.Name)) })
	for _, d := range unbuilt[:min(len(unbuilt), maxListed)] {
		more = append(more, d.state(c.off(), c.wakes(d), d.contexts(c.spawned)))
	}
	if rest := unbuilt[min(len(unbuilt), maxListed):]; len(rest) > 0 {
		more = append(more, fmt.Sprintf("%d more, created before those and not built in this process: %s", len(rest), handedNames(rest)))
	}
	for _, name := range slices.Sorted(maps.Keys(c.lost)) {
		more = append(more, c.lost[name])
	}
	// For a loop that may create a peer and holds types to give it.
	if types := c.eventTypes(); len(types) > 0 && c.creates && (!nestedKey(c.key) || slices.Contains(c.noteOf().has.Tools, CreateTool)) {
		more = append(more, "Event types you may give an agent: "+strings.Join(types, ", "))
	}
	return there, more, nil
}

// goOn says which contexts there are to go on with, the last begun first, of
// which busy are being worked in.
func goOn(contexts, busy []string) string {
	if len(contexts) == 0 {
		return "no context yet"
	}
	var out []string
	for _, id := range slices.Backward(contexts) {
		if len(out) == maxContexts {
			return fmt.Sprintf("its last contexts %s, and %d before them", strings.Join(out, ", "), len(contexts)-maxContexts)
		}
		if slices.Contains(busy, id) {
			id += " (working)"
		}
		out = append(out, id)
	}
	return "its contexts " + strings.Join(out, ", ")
}

// state is what agents says of a peer beside the server's words. The caller
// holds the set's mu.
func (p *peer) state() string {
	at := "idle"
	if p.atWork() {
		at = "working"
	}
	var busy []string
	for _, m := range p.c.mirrored() {
		if m.agent == p.name && m.loop == p.c.key {
			busy = append(busy, m.context)
		}
	}
	if w := p.def.Workspace; w != "" {
		at += "; " + cmp.Or(p.workspaceGone(), "in the workspace "+w)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.name + ": " + at + "; " + goOn(p.contexts, busy)
}

// state is what agents says of a peer the loop was given or the record
// defines, which this process has not built, with the events that will wake it and
// the contexts it has there; with off, why the session runs none, it will not be.
func (d Definition) state(off string, events, contexts []string) string {
	how, state := "created, in this session", "not built in this process; a message to it builds it"
	if d.given {
		how = "yours, given to you"
	} else {
		tools := "the default tools"
		if len(d.Tools) > 0 {
			tools = strings.Join(d.Tools, ", ")
		}
		if len(events) > 0 {
			tools += "; " + wokenBy + strings.Join(events, ", ")
		}
		state = fmt.Sprintf("model %s; tools %s\n  %s", cmp.Or(d.ResolvedModel, d.Model), tools, state)
	}
	switch gone := d.gone(); {
	case off != "" || d.why != "":
		state = "not run, and a message to it is refused: " + cmp.Or(off, d.why)
	case gone != "" && !d.given:
		state = "not run, and a message to it is refused: " + gone + "; " + CloseTool + " frees its name"
	}
	if len(contexts) > 0 {
		state += "; " + goOn(contexts, nil)
	}
	return d.Name + ": " + how + "\n  " + strings.TrimSpace(d.Description) + "\n  " + state
}
