package language

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentturn"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/facts/factspolicy"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/tool"
)

// engine is the engine a session with the language tools over a Go module
// would decide calls with, under settings s plus the extension's rules, its
// matchers and the tools' own facts claims. No server is started: a claim
// reads the files and the manager's state alone. The tools are for Go, and named
// are the servers the person named.
func engine(t *testing.T, s policy.Settings, named ...string) *agentpolicy.Engine {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.21\n",
		"a.go":   "package m\n\nfunc A() {}\n",
		"b.go":   "package m\n\nfunc B() { A() }\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ws, err := workspace.NewLocal(dir, tool.DefaultEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	files := tool.NewFiles(ws)
	set, err := New(Options{Servers: []string{"go"}}).Build(toolset.Env{Workspace: ws, Files: files})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { set.Close() })
	x, tools := New(Options{Servers: named}), set.Tools
	if len(tools) != len(Tools) {
		t.Fatalf("the extension built %d tools, want %d", len(tools), len(Tools))
	}
	var names []string
	for _, tl := range tools {
		names = append(names, tl.Name())
	}
	if !slices.Equal(names, Tools) {
		t.Fatalf("the set's tools are %v, the extension names %v", names, Tools)
	}
	s.Shipped = append(slices.Clone(s.Shipped), policy.Shipped{Name: x.Name, Rules: x.Policy, Owns: names, Lifts: x.Lifts})
	p, err := policy.Build(s)
	if err != nil {
		t.Fatal(err)
	}
	ms, err := factspolicy.Matchers(tools, names, nil, x.Matchers(extension.ToolEnv{}))
	if err != nil {
		t.Fatal(err)
	}
	eng, err := agentpolicy.Build(p, ms)
	if err != nil {
		t.Fatal(err)
	}
	return eng
}

