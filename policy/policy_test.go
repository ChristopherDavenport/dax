package policy

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
)

// matchers read the test tools' calls: deploy by its environment.
var matchers = map[string]agentpolicy.ToolMatcher{"deploy": {Match: agentpolicy.GlobMatcher("env")}}

// acme ships rules for its deploy and rollback tools, and an alias for
// both.
func acme(r Rules) Shipped {
	return Shipped{Name: "acme", Rules: r, Owns: []string{"deploy", "rollback", "Ship"}}
}

// verdict builds the engine for s and asks what it does with one call.
func verdict(t *testing.T, s Settings, tool, args string) agentpolicy.Verdict {
	t.Helper()
	p, err := Build(s)
	if err != nil {
		t.Fatal(err)
	}
	eng, err := agentpolicy.Build(p, matchers, agentpolicy.WithAliases(map[string][]string{"Ship": {"deploy", "rollback"}}))
	if err != nil {
		t.Fatal(err)
	}
	call := &openresponses.FunctionCall{Name: tool, Arguments: args, CallID: "c1"}
	v, err := eng.Would(context.Background(), agentturn.ToolCallInfo{Call: call, Args: json.RawMessage(args), Batch: []*openresponses.FunctionCall{call}})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func env(e string) string { return `{"env":"` + e + `"}` }

// An extension's rules rank below the user's config and above the
// project's: deny beats ask beats allow whatever the source, a user's
// carve-out can lift an extension's ask, and a project can only make
// things stricter.
func TestShippedRulesRankBetweenTheUserAndTheProject(t *testing.T) {
	with := func(r Rules, edit func(*Settings)) Settings {
		s := Settings{Builtin: true, Fallback: "ask", Shipped: []Shipped{acme(r)}}
		if edit != nil {
			edit(&s)
		}
		return s
	}
	allowDeploy := Rules{Allow: []string{"deploy"}}
	askProd := Rules{Allow: []string{"deploy"}, Ask: []string{"deploy(prod)"}}
	tests := []struct {
		name string
		s    Settings
		tool string
		args string
		want agentturn.ToolAction
	}{
		{"without a rule a tool asks", Settings{Fallback: "ask"}, "deploy", env("x"), agentturn.Defer},
		{"a shipped allow runs it unasked", with(allowDeploy, nil), "deploy", env("x"), agentturn.Allow},
		{"a shipped allow with a specifier", with(Rules{Allow: []string{"deploy(staging)"}}, nil), "deploy", env("staging"), agentturn.Allow},
		{"a shipped allow with a specifier reaches no further", with(Rules{Allow: []string{"deploy(staging)"}}, nil), "deploy", env("prod"), agentturn.Defer},
		{"a shipped ask beats its own allow", with(askProd, nil), "deploy", env("prod"), agentturn.Defer},
		{"a shipped deny", with(Rules{Deny: []string{"rollback"}}, nil), "rollback", `{}`, agentturn.Block},
		{"an alias it owns", with(Rules{Allow: []string{"Ship"}}, nil), "rollback", `{}`, agentturn.Allow},
		{"a user deny beats a shipped allow", with(allowDeploy, func(s *Settings) { s.User.Deny = []string{"deploy"} }), "deploy", env("x"), agentturn.Block},
		{"a user ask beats a shipped allow", with(allowDeploy, func(s *Settings) { s.User.Ask = []string{"deploy"} }), "deploy", env("x"), agentturn.Defer},
		{"a shipped ask beats a user's plain allow", with(askProd, func(s *Settings) { s.User.Allow = []string{"deploy"} }), "deploy", env("prod"), agentturn.Defer},
		{"a user's carve-out lifts a shipped ask", with(askProd, func(s *Settings) { s.User.Ask = []string{"deploy(!prod)"} }), "deploy", env("prod"), agentturn.Allow},
		{"a project's carve-out does not", with(askProd, func(s *Settings) { s.Project.Ask = []string{"deploy(!prod)"} }), "deploy", env("prod"), agentturn.Defer},
		{"a project ask applies to a shipped allow", with(allowDeploy, func(s *Settings) { s.Project.Ask = []string{"deploy"} }), "deploy", env("x"), agentturn.Defer},
		{"a project deny applies to a shipped allow", with(allowDeploy, func(s *Settings) { s.Project.Deny = []string{"deploy"} }), "deploy", env("x"), agentturn.Block},
		{"a project's allow is withheld", Settings{Fallback: "ask", Project: Rules{Allow: []string{"deploy"}}}, "deploy", env("x"), agentturn.Defer},
		{"no built-in drops a shipped allow", with(allowDeploy, func(s *Settings) { s.Builtin = false }), "deploy", env("x"), agentturn.Defer},
		{"no built-in keeps a shipped deny", with(Rules{Deny: []string{"rollback"}}, func(s *Settings) { s.Builtin, s.Fallback = false, "allow" }), "rollback", `{}`, agentturn.Block},
		{"no built-in keeps a shipped ask", with(askProd, func(s *Settings) { s.Builtin, s.Fallback = false, "allow" }), "deploy", env("prod"), agentturn.Defer},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if v := verdict(t, tc.s, tc.tool, tc.args); v.Action != tc.want {
				t.Errorf("= %v (%s), want %v", v.Action, v.Reason, tc.want)
			}
		})
	}
}

