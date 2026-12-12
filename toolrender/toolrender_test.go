package toolrender

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agenttool"
	workspace "github.com/ChristopherDavenport/agentworkspace"

	"github.com/ChristopherDavenport/dax/tool"
)

// files is the project every case's tools run in.
var files = map[string]string{
	"a.go":      "line 1\nline 2\nline 3\nline 4\nline 5\nline 6\nline 7\nline 8\nline 9\nline 10\n",
	"sub/b.go":  "package b\n\nfunc Steer() {}\n",
	"sub/c.txt": "steer here\n",
}

func project(t *testing.T) (string, *tool.Files) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ws, err := workspace.NewLocal(dir, tool.DefaultEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	return dir, tool.NewFiles(ws)
}

// run runs a call of tl and returns it as the record holds it once it
// ended: the output the model saw, an error as the loop writes one.
func run(t *testing.T, tl agenttool.Tool, args string) view.Call {
	t.Helper()
	res, err := tl.Execute(context.Background(), agenttool.Call{ID: "call_1", Args: json.RawMessage(args)})
	if err != nil {
		res = agenttool.ErrorResult(err)
	}
	return view.Call{CallID: "call_1", Name: tl.Name(), Args: args, Schema: tl.Parameters(), State: view.CallEnded, Output: tool.Text(res), Committed: true}
}

// drawn is a body as text, or nil when the renderer declined.
func drawn(ls []toolview.Line, ok bool) []string {
	if !ok {
		return nil
	}
	out := []string{}
	for _, l := range ls {
		out = append(out, l.String())
	}
	return out
}

func head(r toolview.Renderer, c view.Call) string {
	l, ok := r.Head(c)
	if !ok {
		return "(declined)"
	}
	return l.String()
}

