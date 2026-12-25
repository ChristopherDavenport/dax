package boxcheck

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentecosystem/project"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

func named(name, hash string, run ...[]string) project.Named {
	return project.Named{Name: name, File: project.File{Path: "workspace.md", Hash: hash}, Check: project.Check{Name: name, Run: run}}
}

// A project's check run in place claims check:project:<hash>: no shipped rule allows it, so the
// first run asks; the grant is the hash-bearing subject, so the same file's next run is allowed
// and a changed file asks again.
func TestAProjectCheckInPlaceAsksOnceForAFileContent(t *testing.T) {
	const h1, h2 = "0123456789abcdef", "fedcba9876543210"
	claim := func(h string) agenttool.Tool {
		return claiming("check", []string{"check:run:unit", "check:project:" + h})
	}
	n1 := named("unit", h1+"ffff", []string{"go", "test", "./..."})
	if got := ProjectSubject(n1); got != "check:project:"+h1 {
		t.Fatalf("subject %q", got)
	}
	x := New(Options{Local: &Local{Project: []project.Named{n1}}})
	rule := x.GrantRule(extension.ToolEnv{})(context.Background(), "check", json.RawMessage(`{"name":"unit"}`))
	if rule != "check(check:project:"+h1+")" {
		t.Fatalf("the rule a yes-always grants: %q", rule)
	}
	// The derived grant is still what a derived check's ask offers.
	if got := x.GrantRule(extension.ToolEnv{})(context.Background(), "check", json.RawMessage(`{"name":"go-test"}`)); got != "check(check:derived:*)" {
		t.Errorf("a name that is not the project's: %q", got)
	}
	granted := policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{rule}}}
	for _, tc := range []struct {
		name string
		s    policy.Settings
		h    string
		want agentturn.ToolAction
	}{
		{"first run asks", defaults, h1, agentturn.Defer},
		{"after the grant the same file does not", granted, h1, agentturn.Allow},
		{"a changed file asks again", granted, h2, agentturn.Defer},
		{"a user's deny refuses it", policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Deny: []string{"check(check:project:*)"}}}, h1, agentturn.Block},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, err := decide(t, tc.s, claim(tc.h))
			if err != nil || v.Action != tc.want {
				t.Errorf("%v (%s) %v, want %v", v.Action, v.Reason, err, tc.want)
			}
			if tc.want == agentturn.Defer && v.Rule != nil {
				t.Errorf("the ask names a rule %v, so no grant would be offered", v.Rule)
			}
		})
	}
}

// The ask says the check, the file and the commands, cleaned and bounded, and keeps the
// subject's own arguments, so every rule still matches.
func TestTheAskOfAProjectCheckSaysWhatWillRun(t *testing.T) {
	n := named("unit", "0123456789abcdef00", []string{"go", "test", "./..."}, []string{"echo", "a b\u202e\nx"})
	n.Check.Build = [][]string{{"make", "gen"}}
	inner := claiming("check", []string{"check:run:unit", "check:project:0123456789abcdef"})
	wrapped := withAskText(inner, map[string]project.Named{"unit": n}, nil)
	f, ok, err := agenttool.FactsOf(context.Background(), wrapped, json.RawMessage(`{"name":"unit"}`))
	if err != nil || !ok || len(f.Calls) != 2 {
		t.Fatalf("facts %+v %v %v", f, ok, err)
	}
	if f.Calls[0].Text != "check:run:unit" {
		t.Errorf("the run subject changed: %q", f.Calls[0].Text)
	}
	text := f.Calls[1].Text
	for _, want := range []string{"check:project:0123456789abcdef", `"unit"`, "workspace.md", "build: [make gen]", "[go test ./...]", `[echo "a b\u202e\nx"]`} {
		if !strings.Contains(text, want) {
			t.Errorf("the ask lacks %q: %s", want, text)
		}
	}
	if strings.ContainsAny(text, "\n\u202e") {
		t.Errorf("the ask holds a line break or bidi mark: %q", text)
	}
	if string(f.Calls[1].Args) != `{"subject":"check:project:0123456789abcdef"}` {
		t.Errorf("the subject's arguments changed: %s", f.Calls[1].Args)
	}
	// Not a project's check, or another tool: unchanged.
	if got := withAskText(inner, nil, nil); got != inner {
		t.Error("a tool with no project check was wrapped")
	}
	if got := withAskText(claiming("check_status", nil), map[string]project.Named{"unit": n}, nil); got.Name() != "check_status" {
		t.Error("another tool changed")
	}
}

