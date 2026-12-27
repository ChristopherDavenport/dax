package toolrender

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/tool"
)

// lateCall is a call as the client hands it to its renderer for a late
// result: ended, with the late output as its output and no background.
func lateCall(name, args, status, output string) view.Call {
	return view.Call{
		CallID: "call_1", Name: name, Args: args, State: view.CallEnded, Output: output, Committed: true,
		Failed: status == agentsession.LateFailed,
		Late:   &view.Late{Status: status, Task: "task-3", CallTool: name},
	}
}

// realProcessEnd starts command with the background tool under a harness
// that takes tasks and returns the call as the client draws its late
// result: the task's result as its output.
func realProcessEnd(t *testing.T, command string) view.Call {
	t.Helper()
	_, files := project(t)
	var bg agenttool.Tool
	for _, tl := range tool.Builtins(files, 1<<20) {
		if tl.Name() == "background" {
			bg = tl
		}
	}
	if bg == nil {
		t.Fatal("no background tool")
	}
	args, _ := json.Marshal(map[string]string{"action": "start", "command": command})
	ctx := agenttool.ContextWithTasks(context.Background(), &agenttool.LocalTasks{KeepOutput: 4096})
	res, err := bg.Execute(ctx, agenttool.Call{ID: "call_1", Args: args})
	if err != nil || res.Task == nil {
		t.Fatalf("start: %+v, %v", res, err)
	}
	select {
	case <-res.Task.Done():
	case <-time.After(30 * time.Second):
		t.Fatal("the process did not end")
	}
	st, err := res.Task.State(context.Background())
	if err != nil || st.Result == nil {
		t.Fatalf("state %+v, %v", st, err)
	}
	c := lateCall("background", string(args), agentsession.LateCompleted, tool.Text(*st.Result))
	c.Schema = bg.Parameters()
	return c
}

// ranFor is how long the state line says a process ran.
var ranFor = regexp.MustCompile(`^\[1\] exited -?\d+ after (\S+): `)

func TestABackgroundProcessEndIsDrawnAsACommandsOutput(t *testing.T) {
	rs := Renderers("")
	for _, tc := range []struct {
		name, command    string
		first            string // the state line the tool wrote, as far as the test can know it, TIME how long it says it ran
		collapsed        []string
		expanded         []string
		collapsedNoLines bool
	}{
		{name: "exit 0", command: "sleep 1.4; echo one; echo two", first: "[1] exited 0 after TIME: sleep 1.4; echo one; echo two",
			collapsed: []string{"· 2 lines (ctrl+o)"},
			expanded:  []string{"one", "two", "exit 0 after TIME"}},
		{name: "exit 0 with no output", command: "sleep 1.4", first: "[1] exited 0 after TIME: sleep 1.4",
			collapsed: []string{},
			expanded:  []string{"exit 0 after TIME"}},
		{name: "exit 3", command: "sleep 1.4; echo a; echo b; echo c; echo d; echo oops; exit 3", first: "[1] exited 3 after TIME: ",
			collapsed: []string{"exit 3 after TIME", "… 2 lines before", "c", "d", "oops"},
			expanded:  []string{"a", "b", "c", "d", "oops", "exit 3 after TIME"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := realProcessEnd(t, tc.command)
			// How long it ran is the machine's to say: it is drawn as the tool wrote it.
			took := ranFor.FindStringSubmatch(c.Output)
			if took == nil {
				t.Fatalf("the tool wrote %q, which says no time", c.Output)
			}
			timed := func(s string) string { return strings.ReplaceAll(s, "TIME", took[1]) }
			for _, lines := range [][]string{tc.collapsed, tc.expanded} {
				for i := range lines {
					lines[i] = timed(lines[i])
				}
			}
			if tc.first = timed(tc.first); !strings.HasPrefix(c.Output, tc.first) {
				t.Fatalf("the tool wrote %q, want it to start %q", c.Output, tc.first)
			}
			if got, want := head(rs["background"], c), "background $ "+strings.Split(tc.command, "\n")[0]; got != want {
				t.Errorf("head %q, want %q", got, want)
			}
			if got := drawn(rs["background"].Body(c, false)); !slices.Equal(got, tc.collapsed) {
				t.Errorf("collapsed %q, want %q", got, tc.collapsed)
			}
			if got := drawn(rs["background"].Body(c, true)); !slices.Equal(got, tc.expanded) {
				t.Errorf("expanded %q, want %q", got, tc.expanded)
			}
		})
	}
}

