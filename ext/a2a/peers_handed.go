package a2a

// An agent handed on (agent_create's agents): the new peer, the holder, may talk
// to agents its creator reaches. One the user configured is the same agent for
// the holder (setLocked), and a message to it asks as the creator's does. Of one
// the creator made, what is handed on is the definition and not the
// running peer: the holder's set builds a peer of its own from it on first use
// (ensure), with the original's instructions, model, tools and workspace, and
// its conversations are the holder's. The definition is kept in the creator's
// record, inside the holder's own (Definition.Handed), reaches the holder's
// set by its conversations' note, and the holder never writes it.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentkit"
)

// notConfigured is why a holder does not reach a configured agent it was handed.
const notConfigured = "the user's config names no such agent now"

// originals are the agents named, as the loop hands them on
// to the peer called holder: those the user configured by name, and peers it
// created, each built if it is not, with
// the tools it was resolved to as the ones named. The caller holds c.mu.
func (c *peerSet) originals(ctx context.Context, kit *agentkit.Kit, holder string, names []string) ([]Definition, error) {
	if len(names) == 0 {
		return nil, nil
	}
	// The holder's runs are a level below this loop's, and the peers it is
	// given one below those.
	level := 0
	if nestedKey(c.key) {
		note := c.noteOf()
		if !slices.Contains(note.held, AgentSendTool) {
			return nil, errors.New("agents: you cannot send to agents yourself, so you cannot give any")
		}
		level = note.level
	}
	deep := func() error {
		if level < c.env.SubagentDepth() {
			return nil
		}
		return fmt.Errorf("agents: one the new agent is given would be past the depth sub-agents nest to, at most %d below the ones the main agent starts (max_subagent_depth); leave agents out", c.env.SubagentDepth())
	}
	var out []Definition
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" || slices.ContainsFunc(out, func(d Definition) bool { return d.Name == n }) {
			continue
		}
		if e, ok := c.configured(n); ok {
			if e.err != nil {
				return nil, errors.New("agents: " + e.notConnected())
			}
			out = append(out, Definition{Name: n, Configured: true})
			continue
		}
		if err := deep(); err != nil {
			return nil, err
		}
		_, given := c.handed[n]
		switch {
		case n == holder:
			return nil, fmt.Errorf("agents: %s is the agent you are creating", n)
		case given:
			return nil, fmt.Errorf("agents: you were given %s, and hand on only an agent you made", n)
		case c.closingNames[n]:
			return nil, fmt.Errorf("agents: %s is being closed", n)
		}
		p, why := c.ensure(ctx, kit, n)
		switch {
		case p == nil && why != "":
			return nil, errors.New("agents: " + why)
		case p == nil:
			return nil, fmt.Errorf("agents: %q is not an agent you reach", n)
		case len(p.def.Handed) > 0:
			return nil, fmt.Errorf("agents: %s was itself given agents, and such an agent cannot be handed on", n)
		case p.workspaceGone() != "":
			return nil, fmt.Errorf("agents: %s: %s", n, p.workspaceGone())
		}
		h := p.def
		h.Tools, h.ResolvedModel = p.given, p.cfg.ModelName
		h.Events, h.Generation, h.Made, h.order = nil, 0, nil, 0
		for _, t := range h.Tools {
			if _, made := c.env.Workspaces().Tool(t); made {
				h.Made = append(h.Made, t)
			}
		}
		out = append(out, h)
	}
	return out, nil
}

// handOn is h, a handed definition of the record, as the loop may hand it on
// now. A record gives no more than a hand-on does: no peers or events of h's
// own, and of its tools those the loop holds, a made workspace's dropped as an
// own definition's are. With none left, or where an own one would not be built
// again, h is not run.
func (c *peerSet) handOn(ctx context.Context, h Definition) Definition {
	if h.Configured {
		h = Definition{Name: h.Name, Configured: true}
		if _, ok := c.configured(h.Name); !ok {
			h.why = notConfigured
		}
		return h
	}
	h.Handed, h.Events = nil, nil
	h.why = h.gone()
	h.Tools = slices.DeleteFunc(slices.Clone(h.Tools), func(n string) bool {
		if slices.Contains(h.Made, strings.TrimSpace(n)) {
			return true
		}
		_, err := c.configOf(ctx, Definition{Tools: []string{n}})
		return err != nil
	})
	if len(h.Tools) == 0 {
		h.why = cmp.Or(h.why, "it no longer has any tool it was given")
	}
	return h
}

// handedNote is what a peer given ds is told of them, "" when it can talk to
// none.
func handedNote(ds []Definition) string {
	var may []string
	for _, d := range ds {
		switch {
		case d.why != "":
		case d.Configured:
			may = append(may, d.Name+" (an agent the user configured)")
		default:
			may = append(may, d.Name+" ("+d.Description+"; your own, which knows nothing of your creator's conversations with an agent of that name)")
		}
	}
	if len(may) == 0 {
		return ""
	}
	return "\n\nYou may talk to these agents with " + AgentSendTool + ": " + strings.Join(may, ", ") + "."
}

// handedNames are the names of the agents ds defines, for a text.
func handedNames(ds []Definition) string {
	names := make([]string, len(ds))
	for i, d := range ds {
		names[i] = d.Name
	}
	return strings.Join(names, ", ")
}