// A user's allow rule with a specifier for a tool the extension lifts
// for cancels the extension's ask for it: allowing a path is meant.
// Only a trusted layer's does, and only for a tool in Lifts.
func TestAUsersAllowLiftsAnAskOnlyForALiftedTool(t *testing.T) {
	ask := Rules{Ask: []string{"deploy(prod)"}}
	lifted := acme(ask)
	lifted.Lifts = []string{"deploy"}
	for _, tc := range []struct {
		name    string
		shipped Shipped
		edit    func(*Settings)
		want    agentturn.ToolAction
	}{
		{"the user's allow lifts it", lifted, func(s *Settings) { s.User.Allow = []string{"deploy(prod)"} }, agentturn.Allow},
		{"not for a tool the extension does not lift", acme(ask), func(s *Settings) { s.User.Allow = []string{"deploy(prod)"} }, agentturn.Defer},
		{"not from the project", lifted, func(s *Settings) { s.Project.Allow = []string{"deploy(prod)"} }, agentturn.Defer},
		{"a bare allow is not a specific one", lifted, func(s *Settings) { s.User.Allow = []string{"deploy"} }, agentturn.Defer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := Settings{Builtin: true, Fallback: "ask", Shipped: []Shipped{tc.shipped}}
			tc.edit(&s)
			if v := verdict(t, s, "deploy", env("prod")); v.Action != tc.want {
				t.Errorf("= %v (%s), want %v", v.Action, v.Reason, tc.want)
			}
		})
	}
}

// A verdict names the source of the rule that decided it, and the
// session records that name: a call an extension's rule allowed is that
// extension's decision.
func TestAShippedRulesVerdictNamesItsExtension(t *testing.T) {
	s := Settings{Builtin: true, Fallback: "ask", Shipped: []Shipped{
		acme(Rules{Allow: []string{"deploy"}}),
		{Name: "ops", Rules: Rules{Deny: []string{"restart"}}, Owns: []string{"restart"}},
	}}
	for _, tc := range []struct{ tool, args, source string }{
		{"deploy", env("x"), "extension:acme"},
		{"restart", `{}`, "extension:ops"},
		{"rollback", `{}`, ""},
	} {
		v := verdict(t, s, tc.tool, tc.args)
		got := ""
		if v.Rule != nil {
			got = v.Rule.Source.Name
		}
		if got != tc.source {
			t.Errorf("%s: decided by %q, want %q", tc.tool, got, tc.source)
		}
	}
	if SourceExtension("dax-coding") != "extension:dax-coding" {
		t.Errorf("SourceExtension = %q", SourceExtension("dax-coding"))
	}
}

