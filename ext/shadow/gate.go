package shadow

import (
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// gate says which calls the judges are told of: those that a mode which
// judged calls in the person's place would send to a judge, whatever the
// config's fallback makes of them here. It names what such a mode would keep
// from the judge, and sends the rest, so that a rule nobody thought of is
// judged and not missed:
//
//   - a refusal, by a rule, a hook or the permission mode;
//   - an ask of a rule, the person's, an extension's or a project's, and of a
//     hook: it is the person's to answer in any mode. An ask for want of a
//     rule is not kept, whatever the person answers, since the judge would
//     have stood in their place;
//   - a call of a tool that only looks;
//   - delegation: making an agent, sending it work, reading and ending it;
//   - a write or an edit, which acceptEdits allows in the project and asks the
//     person about on a path that changes what runs or is trusted;
//   - a call in a workspace made for the session, or allowed because its tools
//     act in a box;
//   - a call every part of which is allowed by a rule an extension ships
//     (the commands that only look, the agent's own tasks, a skill's text)
//     or by a rule of the person's for one exact command, or one MCP tool by
//     its exact name.
type gate struct {
	reads, edits, delegates map[string]bool
	// made says a name is a workspace's made for the session.
	made func(name string) bool
}

func newGate(env extension.Env, o Options) gate {
	g := gate{reads: map[string]bool{}, edits: map[string]bool{}, delegates: map[string]bool{}, made: func(name string) bool {
		_, ok := env.Workspaces().Find(name)
		return ok
	}}
	for _, t := range env.ReadOnlyTools() {
		// An extension names bash there too, whose calls may change things. Both
		// words are the extension's, not a server's.
		if agenttool.AnnotationsOf(t).ReadOnly {
			g.reads[t.Name()] = true
		}
	}
	for _, n := range o.Delegation {
		g.delegates[n] = true
	}
	for _, e := range o.Extensions {
		for _, r := range e.ModeRules[policy.ModeAcceptEdits].Allow {
			g.edits[r] = true
		}
	}
	return g
}

// sends says whether the judges are told of the call v is about. A call has a
// verdict again when it is released or decided anew; the runner judges it once.
func (g gate) sends(v agentpolicy.Verdict) bool {
	switch {
	case v.CallID == "" || v.Grant != "" || v.Guard != "":
		return false // no call's
	case v.Action == agentturn.Block || g.reads[v.Tool] || g.edits[v.Tool] || g.delegates[v.Tool] || g.inMade(v.Tool):
		return false
	case v.Action == agentturn.Defer && !v.Held:
		return v.Rule == nil && !v.Hooked
	case v.By == agentpolicy.ByHuman && !v.Hooked:
		return false // a person's answer
	}
	// Allowed. Where nothing says what allowed it, a hook's allow say, no rule
	// is known to keep it.
	return len(v.AllowedBy) == 0 || slices.ContainsFunc(v.AllowedBy, func(a agentpolicy.Allowed) bool { return !kept(a) })
}

// inMade says the tool called name is one of a made workspace's.
func (g gate) inMade(name string) bool {
	rest, ok := strings.CutPrefix(name, mcpPrefix)
	if !ok {
		return false
	}
	server, _, ok := strings.Cut(rest, "__")
	return ok && g.made(server)
}

const mcpPrefix = "mcp__"

// kept says that what allowed a part of a call allows it in the judged mode
// too.
func kept(a agentpolicy.Allowed) bool {
	if a.Rule == nil {
		return false // the fallback
	}
	if a.Confined {
		return true
	}
	switch src := a.Rule.Source.Name; src {
	case policy.SourceBox:
		return true
	case policy.SourceUser, policy.SourceSaved, policy.SourceSession:
		exact := !strings.Contains(a.Rule.Tool, "*") && !strings.Contains(a.Rule.Spec, "*")
		return exact && (a.Rule.Spec != "" || strings.HasPrefix(a.Rule.Tool, mcpPrefix))
	default:
		return strings.HasPrefix(src, policy.SourceExtension(""))
	}
}
