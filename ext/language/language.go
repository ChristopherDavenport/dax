// Package language is dax-language: language servers as tools, over
// workspace-mcp's language set (workspace-mcp/language: language_server,
// definition, references, hover, symbols, rename and diagnostics). It is off
// unless the user turns it on (the config's language_servers, --language-servers),
// since a language server runs the project's code to analyse it.
//
// Where the session's tools run in this process the extension builds the set
// over the session's workspace, one language.Provider for each session, whose
// servers end with the session (Env.OnClose). Where an executor serves the set
// (`dax workspace-mcp serve --language-servers=...`, which the library's own
// command offers) the extension claims it: the tools arrive under their own
// names, decided by the same rules. The extension is never among the
// extensions a served command builds, so the two never offer one set.
//
// Tools only: nothing is pushed to the model, no event and nothing attached to
// a write's result.
//
// The policy decides before a call runs. The tools' facts claims name a
// subject language_server:<action>:<ecosystem>:<dir>, and a query on a server
// that is not running names the start it would make (language_server:start:...).
// The rules the extension ships allow every tool, status, stop and rescan of
// language_server and every query on a running server, and ask about each
// start. The provider's AllowStart is then left to allow the enabled
// ecosystems: the person has answered when the call runs.
package language

import (
	"encoding/json"
	"strings"
	"sync"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"

	lang "github.com/ChristopherDavenport/workspace-mcp/language"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/tool"
	"github.com/ChristopherDavenport/dax/toolrender"
)

// Name is the extension's name, and so its rules' source:
// extension:dax-language.
const Name = "dax-language"

// Tools are the names of the language set's tools, as the model is offered
// them and a rule names them.
var Tools = []string{"language_server", "definition", "references", "hover", "symbols", "rename", "diagnostics"}

// readOnly are the tools that only look: a query returns what the server says,
// rename returns the edits and applies none. A call that would start a server
// is asked about by the extension's rules.
var readOnly = []string{"definition", "references", "hover", "symbols", "rename", "diagnostics"}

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
// claim names the start of a server asks. A user's allow rule for
// language_server(language_server:start:*) (or the tool's own) lets a start run
// unasked; their deny turns it off.
func Rules() policy.Rules {
	var r policy.Rules
	r.Allow = append(r.Allow, Tools...)
	for _, t := range Tools {
		r.Ask = append(r.Ask, t+"("+startSpec+")")
	}
	return r
}

// startSpec is the specifier that matches the subject of a start.
const startSpec = "language_server:start:*"

// subjectMatcher matches a rule's specifier against a claim's subject: a
// specifier ending in :* is a prefix of it, any other is the whole.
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

// New is dax-language over o. With no servers it is built by no one: the
// program leaves it out.
func New(o Options) extension.Extension {
	s := &state{o: o, provs: map[*tool.Files]*lang.Provider{}}
	matchers := map[string]agentpolicy.ToolMatcher{}
	origins := map[string]toolview.Origin{}
	for _, t := range Tools {
		matchers[t] = agentpolicy.ToolMatcher{Match: subjectMatcher}
		origins[t] = toolview.Workspace
	}
	x := extension.Extension{
		Name:     Name,
		Set:      extension.ToolSet{ID: lang.ID, Version: lang.Version},
		SetTools: Tools,
		Tools:    s.tools,
		ReadOnly: readOnly,
		Kit:      s.kit,
		InDir:    inDir,
		Matchers: extension.FixedMatchers(matchers),
		Policy:   Rules(),
		// A user's allow rule with a specifier, such as
		// definition(language_server:start:go:*), lifts the start's ask.
		Lifts:   Tools,
		Origins: origins,
		// The calls drawn in the terminal client, from the record alone.
		Renderers: toolrender.Language,
	}
	if o.Served {
		x.Tools, x.Kit = nil, nil
	}
	return x
}

// state is the providers of the sessions the extension's tools were built
// for, by the session's files, which one session alone holds.
type state struct {
	o     Options
	mu    sync.Mutex
	provs map[*tool.Files]*lang.Provider
}

// tools is the set built over the session's workspace, with the one
// provider of the session. It offers none where the workspace cannot start a
// process, which a language server needs.
func (s *state) tools(te extension.ToolEnv) []agenttool.Tool {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.provs[te.Files]
	if p == nil {
		var err error
		p, err = lang.New(lang.Options{Enabled: s.o.Servers, MaxRunning: s.o.MaxRunning})
		if err != nil || !p.Offered(te.Workspace) {
			return nil
		}
		s.provs[te.Files] = p
	}
	set, err := p.Builder()(toolset.Env{Workspace: te.Workspace, Files: te.Files, MaxReadBytes: te.MaxReadBytes})
	if err != nil {
		return nil
	}
	return set.Tools
}

// kit ends the session's language servers when it closes, before the
// workspace they run in.
func (s *state) kit(env extension.Env) ([]agentkit.Option, error) {
	files := env.ToolEnv().Files
	env.OnClose(func() {
		s.mu.Lock()
		p := s.provs[files]
		delete(s.provs, files)
		s.mu.Unlock()
		if p != nil {
			p.Close()
		}
	})
	return nil, nil
}
