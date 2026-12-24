// Package boxfetch is dax-box: it claims the box's own fetch tool, the
// packages a box with no network needs, fetched for the project in the box by
// the place maker. The box serves it as the workspace-mcp/fetch set, so the
// extension names that set and builds no tool of its own. The person is asked
// first, since the fetch brings what the ecosystem writes back into the box,
// except in a clone box, whose tools run unasked (policy.Settings.Box).
// Where the executor serves no such set the extension offers nothing.
package boxfetch

import (
	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/workspace-mcp/box"

	"github.com/ChristopherDavenport/dax/extension"
)

// Name is the extension's name, and so its rules' source:
// extension:dax-box.
const Name = "dax-box"

// Tool is the box's fetch tool, as the executor serves it: the name the
// model is offered and the one a rule names.
const Tool = "fetch"

// New is dax-box. Its tool is the box's fetch, in the set the box serves
// (box.FetchSetID, box.FetchSetVersion), offered under its own name. It has
// no shipped rules, so fetch is asked for as any tool is, except in a clone
// box; a user's allow rule lets it run unasked elsewhere, and a user's deny
// turns it off.
func New() extension.Extension {
	return extension.Extension{
		Name: Name,
		Set:  extension.ToolSet{ID: box.FetchSetID, Version: box.FetchSetVersion},
		// An A2A caller cannot use it: its question would go to the caller,
		// another agent, and the fetch sends what the box wrote off this
		// machine, which only the person may agree to.
		PersonOnly: []string{Tool},
		// The fetch brings files into the box, so it acts in the workspace.
		Origins: map[string]toolview.Origin{Tool: toolview.Workspace},
	}
}
