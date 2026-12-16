package agent

// An A2A caller's conversation keeps what it loaded, and a server's name may
// mean another server by its next task, after a restart with another
// configuration. Its own record says what its names meant, its header's map
// and the entries written here, as a resumed session's does for the person's
// (movedNames). A loaded tool of a moved name is held back: the conversation
// goes on without it, and no server is started for it, until it loads the
// name again. That load is the new server's, so the held list applies only to
// what was loaded before it was written.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
)

// heldToolsKey marks a caller's run with what it goes on without (heldRun).
type heldToolsKey struct{}

// heldRun is what a caller's run goes on without: the tools held back at its
// start, but those the conversation has loaded since.
type heldRun struct {
	p    *PeerRecord
	held []string
	from string // the record's leaf at the start of the run
}

// recordedHeldTools is the member of a dax entry of a caller's conversation
// listing the tools held back from it, as they stood when it was written; the
// last one holds, but for the names loaded after it.
const recordedHeldTools = "dax:held_tools"

// loadedIn are the tools path has in force or loaded, which a conversation
// going on from it is offered and has servers started for.
func loadedIn(path []agentsession.Entry) []string {
	return append(agentkit.ToolsInForce(path), agentkit.ToolSearchLoads(path)...)
}

// current is the conversation's session as the store has it now.
func (p *PeerRecord) current(ctx context.Context) *agentsession.Session {
	if sess, err := p.s.store.Open(context.WithoutCancel(ctx), p.ID()); err == nil {
		return sess
	}
	return p.sess
}

// lastHeld is the list of the last entry of path that holds one, and the
// names a tool_search call loaded after it.
func lastHeld(path []agentsession.Entry) (held, since []string) {
	last := -1
	for i, e := range path {
		ce, ok := e.(*agentsession.CustomEntry)
		if !ok || ce.NS != contextNS {
			continue
		}
		var data struct {
			Held []string `json:"dax:held_tools"`
		}
		if json.Unmarshal(ce.Data, &data) == nil && data.Held != nil {
			held, last = data.Held, i
		}
	}
	if last < 0 {
		return nil, nil
	}
	return held, agentkit.ToolSearchLoads(path[last+1:])
}

// heldBack are the tools the conversation's record has loaded that it goes on
// without, since their server's name means another server now than in the
// record: those held back before and not loaded again since, and those found
// now. What changed, and the names as they stand now, go on the record, so
// that the next task compares with these. It returns as well the leaf the
// run starts from, after which a load is the new server's.
func (p *PeerRecord) heldBack(ctx context.Context) (held []string, from string) {
	sess := p.current(ctx)
	path := sess.Path(sess.Leaf())
	before, since := lastHeld(path)
	held = slices.DeleteFunc(slices.Clone(before), func(tool string) bool { return slices.Contains(since, tool) })
	loadedAgain := len(held) != len(before)
	recorded, err := recordedNames(sess.Header(), path)
	if err != nil {
		// Nothing then says what a name meant, so every offered one moved.
		fmt.Fprintf(warnings{}, "dax: A2A conversation in session %s: %v\n", p.ID(), err)
		recorded = nil
	}
	moved := movedNames(recorded, ServersWorkspacesOf(sess.Header()), p.s.serverNames, p.s.configured)
	// A record with no map does not say which server an offered name was.
	var another, unsaid []string
	for _, tool := range loadedIn(path) {
		server, ok := serverOfTool(tool)
		if !ok || !slices.Contains(moved, server) || slices.Contains(held, tool) {
			continue
		}
		held = append(held, tool)
		if recorded == nil && p.s.offeredNow(server) {
			unsaid = append(unsaid, view.CleanLine(tool))
		} else {
			another = append(another, view.CleanLine(tool))
		}
	}
	if len(another) > 0 {
		p.s.opts.log("[A2A conversation in session %s: goes on without %s, loaded from another server of that name, until it loads it again]", p.ID(), strings.Join(another, ", "))
	}
	if len(unsaid) > 0 {
		p.s.opts.log("[A2A conversation in session %s: goes on without %s: the record does not say which server it was; it may load it again]", p.ID(), strings.Join(unsaid, ", "))
	}
	data := map[string]any{}
	if loadedAgain || len(another) > 0 || len(unsaid) > 0 {
		// An empty list, not an absent one, ends the one before.
		data[recordedHeldTools] = append([]string{}, held...)
	}
	if names, changed := changedNames(recorded, p.s.serverNames, p.s.configured); changed {
		data[headerServerNames] = asRecorded(names)
	}
	if len(data) > 0 {
		if _, err := p.rec.Annotate(context.WithoutCancel(ctx), contextNS, data); err != nil {
			fmt.Fprintf(warnings{}, "dax: A2A conversation in session %s: recording its servers' names: %v\n", p.ID(), err)
		}
	}
	return held, p.current(ctx).Leaf()
}

// startLoaded starts the servers the conversation on ctx has a loaded tool
// of, as agentkit's StartLoaded does, but for the tools held back.
func (p *PeerRecord) startLoaded(ctx context.Context, held []string) {
	ts := p.s.Kit.ToolSearch()
	switch {
	case ts == nil:
	case len(held) == 0:
		ts.StartLoaded(ctx)
	default:
		sess := p.current(ctx)
		for _, tool := range loadedIn(sess.Path(sess.Leaf())) {
			if slices.Contains(held, tool) {
				continue
			}
			if server, ok := p.s.serverToStart(ctx, tool); ok {
				// A start that fails is said by the session (firstStarted).
				_ = p.s.startServer(ctx, server)
			}
		}
	}
}

// loadedSince are the names a tool_search call has loaded after the entry
// from of the conversation's record, from "" for all of it.
func (p *PeerRecord) loadedSince(ctx context.Context, from string) []string {
	sess := p.current(ctx)
	path := sess.Path(sess.Leaf())
	i := slices.IndexFunc(path, func(e agentsession.Entry) bool { return e.Base().ID == from })
	if from != "" && i < 0 {
		return nil
	}
	return agentkit.ToolSearchLoads(path[i+1:])
}

// withoutHeld is ts less the tools the caller's run on ctx goes on without.
// Only a tool tool_search holds back is left out: one sent whole is not
// loaded, so it could never be loaded again.
func withoutHeld(ctx context.Context, ts []agenttool.Tool) []agenttool.Tool {
	run, _ := ctx.Value(heldToolsKey{}).(heldRun)
	if len(run.held) == 0 {
		return ts
	}
	since := run.p.loadedSince(ctx, run.from)
	return slices.DeleteFunc(slices.Clone(ts), func(t agenttool.Tool) bool {
		name := t.Name()
		if !slices.Contains(run.held, name) || slices.Contains(since, name) {
			return false
		}
		_, deferred := run.p.s.heldTool(name)
		return deferred
	})
}
