package toolrender

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agenttool"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/workspace-mcp/check"
	"github.com/ChristopherDavenport/workspace-mcp/language"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"

	"github.com/ChristopherDavenport/dax/tool"
)

// languageTools are the real language tools over a Go module in a temp
// directory, and the directory.
func languageTools(t *testing.T) (map[string]agenttool.Tool, string) {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.21\n",
		"a.go":   "package m\n\n// Hello says hi.\nfunc Hello() string { return \"hi\" }\n",
		"b.go":   "package m\n\nfunc Use() string { return Hello() }\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ws, err := workspace.NewLocal(dir, tool.DefaultEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	p, err := language.New(language.Options{Enabled: []string{"go"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close(); ws.Close() })
	set, err := p.Builder()(toolset.Env{Workspace: ws, Files: tool.NewFiles(ws)})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]agenttool.Tool{}
	for _, tl := range set.Tools {
		out[tl.Name()] = tl
	}
	return out, dir
}

// The language tools are drawn by what they ask, and their results by the
// first line and a count of the rest: the real tools run here, and the real
// server where gopls is on PATH.
func TestTheLanguageToolsAreDrawnByWhatTheyAsk(t *testing.T) {
	tools, dir := languageTools(t)
	rs := Language(dir)
	for _, tc := range []struct {
		tool, args string
		head       string
	}{
		{"definition", `{"file":"b.go","line":3,"column":28}`, "definition b.go:3:28"},
		{"definition", `{"file":"` + filepath.Join(dir, "b.go") + `","line":3,"symbol":"Hello"}`, "definition b.go:3 Hello"},
		{"references", `{"file":"a.go","line":4,"symbol":"Hello"}`, "references a.go:4 Hello"},
		{"hover", `{"file":"a.go","line":4,"symbol":"Hello"}`, "hover a.go:4 Hello"},
		{"rename", `{"file":"a.go","line":4,"symbol":"Hello","new_name":"Greet"}`, "rename a.go:4 Hello → Greet"},
		{"symbols", `{"file":"a.go"}`, "symbols a.go"},
		{"symbols", `{"query":"Steer"}`, `symbols "Steer"`},
		{"diagnostics", `{"file":"a.go"}`, "diagnostics a.go"},
		{"diagnostics", `{}`, "diagnostics"},
		{"language_server", `{"action":"status"}`, "language_server status"},
		{"language_server", `{"action":"start","ecosystem":"go"}`, "language_server start go ."},
		{"language_server", `{"action":"stop","ecosystem":"go","dir":"sub"}`, "language_server stop go sub"},
	} {
		c := run(t, tools[tc.tool], tc.args)
		if got := head(rs[tc.tool], c); got != tc.head {
			t.Errorf("%s %s: head %q, want %q", tc.tool, tc.args, got, tc.head)
		}
	}
	// A tool of another shape is declined, not drawn wrongly.
	if _, ok := rs["definition"].Head(view.Call{Name: "definition", Args: `{"file":"a.go","line":1}`, Schema: []byte(`{"properties":{"path":{}}}`)}); ok {
		t.Error("a definition tool with no file property was drawn")
	}

	// A result: its first line, and a count of the rest. Whatever the status says
	// (a server ready, or one that could not start where no gopls is installed),
	// the collapsed body is that rule.
	status := run(t, tools["language_server"], `{"action":"status"}`)
	all := lines(status.Output)
	want := []string{clip(all[0])}
	if len(all) > 1 {
		want = append(want, moreLines(len(all)-1))
	}
	if got := drawn(rs["language_server"].Body(status, false)); !slices.Equal(got, want) {
		t.Errorf("status collapsed: %q, want %q of %q", got, want, all)
	}
	// A failure is its message.
	bad := run(t, tools["definition"], `{"file":"../outside.go","line":1,"column":1}`)
	if !strings.HasPrefix(bad.Output, "Error: ") {
		t.Fatalf("a path outside the workspace: %q", bad.Output)
	}
	if got := drawn(rs["definition"].Body(bad, false)); len(got) != 1 || strings.HasPrefix(got[0], "Error") {
		t.Errorf("a failure drawn as %q", got)
	}

	// With gopls, a real answer.
	if _, err := exec.LookPath("gopls"); err == nil {
		def := run(t, tools["definition"], `{"file":"b.go","line":3,"symbol":"Hello"}`)
		body := drawn(rs["definition"].Body(def, false))
		if len(body) == 0 || !strings.Contains(strings.Join(lines(def.Output), "\n"), "a.go:4") {
			t.Errorf("definition: output %q drawn %q", def.Output, body)
		}
		// Several lines: the first, and how many more.
		refs := run(t, tools["references"], `{"file":"a.go","line":4,"symbol":"Hello","include_declaration":true}`)
		all := lines(refs.Output)
		got := drawn(rs["references"].Body(refs, false))
		if len(all) < 2 || len(got) != 2 || got[0] != clip(all[0]) || got[1] != moreLines(len(all)-1) {
			t.Errorf("references collapsed: %q of %q", got, all)
		}
		if exp := drawn(rs["references"].Body(refs, true)); !slices.Equal(exp, all) {
			t.Errorf("references expanded: %q, want %q", exp, all)
		}
	}
}

