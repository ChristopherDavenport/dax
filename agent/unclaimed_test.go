package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// lintSet is the set acme/lint, one tool, check, whose call answers
// "check ran" (fn).
func lintSet(toolset.Env) (toolset.Set, error) {
	return toolset.Set{ID: "acme/lint", Version: "1", Tools: []agenttool.Tool{fn("check", nil)}}, nil
}

// lintExecutor is an executor offering the standard set, which the
// session's coding extension claims, and the set acme/lint, which no
// extension claims. Its tools run in this process over dir.
func lintExecutor(t *testing.T, dir string, sets ...toolset.Builder) connect.Executor {
	t.Helper()
	x, err := connect.InProcess(toolset.Env{Workspace: localWorkspace(t, dir)}, append([]toolset.Builder{toolset.Standard(), lintSet}, sets...)...)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// A tool of a set no extension claims is named under its set's prefix,
// with each character outside [a-zA-Z0-9_-] as `_`.
func TestAnUnclaimedSetsPrefixIsItsIDWithOnlyNameCharacters(t *testing.T) {
	for _, tc := range []struct{ set, tool, want string }{
		{"acme/lint", "check", "acme_lint__check"},
		{"dax/nobody", "deploy", "dax_nobody__deploy"},
		{"workspace-mcp/standard", "read", "workspace-mcp_standard__read"},
		{"a.b c", "x", "a_b_c__x"},
		{"é/x", "y", "__x__y"},
	} {
		if got := unclaimedName(tc.set, tc.tool); got != tc.want {
			t.Errorf("%s %s: %q, want %q", tc.set, tc.tool, got, tc.want)
		}
	}
}

// A call of the prefixed tool is offered beside the standard set, which
// the coding extension claims and so keeps its own names, asks under the
// default policy, and runs in the executor under the tool's own name.
func TestAnUnclaimedToolIsOfferedUnderItsPrefixAndAsked(t *testing.T) {
	ctx := context.Background()
	model := &scripted{calls: [][2]string{{"acme_lint__check", `{}`}}}
	o := options(t, model)
	o.executor = lintExecutor(t, o.Dir)
	o.Policy = confirmPolicy(t)
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	names := toolNames(s)
	if !slices.Contains(names, "acme_lint__check") || slices.Contains(names, "check") {
		t.Fatalf("the session offers %v, want acme_lint__check and not check", names)
	}
	if !slices.Contains(names, "read") {
		t.Errorf("the coding extension's read is not offered: %v", names)
	}
	var asked []string
	if _, err := promptOn(ctx, s, "lint it", func(c *openresponses.FunctionCall, _ string) bool {
		asked = append(asked, c.Name)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(asked, []string{"acme_lint__check"}) {
		t.Errorf("asked about %v, want the unclaimed tool, which asks by default", asked)
	}
	if outs := outputs(s); len(outs) != 1 || outs[0] != "check ran" {
		t.Errorf("outputs %q, want the executor's answer to check", outs)
	}
}

// The user's rules name the prefixed tool as they name an MCP server's:
// an allow of its exact name runs it unasked, a glob in the deny list
// refuses it, and a project's allow of it is withheld, since a project's
// rules are untrusted.
func TestAUserRuleNamingAnUnclaimedToolDecidesIt(t *testing.T) {
	for _, tc := range []struct {
		name  string
		rules func(*policy.Settings)
		asked bool
		ran   bool
	}{
		{"allowed by name", func(p *policy.Settings) { p.User.Allow = []string{"acme_lint__check"} }, false, true},
		{"denied by a glob", func(p *policy.Settings) { p.User.Deny = []string{"acme_lint__*"} }, false, false},
		{"a project's allow is withheld", func(p *policy.Settings) { p.Project.Allow = []string{"acme_lint__check"} }, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			model := &scripted{calls: [][2]string{{"acme_lint__check", `{}`}}}
			o := options(t, model)
			o.executor = lintExecutor(t, o.Dir)
			p := confirmPolicy(t)
			tc.rules(p)
			o.Policy = p
			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			var asked []string
			if _, err := promptOn(ctx, s, "lint it", func(c *openresponses.FunctionCall, _ string) bool {
				asked = append(asked, c.Name)
				return true
			}); err != nil {
				t.Fatal(err)
			}
			if got := len(asked) > 0; got != tc.asked {
				t.Errorf("asked %v, want asked %v", asked, tc.asked)
			}
			outs := outputs(s)
			if len(outs) != 1 {
				t.Fatalf("outputs %q, want one", outs)
			}
			if ran := outs[0] == "check ran"; ran != tc.ran {
				t.Errorf("ran %v, want %v: output %q", ran, tc.ran, outs[0])
			}
		})
	}
}

// A tool of an unclaimed set keeps its stamp: only the standard set's
// tools are workspace-mcp's, which stamp and so have the stamp taken out
// for the person.
func TestAnUnclaimedToolKeepsItsStamp(t *testing.T) {
	args := json.RawMessage(`{"command":"ls","stamp":"plan-1"}`)
	s := &Session{}
	if got := s.unstamped("acme_lint__check", args); string(got) != string(args) {
		t.Errorf("unstamped %s, want the stamp kept: %s", got, args)
	}
}

// A tool of an unclaimed set whose prefixed name an extension owns
// refuses the session's start, and the error names both.
func TestAnUnclaimedToolNamedAsAnExtensionsRefusesStart(t *testing.T) {
	o := options(t, &scripted{})
	o.Extensions = append(o.Extensions, extension.Extension{Name: "other", Owns: []string{"acme_lint__check"}})
	o.executor = lintExecutor(t, o.Dir)
	s, err := New(context.Background(), o)
	if err == nil {
		s.Close()
		t.Fatal("the session started with two tools of one name")
	}
	for _, want := range []string{"acme_lint__check", "acme/lint", "extension other"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want it to name %q", err, want)
		}
	}
}

// Two unclaimed sets whose tools have one prefixed name refuse the
// session's start, and the error names it. Their executor names differ
// (x__y and y), so the executor takes both; the prefixes are a/b and
// a_b__x, which both give a_b__x__y.
func TestTwoUnclaimedToolsWithOnePrefixedNameRefuseStart(t *testing.T) {
	slash := func(toolset.Env) (toolset.Set, error) {
		return toolset.Set{ID: "a/b", Version: "1", Tools: []agenttool.Tool{fn("x__y", nil)}}, nil
	}
	under := func(toolset.Env) (toolset.Set, error) {
		return toolset.Set{ID: "a_b__x", Version: "1", Tools: []agenttool.Tool{fn("y", nil)}}, nil
	}
	o := options(t, &scripted{})
	o.executor = lintExecutor(t, o.Dir, slash, under)
	s, err := New(context.Background(), o)
	if err == nil {
		s.Close()
		t.Fatal("the session started with two sets' tools of one prefixed name")
	}
	if !strings.Contains(err.Error(), "a_b__x__y") {
		t.Errorf("err = %v, want it to name a_b__x__y", err)
	}
}

// namedSet is the set acme/names, one tool named tool, which answers
// "tool ran".
func namedSet(tool string) toolset.Builder {
	return func(toolset.Env) (toolset.Set, error) {
		return toolset.Set{ID: "acme/names", Version: "1", Tools: []agenttool.Tool{fn(tool, nil)}}, nil
	}
}

// An unclaimed tool's name, its set's prefix included, is checked where
// it is offered: a session whose tool would take a name the policy or a
// provider cannot take does not start, and the error names the set, the
// executor's name and the rule. A name of 64 characters is taken.
func TestAnUnclaimedToolsNameIsCheckedBeforeItIsOffered(t *testing.T) {
	prefix := unclaimedName("acme/names", "")
	for _, tc := range []struct {
		name string
		tool string
		ok   bool
	}{
		{"a star", "*", false},
		{"a dotted name", "a.b", false},
		{"65 characters with the prefix", strings.Repeat("x", 65-len(prefix)), false},
		{"64 characters with the prefix", strings.Repeat("x", 64-len(prefix)), true},
		{"an empty name", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := options(t, &scripted{})
			x, err := connect.InProcess(toolset.Env{Workspace: localWorkspace(t, o.Dir)}, toolset.Standard(), namedSet(tc.tool))
			if err != nil {
				t.Fatal(err)
			}
			o.executor = x
			s, err := New(context.Background(), o)
			if tc.ok {
				if err != nil {
					t.Fatalf("the session did not start: %v", err)
				}
				s.Close()
				return
			}
			if err == nil {
				s.Close()
				t.Fatal("the session started with a tool whose name is refused")
			}
			for _, want := range []string{"acme/names", fmt.Sprintf("%q", tc.tool), unclaimedNameRule} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("err = %v, want it to name %q", err, want)
				}
			}
		})
	}
}
