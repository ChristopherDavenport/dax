package boxcheck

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

	"github.com/ChristopherDavenport/dax/facts/factspolicy"
	"github.com/ChristopherDavenport/dax/policy"
)

// claiming is a tool of the check set with the claim the box gives it: the
// place the call acts on, and for check the named check. calls nil is the claim
// of no calls at all, which a place not yet made gives.
func claiming(name string, calls []string) agenttool.Tool {
	return agenttool.NewFunc(name, "a check tool", json.RawMessage(`{"type":"object"}`),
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
	ms, err := factspolicy.Matchers([]agenttool.Tool{tool}, Tools, nil, nil)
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

// The extension claims the box's check set and builds nothing of its own.
func TestDaxCheckClaimsTheCheckSet(t *testing.T) {
	x := New(Options{})
	if x.Set.ID != "workspace-mcp/check" || x.Set.Version == "" {
		t.Errorf("set %+v", x.Set)
	}
	if x.Tools != nil {
		t.Error("dax-check builds tools of its own")
	}
	if !slices.Equal(x.SetTools, []string{"check", "check_status", "check_output"}) {
		t.Errorf("SetTools %v", x.SetTools)
	}
}

// The shipped rules allow the three tools and nothing else: no ask, no deny,
// no rule for a command line (a compound bash command that happens to run a
// check's program is dax-coding's to decide, not this extension's).
func TestTheShippedRulesAllowTheThreeTools(t *testing.T) {
	r := Rules()
	if !slices.Equal(r.Allow, []string{"check", "check_status", "check_output"}) || len(r.Ask) != 0 || len(r.Deny) != 0 {
		t.Errorf("rules %+v", r)
	}
}

// Each tool, over a made place, is allowed on its claim (the place, and for
// check the name), as the box gives it; the user's deny turns a tool off, and
// without the built-in allow rules a call asks.
func TestACheckToolInAMadePlaceRunsUnasked(t *testing.T) {
	for _, tc := range []struct {
		tool  string
		calls []string
	}{
		{"check", []string{"place:p1", "check:run:test"}},
		{"check_status", []string{"place:p1", "check:status"}},
		{"check_output", []string{"place:p1", "check:output"}},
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

// Before a place is made the box's claim holds no calls at all, which the policy
// cannot evaluate in workspace-mcp v0.0.12 ("splitter returned no subjects"):
// the same defect as language_server's status. A model reaches none of it, since
// the session's place is made before the model runs, so the tools are always
// claimed with a place. This test asserts what the fix should give, an allowed
// call, and skips until then.
func TestAClaimWithNoCallsIsAllowedOnceTheLibraryIsFixed(t *testing.T) {
	v, err := decide(t, defaults, claiming("check_status", nil))
	if err != nil || strings.Contains(v.Reason, "could not be evaluated") {
		t.Skipf("workspace-mcp's claim with no calls is blocked by the policy: %v %s", err, v.Reason)
	}
	if v.Action != agentturn.Allow {
		t.Errorf("verdict %v (%s), want allowed", v.Action, v.Reason)
	}
}