// moreLines is the line that says how many more are behind ctrl+o.
func moreLines(n int) string {
	if n == 1 {
		return "… 1 more line (ctrl+o)"
	}
	return fmt.Sprintf("… %d more lines (ctrl+o)", n)
}

// checkTools are the real check tools in place over a temp directory.
func checkTools(t *testing.T) (map[string]agenttool.Tool, string) {
	t.Helper()
	dir := t.TempDir()
	ws, err := workspace.NewLocal(dir, tool.DefaultEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	src, err := check.NewInPlace(tool.NewFiles(ws), t.TempDir(), 8)
	if err != nil {
		t.Fatal(err)
	}
	sh := func(script string) workspace.Plan {
		return workspace.Plan{Run: []workspace.PlanCommand{{Argv: []string{"sh", "-c", script}}}}
	}
	eng, err := check.New(check.Options{
		Checks: map[string]check.Check{
			"ok":   {Plan: sh("echo one; echo two; echo three")},
			"fail": {Plan: sh("echo broke; exit 1")},
		},
		Source: src, KeptRuns: 8, Intro: "Run a check.",
		Definitive: func(workspace.RunResult) (bool, string) { return false, "in place" },
	})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]agenttool.Tool{}
	for _, tl := range eng.Set().Tools {
		out[tl.Name()] = tl
	}
	return out, dir
}

// check is drawn as its name and its state, a failure in the error style, an
// in-place pass as not definitive; check_status as each check's last run;
// check_output as the run it reads and the first line and count of the output.
func TestTheCheckToolsAreDrawnByTheirState(t *testing.T) {
	tools, _ := checkTools(t)
	rs := Checks()
	// The check tool runs as a task where there is one; here it runs in the call.
	pass := run(t, tools["check"], `{"name":"ok"}`)
	fail := run(t, tools["check"], `{"name":"fail"}`)
	if got := head(rs["check"], pass); got != "check ok" {
		t.Errorf("check head %q", got)
	}
	if got := drawn(rs["check"].Body(pass, false)); !slices.Equal(got, []string{"ok: passed (run 1), not definitive: in place"}) {
		t.Errorf("a pass drawn as %q (output %q)", got, pass.Output)
	}
	got := drawn(rs["check"].Body(fail, false))
	if !slices.Equal(got, []string{"fail: failed (run 2), not definitive: in place"}) {
		t.Errorf("a failure drawn as %q (output %q)", got, fail.Output)
	}
	if l, _ := rs["check"].Body(fail, false); l[0][0].Role != toolview.Error {
		t.Errorf("a failed check is drawn as role %v, want the error's", l[0][0].Role)
	}
	if l, _ := rs["check"].Body(pass, false); l[0][0].Role == toolview.Error {
		t.Error("a passed check is drawn as an error")
	}
	if exp := drawn(rs["check"].Body(fail, true)); len(exp) <= 1 {
		t.Errorf("expanded: %q", exp)
	}
	// A check that is not a check of this shape or a call that failed.
	if got := drawn(rs["check"].Body(run(t, tools["check"], `{"name":"nope"}`), false)); len(got) != 1 {
		t.Errorf("an unknown check drawn as %q", got)
	}

	status := run(t, tools["check_status"], `{}`)
	if got := head(rs["check_status"], status); got != "check_status" {
		t.Errorf("status head %q", got)
	}
	st := drawn(rs["check_status"].Body(status, false))
	if len(st) != 2 || !strings.HasPrefix(st[0], "fail: failed (run 2)") || !strings.HasPrefix(st[1], "ok: passed (run 1)") {
		t.Errorf("status drawn as %q (output %q)", st, status.Output)
	}

	out := run(t, tools["check_output"], `{"run":1,"step":"run","command":0}`)
	if got := head(rs["check_output"], out); got != "check_output 1 run 0" {
		t.Errorf("output head %q", got)
	}
	body := drawn(rs["check_output"].Body(out, false))
	if len(body) != 2 || body[0] != "one" || !strings.Contains(body[1], "2 more lines") {
		t.Errorf("output drawn as %q (output %q)", body, out.Output)
	}
	if exp := drawn(rs["check_output"].Body(out, true)); !slices.Equal(exp, []string{"one", "two", "three"}) {
		t.Errorf("output expanded: %q", exp)
	}
}