func TestAKilledBackgroundProcessIsDrawnAsKilled(t *testing.T) {
	rs := Renderers("")
	c := realProcessEnd(t, "sleep 1.4; kill -9 $$")
	t.Logf("the tool wrote %q", c.Output)
	got := drawn(rs["background"].Body(c, true))
	if len(got) == 0 || !strings.HasPrefix(got[len(got)-1], "killed by signal after") {
		t.Errorf("a killed process drawn as %q", got)
	}
}

// The forms the tool writes that a short real run does not make.
func TestABackgroundProcessEndInEveryForm(t *testing.T) {
	rs := Renderers("")
	args := `{"action":"start","command":"make  test"}`
	for _, tc := range []struct {
		name, status, out string
		collapsed, expand []string
	}{
		{name: "killed by a signal", status: agentsession.LateCompleted,
			out:       "[2] exited -1 after 1m30s: make test\n[no unread output]",
			collapsed: []string{"killed by signal after 1m30s"},
			expand:    []string{"killed by signal after 1m30s"}},
		{name: "a wait error", status: agentsession.LateCompleted,
			out:       "[2] exited -1 after 2s: make test (signal: killed)\npartial",
			collapsed: []string{"killed by signal after 2s: signal: killed", "partial"},
			expand:    []string{"partial", "killed by signal after 2s: signal: killed"}},
		{name: "output left out", status: agentsession.LateCompleted,
			out:       "[2] exited 2 after 4s: make test\n[900 bytes of unread output left out; the last 6 follow]\nFAILED",
			collapsed: []string{"exit 2 after 4s", "… 900 bytes left out", "FAILED"},
			expand:    []string{"… 900 bytes left out", "FAILED", "exit 2 after 4s"}},
		{name: "the tool failed", status: agentsession.LateFailed, out: "workspace gone",
			collapsed: []string{"workspace gone"}, expand: []string{"workspace gone"}},
		{name: "cancelled", status: agentsession.LateCancelled, out: "",
			collapsed: []string{"cancelled"}, expand: []string{"cancelled"}},
		{name: "not a state line", status: agentsession.LateCompleted, out: "something the tool did not write"},
		{name: "empty", status: agentsession.LateCompleted, out: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := lateCall("background", args, tc.status, tc.out)
			if got := drawn(rs["background"].Body(c, false)); !slices.Equal(got, tc.collapsed) {
				t.Errorf("collapsed %q, want %q", got, tc.collapsed)
			}
			if got := drawn(rs["background"].Body(c, true)); !slices.Equal(got, tc.expand) {
				t.Errorf("expanded %q, want %q", got, tc.expand)
			}
		})
	}
	// Only a start has a late end; another action's late call is declined.
	c := lateCall("background", `{"action":"output","id":2}`, agentsession.LateCompleted, "[2] exited 0 after 1s: x\n[no unread output]")
	if got := drawn(rs["background"].Body(c, false)); got != nil {
		t.Errorf("a late output action drawn: %q", got)
	}
}

func TestABackgroundCallIsDrawnAsBeforeWithoutLate(t *testing.T) {
	rs := Renderers("")
	start := view.Call{Name: "background", State: view.CallEnded, Args: `{"action":"start","command":"sleep 9"}`,
		Output: "[1] running for 1s: sleep 9\n[no new output]\n" + backgroundStart}
	if got := drawn(rs["background"].Body(start, false)); got != nil {
		t.Errorf("a start drawn %q", got)
	}
	ended := view.Call{Name: "background", State: view.CallEnded, Args: `{"action":"output","id":1}`,
		Output: "[1] exited 0: sleep 9\nbye"}
	if got, want := drawn(rs["background"].Body(ended, false)), []string{"exited 0", "bye"}; !slices.Equal(got, want) {
		t.Errorf("output body %q, want %q", got, want)
	}
}

func TestABashCallIsDrawnAsBeforeAfterTheSharedHelper(t *testing.T) {
	rs := Renderers("")
	for _, tc := range []struct {
		out      string
		expanded bool
		want     []string
	}{
		{"a\nb\n[exit 0]", false, []string{"· 2 lines (ctrl+o)"}},
		{"a\nb\n[exit 0]", true, []string{"a", "b", "exit 0"}},
		{"a\nb\nc\nd\n[exit 1]", false, []string{"exit 1", "… 1 lines before", "b", "c", "d"}},
		{"a\n[killed after 5s]", true, []string{"a", "killed after 5s"}},
	} {
		c := view.Call{Name: "bash", State: view.CallEnded, Args: `{"command":"x"}`, Output: tc.out}
		if got := drawn(rs["bash"].Body(c, tc.expanded)); !slices.Equal(got, tc.want) {
			t.Errorf("%q expanded %v: %q, want %q", tc.out, tc.expanded, got, tc.want)
		}
	}
}