func TestRenderersDrawWhatTheToolsWrote(t *testing.T) {
	for _, c := range []struct {
		name, tool, args string
		head             string
		body, expanded   []string // nil: the renderer declines
	}{
		{name: "read a range", tool: "read", args: `{"path":"a.go","offset":3,"limit":4}`,
			head: "a.go:3-6", body: []string{"3  line 3", "4  line 4", "5  line 5", "6  line 6", "… (lines 3-6 of 10; use offset=7)"}},
		{name: "read the tail", tool: "read", args: `{"path":"a.go","tail":2}`,
			head: "a.go:9-10", body: []string{" 9  line 9", "10  line 10", "… (lines 9-10 of 10)"}},
		{name: "read a whole file", tool: "read", args: `{"path":"sub/b.go"}`,
			head: "sub/b.go", body: []string{"· whole file, 3 lines"}},
		{name: "read past the end", tool: "read", args: `{"path":"a.go","offset":40}`,
			head: "a.go:40-", body: []string{"(file has 10 lines; offset 40 is past the end)"}},
		{name: "write", tool: "write", args: `{"path":"new.go","content":"a\nb\n"}`,
			head: "new.go (2 lines)", body: []string{"+ a", "+ b"}, expanded: []string{"+ a", "+ b"}},
		{name: "edit", tool: "edit", args: `{"path":"a.go","old_string":"line 3\nline 4","new_string":"line 3\nLINE 4\nline 4b"}`,
			head: "a.go:3-5 +2 −1", body: []string{"  line 3", "- line 4", "+ LINE 4", "+ line 4b"},
			expanded: []string{"  line 3", "- line 4", "+ LINE 4", "+ line 4b"}},
		{name: "edit of one line", tool: "edit", args: `{"path":"a.go","old_string":"line 7","new_string":"LINE 7"}`,
			head: "a.go:7 +1 −1", body: []string{"- line 7", "+ LINE 7"}, expanded: []string{"- line 7", "+ LINE 7"}},
		{name: "edit that removes", tool: "edit", args: `{"path":"a.go","old_string":"line 7\n","new_string":""}`,
			head: "a.go:7 +0 −1", body: []string{"- line 7"}, expanded: []string{"- line 7"}},
		{name: "edit that misses", tool: "edit", args: `{"path":"a.go","old_string":"nope","new_string":"yes"}`,
			head: "a.go +1 −1", body: []string{"old_string not found in file"},
			expanded: []string{"old_string not found in file", "- nope", "+ yes"}},
		{name: "glob", tool: "glob", args: `{"pattern":"**/*.go"}`,
			head: "**/*.go", body: []string{"· 2 files"}},
		{name: "glob in a directory", tool: "glob", args: `{"pattern":"*.txt","path":"sub"}`,
			head: "*.txt in sub", body: []string{"· 1 file"}},
		{name: "glob that finds nothing", tool: "glob", args: `{"pattern":"*.rs"}`,
			head: "*.rs", body: []string{"· no files match"}},
		{name: "glob stopped at its limit", tool: "glob", args: `{"pattern":"**/*","max_results":2}`,
			head: "**/*", body: []string{"· 2 files (stopped at 2)"}},
		{name: "grep", tool: "grep", args: `{"pattern":"[Ss]teer"}`,
			head: "/[Ss]teer/", body: []string{"· 2 matches in 2 files"}},
		{name: "grep narrowed", tool: "grep", args: `{"pattern":"steer","include":"*.go","ignore_case":true}`,
			head: "/steer/ (*.go, -i)", body: []string{"· 1 match in 1 file"}},
		{name: "grep that finds nothing", tool: "grep", args: `{"pattern":"zebra"}`,
			head: "/zebra/", body: []string{"· no matches"}},
		{name: "grep with a bar that finds nothing", tool: "grep", args: `{"pattern":"zebra\\|yak"}`,
			head: `/zebra\|yak/`, body: []string{"· no matches"}},
		{name: "grep in several paths", tool: "grep", args: `{"pattern":"steer","path":"sub","paths":["a.go"],"ignore_case":true}`,
			head: "/steer/ in sub, a.go (-i)", body: []string{"· 2 matches in 2 files"}},
		{name: "grep in paths alone", tool: "grep", args: `{"pattern":"line 1$","paths":["a.go"]}`,
			head: "/line 1$/ in a.go", body: []string{"· 1 match in 1 file"}},
		{name: "grep excluding", tool: "grep", args: `{"pattern":"[Ss]teer","exclude":"*.txt"}`,
			head: "/[Ss]teer/ (not *.txt)", body: []string{"· 1 match in 1 file"}},
		{name: "grep for files", tool: "grep", args: `{"pattern":"line|Steer","output_mode":"files"}`,
			head: "/line|Steer/ (files)", body: []string{"· 2 files"}},
		{name: "grep for counts", tool: "grep", args: `{"pattern":"line [1-3]$|steer","output_mode":"count"}`,
			head: "/line [1-3]$|steer/ (count)", body: []string{"· 4 matches in 2 files"}},
		{name: "grep with context", tool: "grep", args: `{"pattern":"line [37]$","context":1}`,
			head: "/line [37]$/ (-C 1)", body: []string{"· 2 matches in 1 file"}},
		{name: "grep with lines before", tool: "grep", args: `{"pattern":"line 5$","before":2,"after":0}`,
			head: "/line 5$/ (-B 2)", body: []string{"· 1 match in 1 file"}},
		{name: "grep with a bad pattern", tool: "grep", args: `{"pattern":"("}`,
			head: "/(/", body: []string{"bad pattern: error parsing regexp: missing closing ): `(`"},
			expanded: []string{"bad pattern: error parsing regexp: missing closing ): `(`"}},
		{name: "ls", tool: "ls", args: `{}`,
			head: ".", body: []string{"· 2 entries"}},
		{name: "ls a directory", tool: "ls", args: `{"path":"sub"}`,
			head: "sub", body: []string{"· 2 entries"}},
		{name: "ls several directories", tool: "ls", args: `{"path":"sub","paths":["."]}`,
			head: "sub, .", body: []string{"· 4 entries in 2 directories"}},
		{name: "ls paths alone", tool: "ls", args: `{"paths":["sub"]}`,
			head: "sub", body: []string{"· 2 entries"}},
		{name: "ls with a pattern", tool: "ls", args: `{"pattern":"*.go"}`,
			head: ". (*.go)", body: []string{"· 1 entry"}},
		{name: "ls with a pattern nothing matches", tool: "ls", args: `{"path":"sub","pattern":"*.md"}`,
			head: "sub (*.md)", body: []string{"· 0 entries"}},
		{name: "bash", tool: "bash", args: `{"command":"echo hi"}`,
			head: "$ echo hi", body: []string{"· 1 line (ctrl+o)"}, expanded: []string{"hi", "exit 0"}},
		{name: "bash that prints nothing", tool: "bash", args: `{"command":"true"}`,
			head: "$ true", body: []string{}, expanded: []string{"exit 0"}},
		{name: "bash that fails", tool: "bash", args: `{"command":"printf 'a\\nb\\nc\\nd\\nError: boom\\n'; exit 3"}`,
			head:     `$ printf 'a\nb\nc\nd\nError: boom\n'; exit 3`,
			body:     []string{"exit 3", "… 2 lines before", "c", "d", "Error: boom"},
			expanded: []string{"a", "b", "c", "d", "Error: boom", "exit 3"}},
		{name: "bash killed", tool: "bash", args: `{"command":"sleep 5","timeout_seconds":1}`,
			head: "$ sleep 5 (timeout 1s)", body: []string{"killed after 1s"}, expanded: []string{"killed after 1s"}},
		{name: "bash with no command", tool: "bash", args: `{"command":" "}`,
			head: "(declined)", body: []string{"command is required"}, expanded: []string{"command is required"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, ws := project(t)
			tools := map[string]agenttool.Tool{}
			for _, tl := range tool.Builtins(ws, 1<<20) {
				tools[tl.Name()] = tl
			}
			r := Renderers(dir)[c.tool]
			call := run(t, tools[c.tool], c.args)
			if got := head(r, call); got != c.head {
				t.Errorf("head = %q, want %q (output %q)", got, c.head, call.Output)
			}
			if got := drawn(r.Body(call, false)); !slices.Equal(got, c.body) {
				t.Errorf("body = %q, want %q (output %q)", got, c.body, call.Output)
			}
			if got := drawn(r.Body(call, true)); !slices.Equal(got, c.expanded) {
				t.Errorf("expanded = %q, want %q (output %q)", got, c.expanded, call.Output)
			}
		})
	}
}