// A status with a server that could not start, as a machine with no gopls gives it,
// is drawn as its first line and a count of the rest, and expanded whole.
func TestAStatusWithAFailedStartIsDrawnAsItsFirstLineAndACount(t *testing.T) {
	out := "go dir=. state=failed starts=2 command: gopls\n  | it could not be started: exec: \"gopls\": executable file not found in $PATH\nlanguage server discovery: a note"
	c := view.Call{Name: "language_server", Args: `{"action":"status"}`, State: view.CallEnded, Output: out}
	r := Language(t.TempDir())["language_server"]
	if got, want := drawn(r.Body(c, false)), []string{"go dir=. state=failed starts=2 command: gopls", "… 2 more lines (ctrl+o)"}; !slices.Equal(got, want) {
		t.Errorf("collapsed %q, want %q", got, want)
	}
	if got := drawn(r.Body(c, true)); !slices.Equal(got, lines(out)) {
		t.Errorf("expanded %q", got)
	}
}

// A check whose reader read its output is drawn as the counts and the first failing
// tests: go-test failed: 2 failed, 14 passed: TestA, TestB.
func TestACheckWithTestsIsDrawnAsCountsAndNames(t *testing.T) {
	r := Checks()["check"]
	failed := view.Call{Name: "check", Args: `{"name":"go-test"}`, State: view.CallEnded, Output: `{"check":"go-test","run":1,"state":"failed","definitive":false,"tests":{"passed":14,"failed":2,"skipped":0,"failures":[{"package":"m","test":"TestA"},{"package":"m","test":"TestB"}]}}`}
	if got, want := drawn(r.Body(failed, false)), []string{"go-test failed: 2 failed, 14 passed: TestA, TestB, not definitive"}; !slices.Equal(got, want) {
		t.Errorf("failed: %q, want %q", got, want)
	}
	passed := view.Call{Name: "check", Args: `{"name":"go-test"}`, State: view.CallEnded, Output: `{"check":"go-test","run":2,"state":"passed","definitive":true,"tests":{"passed":16,"failed":0,"skipped":1}}`}
	if got, want := drawn(r.Body(passed, false)), []string{"go-test passed: 16 passed, 1 skipped"}; !slices.Equal(got, want) {
		t.Errorf("passed: %q, want %q", got, want)
	}
}

