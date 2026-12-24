package agent

// This file is which tools run unasked because they act in a box
// (policy.Settings.Box), and whose calls an A2A caller's floor decides
// again for it (docs/sandbox.md, "Fewer questions in a box").

import (
	"slices"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/workspace-mcp/box"
	lang "github.com/ChristopherDavenport/workspace-mcp/language"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// boxSets are the sets whose tools act in a box place and nowhere else.
var boxSets = []string{toolset.StandardID, box.CheckSetID, box.ServiceSetID, lang.ID, box.FetchSetID}

// boxTools are the tools the session's extensions bind from boxSets, where
// its place is one this program made as a clone (Workspace.Made,
// Executor.SetPlaceMode), and none anywhere else: an rw place writes the
// person's own files, and an executor's word that it is a box is not taken.
// Nothing a project or the box says adds to them.
func (o Options) boxTools(a *assembly) []string {
	if r := o.reached(); !r.made || r.placeMode != workspace.ModeClone {
		return nil
	}
	var out []string
	for _, t := range a.set.Tools() {
		if a.bound[t.Set] && slices.Contains(boxSets, t.Set) {
			out = append(out, t.Name())
		}
	}
	return out
}

// boxFloor are the tools whose decisions the box's allow can change, so an
// A2A caller's call of one is decided again without it (peerFloor): the
// box's tools, the others of an extension whose asks the box leaves out
// (policy.Build), and those held to one of these (Extension.HeldTo).
// Only these, so a caller's skill grant of any other tool stands.
func boxFloor(tools []string, shipped []policy.Shipped, exts []extension.Extension) map[string]bool {
	out := map[string]bool{}
	for _, n := range tools {
		out[n] = true
	}
	for _, sh := range shipped {
		if slices.ContainsFunc(sh.Owns, func(n string) bool { return slices.Contains(tools, n) }) {
			for _, n := range sh.Owns {
				out[n] = true
			}
		}
	}
	for _, e := range exts {
		for name, targets := range e.HeldTo {
			if slices.ContainsFunc(targets, func(t string) bool { return out[t] }) {
				out[name] = true
			}
		}
	}
	return out
}
