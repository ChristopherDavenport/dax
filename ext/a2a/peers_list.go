package a2a

// agents, the one list of what a loop reaches: the server's words, and what dax
// knows beside them.

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agenttool"
)

// list is agents. It builds no peer.
func (c *peerSet) list(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	t, err := c.agentTool(ctx, AgentsTool)
	if err != nil {
		return agenttool.Result{}, err
	}
	res, err := t.Execute(ctx, call)
	if err != nil {
		return res, err
	}
	var more []string
	for _, e := range c.reaches {
		if e.err != nil {
			more = append(more, e.notConnected())
		}
	}
	c.mu.Lock()
	for _, name := range slices.Sorted(maps.Keys(c.defs)) {
		switch d, p := c.defs[name], c.peers[name]; {
		case p != nil && p.workspaceGone() != "":
			more = append(more, name+" takes no message: "+p.workspaceGone())
		case p == nil && c.unrun(d) != "":
			more = append(more, name+" is not run, and a message to it is refused: "+c.unrun(d))
		case d.given:
			more = append(more, name+" was given to you: it is your own, and not yours to close")
		}
	}
	none := len(c.defs) == 0 && !slices.ContainsFunc(c.reaches, func(e *entry) bool { return e.err == nil })
	c.mu.Unlock()
	// For a loop that may create a peer and holds types to give it.
	if types := c.eventTypes(); len(types) > 0 && c.creates && (!nestedKey(c.key) || slices.Contains(c.noteOf().has.Tools, CreateTool)) {
		more = append(more, "Event types you may give an agent: "+strings.Join(types, ", "))
	}
	if none && len(more) > 0 {
		res = text("") // the server's words for an empty set
	}
	for _, s := range more {
		appendText(&res, s)
	}
	return res, nil
}