// answerOf is what the client draws as the markdown answer of c, if any.
func answerOf(r toolview.Renderer, c view.Call) (string, bool) {
	a, ok := r.(toolview.Answerer)
	if !ok {
		return "", false
	}
	return a.Answer(c)
}

func TestALateAnswerIsDrawnAsTheToolsOrdinaryResult(t *testing.T) {
	md := "## Found\n\n- `a.go` has **Steer**\n"
	sub, peers := SubAgents(), Peers("reviewer")
	for _, tc := range []struct {
		name string
		r    toolview.Renderer
		args string
		tool string
	}{
		{"task", sub["task"], `{"input":"look into it","background":true}`, "task"},
		{"fork", sub["fork"], `{"input":"carry on","background":true}`, "fork"},
		{"peer_send", peers["peer_send"], `{"peer":"flash","input":"review it","background":true}`, "peer_send"},
		{"configured peer", peers["reviewer"], `{"input":"review it"}`, "reviewer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			done := lateCall(tc.tool, tc.args, agentsession.LateCompleted, md)
			if got, ok := answerOf(tc.r, done); !ok || got != md {
				t.Errorf("answer %q, %v; want the markdown", got, ok)
			}
			// An answer stands for the body.
			failed := lateCall(tc.tool, tc.args, agentsession.LateFailed, "the sub-agent hit its turn limit")
			if got, ok := answerOf(tc.r, failed); ok {
				t.Errorf("a failed end answered %q", got)
			}
			if got, want := drawn(tc.r.Body(failed, false)), []string{"the sub-agent hit its turn limit"}; !slices.Equal(got, want) {
				t.Errorf("failed %q, want %q", got, want)
			}
			cancelled := lateCall(tc.tool, tc.args, agentsession.LateCancelled, "context canceled")
			if got, ok := answerOf(tc.r, cancelled); ok {
				t.Errorf("a cancelled end answered %q", got)
			}
			if got, want := drawn(tc.r.Body(cancelled, false)), []string{"cancelled"}; !slices.Equal(got, want) {
				t.Errorf("cancelled %q, want %q", got, want)
			}
			wait := lateCall(tc.tool, tc.args, agentsession.LateCompleted, `[waiting on: bash {"command":"rm -rf x"}]`)
			if got, ok := answerOf(tc.r, wait); ok {
				t.Errorf("a waiting end answered %q", got)
			}
			if got, want := drawn(tc.r.Body(wait, false)), []string{`waiting on: bash {"command":"rm -rf x"}`}; !slices.Equal(got, want) {
				t.Errorf("waiting %q, want %q", got, want)
			}
			empty := lateCall(tc.tool, tc.args, agentsession.LateCompleted, " \n")
			if _, ok := answerOf(tc.r, empty); ok {
				t.Error("an empty end answered")
			}
			if got := drawn(tc.r.Body(empty, false)); got != nil {
				t.Errorf("an empty end drawn %q", got)
			}
		})
	}
}

// What a peer_send, a sub-agent and a configured peer drew before stays.
func TestTheAgentRenderersDrawAsBeforeWithoutLate(t *testing.T) {
	sub, peers := SubAgents(), Peers("reviewer")
	report := "First line.\nSecond line.\nThird line."
	for _, tc := range []struct {
		name string
		r    toolview.Renderer
		c    view.Call
		want []string
		ans  bool
	}{
		{"task", sub["task"], view.Call{Name: "task", State: view.CallEnded, Args: `{"input":"x"}`, Output: report}, nil, true},
		{"background task start", sub["task"], view.Call{Name: "task", State: view.CallEnded, Args: `{"input":"x","background":true}`, Output: backgroundStart}, []string{"↗ task-3 in background"}, false},
		{"peer_send", peers["peer_send"], view.Call{Name: "peer_send", State: view.CallEnded, Args: `{"peer":"flash","input":"x"}`, Output: report}, []string{"First line.", "Second line.", "… 1 more line (ctrl+o)"}, false},
		{"peer_send asks", peers["peer_send"], view.Call{Name: "peer_send", State: view.CallEnded, Args: `{"peer":"flash","input":"x"}`, Output: "Error: the agent needs more input: which file?"}, []string{"asks: which file?"}, false},
		{"configured peer", peers["reviewer"], view.Call{Name: "reviewer", State: view.CallEnded, Args: `{"input":"x"}`, Output: report}, []string{"First line.", "Second line.", "… 1 more line (ctrl+o)"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok := answerOf(tc.r, tc.c); ok != tc.ans {
				t.Errorf("answered %v, want %v", ok, tc.ans)
			}
			if tc.want == nil {
				return
			}
			if got := drawn(tc.r.Body(tc.c, false)); !slices.Equal(got, tc.want) {
				t.Errorf("body %q, want %q", got, tc.want)
			}
		})
	}
}

