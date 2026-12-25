// Package boxcheck is dax-check: it owns the check set, workspace-mcp/check
// (check, check_status and check_output), so the tools arrive under their own
// names and under the extension's rules, in every mode a session has them:
//
//   - In a box, the box host config's checks (the profile's and the host's) are
//     the box server's. The extension builds no tool of its own: it claims the
//     set the box serves. A check runs the plan in a throwaway place derived from
//     the session's tree, so nothing it does reaches the session's own files,
//     and its result is definitive for the tree it names.
//   - Over an executor (command or URL) or ssh, the checks are the other side's own
//     (`workspace-mcp serve --checks FILE` there): the extension claims the set
//     where it is served, and offers nothing where it is not.
//   - In a local session with a checks file (the config's checks_file,
//     --checks), the extension builds the set itself through the library's
//     in-place source (Options.Local), and the session serves it as it does
//     its other tools. The commands run on this machine, as the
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
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentecosystem/project"
	"github.com/ChristopherDavenport/agentpolicy"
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

// DerivedSpec is the specifier of the subject of a run of a check derived from the
// project in place, which runs the project's own code on this machine as the user.
const DerivedSpec = "check:derived:*"

// Rules are the rules the extension ships. check_status and check_output run unasked,
// and so does a check by the subjects a run of one of the user's own file's checks
// (check:run:<name>) or a box's (place:<id>) claims. No rule names check:derived:<eco>,
// which a derived run in place adds: that subject falls to the default, which asks, and
// the person's "yes, for this session" is then offered as the grant
// check(check:derived:*) (see GrantRule), so the first answer holds. A user's allow
// check(check:derived:go) says yes for good for one ecosystem; a deny refuses. A check
// found when its directory was asked about claims check:found:<dir>:<kind> instead: it
// asks too, the grant is that subject alone, and check(check:found:*) allows them all.
func Rules() policy.Rules {
	return policy.Rules{Allow: []string{"check_status", "check_output", "check(check:run:*)", "check(place:*)"}}
}

// grantRule is the rule "yes, always" grants for a call of the extension's tools: for
// check, every derived run of a listed check (New has a project's and a found one's own);
// nothing for the tools that are never asked.
func grantRule(extension.ToolEnv) func(context.Context, string, json.RawMessage) string {
	return func(_ context.Context, tool string, _ json.RawMessage) string {
		if tool == "check" {
			return "check(" + DerivedSpec + ")"
		}
		return ""
	}
}

// subjectMatcher matches a rule's specifier against a claim's subject: a specifier that
// ends in :* is a prefix of it, any other is the whole.
func subjectMatcher(spec string, args json.RawMessage) bool {
	var m struct {
		Subject *string `json:"subject"`
	}
	if err := json.Unmarshal(args, &m); err != nil || m.Subject == nil {
		return false
	}
	if p, ok := strings.CutSuffix(spec, "*"); ok && strings.HasSuffix(p, ":") {
		return strings.HasPrefix(*m.Subject, p)
	}
	return *m.Subject == spec
}

// Instructions are what the model is told when a check set is offered: under 60 words.
const Instructions = "This project has checks: check_status lists them. Run the relevant check before you say work is done. " +
	"In a box a check judges against the person's own tests as they were when the session started; a check run here, in place, is not definitive."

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
	// Derived are the checks the session's project has by its ecosystem (go-test,
	// go-vet for a Go module), in their in-place form: the checks above of the same
	// name replace them. Their runs ask the person (Rules).
	Derived []check.Derived
	// Project are the checks the project's workspace.md files declare (the config's
	// project_file "on"), merged against the names above and Derived (project.Merge). They
	// run in place, never definitive, and each run claims check:project:<hash of its
	// file>, which no shipped rule allows: the first run asks, saying what will run, and a
	// grant is for that file's content.
	Project []project.Named
	// Find are the ecosystems ("all" for every one) whose checks are found, as Derived
	// are, when check_status is asked about a dir (check.InPlaceOptions.Find).
	Find []string

	// found is the check:found: subject each check name was claimed with (see).
	mu    sync.Mutex
	found map[string]string
}

// Options say how the extension has the set. The zero value claims the set
// where an executor, a box or ssh serves it.
type Options struct {
	// Local, when set, has the extension build the set itself, run in place.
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
		// Said when the session has the check set: a box's, an executor's or ssh's,
		// or the one the extension builds.
		Instructions:      Instructions,
		InstructWhenBound: true,
		ReadOnly:          []string{"check_status", "check_output"},
		Policy:            Rules(),
		Matchers:          extension.FixedMatchers(map[string]agentpolicy.ToolMatcher{"check": {Match: subjectMatcher}}),
		// What "yes, for this session" grants for a derived run (see Rules).
		GrantRule: grantRule,
		Origins:   origins,
		// A peer's check_status asks about its own directory.
		InDir: inDir,
		// The calls drawn in the terminal client, from the record alone.
		Renderers: func(string) toolview.Renderers { return toolrender.Checks() },
	}
	if o.Local != nil {
		x.Tools = func(te extension.ToolEnv) []agenttool.Tool { return o.Local.tools(te) }
		ps := byName(o.Local.Project)
		x.GrantRule = func(te extension.ToolEnv) func(context.Context, string, json.RawMessage) string {
			base := grantRule(te)
			return func(ctx context.Context, tool string, args json.RawMessage) string {
				if tool == "check" {
					if n, ok := ps[nameOf(args)]; ok {
						return "check(" + ProjectSubject(n) + ")"
					}
					if rule, ok := o.Local.foundRule(nameOf(args)); ok {
						return rule
					}
				}
				return base(ctx, tool, args)
			}
		}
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
		Derived:   l.Derived,
		Project:   l.Project,
		Find:      l.Find,
	})
	if err != nil {
		return nil
	}
	ps := byName(l.Project)
	tools := eng.Set().Tools
	for i, t := range tools {
		tools[i] = withAskText(t, ps, l.see)
	}
	return tools
}
