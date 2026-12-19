// Package boxcheck is dax-check: it owns the check set, workspace-mcp/check
// (check, check_status and check_output), so the tools arrive under their own
// names and under the extension's rules, in every mode a session has them:
//
//   - In a box, the box host config's checks (the profile's and the host's) are
//     the box server's. The extension builds no tool of its own: it claims the
//     set the box serves. A check runs the plan in a throwaway place derived from
//     the session's tree, so nothing it does reaches the session's own files,
//     and its result is definitive for the tree it names.
//   - Over an executor or ssh, the checks are the other side's own
//     (`workspace-mcp serve --checks FILE` there): the extension claims the set
//     where it is served, and offers nothing where it is not.
//   - In a local session with a checks file (the config's checks_file,
//     --checks), the extension builds the set in process through the library's
//     in-place source (Options.Local). The commands run on this machine, as the
//     user, in the session's own directory, from a file the user named and that
//     lies outside the project; nothing a model can write is in the plan. The
//     checks run over files the session can write, so the result always says
//     definitive: false, with why: a pass is not proof against edits to the
//     tests or to what they run.
//
// The model names a check and never gives a plan: what runs is the user's own
// file, and the model supplies no input of its own but a name from the user's
// list. That is why the extension's rules allow all three tools without asking.
// In a box the run is in a copy; in place it is the user's own command line, as
// they would run it, and the person who wrote the file has accepted that by
// naming it (a file inside the project is refused, since the model could
// rewrite it). An ask or deny rule of the user's own for a check tool still
// holds. The claim of each tool is the place it acts on (place:<id>, in a box)
// and its own subject (check:run:<name>, check:status, check:output), each
// decided as the called tool, which the bare allow covers whatever the subject.
package boxcheck

import (
	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/ChristopherDavenport/workspace-mcp/check"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/toolrender"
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

// Local is a checks file's checks, run in place in a local session.
type Local struct {
	// Checks are the checks, validated by check.ValidateInPlace.
	Checks map[string]check.Check
	// KeptRuns is how many runs' output are kept (checkout's default, 8, when the
	// file says none); ClipBytes how much of the end of a command's output a
	// result carries, zero the library's.
	KeptRuns, ClipBytes int
	// StateDir is where the runs' output is kept, outside the project; empty is
	// check.InPlaceStateDir of the session's directory.
	StateDir string
	// OnError is told the full text of an error a result shows as a reference.
	OnError func(ref string, err error)
}

// Options say how the extension has the set. The zero value claims the set
// where an executor, a box or ssh serves it.
type Options struct {
	// Local, when set, has the extension build the set in process, in place.
	Local *Local
}

// New is dax-check. Its tools are the check set (box.CheckSetID,
// box.CheckSetVersion), offered under their own names; check_status and
// check_output only read.
func New(o Options) extension.Extension {
	origins := map[string]toolview.Origin{}
	for _, t := range Tools {
		origins[t] = toolview.Workspace
	}
	x := extension.Extension{
		Name:     Name,
		Set:      extension.ToolSet{ID: box.CheckSetID, Version: box.CheckSetVersion},
		SetTools: Tools,
		ReadOnly: []string{"check_status", "check_output"},
		Policy:   Rules(),
		Origins:  origins,
		// The calls drawn in the terminal client, from the record alone.
		Renderers: func(string) toolview.Renderers { return toolrender.Checks() },
	}
	if o.Local != nil {
		x.Tools = func(te extension.ToolEnv) []agenttool.Tool { return o.Local.tools(te) }
	}
	return x
}

// tools are the check set over the session's workspace, run in place. A
// session that cannot be given them offers none; the file was validated
// before.
func (l *Local) tools(te extension.ToolEnv) []agenttool.Tool {
	eng, err := check.NewInPlaceEngine(te.Files, l.Checks, check.InPlaceOptions{
		Dir:       te.Workspace.Descriptor().Root,
		StateDir:  l.StateDir,
		KeptRuns:  l.KeptRuns,
		ClipBytes: l.ClipBytes,
		OnError:   l.OnError,
	})
	if err != nil {
		return nil
	}
	return eng.Set().Tools
}