// A renderer for a tool that never runs in the background is handed a late
// call only by a record that says so; none panics, and none draws a late
// end as a running one.
func TestNoRendererFailsOnALateCall(t *testing.T) {
	sets := []toolview.Renderers{Renderers("/w"), SubAgents(), Peers("reviewer"), Plan(), Memory(), Skills(), ToolSearch()}
	for _, set := range sets {
		for name, r := range set {
			for _, status := range []string{agentsession.LateCompleted, agentsession.LateFailed, agentsession.LateCancelled} {
				c := lateCall(name, `{}`, status, "output")
				c.Args = `{"input":"x","peer":"p","path":"a","pattern":"p","command":"c","action":"start","name":"n","plan":"p"}`
				r.Head(c)
				ls, ok := r.Body(c, false)
				for _, l := range ls {
					if ok && strings.Contains(strings.ToLower(l.String()), "running") {
						t.Errorf("%s: a late call drawn as running: %q", name, l.String())
					}
				}
				if a, isA := r.(toolview.Answerer); isA {
					a.Answer(c)
				}
			}
		}
	}
}

// A completed task whose result is marked as an error (the client sets
// Failed) is drawn as the failure it is: a sub-agent's or a peer's error
// as error lines, and a process that exited non-zero as a failed command.
func TestALateResultMarkedAsAnErrorIsDrawnAsFailed(t *testing.T) {
	sub := SubAgents()["task"]
	c := lateCall("task", `{"input":"x","background":true}`, agentsession.LateCompleted, "the sub-agent hit its turn limit")
	c.Failed = true
	if got, ok := answerOf(sub, c); ok {
		t.Errorf("an error answered %q", got)
	}
	if got, want := drawn(sub.Body(c, false)), []string{"the sub-agent hit its turn limit"}; !slices.Equal(got, want) {
		t.Errorf("drawn %q, want %q", got, want)
	}
	bg := Renderers("")["background"]
	p := lateCall("background", `{"action":"start","command":"make test"}`, agentsession.LateCompleted, "[1] exited 0 after 2s: make test\n[no unread output]")
	if got := drawn(bg.Body(p, true)); len(got) == 0 || got[len(got)-1] != "exit 0 after 2s" {
		t.Fatalf("an ordinary end drawn %q", got)
	}
	ok, _ := bg.Body(p, true)
	p.Failed = true
	bad, _ := bg.Body(p, true)
	if last := bad[len(bad)-1]; last[0].Role != toolview.Error || ok[len(ok)-1][0].Role == toolview.Error {
		t.Errorf("a process end marked as an error was not drawn as one: %+v", last)
	}
}

// A bash call whose output is marked as an error (the client's Failed) is
// drawn as a failed exit as before: the status label as an error line, the
// output shown, and no "Error:" line made up.
func TestABashCallMarkedFailedIsDrawnAsAFailedExit(t *testing.T) {
	r := Renderers("")["bash"]
	c := view.Call{CallID: "c", Name: "bash", Args: `{"command":"make test"}`, State: view.CallEnded, Output: "boom\n[exit 3]", Committed: true}
	before, _ := r.Body(c, true)
	c.Failed = true
	after, ok := r.Body(c, true)
	if !ok || !slices.Equal(drawn(after, ok), drawn(before, true)) {
		t.Errorf("drawn %q, want as unmarked %q", drawn(after, ok), drawn(before, true))
	}
	got := drawn(after, ok)
	if len(got) != 2 || got[0] != "boom" || got[1] != "exit 3" || after[1][0].Role != toolview.Error {
		t.Errorf("drawn %q", got)
	}
}
