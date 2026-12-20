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
	wrapped := withAskText(inner, map[string]project.Named{"unit": n})
	f, ok, err := agenttool.FactsOf(context.Background(), wrapped, json.RawMessage(`{"name":"unit"}`))
	if err != nil || !ok || len(f.Calls) != 2 {
		t.Fatalf("facts %+v %v %v", f, ok, err)
	}
	if f.Calls[0].Text != "check:run:unit" {
		t.Errorf("the run subject changed: %q", f.Calls[0].Text)
	}
	text := f.Calls[1].Text
	for _, want := range []string{"check:project:0123456789abcdef", `"unit"`, "workspace.md", "[make gen]", "[go test ./...]", `[echo "a b\u202e\nx"]`} {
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
	if got := withAskText(inner, nil); got != inner {
		t.Error("a tool with no project check was wrapped")
	}
	if got := withAskText(claiming("check_status", nil), map[string]project.Named{"unit": n}); got.Name() != "check_status" {
		t.Error("another tool changed")
	}
	// Bounded: many long commands.
	var many [][]string
	for i := 0; i < 30; i++ {
		many = append(many, []string{strings.Repeat("x", 500)})
	}
	if got := ProjectText(named("big", "0123456789abcdef00", many...)); len(got) > askTotalBytes+300 || !strings.Contains(got, "more]") {
		t.Errorf("unbounded ask: %d bytes", len(got))
	}
}