// Tests of the person's that did not run are said beside the counts.
func TestACheckWithTestsThatDidNotRun(t *testing.T) {
	r := Checks()["check"]
	c := view.Call{Name: "check", Args: `{"name":"go-test"}`, State: view.CallEnded, Output: `{"check":"go-test","run":1,"state":"failed","tests":{"passed":3,"failed":0,"missing":["m.TestA","m.TestB"],"more_missing":1}}`}
	if got, want := drawn(r.Body(c, false)), []string{"go-test failed: 3 passed, 3 did not run"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

// A failure that is no test's, as of a package that did not compile, is named by its package.
func TestACheckWithAFailureOfAPackage(t *testing.T) {
	r := Checks()["check"]
	c := view.Call{Name: "check", Args: `{"name":"rust-test"}`, State: view.CallEnded, Output: `{"check":"rust-test","run":1,"state":"failed","tests":{"passed":3,"failed":2,"failures":[{"package":"api"},{"package":"cli","test":"adds"}]}}`}
	if got, want := drawn(r.Body(c, false)), []string{"rust-test failed: 2 failed, 3 passed: api, adds"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

// Tests of the person's that were skipped though their own body has no skip are said too.
func TestACheckWithTestsSkippedUnexpectedly(t *testing.T) {
	r := Checks()["check"]
	c := view.Call{Name: "check", Args: `{"name":"go-test"}`, State: view.CallEnded, Output: `{"check":"go-test","run":1,"state":"failed","tests":{"passed":3,"failed":0,"skipped":2,"skipped_unexpectedly":["m.TestA"],"more_skipped":1}}`}
	if got, want := drawn(r.Body(c, false)), []string{"go-test failed: 3 passed, 2 skipped, 2 skipped unexpectedly"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

// A project's check says where it comes from in check_status and, when its run is not
// definitive, why, in the words the library gave; a check result says why too.
func TestAProjectChecksOriginAndReasonAreDrawn(t *testing.T) {
	rs := Checks()
	status := view.Call{Name: "check_status", Args: `{}`, State: view.CallEnded, Output: `{"checks":[` +
		`{"check":"unit","origin":"from workspace.md","last_run":{"run":1,"state":"passed","definitive":true,"tree_is_run":"true"}},` +
		`{"check":"lint","origin":"from web/workspace.md; not definitive: restores nothing: the files it runs against are the working tree's","last_run":{"run":2,"state":"passed","definitive":false,"not_definitive":"restores nothing: the files it runs against are the working tree's","tree_is_run":"true"}},` +
		`{"check":"fresh","origin":"from workspace.md"}]}`}
	want := []string{
		"unit: passed (run 1), tree is the run's: true [from workspace.md]",
		"lint: passed (run 2), tree is the run's: true, not definitive: restores nothing: the files it runs against are the working tree's [from web/workspace.md; not definitive: restores nothing: the files it runs against are the working tree's]",
		"fresh: not run [from workspace.md]",
	}
	if got := drawn(rs["check_status"].Body(status, false)); !slices.Equal(got, want) {
		t.Errorf("check_status drawn as\n%q\nwant\n%q", got, want)
	}
	res := view.Call{Name: "check", Args: `{"name":"lint"}`, State: view.CallEnded, Output: `{"check":"lint","run":2,"state":"passed","definitive":false,"not_definitive":"restores nothing: the files it runs against are the working tree's"}`}
	if got, want := drawn(rs["check"].Body(res, false)), []string{"lint: passed (run 2), not definitive: restores nothing: the files it runs against are the working tree's"}; !slices.Equal(got, want) {
		t.Errorf("check drawn as %q, want %q", got, want)
	}
}

// What a result says of a check (its name, origin, state, why it is not definitive, a
// service's name) is untrusted text: ESC, CSI sequences and bidirectional marks are removed
// before it is clipped and drawn.
func TestAChecksUntrustedWordsAreCleanedWhenDrawn(t *testing.T) {
	const evil = "\x1b[2J\x1b]0;owned\x07\u202eevil\u2066x\u2069\r\x9b31m"
	js := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	rs := Checks()
	status := view.Call{Name: "check_status", Args: `{}`, State: view.CallEnded, Output: `{"checks":[` +
		`{"check":` + js("a"+evil) + `,"origin":` + js("from "+evil) + `,"last_run":{"run":1,"state":` + js("failed"+evil) + `,"definitive":false,"not_definitive":` + js("why "+evil) + `,"tree_is_run":"true"}}]}`}
	res := view.Call{Name: "check", Args: `{"name":"a"}`, State: view.CallEnded, Output: `{"check":` + js("a"+evil) + `,"run":1,"state":"failed","definitive":false,"not_definitive":` + js("why "+evil) + `,"services":[{"name":` + js("db"+evil) + `,"state":` + js("up"+evil) + `}]}`}
	for name, lines := range map[string][]string{
		"check_status": drawn(rs["check_status"].Body(status, false)),
		"check":        drawn(rs["check"].Body(res, false)),
	} {
		if len(lines) == 0 {
			t.Fatalf("%s drew nothing", name)
		}
		for _, l := range lines {
			for _, r := range l {
				if r < 0x20 || (r >= 0x7f && r <= 0x9f) || r == 0x202e || (r >= 0x2066 && r <= 0x2069) {
					t.Errorf("%s drew %U in %q", name, r, l)
				}
			}
			if strings.Contains(l, "\x1b") {
				t.Errorf("%s drew an escape: %q", name, l)
			}
		}
	}
}
