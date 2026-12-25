package boxcheck

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// found is the claim of a run of name, a check found in dir with kind.
func found(name, dir, kind string) []string {
	return []string{"check:run:" + name, "check:found:" + dir + ":" + kind}
}

// claim has l hear the claim of a run of name, as an agent's engine makes it.
func claim(t *testing.T, l *Local, name string, calls []string) {
	t.Helper()
	args, _ := json.Marshal(map[string]string{"name": name})
	if _, _, err := agenttool.FactsOf(context.Background(), withAskText(claiming("check", calls), nil, l.see), args); err != nil {
		t.Fatal(err)
	}
}

func offered(x extension.Extension, name string) string {
	args, _ := json.Marshal(map[string]string{"name": name})
	return x.GrantRule(extension.ToolEnv{})(context.Background(), "check", args)
}

// A found check's run asks: neither a shipped rule nor the grant of the listed ones lifts
// it. check(check:found:*) does, for every directory.
func TestARunOfAFoundCheckAsks(t *testing.T) {
	user := func(allow, deny string) policy.Settings {
		s := policy.Settings{Builtin: true, Fallback: "ask"}
		if allow != "" {
			s.User.Allow = []string{allow}
		}
		if deny != "" {
			s.User.Deny = []string{deny}
		}
		return s
	}
	run := found("go-test-a", "a", "test")
	unknown := []string{"check:run:go-test-a", "check:found:?:go-test-a"}
	for _, tc := range []struct {
		name  string
		s     policy.Settings
		calls []string
		want  agentturn.ToolAction
	}{
		{"found", defaults, run, agentturn.Defer},
		{"not known yet", defaults, unknown, agentturn.Defer},
		{"a run of any name allowed", user("check(check:run:*)", ""), run, agentturn.Defer},
		{"the listed ones' grant", user("check(check:derived:*)", ""), run, agentturn.Defer},
		{"every found one", user("check(check:found:*)", ""), run, agentturn.Allow},
		{"a deny", user("", "check(check:found:*)"), run, agentturn.Block},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, err := decide(t, tc.s, claiming("check", tc.calls))
			if err != nil || v.Action != tc.want {
				t.Errorf("%v (%s) %v, want %v", v.Action, v.Reason, err, tc.want)
			}
			if tc.name == "found" && v.Rule != nil {
				t.Errorf("the ask names a rule %v, so no grant would be offered", v.Rule)
			}
		})
	}
}

// The rule offered for a check is its directory's and kind's, from the claims heard of
// its name; "" when they name no one directory.
func TestTheGrantOfAFoundCheck(t *testing.T) {
	unknown := []string{"check:run:n", "check:found:?:n"}
	listed := []string{"check:run:n", "check:derived:go"}
	one, other := found("n", "a", "test"), found("n", "b", "test")
	const rule = "check(check:found:a:test)"
	for _, tc := range []struct {
		name   string
		claims [][]string
		want   string
	}{
		{"nothing heard", nil, "check(check:derived:*)"},
		{"listed", [][]string{listed}, "check(check:derived:*)"},
		{"found", [][]string{one}, rule},
		{"found, claimed again", [][]string{one, one}, rule},
		{"not known yet", [][]string{unknown}, ""},
		{"not known, then found", [][]string{unknown, one}, rule},
		{"found, then not known to another agent", [][]string{one, unknown}, rule},
		{"two directories", [][]string{one, other}, ""},
		{"two directories, then the first again", [][]string{one, other, one}, ""},
		{"two directories, then not known", [][]string{one, other, unknown}, ""},
		{"two kinds", [][]string{one, found("n", "a", "vet")}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := &Local{}
			x := New(Options{Local: l})
			for _, c := range tc.claims {
				claim(t, l, "n", c)
			}
			if got := offered(x, "n"); got != tc.want {
				t.Errorf("offered %q, want %q", got, tc.want)
			}
		})
	}
}

// The offered rule reads back as that one subject, whatever the directory is called, and
// covers that directory's kind alone.
func TestAFoundGrantCoversOneDirectoryAndKind(t *testing.T) {
	for _, dir := range []string{".", "a", "my repo", "a  b", ".work/x.y", "me@host", "c++", "a,b", "!x", "it's \"q\" [1] {2} \\ $;|&"} {
		t.Run(dir, func(t *testing.T) {
			l := &Local{}
			x := New(Options{Local: l})
			claim(t, l, "n", found("n", dir, "test"))
			rule := offered(x, "n")
			want := "check:found:" + dir + ":test"
			r, err := agentpolicy.ParseRules(rule)
			if err != nil || len(r) != 1 || r[0].Tool != "check" || r[0].Spec != want {
				t.Fatalf("%q parses as %+v, %v", rule, r, err)
			}
			granted := policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{rule}}}
			for _, tc := range []struct {
				name  string
				calls []string
				want  agentturn.ToolAction
			}{
				{"the same", found("n", dir, "test"), agentturn.Allow},
				{"another directory", found("n", dir+"x", "test"), agentturn.Defer},
				{"a directory below", found("n", dir+"/sub", "test"), agentturn.Defer},
				{"another kind", found("n", dir, "vet"), agentturn.Defer},
				{"a name not known", []string{"check:run:n", "check:found:?:n"}, agentturn.Defer},
				{"a listed one", []string{"check:run:n", "check:derived:go"}, agentturn.Defer},
			} {
				v, err := decide(t, granted, claiming("check", tc.calls))
				if err != nil || v.Action != tc.want {
					t.Errorf("%s: %v (%s) %v, want %v", tc.name, v.Action, v.Reason, err, tc.want)
				}
			}
		})
	}
}

// A peer's check_status asks about the dir it names from its own directory; no dir stays
// none, and no other call is touched.
func TestAPeersCheckStatusAsksFromItsDirectory(t *testing.T) {
	x := New(Options{})
	for _, tc := range []struct{ name, dir, tool, args, want string }{
		{"its own", "x", "check_status", `{"dir":"."}`, `{"dir":"x"}`},
		{"below", "x", "check_status", `{"dir":"y/z","stamp":"s"}`, `{"dir":"x/y/z","stamp":"s"}`},
		{"beside", "x", "check_status", `{"dir":"../y"}`, `{"dir":"y"}`},
		{"none given", "x", "check_status", `{}`, `{}`},
		{"empty", "x", "check_status", `{"dir":""}`, `{"dir":""}`},
		{"absolute", "x", "check_status", `{"dir":"/y"}`, `{"dir":"/y"}`},
		{"the root's peer", ".", "check_status", `{"dir":"y"}`, `{"dir":"y"}`},
		{"a run", "x", "check", `{"name":"n"}`, `{"name":"n"}`},
		{"not a string", "x", "check_status", `{"dir":1}`, `{"dir":1}`},
		{"not an object", "x", "check_status", `null`, `null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := x.InDir(tc.dir, tc.tool, json.RawMessage(tc.args)); string(got) != tc.want {
				t.Errorf("%s, want %s", got, tc.want)
			}
		})
	}
}