func TestAHeadNamesThePathWhileTheArgumentsStream(t *testing.T) {
	rs := Renderers("/work")
	write := view.Call{Name: "write", Args: `{"path":"/work/internal/x.go","content":"package x\nfunc`, State: view.CallOpen}
	if got := head(rs["write"], write); got != "internal/x.go" {
		t.Errorf("write streaming: %q", got)
	}
	if got := drawn(rs["write"].Body(write, true)); got != nil {
		t.Errorf("write streaming has a body: %q", got)
	}
	edit := view.Call{Name: "edit", Args: `{"path":"a.go","old_string":"x","new_str`, State: view.CallOpen}
	if got := head(rs["edit"], edit); got != "a.go" {
		t.Errorf("edit streaming: %q", got)
	}
	if got := head(rs["bash"], view.Call{Name: "bash", Args: `{"command":"go te`, State: view.CallOpen}); got != "(declined)" {
		t.Errorf("bash streaming: %q", got)
	}
	if got := head(rs["read"], view.Call{Name: "read", Args: `{"pa`, State: view.CallOpen}); got != "(declined)" {
		t.Errorf("read streaming: %q", got)
	}
	if got := head(rs["read"], view.Call{Name: "read", Args: `{"path":"a.go","tail":20}`, State: view.CallRunning}); got != "a.go tail 20" {
		t.Errorf("read of a tail, running: %q", got)
	}
}

func TestAPathOutsideTheWorkspaceStaysAsGiven(t *testing.T) {
	rs := Renderers("/work")
	for p, want := range map[string]string{"/work/a.go": "a.go", "/work": ".", "/workshop/a.go": "/workshop/a.go", "/etc/passwd": "/etc/passwd", "../x": "../x"} {
		if got := head(rs["read"], view.Call{Name: "read", Args: `{"path":"` + p + `"}`}); got != want {
			t.Errorf("%s: %q, want %q", p, got, want)
		}
	}
}

func TestAToolOfAnotherShapeIsDeclined(t *testing.T) {
	rs := Renderers("")
	other := json.RawMessage(`{"type":"object","properties":{"file":{"type":"string"}}}`)
	c := view.Call{Name: "read", Args: `{"path":"a.go"}`, Schema: other, State: view.CallEnded, Output: "     1\tx\n"}
	if _, ok := rs["read"].Head(c); ok {
		t.Error("read drew a call against another schema")
	}
	// A sub-agent's call carries no schema, and is drawn.
	c.Schema = nil
	if got := head(rs["read"], c); got != "a.go" {
		t.Errorf("a child call: %q", got)
	}
}

