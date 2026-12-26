package a2a

// A peer handed on (peer_create's peers): the new peer, the holder, may talk
// to peers its creator made. What is handed on is the definition and not the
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

// originals are the definitions of the peers named, which the loop hands on
// to the peer called holder: peers it created, each built if it is not, with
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
		if !slices.Contains(note.held, SendTool) {
			return nil, errors.New("peers: you cannot send to peers yourself, so you cannot give any")
		}
		level = note.level
	}
	if level >= c.env.SubagentDepth() {
		return nil, fmt.Errorf("peers: a peer of the new one would be past the depth sub-agents nest to, at most %d below the ones the main agent starts (max_subagent_depth); leave peers out", c.env.SubagentDepth())
	}
	var out []Definition
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" || slices.ContainsFunc(out, func(d Definition) bool { return d.Name == n }) {
			continue
		}
		_, given := c.handed[n]
		switch {
		case n == holder:
			return nil, fmt.Errorf("peers: %s is the peer you are creating", n)
		case given:
			return nil, fmt.Errorf("peers: you were given %s, and hand on only a peer you created", n)
		case c.reserved[n]:
			return nil, fmt.Errorf("peers: %s is an agent the user configured: a peer given %s in tools reaches it, so leave it out", n, AgentSendTool)
		case c.closingNames[n]:
			return nil, fmt.Errorf("peers: %s is being closed", n)
		}
		p, why := c.ensure(ctx, kit, n)
		switch {
		case p == nil && why != "":
			return nil, errors.New("peers: " + why)
		case p == nil:
			return nil, fmt.Errorf("peers: %q is not a peer you created", n)
		case len(p.def.Handed) > 0:
			return nil, fmt.Errorf("peers: %s was itself given peers, and such a peer cannot be handed on", n)
		case p.workspaceGone() != "":
			return nil, fmt.Errorf("peers: %s: %s", n, p.workspaceGone())
		}
		h := p.def
		h.Tools, h.ResolvedModel = p.given, p.cfg.ModelName
		h.Events, h.Generation, h.Made = nil, 0, nil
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
		if d.why == "" {
			may = append(may, d.Name+" ("+d.Description+")")
		}
	}
	if len(may) == 0 {
		return ""
	}
	return "\n\nYou may talk to these peers with " + SendTool + ": " + strings.Join(may, ", ") +
		". Each is your own: it knows nothing of your creator's conversations with a peer of that name."
}

// handedNames are the names of the peers ds defines, as peers says them.
func handedNames(ds []Definition) string {
	names := make([]string, len(ds))
	for i, d := range ds {
		names[i] = d.Name
	}
	return strings.Join(names, ", ")
}
