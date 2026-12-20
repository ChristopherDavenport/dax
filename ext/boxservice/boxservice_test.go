package boxservice

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/facts/factspolicy"
	"github.com/ChristopherDavenport/dax/policy"
)

// claiming is a tool of the service set with the claim the box gives it.
func claiming(name string, calls []string) agenttool.Tool {
	return agenttool.NewFunc(name, "a service tool", json.RawMessage(`{"type":"object"}`),
		func(context.Context, agenttool.Call) (agenttool.Result, error) { return agenttool.Text("ran"), nil },
		agenttool.WithFacts(func(context.Context, json.RawMessage) (agenttool.Facts, error) {
			fc := []agenttool.FactCall{}
			for _, c := range calls {
				a, _ := json.Marshal(map[string]string{"subject": c})
				fc = append(fc, agenttool.FactCall{Args: a, Text: c})
			}
			return agenttool.Facts{Calls: fc}, nil
		}))
}

func decide(t *testing.T, s policy.Settings, tool agenttool.Tool) (agentpolicy.Verdict, error) {
	t.Helper()
	x := New(Options{})
	s.Shipped = append(s.Shipped, policy.Shipped{Name: x.Name, Rules: x.Policy, Owns: Tools})
	p, err := policy.Build(s)
	if err != nil {
		t.Fatal(err)
	}
	ms, err := factspolicy.Matchers([]agenttool.Tool{tool}, Tools, nil, x.Matchers(extension.ToolEnv{}))
	if err != nil {
		t.Fatal(err)
	}
	eng, err := agentpolicy.Build(p, ms)
	if err != nil {
		t.Fatal(err)
	}
	call := &openresponses.FunctionCall{Name: tool.Name(), Arguments: `{}`, CallID: "c1"}
	return eng.Would(context.Background(), agentturn.ToolCallInfo{Call: call, Args: json.RawMessage(`{}`), Batch: []*openresponses.FunctionCall{call}})
}

var defaults = policy.Settings{Builtin: true, Fallback: "ask"}

func TestDaxServiceClaimsTheServiceSet(t *testing.T) {
	x := New(Options{})
	if x.Set.ID != "workspace-mcp/service" || x.Set.Version == "" || x.Tools != nil {
		t.Errorf("set %+v, tools %v", x.Set, x.Tools != nil)
	}
	if !slices.Equal(x.SetTools, []string{"services", "service_logs", "service_restart"}) || !slices.Equal(x.ReadOnly, []string{"services", "service_logs"}) {
		t.Errorf("SetTools %v, ReadOnly %v", x.SetTools, x.ReadOnly)
	}
	r := Rules()
	if len(r.Ask) != 0 || len(r.Deny) != 0 || len(r.Allow) != 4 {
		t.Errorf("rules %+v", r)
	}
}

// Each tool, over a made place, is allowed on its claim; a user's deny turns a tool off
// (or a service's restart); without the built-in rules a call asks.
func TestAServiceToolInAMadePlaceRunsUnasked(t *testing.T) {
	for _, tc := range []struct {
		tool  string
		calls []string
	}{
		{"services", []string{"place:p1", "service:status"}},
		{"service_logs", []string{"place:p1", "service:logs:db"}},
		{"service_restart", []string{"place:p1", "service:restart:db"}},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			v, err := decide(t, defaults, claiming(tc.tool, tc.calls))
			if err != nil || v.Action != agentturn.Allow {
				t.Errorf("verdict %v %v (%s), want allowed", v.Action, err, v.Reason)
			}
			v, err = decide(t, policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Deny: []string{tc.tool}}}, claiming(tc.tool, tc.calls))
			if err != nil || v.Action != agentturn.Block {
				t.Errorf("with a user's deny: %v %v, want refused", v.Action, err)
			}
			v, err = decide(t, policy.Settings{Builtin: false, Fallback: "ask"}, claiming(tc.tool, tc.calls))
			if err != nil || v.Action != agentturn.Defer {
				t.Errorf("without builtin: %v %v, want asked", v.Action, err)
			}
		})
	}
}

// A restart's allow is by subject: a restart that claims no place of the box, or a subject
// that is not a restart's, asks; a user's deny of one service's restart refuses it.
// The rules name only the extension's own tools, so a compound bash command that happens
// to run a service's program is dax-coding's to decide, and a restart's allow does not
// reach it.
func TestARestartIsAllowedBySubject(t *testing.T) {
	for _, tc := range []struct {
		name  string
		s     policy.Settings
		calls []string
		want  agentturn.ToolAction
	}{
		{"place and subject", defaults, []string{"place:p1", "service:restart:db"}, agentturn.Allow},
		// Each claimed subject is decided by itself: the place's claim is the box's to make.
		{"subject alone", defaults, []string{"service:restart:db"}, agentturn.Allow},
		{"another subject", defaults, []string{"place:p1", "service:other:db"}, agentturn.Defer},
		{"a deny of that service", policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Deny: []string{"service_restart(service:restart:db)"}}}, []string{"place:p1", "service:restart:db"}, agentturn.Block},
		{"a deny of another service", policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Deny: []string{"service_restart(service:restart:web)"}}}, []string{"place:p1", "service:restart:db"}, agentturn.Allow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, err := decide(t, tc.s, claiming("service_restart", tc.calls))
			if err != nil || v.Action != tc.want {
				t.Errorf("%v (%s) %v, want %v", v.Action, v.Reason, err, tc.want)
			}
		})
	}
	for _, r := range Rules().Allow {
		if strings.Contains(r, "bash") {
			t.Errorf("a rule reaches bash: %q", r)
		}
	}
}

func TestTheInstructionsAboutServices(t *testing.T) {
	if n := len(strings.Fields(Instructions)); n >= 60 {
		t.Errorf("the instructions are %d words", n)
	}
	if !strings.Contains(Instructions, "only if the box configuration names them for it") {
		t.Errorf("the instructions say nothing of which checks get services: %q", Instructions)
	}
	for _, o := range []Options{{}, {Offered: true}} {
		if x := New(o); x.Instructions == "" || !x.InstructWhenBound {
			t.Errorf("options %+v: the paragraph is in the prompt only where the session has the set", o)
		}
	}
}

// How the policy combines the subjects a call claims, for rules written as tool(pattern):
// every claimed subject must be allowed by some rule, and one subject no rule covers makes
// the whole call ask. One match is not enough. (The evaluation is agentpolicy's, reached
// through factspolicy's matchers; this pins what dax gets of it for service_restart.)
func TestEveryClaimedSubjectMustBeAllowed(t *testing.T) {
	for _, tc := range []struct {
		name  string
		calls []string
		want  agentturn.ToolAction
	}{
		{"place and service", []string{"place:p1", "service:restart:db"}, agentturn.Allow},
		{"the service alone", []string{"service:restart:db"}, agentturn.Allow},
		{"a subject no rule covers", []string{"place:p1", "service:restart:db", "other:thing"}, agentturn.Defer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, err := decide(t, defaults, claiming("service_restart", tc.calls))
			if err != nil || v.Action != tc.want {
				t.Errorf("%v (%s) %v, want %v", v.Action, v.Reason, err, tc.want)
			}
		})
	}
}
