package agent

// An A2A caller's conversation keeps what it loaded, and a server's name may
// mean another server by its next task, after a restart with another
// configuration. Its own record says what its names meant, its header's map
// and the entries written here, as a resumed session's does for the person's
// (movedNames). A loaded tool of a moved name is held back from then on: the
// conversation goes on without it, and no server is started for it.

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

// heldToolsKey marks a caller's run with the tools its record had loaded
// that it goes on without (heldBack).
type heldToolsKey struct{}

// recordedHeldTools is the member of a dax entry of a caller's conversation
// listing every tool held back from it, the last entry's list holding.
const recordedHeldTools = "dax:held_tools"

// loadedIn are the tools path has in force or loaded, which a conversation
// going on from it is offered and has servers started for.
func loadedIn(path []agentsession.Entry) []string {
	return append(agentkit.ToolsInForce(path), agentkit.ToolSearchLoads(path)...)
}

// heldBack are the tools the conversation's record has loaded that it goes on
// without, since their server's name means another server now than in the
// record, those held back before among them. What it finds, and the names as
// they stand now, go on the record, so that the next task compares with
// these and a name loaded anew from here on is the new server's.
func (p *PeerRecord) heldBack(ctx context.Context) []string {
	path := p.sess.Path(p.sess.Leaf())
	var held []string
	for _, e := range path {
		ce, ok := e.(*agentsession.CustomEntry)
		if !ok || ce.NS != contextNS {
			continue
		}
		var data struct {
			Held []string `json:"dax:held_tools"`
		}
		if json.Unmarshal(ce.Data, &data) == nil && data.Held != nil {
			held = data.Held
		}
	}
	recorded, err := recordedNames(p.sess.Header(), path)
	if err != nil {
		// Nothing then says what a name meant, so every offered one moved.
		fmt.Fprintf(warnings{}, "dax: A2A conversation in session %s: %v\n", p.ID(), err)
		recorded = nil
	}
	moved := movedNames(recorded, ServersWorkspacesOf(p.sess.Header()), p.s.serverNames, p.s.configured)
	var found []string
	for _, tool := range loadedIn(path) {
		if server, ok := serverOfTool(tool); ok && slices.Contains(moved, server) && !slices.Contains(held, tool) {
			held = append(held, tool)
			found = append(found, view.CleanLine(tool))
		}
	}
	data := map[string]any{}
	if len(found) > 0 {
		data[recordedHeldTools] = held
		p.s.opts.log("[A2A conversation in session %s: goes on without %s, loaded from another server of that name]", p.ID(), strings.Join(found, ", "))
	}
	if names, changed := changedNames(recorded, p.s.serverNames, p.s.configured); changed {
		data[headerServerNames] = asRecorded(names)
	}
	if len(data) > 0 {
		if _, err := p.rec.Annotate(context.WithoutCancel(ctx), contextNS, data); err != nil {
			fmt.Fprintf(warnings{}, "dax: A2A conversation in session %s: recording its servers' names: %v\n", p.ID(), err)
		}
	}
	return held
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
		for _, tool := range loadedIn(p.sess.Path(p.sess.Leaf())) {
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

// withoutHeld is ts less the tools the caller's run on ctx goes on without.
func withoutHeld(ctx context.Context, ts []agenttool.Tool) []agenttool.Tool {
	held, _ := ctx.Value(heldToolsKey{}).([]string)
	if len(held) == 0 {
		return ts
	}
	return slices.DeleteFunc(slices.Clone(ts), func(t agenttool.Tool) bool { return slices.Contains(held, t.Name()) })
}