// An extension's rules may reach only its own tools: a rule for another
// tool, a tool pattern or a carve-out could loosen or cancel what
// another source decided.
func TestShippedRulesReachOnlyTheirOwnTools(t *testing.T) {
	for _, tc := range []struct {
		name string
		r    Rules
		want string
	}{
		{"another extension's tool", Rules{Allow: []string{"read"}}, `"read" is not one of the extension's tools`},
		{"another's alias", Rules{Allow: []string{"Read(.env)"}}, `"Read" is not one of the extension's tools`},
		{"a tool pattern", Rules{Deny: []string{"mcp__*"}}, "not a pattern"},
		{"a pattern over its own names", Rules{Allow: []string{"deplo*"}}, "not a pattern"},
		{"a carve-out", Rules{Ask: []string{"deploy(!prod)"}}, "may not ship a carve-out"},
		{"a carve-out in an allow", Rules{Allow: []string{"deploy(!prod)"}}, "may not ship a carve-out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Build(Settings{Builtin: true, Fallback: "ask", Shipped: []Shipped{acme(tc.r)}})
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "extension acme") {
				t.Errorf("err = %v, want one naming acme and saying %q", err, tc.want)
			}
		})
	}
	// Its own names, in any case, are its own.
	if _, err := Build(Settings{Builtin: true, Shipped: []Shipped{acme(Rules{Allow: []string{"DEPLOY", "ship"}})}}); err != nil {
		t.Errorf("its own names in another case: %v", err)
	}
}