// The ask shows everything the grant covers: the environment, the directory, a long
// argument and many commands, in full, with no cut, while under the bound.
func TestTheAskShowsTheWholeCheck(t *testing.T) {
	long := strings.Repeat("x", 1024)
	var cmds [][]string
	cmds = append(cmds, []string{"echo", long})
	for i := 1; i < 9; i++ {
		cmds = append(cmds, []string{"cmd" + strings.Repeat("y", i), "--flag=1", "a b"})
	}
	n := named("web", "0123456789abcdef00", cmds...)
	n.Dir = "web"
	n.Check.Dir = "app"
	n.Check.Env = map[string]string{"NODE_OPTIONS": "--require ./x.js", "B": "plain"}
	text, ok := ProjectAsk(n)
	if !ok {
		t.Fatalf("%d bytes are over the bound", len(text))
	}
	for _, want := range []string{`NODE_OPTIONS="--require ./x.js"`, "B=plain", "dir: web/app;", long, `[cmdyyyyyyyy --flag=1 "a b"]`} {
		if !strings.Contains(text, want) {
			t.Errorf("the ask lacks %q: %s", want, text)
		}
	}
	if strings.Contains(text, "…") || strings.Contains(text, "more]") {
		t.Errorf("the ask cuts: %s", text)
	}
	t.Log(text[:min(len(text), 300)])
}

// A check whose whole ask is over the bound is reported so, never cut.
func TestAnAskOverTheBoundIsNotMade(t *testing.T) {
	var many [][]string
	for i := 0; i < 30; i++ {
		many = append(many, []string{strings.Repeat("x", 500)})
	}
	text, ok := ProjectAsk(named("big", "0123456789abcdef00", many...))
	if ok || len(text) <= MaxAskBytes || strings.Contains(text, "…") {
		t.Errorf("ok %v, %d bytes", ok, len(text))
	}
}

// Escapes, bidi marks and line breaks in any word are written out.
func TestTheAskWritesOutControlAndBidi(t *testing.T) {
	n := named("u\x1b[31mnit\u202e", "0123456789abcdef00", []string{"echo", "\x1b[2J\u2066x\u2069\r\n", "ok"})
	n.File.Path = "a\u202eb/workspace.md"
	n.Check.Env = map[string]string{"K\x1b": "v\x07"}
	text, _ := ProjectAsk(n)
	for _, r := range text {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || (r >= 0x2066 && r <= 0x2069) || r == 0x202e {
			t.Fatalf("the ask holds %U: %q", r, text)
		}
	}
	for _, want := range []string{`\x1b[2J`, `\u2066x\u2069\r\n`, `\u202e`, `v\a`} {
		if !strings.Contains(text, want) {
			t.Errorf("the ask lacks %q: %s", want, text)
		}
	}
}

// The grant is exact: a user's own check(check:run:*) does not lift the ask of a project's
// check, and a grant of one file's hash covers neither a nested file's check nor the root
// file once it has changed.
func TestAProjectGrantCoversOneFileContentAlone(t *testing.T) {
	const root, rootChanged, nested = "0123456789abcdef", "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"
	claim := func(name, h string) agenttool.Tool {
		return claiming("check", []string{"check:run:" + name, "check:project:" + h})
	}
	asks := func(s policy.Settings, name, h string) agentturn.ToolAction {
		v, err := decide(t, s, claim(name, h))
		if err != nil {
			t.Fatal(err)
		}
		return v.Action
	}
	runAll := policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{"check(check:run:*)"}}}
	if got := asks(runAll, "unit", root); got != agentturn.Defer {
		t.Errorf("a user's check(check:run:*) lifted the ask: %v", got)
	}
	// What the ask's "always" stores for the root file's check.
	x := New(Options{Local: &Local{Project: []project.Named{named("unit", root+"ffff", []string{"go", "test"})}}})
	rule := x.GrantRule(extension.ToolEnv{})(context.Background(), "check", json.RawMessage(`{"name":"unit"}`))
	granted := policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{rule}}}
	for _, tc := range []struct {
		name, check, hash string
		want              agentturn.ToolAction
	}{
		{"the same file", "unit", root, agentturn.Allow},
		{"a nested web/workspace.md's check of the same name", "unit", nested, agentturn.Defer},
		{"a nested file's other check", "web", nested, agentturn.Defer},
		{"the root file after it changed", "unit", rootChanged, agentturn.Defer},
	} {
		if got := asks(granted, tc.check, tc.hash); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}
