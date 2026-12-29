// Package language is dax-language: language servers as tools, over
// workspace-mcp's language set (workspace-mcp/language: language_server,
// definition, references, hover, symbols, rename and diagnostics). It is off
// unless the user turns it on (the config's language_servers, --language-servers),
// since a language server runs the project's code to analyse it.
//
// Where the session's tools run in this process the extension is the library's
// set over the session's workspace (Build), whose servers end with the session's
// tools. Where an executor serves the set (`dax workspace-mcp serve
// --language-servers=...`, which the library's own command offers) the extension
// claims it: the tools arrive under their own names, decided by the same rules.
// The extension is never among the extensions a served command builds, so the two
// never offer one set.
//
// The policy decides before a call runs. The tools' facts claims name a
// subject language_server:<action>:<ecosystem>:<dir>, and a query on a server
// that is not running names the start it would make (language_server:start:...).
// The rules the extension ships allow every tool, and ask about the start of a
// server that the person's own config or flags do not name (a project's file may
// name none): one the place a session acts in serves of its own accord. A call for
// an A2A caller may start a server the person named, but ends none unasked (held).
package language

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	lang "github.com/ChristopherDavenport/workspace-mcp/language"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/toolrender"
)

// Name is the extension's name, and so its rules' source:
// extension:dax-language.
const Name = "dax-language"

// Tools are the names of the language set's tools, as the model is offered
// them and a rule names them.
var Tools = []string{"language_server", "definition", "references", "hover", "symbols", "rename", "diagnostics"}

// instructions say when to ask a language server, in the prompt of a session, and
// of the agents it makes, that has the tools.
const instructions = "To find where a symbol is defined, who calls or uses it, or what a name in the code means, use definition, references and symbols with the symbol's name, before grep and in place of it: " +
	"one call gives the source or every caller, and grep is for text, comments and files of no language server. " +
	"Ask references before you change a signature or rename, and diagnostics for what does not compile."

// Options say which language servers are on.
type Options struct {
	// Servers are the ecosystems whose servers a query or language_server
	// start may start, as language.Resolve gives them. None offers nothing.
	Servers []string
	// MaxRunning is the most servers that run at once; zero is the library's
	// default.
	MaxRunning int
	// Served says the set is served by whoever runs the tools (a box's place, an
	// executor), never built in process: the extension builds no tool, claims the
	// set where it is offered and offers nothing where it is not, so a box
	// whose place cannot serve the servers is a session without them, not one
	// that fails to start.
	Served bool
}

// Rules are the rules the extension ships: every tool runs, and a call whose
// claim names the start of a server that is not the person's own choice asks. A
// user's allow rule for language_server(language_server:start:*) (or the tool's
// own) lets that start run unasked too; their ask or deny rule holds for any.
func Rules() policy.Rules {
	var r policy.Rules
	r.Allow = append(r.Allow, Tools...)
	for _, t := range Tools {
		r.Ask = append(r.Ask, t+"("+unnamedStart+")")
	}
	return r
}

const (
	// startPrefix begins the subject of a start.
	startPrefix = "language_server:start:"
	// unnamedStart is the specifier that matches the start of a server of an
	// ecosystem Options.Servers does not name.
	unnamedStart = "language_server:start-unnamed"
)

// subjectMatcher matches a rule's specifier against a claim's subject: a
// specifier ending in :* is a prefix of it, unnamedStart a start of a server not
// among servers, and any other is the whole.
func subjectMatcher(servers []string) func(spec string, args json.RawMessage) bool {
	return func(spec string, args json.RawMessage) bool { return matches(servers, spec, args) }
}

func matches(servers []string, spec string, args json.RawMessage) bool {
	var m struct {
		Subject *string `json:"subject"`
	}
	if err := json.Unmarshal(args, &m); err != nil || m.Subject == nil {
		return false
	}
	if spec == unnamedStart {
		eco, start := strings.CutPrefix(*m.Subject, startPrefix)
		eco, _, _ = strings.Cut(eco, ":")
		return start && !slices.Contains(servers, eco)
	}
	if p, ok := strings.CutSuffix(spec, "*"); ok && strings.HasSuffix(p, ":") {
		return strings.HasPrefix(*m.Subject, p)
	}
	return *m.Subject == spec
}

// held keeps an A2A caller's calls from ending a server the person's session may
// use: a stop and a rescan ask, whatever the rules allow, and a start that would end
// one to make room is refused.
func held(ctx context.Context, env extension.Env, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
	if _, caller := env.Caller(ctx); !caller || info.Tool == nil || !slices.Contains(Tools, info.Call.Name) {
		return nil, nil
	}
	f, _, err := agenttool.FactsOf(ctx, info.Tool, info.Args)
	if err != nil {
		return nil, err
	}
	d := &agentturn.ToolDecision{By: agentpolicy.ByPolicy}
	for _, c := range f.Calls {
		switch {
		case c.Text == "language_server:make-room":
			d.Action, d.Reason = agentturn.Block, "as many language servers run as may, and a caller's call ends none to make room for another"
			return d, nil
		case c.Text == "language_server:rescan" || strings.HasPrefix(c.Text, "language_server:stop:"):
			d.Action, d.Reason = agentturn.Defer, "a caller asks to change the language servers this session uses"
		}
	}
	return d, nil
}

// New is dax-language over o. With no servers it is built by no one: the
// program leaves it out.
func New(o Options) extension.Extension {
	matchers := map[string]agentpolicy.ToolMatcher{}
	origins := map[string]toolview.Origin{}
	for _, t := range Tools {
		matchers[t] = agentpolicy.ToolMatcher{Match: subjectMatcher(o.Servers)}
		origins[t] = toolview.Workspace
	}
	x := extension.Extension{
		Name:     Name,
		Set:      extension.ToolSet{ID: lang.ID, Version: lang.Version},
		SetTools: Tools,
		Build:    o.build,
		InDir:    inDir,
		Matchers: extension.FixedMatchers(matchers),
		Policy:   Rules(),
		// A user's allow rule with a specifier, such as
		// definition(language_server:start:go:*), lifts the start's ask.
		Lifts:             Tools,
		Origins:           origins,
		Instructions:      instructions,
		InstructWhenBound: true,
		PolicyHooks: func(env extension.Env) (extension.PolicyHooks, error) {
			return extension.PolicyHooks{Decide: func(ctx context.Context, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
				return held(ctx, env, info)
			}}, nil
		},
		// The calls drawn in the terminal client, from the record alone.
		Renderers: toolrender.Language,
	}
	if o.Served {
		x.Build = nil
	}
	return x
}

// build is the set over the session's workspace, with servers of its own, which
// end with it. It holds no tool where the workspace cannot start a process, which
// a language server needs.
func (o Options) build(e toolset.Env) (toolset.Set, error) {
	p, err := lang.New(lang.Options{Enabled: o.Servers, MaxRunning: o.MaxRunning})
	if err != nil || !p.Offered(e.Workspace) {
		return toolset.Set{ID: lang.ID, Version: lang.Version}, err
	}
	return p.OwnedBuilder()(e)
}
