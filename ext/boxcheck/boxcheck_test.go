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

	"github.com/ChristopherDavenport/dax/extension"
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
	if !slices.Equal(r.Allow, []string{"check_status", "check_output", "check(check:run:*)", "check(place:*)"}) || len(r.Ask) != 0 || len(r.Deny) != 0 {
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
		// A check a project's workspace.md declares runs in the throwaway place as a
		// configured one does: the box claims place and name alone.
		{"check", []string{"place:p1", "check:run:unit"}},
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

// A run of a check derived from the project in place, which runs its code on this machine
// as the user, asks; a check from the user's own file (check:run only), a derived one in a
// box (a place, a throwaway copy) and the other two tools run unasked. A user's allow rule
// for the derived subject lifts the ask for that ecosystem alone, their deny refuses it.
// No grant is offered for the ask (a grant never answers a rule's ask): the person's
// "yes" is for the one call, and the rule is the way to say yes for good.
func TestARunOfADerivedCheckInPlaceAsks(t *testing.T) {
	derived := claiming("check", []string{"check:run:go-test", "check:derived:go"})
	file := claiming("check", []string{"check:run:lint"})
	inBox := claiming("check", []string{"place:p1", "check:run:go-test"})
	user := func(allow, deny string) policy.Settings {
		var r policy.Rules
		if allow != "" {
			r.Allow = []string{allow}
		}
		if deny != "" {
			r.Deny = []string{deny}
		}
		return policy.Settings{Builtin: true, Fallback: "ask", User: r}
	}
	for _, tc := range []struct {
		name string
		s    policy.Settings
		tool agenttool.Tool
		want agentturn.ToolAction
	}{
		{"derived in place asks", defaults, derived, agentturn.Defer},
		{"a file's check runs", defaults, file, agentturn.Allow},
		{"a derived check in a box runs", defaults, inBox, agentturn.Allow},
		{"derived: a user's allow of its ecosystem lifts the ask", user("check(check:derived:go)", ""), derived, agentturn.Allow},
		{"derived: the grant dax offers (every derived run) lifts it", user("check(check:derived:*)", ""), derived, agentturn.Allow},
		{"derived: another ecosystem's allow does not", user("check(check:derived:rust)", ""), derived, agentturn.Defer},
		{"derived: a user's deny refuses it", user("", "check(check:derived:*)"), derived, agentturn.Block},
		{"a file's check stays allowed beside a derived deny", user("", "check(check:derived:*)"), file, agentturn.Allow},
		{"status runs", defaults, claiming("check_status", []string{"check:status"}), agentturn.Allow},
		{"output runs", defaults, claiming("check_output", []string{"check:output"}), agentturn.Allow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, err := decide(t, tc.s, tc.tool)
			if err != nil || v.Action != tc.want {
				t.Errorf("%v (%s) %v, want %v", v.Action, v.Reason, err, tc.want)
			}
		})
	}
}

// The paragraph about checks is short, and is in the prompt only where the session
// has the check set.
func TestTheInstructionsAboutChecks(t *testing.T) {
	if n := len(strings.Fields(Instructions)); n >= 60 {
		t.Errorf("the instructions are %d words", n)
	}
	// Whatever Options say, the paragraph is given exactly when the session has a
	// tool of the set (the session's reading, agent.Session.systemPrompt).
	for _, o := range []Options{{}, {Offered: true}, {Local: &Local{}}} {
		x := New(o)
		if x.Instructions == "" || !x.InstructWhenBound {
			t.Errorf("options %+v: instructions %q, when bound %v", o, x.Instructions, x.InstructWhenBound)
		}
	}
}

// The ask of a derived run is the default's, not a rule's, so dax offers the person a
// grant with their "yes" (agent.Session.GrantOffer offers one only when the verdict
// names no rule): check(check:derived:*), which the first answer then holds for the
// session. No other tool is offered one.
func TestTheAskOfADerivedRunIsTheDefaultsAndOffersAGrant(t *testing.T) {
	v, err := decide(t, defaults, claiming("check", []string{"check:run:go-test", "check:derived:go"}))
	if err != nil || v.Action != agentturn.Defer || v.Rule != nil {
		t.Fatalf("verdict %v, rule %v, %v: want a default's ask naming no rule", v.Action, v.Rule, err)
	}
	fn := New(Options{}).GrantRule(extension.ToolEnv{})
	if got := fn(context.Background(), "check", nil); got != "check(check:derived:*)" {
		t.Errorf("the rule offered for check: %q", got)
	}
	if got := fn(context.Background(), "check_status", nil); got != "" {
		t.Errorf("the rule offered for check_status: %q", got)
	}
}
