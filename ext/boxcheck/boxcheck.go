// Package boxcheck is dax-check: it claims a box's checks, the set
// workspace-mcp/check (check, check_status and check_output), so the tools
// arrive under their own names and under the extension's rules. The box serves
// the set when the box host config names a check (the profile's or the host's);
// the extension builds no tool of its own, and where the executor serves no such
// set it offers nothing.
//
// A check is a plan the user wrote in the box host config, a file outside the
// project. The model names a check and never gives a plan: what runs, and what
// is laid back from the person's tree before it runs, is fixed by that file. The
// maker runs it in a throwaway place derived from the session's tree, so
// nothing a check does reaches the session's own files, and its result is for
// the tree it names. That is why the extension's rules allow all three tools: a
// call runs the user's own command line, in a copy, with no input of the
// model's but a name from the user's list. The extension asks for nothing, and a
// user's ask or deny rule for a check tool still holds.
//
// The claim of each tool is the place it acts on (place:<id>) and its own
// subject (check:run:<name>, check:status, check:output; v0.0.12 of
// workspace-mcp said check:<name> for check alone); each is decided as the
// called tool, which the bare allow covers whatever the subject.
package boxcheck

import (
	"github.com/ChristopherDavenport/agentconsole/toolview"

	"github.com/ChristopherDavenport/workspace-mcp/box"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// Name is the extension's name, and so its rules' source: extension:dax-check.
const Name = "dax-check"

// Tools are the check set's tools, as the model is offered them and a rule
// names them.
var Tools = []string{"check", "check_status", "check_output"}

// Rules are the rules the extension ships: every check tool runs unasked.
func Rules() policy.Rules {
	return policy.Rules{Allow: append([]string(nil), Tools...)}
}

// New is dax-check. Its tools are the box's check set (box.CheckSetID,
// box.CheckSetVersion), offered under their own names; check_status and
// check_output only read.
func New() extension.Extension {
	origins := map[string]toolview.Origin{}
	for _, t := range Tools {
		origins[t] = toolview.Workspace
	}
	return extension.Extension{
		Name:     Name,
		Set:      extension.ToolSet{ID: box.CheckSetID, Version: box.CheckSetVersion},
		SetTools: Tools,
		ReadOnly: []string{"check_status", "check_output"},
		Policy:   Rules(),
		Origins:  origins,
	}
}