func would(t *testing.T, eng *agentpolicy.Engine, tool, args string) agentpolicy.Verdict {
	t.Helper()
	call := &openresponses.FunctionCall{Name: tool, Arguments: args, CallID: "c1"}
	v, err := eng.Would(context.Background(), agentturn.ToolCallInfo{
		Call: call, Args: json.RawMessage(args), Batch: []*openresponses.FunctionCall{call},
	})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

var defaults = policy.Settings{Builtin: true, Fallback: "ask"}

// The rules as shipped: every tool runs, and a call that names the start of a
// server the person did not name asks. The rules name only the extension's own tools and no bash
// command: a compound command that runs gopls is dax-coding's to decide, and
// asks there, whatever these rules say.
func TestTheShippedRules(t *testing.T) {
	r := Rules()
	if want := strings.Fields("language_server definition references hover symbols rename diagnostics"); !slices.Equal(r.Allow, want) {
		t.Errorf("allow %v, want %v", r.Allow, want)
	}
	if len(r.Ask) != len(Tools) || r.Ask[0] != "language_server(language_server:start-unnamed)" || r.Ask[1] != "definition(language_server:start-unnamed)" {
		t.Errorf("ask %v, want each tool's start of a server not named", r.Ask)
	}
	if len(r.Deny) != 0 {
		t.Errorf("deny %v, want none", r.Deny)
	}
}

// A query on a server that is off, and that the person did not name, asks for the
// start (the claim's subject names it), a stop and a rescan of language_server run,
// and builtin: false drops the allows while the asks stay.
func TestAQueryThatStartsAServerAsksAndTheRestRuns(t *testing.T) {
	const start = `{"file":"b.go","line":3,"symbol":"A"}`
	tests := []struct {
		name       string
		s          policy.Settings
		tool, args string
		want       agentturn.ToolAction
		subject    string
	}{
		{"definition, server off", defaults, "definition", start, agentturn.Defer, "language_server:start:go:."},
		{"references, server off", defaults, "references", start, agentturn.Defer, "language_server:start:go:."},
		{"hover, server off", defaults, "hover", start, agentturn.Defer, "language_server:start:go:."},
		{"rename, server off", defaults, "rename", `{"file":"b.go","line":3,"symbol":"A","new_name":"C"}`, agentturn.Defer, "language_server:start:go:."},
		{"diagnostics of a file, server off", defaults, "diagnostics", `{"file":"a.go"}`, agentturn.Defer, "language_server:start:go:."},
		{"references by name, server off", defaults, "references", `{"symbol":"A"}`, agentturn.Defer, "language_server:start:go:."},
		{"symbols by query, server off", defaults, "symbols", `{"query":"A"}`, agentturn.Defer, "language_server:start:go:."},
		{"symbols of a file, server off", defaults, "symbols", `{"file":"a.go"}`, agentturn.Defer, "language_server:start:go:."},
		{"explicit start", defaults, "language_server", `{"action":"start","ecosystem":"go"}`, agentturn.Defer, "language_server:start:go:."},
		{"start of every server", defaults, "language_server", `{"action":"start"}`, agentturn.Defer, "language_server:start:go:."},
		{"status", defaults, "language_server", `{"action":"status"}`, agentturn.Allow, ""},
		{"stop", defaults, "language_server", `{"action":"stop","ecosystem":"go"}`, agentturn.Allow, ""},
		{"rescan", defaults, "language_server", `{"action":"rescan"}`, agentturn.Allow, ""},
		{"diagnostics of the place starts none", defaults, "diagnostics", `{}`, agentturn.Allow, ""},
		{"no builtin: a stop asks", policy.Settings{Builtin: false, Fallback: "ask"}, "language_server", `{"action":"stop","ecosystem":"go"}`, agentturn.Defer, ""},
		// The user's allow with the start's specifier lifts the ask, for the one
		// server and not for another.
		{"user allows the go start", policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{"definition(language_server:start:go:*)"}}}, "definition", start, agentturn.Allow, ""},
		{"user allows the rust start only", policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{"definition(language_server:start:rust:*)"}}}, "definition", start, agentturn.Defer, "language_server:start:go:."},
		{"a user's deny refuses the start", policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Deny: []string{"definition(language_server:start:*)"}}}, "definition", start, agentturn.Block, "language_server:start:go:."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := would(t, engine(t, tt.s, "rust"), tt.tool, tt.args)
			if v.Action != tt.want {
				t.Errorf("%s %s: %v (%s) [%s], want %v", tt.tool, tt.args, v.Action, v.Reason, v.Subject, tt.want)
			}
			if tt.subject != "" && v.Subject != tt.subject {
				t.Errorf("decided on subject %q, want %q", v.Subject, tt.subject)
			}
		})
	}
}

// Naming a server in one's own config or flags is the consent to start it; an ask
// or deny rule of the person's own still holds.
func TestAServerThePersonNamedStartsUnasked(t *testing.T) {
	rules := func(r policy.Rules) policy.Settings {
		return policy.Settings{Builtin: true, Fallback: "ask", User: r}
	}
	for _, tt := range []struct {
		name       string
		s          policy.Settings
		tool, args string
		want       agentturn.ToolAction
	}{
		{"a query", defaults, "references", `{"symbol":"A"}`, agentturn.Allow},
		{"a query of a file", defaults, "definition", `{"file":"b.go","line":3,"symbol":"A"}`, agentturn.Allow},
		{"an explicit start", defaults, "language_server", `{"action":"start","ecosystem":"go"}`, agentturn.Allow},
		{"another's start", defaults, "language_server", `{"action":"start","ecosystem":"rust"}`, agentturn.Defer},
		{"the person's ask", rules(policy.Rules{Ask: []string{"references(language_server:start:*)"}}), "references", `{"symbol":"A"}`, agentturn.Defer},
		{"the person's deny", rules(policy.Rules{Deny: []string{"references(language_server:start:go:*)"}}), "references", `{"symbol":"A"}`, agentturn.Block},
		{"no builtin rules", policy.Settings{Fallback: "ask"}, "references", `{"symbol":"A"}`, agentturn.Defer},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if v := would(t, engine(t, tt.s, "go"), tt.tool, tt.args); v.Action != tt.want {
				t.Errorf("%s %s: %v (%s) [%s], want %v", tt.tool, tt.args, v.Action, v.Reason, v.Subject, tt.want)
			}
		})
	}
}