func TestACallWaitingOnAPermissionShowsWhatItWouldDo(t *testing.T) {
	rs := Renderers("")
	edit := view.Call{Name: "edit", Args: `{"path":"a.go","old_string":"a\nb","new_string":"a\nc"}`, State: view.CallDeferred}
	if got, want := drawn(rs["edit"].Body(edit, false)), []string{"  a", "- b", "+ c"}; !slices.Equal(got, want) {
		t.Errorf("edit: %q, want %q", got, want)
	}
	bash := view.Call{Name: "bash", Args: `{"command":"cd sub &&\n  go test ./...\n  go vet ./..."}`, State: view.CallDeferred}
	if got, want := head(rs["bash"], bash), "$ cd sub && (+2 lines)"; got != want {
		t.Errorf("bash head: %q, want %q", got, want)
	}
	if got, want := drawn(rs["bash"].Body(bash, false)), []string{"    go test ./...", "    go vet ./..."}; !slices.Equal(got, want) {
		t.Errorf("bash body: %q, want %q", got, want)
	}
	// Running, the client shows what the command prints.
	bash.State, bash.Partial = view.CallRunning, "ok\n"
	if got := drawn(rs["bash"].Body(bash, false)); got != nil {
		t.Errorf("a running command has a body: %q", got)
	}
}

func TestASubAgentShowsItsBriefAndTheStartOfItsReport(t *testing.T) {
	rs := SubAgents()
	c := view.Call{Name: "task", State: view.CallRunning,
		Args: `{"input":"Rename Steer to Nudge in internal/agent.\nKeep the tests passing.","context":"fork","model":"main"}`}
	if got, want := head(rs["task"], c), "Rename Steer to Nudge in internal/agent. (fork, main model)"; got != want {
		t.Errorf("head: %q, want %q", got, want)
	}
	// The tools a call gives are named, the first four; and a task is
	// drawn under the schema it has now, which has no context, as under
	// the one it had (v0.0.68 declined it for want of that property).
	now := json.RawMessage(`{"type":"object","properties":{"input":{},"tools":{},"model":{},"background":{}}}`)
	g := view.Call{Name: "task", State: view.CallRunning, Schema: now,
		Args: `{"input":"Find the flag.","tools":["read","glob","grep","ls","mcp__brave__brave_web_search"]}`}
	if got, want := head(rs["task"], g), "Find the flag. (tools read glob grep ls +1)"; got != want {
		t.Errorf("head: %q, want %q", got, want)
	}
	// A call that wrote the sub-agent's own prompt says so, not what.
	withInstructions := json.RawMessage(`{"type":"object","properties":{"input":{},"tools":{},"model":{},"instructions":{},"background":{}}}`)
	in := view.Call{Name: "task", State: view.CallRunning, Schema: withInstructions,
		Args: `{"input":"Review main.go.","instructions":"You are a strict reviewer.","model":"main"}`}
	if got, want := head(rs["task"], in), "Review main.go. (main model, instructions given)"; got != want {
		t.Errorf("head: %q, want %q", got, want)
	}
	// A fork has its brief and nothing to say of a model or a context.
	f := view.Call{Name: "fork", State: view.CallRunning, Args: `{"input":"Try the other fix.\nReport which holds."}`}
	if got, want := head(rs["fork"], f), "Try the other fix."; got != want {
		t.Errorf("fork head: %q, want %q", got, want)
	}
	// A model the call names by its id is shown, on either tool; the
	// roles' default is not.
	for args, want := range map[string]string{
		`{"input":"Review the diff.","model":"claude-opus-9"}`:                   "Review the diff. (model claude-opus-9)",
		`{"input":"Review the diff.","model":"subagent"}`:                        "Review the diff.",
		`{"input":"Review the diff.","model":"` + strings.Repeat("m", 60) + `"}`: "Review the diff. (model " + strings.Repeat("m", 39) + "…)",
	} {
		for _, name := range []string{"task", "explore"} {
			if got := head(rs[name], view.Call{Name: name, State: view.CallRunning, Args: args}); got != want {
				t.Errorf("%s head for %s: %q, want %q", name, args, got, want)
			}
		}
	}
	if got := drawn(rs["task"].Body(c, false)); got != nil {
		t.Errorf("a running task has a body: %q", got)
	}
	c.State, c.Output = view.CallEnded, "Done.\n\nRenamed it in 4 files.\nThe tests pass.\n"
	if got, want := drawn(rs["task"].Body(c, false)), []string{"Done.", "Renamed it in 4 files.", "… 1 more line (ctrl+o)"}; !slices.Equal(got, want) {
		t.Errorf("report: %q, want %q", got, want)
	}
	if got := drawn(rs["task"].Body(c, true)); got != nil {
		t.Errorf("expanded, the client shows the report: %q", got)
	}
	// The report is the call's answer, drawn as markdown; a running
	// call, an empty report or a failure has none, so Body draws it.
	answerer, ok := rs["task"].(toolview.Answerer)
	if !ok {
		t.Fatal("the task renderer is no Answerer")
	}
	if got, ok := answerer.Answer(c); !ok || got != c.Output {
		t.Errorf("answer: %q %v, want the report", got, ok)
	}
	for _, d := range []view.Call{
		{Name: "task", Args: c.Args, State: view.CallRunning},
		{Name: "task", Args: c.Args, State: view.CallEnded, Output: " \n"},
		{Name: "task", Args: c.Args, State: view.CallEnded, Output: "Error: the sub-agent hit its turn limit"},
		{Name: "task", Args: c.Args, State: view.CallEnded, Output: "Done.", Schema: []byte(`{"type":"object","properties":{"other":{"type":"string"}}}`)},
	} {
		if got, ok := answerer.Answer(d); ok {
			t.Errorf("%+v answered %q", d, got)
		}
	}
	long := view.Call{Name: "explore", Args: `{"input":"` + strings.Repeat("x", 200) + `"}`}
	if got := head(rs["explore"], long); len([]rune(got)) != headRunes {
		t.Errorf("a long brief is not cut to %d: %d", headRunes, len([]rune(got)))
	}
}