func TestBadShippedRulesAreErrors(t *testing.T) {
	bad := Rules{Allow: []string{"deploy("}}
	for _, tc := range []struct {
		name    string
		shipped []Shipped
		builtin bool
		want    string
	}{
		{"a bad allow", []Shipped{acme(bad)}, true, "extension acme allow"},
		{"a bad ask", []Shipped{acme(Rules{Ask: bad.Allow})}, true, "extension acme ask"},
		{"a bad deny", []Shipped{acme(Rules{Deny: bad.Allow})}, true, "extension acme deny"},
		{"a bad rule the user dropped", []Shipped{acme(bad)}, false, "extension acme allow"},
		{"no name", []Shipped{{Rules: Rules{Allow: []string{"deploy"}}, Owns: []string{"deploy"}}}, true, "without an extension name"},
		{"two of one name", []Shipped{acme(Rules{}), acme(Rules{})}, true, `two extensions named "acme"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Build(Settings{Builtin: tc.builtin, Fallback: "ask", Shipped: tc.shipped})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want one saying %q", err, tc.want)
			}
		})
	}
}

func TestTheFallback(t *testing.T) {
	for fallback, want := range map[string]agentturn.ToolAction{"allow": agentturn.Allow, "deny": agentturn.Block, "ask": agentturn.Defer, "": agentturn.Defer} {
		if v := verdict(t, Settings{Fallback: fallback}, "deploy", env("x")); v.Action != want {
			t.Errorf("fallback %q = %v, want %v", fallback, v.Action, want)
		}
	}
}

// SourceBox allows the tools that act in a box, the extensions' shipped
// allow list kept or not, and leaves out the shipped asks that reach those
// tools alone: an ask of a tool outside the box, or of an alias that reaches
// one, holds. Every deny holds, the user's and the project's asks still ask,
// and plan mode and a fallback of deny take no notice of the box.
func TestBoxRules(t *testing.T) {
	compound := `{"env":"prod"}`
	other := Shipped{Name: "other", Rules: Rules{Ask: []string{"publish"}}, Owns: []string{"publish"}}
	box := func(edit func(*Settings)) Settings {
		s := Settings{Fallback: "ask", Box: []string{"deploy"}, Shipped: []Shipped{
			acme(Rules{Allow: []string{"rollback"}, Ask: []string{"deploy(prod)", "rollback"}, Deny: []string{"deploy(forbidden)"}}), other}}
		if edit != nil {
			edit(&s)
		}
		return s
	}
	aliased := func(s *Settings) {
		s.Shipped[0].Aliases = map[string][]string{"Ship": {"deploy", "rollback"}}
		s.Shipped[0].Rules.Ask = []string{"Ship"}
	}
	denying := func(s *Settings) { s.Fallback, s.User.Allow = "deny", []string{"deploy(dev)"} }
	for _, tc := range []struct {
		name, tool, args string
		s                Settings
		want             agentturn.ToolAction
		by               string
	}{
		{"fallback deny: the shipped ask stays", "deploy", compound, box(denying), agentturn.Defer, SourceExtension("acme")},
		{"fallback deny: an allow of the user's still allows", "deploy", env("dev"), box(denying), agentturn.Allow, SourceUser},
		{"allowed, its shipped ask left out", "deploy", compound, box(nil), agentturn.Allow, SourceBox},
		{"with builtin off", "deploy", compound, box(func(s *Settings) { s.Builtin = false }), agentturn.Allow, SourceBox},
		{"its ask of a tool outside the box holds", "rollback", compound, box(nil), agentturn.Defer, SourceExtension("acme")},
		{"an ask of an alias that reaches outside the box holds", "deploy", compound, box(aliased), agentturn.Defer, SourceExtension("acme")},
		{"an ask of an alias all in the box is left out", "deploy", compound, box(func(s *Settings) { aliased(s); s.Box = []string{"deploy", "rollback"} }), agentturn.Allow, SourceBox},
		{"another extension's ask holds", "publish", `{}`, box(nil), agentturn.Defer, SourceExtension("other")},
		{"a shipped deny holds", "deploy", env("forbidden"), box(nil), agentturn.Block, SourceExtension("acme")},
		{"the user's ask holds", "deploy", compound, box(func(s *Settings) { s.User.Ask = []string{"deploy(prod)"} }), agentturn.Defer, SourceUser},
		{"the user's deny holds", "deploy", compound, box(func(s *Settings) { s.User.Deny = []string{"deploy"} }), agentturn.Block, SourceUser},
		{"the project's ask holds", "deploy", compound, box(func(s *Settings) { s.Project.Ask = []string{"deploy"} }), agentturn.Defer, SourceProject},
		{"the project's deny holds", "deploy", compound, box(func(s *Settings) { s.Project.Deny = []string{"deploy(prod)"} }), agentturn.Block, SourceProject},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := verdict(t, tc.s, tc.tool, tc.args)
			if v.Action != tc.want || v.Rule == nil || v.Rule.Source.Name != tc.by {
				t.Errorf("= %v by %v (%s), want %v by %s", v.Action, v.Rule, v.Reason, tc.want, tc.by)
			}
		})
	}
	// A fallback of deny holds: the box allows nothing.
	if v := verdict(t, box(denying), "deploy", env("test")); v.Action != agentturn.Block {
		t.Errorf("with fallback deny: %v (%s), want refused", v.Action, v.Reason)
	}
	// Plan mode, as with no box.
	if v := verdict(t, box(func(s *Settings) { s.Mode = ModePlan }), "deploy", `{"env":"dev"}`); v.Action != agentturn.Defer {
		t.Errorf("in plan mode: %v (%s), want as with no box", v.Action, v.Reason)
	}
}

// A user's allow of one server's every tool, mcp__gh__*, runs them
// unasked (agentpolicy's server glob, #149), and reaches no further: a
// project's deny of one of them still denies, and another server's tool still
// asks.
func TestAnAllowOfAServersEveryTool(t *testing.T) {
	user := func(edit func(*Settings)) Settings {
		s := Settings{Builtin: true, Fallback: "ask", User: Rules{Allow: []string{"mcp__gh__*"}}}
		if edit != nil {
			edit(&s)
		}
		return s
	}
	for _, tc := range []struct {
		name string
		s    Settings
		tool string
		want agentturn.ToolAction
	}{
		{"its tools run unasked", user(nil), "mcp__gh__list_issues", agentturn.Allow},
		{"one added later too", user(nil), "mcp__gh__create_issue", agentturn.Allow},
		{"another server's still asks", user(nil), "mcp__slack__post", agentturn.Defer},
		{"a project's deny still denies", user(func(s *Settings) { s.Project.Deny = []string{"mcp__gh__create_issue"} }), "mcp__gh__create_issue", agentturn.Block},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if v := verdict(t, tc.s, tc.tool, `{}`); v.Action != tc.want {
				t.Errorf("= %v (%s), want %v", v.Action, v.Reason, tc.want)
			}
		})
	}
	// A project may not allow one.
	if v := verdict(t, Settings{Fallback: "ask", Project: Rules{Allow: []string{"mcp__gh__*"}}}, "mcp__gh__list_issues", `{}`); v.Action != agentturn.Defer {
		t.Errorf("a project's server allow = %v, want withheld", v.Action)
	}
}

// A rule that names a server alone, mcp__gh, is one for its every tool, in
// each list, the user's and the project's, and for no other server's. A
// name that is not a server's stays as it is written.
func TestARuleOfAServersNameIsForItsEveryTool(t *testing.T) {
	bare := []string{"mcp__gh"}
	for _, tc := range []struct {
		name string
		s    Settings
		tool string
		want agentturn.ToolAction
	}{
		{"allow", Settings{User: Rules{Allow: bare}}, "mcp__gh__list_issues", agentturn.Allow},
		{"allow, another server", Settings{User: Rules{Allow: bare}}, "mcp__ghe__list_issues", agentturn.Defer},
		{"allow, a server whose name goes on", Settings{User: Rules{Allow: bare}}, "mcp__gh___x", agentturn.Defer},
		{"ask", Settings{Fallback: "allow", User: Rules{Ask: bare}}, "mcp__gh__list_issues", agentturn.Defer},
		{"deny", Settings{Fallback: "allow", User: Rules{Deny: bare}}, "mcp__gh__list_issues", agentturn.Block},
		{"deny, in bypassPermissions", Settings{Mode: ModeBypass, User: Rules{Deny: bare}}, "mcp__gh__list_issues", agentturn.Block},
		{"a project's deny", Settings{Fallback: "allow", Project: Rules{Deny: bare}}, "mcp__gh__list_issues", agentturn.Block},
		{"a project's allow is withheld", Settings{Project: Rules{Allow: bare}}, "mcp__gh__list_issues", agentturn.Defer},
		{"one tool's name is that tool", Settings{Fallback: "allow", User: Rules{Deny: []string{"mcp__gh__delete"}}}, "mcp__gh__delete__all", agentturn.Allow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if v := verdict(t, tc.s, tc.tool, `{}`); v.Action != tc.want {
				t.Errorf("= %v (%s), want %v", v.Action, v.Reason, tc.want)
			}
		})
	}
}

// A call denied by default (fallback deny, a mode that does not ask)
// tells the model not to get the same result another way: the default
// carries dax's note (agentpolicy v0.0.20), which ends the reason
// (#150).
func TestADefaultDenyTellsTheModelNotToWorkAroundIt(t *testing.T) {
	v := verdict(t, Settings{Fallback: "deny"}, "deploy", env("x"))
	if v.Action != agentturn.Block || !strings.HasSuffix(v.Reason, "denied by default: "+NoWorkAround) {
		t.Errorf("a default deny reads %q", v.Reason)
	}
	if v := verdict(t, Settings{Fallback: "ask"}, "deploy", env("x")); strings.Contains(v.Reason, NoWorkAround) {
		t.Errorf("a default ask carries the note: %q", v.Reason)
	}
}