func TestDiff(t *testing.T) {
	for _, c := range []struct {
		name     string
		old, new string
		want     []string
	}{
		{"a line changed", "a\nb\nc", "a\nB\nc", []string{"  a", "- b", "+ B", "  c"}},
		{"a line added", "a\nc", "a\nb\nc", []string{"  a", "+ b", "  c"}},
		{"a line removed", "a\nb\nc", "a\nc", []string{"  a", "- b", "  c"}},
		{"kept lines between changes", "x\na\ny", "X\na\nY", []string{"- x", "+ X", "  a", "- y", "+ Y"}},
		{"from nothing", "", "a", []string{"+ a"}},
		{"to nothing", "a", "", []string{"- a"}},
	} {
		got := drawn(diffLines(diff(lines(c.old), lines(c.new)), true, "a.go"), true)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestACollapsedDiffKeepsToTheChange(t *testing.T) {
	var old, new []string
	for i := range 30 {
		old = append(old, "same")
		new = append(new, "same")
		if i == 14 {
			for j := range 12 {
				new = append(new, "added "+string(rune('a'+j)))
			}
		}
	}
	got := drawn(diffLines(diff(old, new), false, "a.go"), true)
	want := []string{"  same", "+ added a", "+ added b", "+ added c", "+ added d", "+ added e", "+ added f", "+ added g", "… 6 more lines (ctrl+o)"}
	if !slices.Equal(got, want) {
		t.Errorf("collapsed: %q, want %q", got, want)
	}
	if n := len(diffLines(diff(old, new), true, "a.go")); n != 42 {
		t.Errorf("expanded: %d lines, want all 42", n)
	}
}

func TestABigDiffIsRemovedThenAdded(t *testing.T) {
	var old, new []string
	for i := range 600 {
		old = append(old, "o"+string(rune(i)))
		new = append(new, "n"+string(rune(i)))
	}
	ops := diff(old, new)
	if a, r := counts(ops); a != 600 || r != 600 || ops[0].kind != '-' || ops[600].kind != '+' {
		t.Errorf("a diff past maxDiffCells: +%d -%d, first %c, 601st %c", a, r, ops[0].kind, ops[600].kind)
	}
}

func TestParseArgs(t *testing.T) {
	for raw, want := range map[string]struct {
		keys     []string
		complete bool
	}{
		`{"a":"x","b":1}`:          {[]string{"a", "b"}, true},
		`{"a":"x","b":[1,2`:        {[]string{"a"}, false},
		`{"a":"x","b":{"c":1},"d"`: {[]string{"a", "b"}, false},
		`{"a":"x`:                  {nil, false},
		``:                         {nil, false},
		`[1]`:                      {nil, false},
		`not json`:                 {nil, false},
	} {
		a := parseArgs(raw)
		var keys []string
		for k := range a.fields {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if !slices.Equal(keys, want.keys) || a.complete != want.complete {
			t.Errorf("%q: %v complete %v, want %v complete %v", raw, keys, a.complete, want.keys, want.complete)
		}
	}
}

func TestTheLinesCarryTheirRoles(t *testing.T) {
	rs := Renderers("")
	roles := func(l toolview.Line) []toolview.Role {
		var out []toolview.Role
		for _, s := range l {
			out = append(out, s.Role)
		}
		return out
	}
	edit := view.Call{Name: "edit", Args: `{"path":"a.go","old_string":"a\nb","new_string":"a\nc"}`, State: view.CallEnded, Output: "edited a.go"}
	h, _ := rs["edit"].Head(edit)
	if got, want := roles(h), []toolview.Role{toolview.Emphasis, toolview.Plain, toolview.Added, toolview.Plain, toolview.Removed}; !slices.Equal(got, want) {
		t.Errorf("edit head roles %v, want %v", got, want)
	}
	// A line of the diff is one role through, its mark and its text.
	body, _ := rs["edit"].Body(edit, false)
	var got []toolview.Role
	for _, l := range body {
		rs := slices.Compact(roles(l))
		if len(rs) != 1 {
			t.Errorf("a diff's line has roles %v, want one", rs)
		}
		got = append(got, rs...)
	}
	if want := []toolview.Role{toolview.Dim, toolview.Removed, toolview.Added}; !slices.Equal(got, want) {
		t.Errorf("edit body roles %v, want %v", got, want)
	}
	bash := view.Call{Name: "bash", Args: `{"command":"false"}`, State: view.CallEnded, Output: "[exit 1]"}
	if body, _ := rs["bash"].Body(bash, false); len(body) != 1 || body[0][0].Role != toolview.Error {
		t.Errorf("a failing command's status is not an error: %v", body)
	}
	bash.Output = "[exit 0]"
	if body, _ := rs["bash"].Body(bash, true); len(body) != 1 || body[0][0].Role != toolview.Dim {
		t.Errorf("a passing command's status is not dim: %v", body)
	}
	failed := view.Call{Name: "read", Args: `{"path":"a.go"}`, State: view.CallEnded, Output: "Error: open a.go: no such file"}
	if body, _ := rs["read"].Body(failed, false); len(body) != 1 || body[0][0].Role != toolview.Error {
		t.Errorf("a failed read is not an error: %v", body)
	}
}

// dax-coding's renderers and the sub-agents' are separate sets, for
// two extensions, and draw no tool in common.
func TestTheRendererSetsAreSeparate(t *testing.T) {
	coding, agents := Renderers(""), SubAgents()
	for name := range agents {
		if _, ok := coding[name]; ok {
			t.Errorf("both sets draw %s", name)
		}
	}
	for _, name := range []string{"read", "write", "edit", "glob", "grep", "ls", "bash"} {
		if coding[name] == nil {
			t.Errorf("no renderer for %s", name)
		}
	}
	for _, name := range []string{"task", "explore"} {
		if agents[name] == nil {
			t.Errorf("no renderer for %s", name)
		}
	}
}

// exit_plan_mode's plan is drawn whole while the call waits for the
// person, so the terminal client shows it above the permission panel,
// and to its start once the call has ended. (#147)
func TestThePlanIsDrawnWholeWhileItWaits(t *testing.T) {
	schema := []byte(`{"type":"object","properties":{"plan":{"type":"string"}},"required":["plan"]}`)
	var plan []string
	for i := 1; i <= 12; i++ {
		plan = append(plan, fmt.Sprintf("%d. step %d", i, i))
	}
	args, _ := json.Marshal(map[string]string{"plan": strings.Join(plan, "\n")})
	r := Plan()["exit_plan_mode"]
	c := view.Call{Name: "exit_plan_mode", Args: string(args), Schema: schema, State: view.CallDeferred}
	if h := head(r, c); !strings.Contains(h, "1. step 1") || !strings.Contains(h, "12 lines") {
		t.Errorf("head %q", h)
	}
	if b, _ := r.Body(c, false); len(b) != 12 {
		t.Errorf("waiting: %d lines, want the whole plan", len(b))
	}
	c.State = view.CallEnded
	if b, _ := r.Body(c, false); len(b) != collapsedLines+1 {
		t.Errorf("ended: %d lines, want %d and a more line", len(b), collapsedLines+1)
	}
}

// A bash line names the command after a leading cd, and the directory
// apart, relative to the workspace when inside it.
func TestBashHeadNamesTheCommandAfterItsCd(t *testing.T) {
	r := Renderers("/work")["bash"]
	for _, tc := range []struct{ cmd, want string }{
		{"cd /work/agentkit && go test ./...", "$ go test ./... (in agentkit)"},
		{"cd agentkit; make check", "$ make check (in agentkit)"},
		{"cd /tmp && ls", "$ ls (in /tmp)"},
		{`cd "/work/my dir" && ls`, "$ ls (in my dir)"},
		{"cd a && cd b && git status", "$ git status (in a/b)"},
		{"cd a && go vet\ngo test", "$ go vet (in a) (+1 lines)"},
		{"cd x", "$ cd x"},
		{"cd $(pwd) && ls", "$ cd $(pwd) && ls"},
		{"cd x || exit 1", "$ cd x || exit 1"},
		{"go test ./...", "$ go test ./..."},
	} {
		a, _ := json.Marshal(map[string]string{"command": tc.cmd})
		if got := head(r, view.Call{Name: "bash", Args: string(a)}); got != tc.want {
			t.Errorf("%q: head %q, want %q", tc.cmd, got, tc.want)
		}
	}
}

// A bare renderer's head stands in for the tool's name, so it must say
// what the tool is by itself, and decline a call it was not written for.
func TestBashAndBackgroundHeadsStandInForTheName(t *testing.T) {
	rs := Renderers("")
	for _, name := range []string{"bash", "background"} {
		b, ok := rs[name].(toolview.Bare)
		if !ok || !b.Bare() {
			t.Errorf("%s is not bare", name)
		}
	}
	// background's head names the tool itself; bash's is the command.
	if got := head(rs["background"], view.Call{Name: "background", Args: `{"action":"start","command":"sleep 9"}`}); got != "background $ sleep 9" {
		t.Errorf("background head %q", got)
	}
	if got := head(rs["bash"], view.Call{Name: "bash", Args: `{"command":"ls"}`}); got != "$ ls" {
		t.Errorf("bash head %q", got)
	}
	other := json.RawMessage(`{"type":"object","properties":{"cmd":{"type":"string"}}}`)
	for name, args := range map[string]string{"bash": `{"command":"ls"}`, "background": `{"action":"start","command":"ls"}`} {
		if _, ok := rs[name].Head(view.Call{Name: name, Args: args, Schema: other}); ok {
			t.Errorf("%s drew a call against another schema", name)
		}
	}
}

// A short read shows what it read, the numbers in one column and a
// tab's indent kept; a longer one is a count.
func TestAShortReadShowsItsLinesAndALongOneACount(t *testing.T) {
	rs := Renderers("")
	output := func(from, to int) string {
		out := ""
		for i := from; i <= to; i++ {
			out += fmt.Sprintf("%6d\t\tx := %d\n", i, i)
		}
		return out
	}
	c := view.Call{Name: "read", Args: `{"path":"a.go","offset":98,"limit":3}`, State: view.CallEnded, Output: output(98, 100) + "... (lines 98-100 of 140; use offset=101)\n"}
	want := []string{" 98      x := 98", " 99      x := 99", "100      x := 100", "… (lines 98-100 of 140; use offset=101)"}
	if got := drawn(rs["read"].Body(c, false)); !slices.Equal(got, want) {
		t.Errorf("short = %q, want %q", got, want)
	}
	// Every line of it is dim: it is context, not a change.
	body, _ := rs["read"].Body(c, false)
	for _, l := range body {
		for _, sp := range l {
			if sp.Role != toolview.Dim {
				t.Errorf("span %q has role %v, want dim", sp.Text, sp.Role)
			}
		}
	}
	// The cutoff: shortRead lines are shown, one more is a count.
	c.Args, c.Output = `{"path":"a.go","offset":5}`, output(5, 4+shortRead)
	if got := drawn(rs["read"].Body(c, false)); len(got) != shortRead {
		t.Errorf("%d lines read: %d lines drawn, want them all", shortRead, len(got))
	}
	c.Output = output(5, 5+shortRead)
	// The head names every line read, not the ones drawn or asked for.
	if got, want := head(rs["read"], c), fmt.Sprintf("a.go:5-%d", 5+shortRead); got != want {
		t.Errorf("head = %q, want %q", got, want)
	}
	if got := drawn(rs["read"].Body(c, false)); !slices.Equal(got, []string{fmt.Sprintf("· %d lines", shortRead+1)}) {
		t.Errorf("past the cutoff = %q", got)
	}
	// A read of the whole file says so and shows none of it, however
	// short the file.
	c.Args, c.Output = `{"path":"a.go"}`, output(1, 3)
	if got := drawn(rs["read"].Body(c, false)); !slices.Equal(got, []string{"· whole file, 3 lines"}) || head(rs["read"], c) != "a.go" {
		t.Errorf("a short whole file = %q", got)
	}
	// A long read from the top says when it was the whole file: with a
	// limit that cut it, the tool's note says what is left.
	c.Args, c.Output = `{"path":"a.go"}`, output(1, 30)
	if got := drawn(rs["read"].Body(c, false)); !slices.Equal(got, []string{"· whole file, 30 lines"}) || head(rs["read"], c) != "a.go" {
		t.Errorf("whole file = %q", got)
	}
	c.Args, c.Output = `{"path":"a.go","limit":30}`, output(1, 30)+"... (lines 1-30 of 70; use offset=31)\n"
	if got := head(rs["read"], c); got != "a.go:1-30" {
		t.Errorf("cut from the top: head = %q, want the lines it read", got)
	}
	if got := drawn(rs["read"].Body(c, false)); !slices.Equal(got, []string{"· 30 lines (lines 1-30 of 70; use offset=31)"}) {
		t.Errorf("cut from the top = %q", got)
	}
	// An empty file is a count, and expanded the client shows the output.
	empty := view.Call{Name: "read", Args: `{"path":"e"}`, State: view.CallEnded}
	if got := drawn(rs["read"].Body(empty, false)); !slices.Equal(got, []string{"· 0 lines"}) {
		t.Errorf("empty = %q", got)
	}
	if _, ok := rs["read"].Body(c, true); ok {
		t.Error("an expanded read did not leave the output to the client")
	}
}

// A write shows the start of what it wrote, cut as an edit's diff is,
// and all of it expanded.
func TestAWriteShowsTheStartOfItsContent(t *testing.T) {
	rs := Renderers("")
	content := ""
	for i := 1; i <= 12; i++ {
		content += fmt.Sprintf("line %d\\n", i)
	}
	c := view.Call{Name: "write", Args: `{"path":"n.go","content":"` + content + `"}`, State: view.CallEnded, Output: "wrote 90 bytes to n.go"}
	got := drawn(rs["write"].Body(c, false))
	if len(got) != collapsedLines+1 || got[0] != "+ line 1" || got[collapsedLines] != "… 4 more lines (ctrl+o)" {
		t.Errorf("collapsed = %q", got)
	}
	if got := drawn(rs["write"].Body(c, true)); len(got) != 12 || got[11] != "+ line 12" {
		t.Errorf("expanded = %q", got)
	}
}

// An edit, a write and a read are never folded into a run of quiet
// calls, and the other tools may be.
func TestEditWriteAndReadAreLoud(t *testing.T) {
	for name, r := range Renderers("") {
		l, ok := r.(toolview.Loud)
		loud := ok && l.Loud()
		if want := name == "edit" || name == "write" || name == "read"; loud != want {
			t.Errorf("%s: loud = %v, want %v", name, loud, want)
		}
	}
}

// The lines of a diff, of what a write wrote and of a short read say
// their text is code in the file, by its name, for a client that colors
// code; the mark or the number before the text is not code.
func TestCodeLinesNameTheirFile(t *testing.T) {
	rs := Renderers("/work")
	for name, c := range map[string]view.Call{
		"edit":  {Name: "edit", Args: `{"path":"/work/cmd/main.go","old_string":"a := 1","new_string":"a := 2"}`, State: view.CallEnded, Output: "edited cmd/main.go"},
		"write": {Name: "write", Args: `{"path":"cmd/main.go","content":"package main\n"}`, State: view.CallEnded, Output: "wrote 13 bytes to cmd/main.go"},
		"read":  {Name: "read", Args: `{"path":"cmd/main.go","offset":4,"limit":1}`, State: view.CallEnded, Output: "     4\tfunc main() {}\n... (line 4 of 7; use offset=5)\n"},
	} {
		for _, expanded := range []bool{false, true} {
			body, ok := rs[name].Body(c, expanded)
			if !ok {
				continue // an expanded read is the client's
			}
			code := 0
			for _, l := range body {
				for i, sp := range l {
					if sp.Syntax == "" {
						continue
					}
					code++
					if sp.Syntax != "main.go" || i == 0 {
						t.Errorf("%s: span %d %q has syntax %q, want the text after the mark as main.go", name, i, sp.Text, sp.Syntax)
					}
				}
			}
			if code == 0 {
				t.Errorf("%s (expanded %v): no line says it is code: %v", name, expanded, body)
			}
		}
	}
}
