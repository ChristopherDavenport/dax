package a2a_test

// The session's one list of what runs in the workspace, over an executor
// served in this process: who sees whose task, what outlives an agent, and
// what an A2A caller's end stops.

import (
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentturn"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/a2aproject/a2a-go/a2a"
	"github.com/a2aproject/a2a-go/a2asrv"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/tool"
	"github.com/ChristopherDavenport/workspace-mcp/offer"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"
)

// servedExecutor is the standard tools served in this process over a
// directory of its own, with their processes, reached over MCP in memory.
func servedExecutor(t *testing.T) *agent.Executor {
	t.Helper()
	ctx := context.Background()
	ws, err := workspace.NewLocal(t.TempDir(), tool.DefaultEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	srv, err := offer.NewServer(offer.ServeOptions{Name: "workspace-mcp", Version: "test",
		Descriptor: workspace.Descriptor{Kind: workspace.KindContainer, Ref: "box", Root: "/work"}, Processes: true},
		toolset.Env{Workspace: ws}, toolset.Standard())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	st, ct := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	ex, err := agent.OpenWorkspace(ctx, agent.Workspace{Dial: func(context.Context) (mcp.Transport, error) { return ct, nil }, Once: true},
		agent.Client{Name: "dax", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ex.Close() })
	return ex
}

// executing has a session's tools run in a served executor, every command allowed.
func executing(t *testing.T) func(*agent.Options) {
	return func(o *agent.Options) {
		o.Policy.User.Allow = append(o.Policy.User.Allow, "bash", daxa2a.CloseTool+"(peer:drop:*)")
		o.Executor = servedExecutor(t)
	}
}

// commands is how many running commands a tasks list holds, and by is its line of the
// one the agent named began.
func commands(list string) int { return len(commandLine.FindAllString(list, -1)) }

// commandLine is that of a running command, whose task has an id of the process
// that runs it: hexadecimal, where an agent's is not.
var commandLine = regexp.MustCompile(`(?m)^  ([0-9a-f]{8})  +\d+s  "`)

func by(list, who string) string {
	for line := range strings.SplitSeq(list, "\n") {
		if strings.Contains(line, "(started by "+who+")") {
			return line
		}
	}
	return ""
}

// idOf is the id by which a tasks list names the first command it holds.
func idOf(list string) string {
	if m := commandLine.FindStringSubmatch(list); m != nil {
		return m[1]
	}
	return ""
}

// mainCall has the main agent make one call, and is what it came to.
func mainCall(t *testing.T, s *agent.Session, model *roles, name, args string) string {
	t.Helper()
	model.then(map[string][][2]string{"main": {{name, args}}})
	out := answered(t, s, agent.Rules{})
	if len(out) != 1 {
		t.Fatalf("%s answered %q", name, out)
	}
	return out[0]
}

// An agent's command is on the session's list: it runs on when the agent is closed, the
// main agent's tasks lists it as the agent's, task_output reads it, the note names it
// once, and task_cancel stops it, promising no late result. An agent's agent's the same.
func TestAClosedPeersCommandStaysListed(t *testing.T) {
	t.Parallel()
	for who, nested := range map[string]bool{"builder": false, "digger": true} {
		t.Run(who, func(t *testing.T) {
			t.Parallel()
			pidfile := filepath.Join(t.TempDir(), "pid")
			start := startIn("echo one; " + serving(pidfile))
			calls := map[string][][2]string{
				"main": {makesWith("builder", "A", append(reachTools, "background")...), sendAgent("builder", "go")},
				"A":    {start},
			}
			first := "A says:"
			if nested {
				calls["A"], calls["B"] = [][2]string{makesWith("digger", "B", "background"), sendAgent("digger", "go")}, [][2]string{start}
				first = "B says:"
			}
			model := script(calls)
			s, _, _ := rolesSession(t, model, executing(t))
			begun(t, s)
			pid := pidIn(t, pidfile)
			waitUntil(t, "the agent to end its turn", func() bool { return model.told("main", `[Event from the agent "builder"`, first) })
			if err := s.Agent().WaitForIdle(t.Context()); err != nil {
				t.Fatal(err)
			}
			has(t, "agent_close", mainCall(t, s, model, daxa2a.CloseTool, `{"name":"builder","drop_work":true}`), "Closed the agent builder.")

			line := by(mainCall(t, s, model, "tasks", `{}`), "the agent "+who)
			if commands(line) != 1 || !runs(pid) {
				t.Fatalf("tasks has %q of the agent %s; the command runs: %v", line, who, runs(pid))
			}
			note := ""
			for _, u := range model.of("main").users {
				if strings.HasPrefix(u, "[Background, still running]") {
					note = u
				}
			}
			if strings.Count(note, "(started by the agent "+who+")") != 1 || strings.Count(note, "\n- ") != 1 {
				t.Errorf("the note = %q, want the agent's command once", note)
			}
			if read := mainCall(t, s, model, "task_output", `{"id":"`+idOf(line)+`"}`); !strings.HasSuffix(read, "\none") {
				t.Errorf("task_output = %q, want what the command printed", read)
			}
			if out := mainCall(t, s, model, "task_cancel", `{"id":"`+idOf(line)+`"}`); !strings.HasSuffix(out, "\n[cancelled]") || strings.Contains(out, "late result") {
				t.Errorf("task_cancel = %q, want only that it was cancelled", out)
			}
			waitUntil(t, "the command to be stopped", func() bool { return !runs(pid) })
		})
	}
}

// An agent sees another's task only when it holds the tool that started it, and two
// agents that read one task each get the whole of its output.
func TestAPeerSeesWhatItHoldsTheToolOf(t *testing.T) {
	t.Parallel()
	pidfile := filepath.Join(t.TempDir(), "pid")
	model := script(map[string][][2]string{
		"main": {startIn("echo one; " + serving(pidfile)), makesWith("reader", "A", "read"), makesWith("runner", "B", "background")},
		"A":    {{"tasks", `{}`}},
	})
	s, _, _ := rolesSession(t, model, executing(t))
	begun(t, s)
	pidIn(t, pidfile)
	list := toolOf(t, s, "tasks", `{}`)
	if commands(list) != 1 {
		t.Fatalf("the main agent's tasks = %q, want its command", list)
	}
	read := [2]string{"task_output", `{"id":"` + idOf(list) + `"}`}
	model.then(map[string][][2]string{"main": {read, sendAgent("reader", "look"), sendAgent("runner", "look")}, "B": {{"tasks", `{}`}, read, read}})
	out := begun(t, s)
	if !strings.HasSuffix(out[0], "\none") {
		t.Fatalf("the main agent's read of the command: %q", out[0])
	}
	waitUntil(t, "both agents to have looked", func() bool { return len(model.of("A").everRead) == 1 && len(model.of("B").everRead) == 3 })
	if got := model.of("A").everRead[0]; got != "no tasks" {
		t.Errorf("an agent without the tool reads %q, want no tasks", got)
	}
	got := model.of("B").everRead
	if commands(by(got[0], "the main agent")) != 1 {
		t.Errorf("an agent with the tool reads %q, want the main agent's command", got[0])
	}
	if !strings.HasSuffix(got[1], "\none") || !strings.HasSuffix(got[2], "\n[no new output]") {
		t.Errorf("the agent's reads %q, want the whole output and then nothing new", got[1:])
	}
}

// Two A2A callers and the person each see their own work alone, a caller's agent's
// command among the caller's; and none reads or stops another's.
func TestCallersAndThePersonSeeTheirOwnTasks(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	start := func(who string) [2]string { return startIn("echo of " + who + "; " + serving(filepath.Join(dir, who))) }
	list := [2]string{"tasks", `{}`}
	model := script(map[string][][2]string{
		"main":  {start("main")},
		"ALICE": {start("alice"), makesWith("helper", "A", "background"), sendAgent("helper", "go")},
		"A":     {start("helper"), list},
	})
	s, _, _ := rolesSession(t, model, executing(t))
	begun(t, s)
	mine := pidIn(t, filepath.Join(dir, "main"))
	callerRuns(t, s, "ALICE go")
	waitUntil(t, "alice's agent to have looked", func() bool { return len(model.of("A").everRead) == 2 })
	if got := model.of("A").read; commands(got) != 2 || commands(by(got, "another agent")) != 1 {
		t.Errorf("alice's agent's tasks = %q, want its own command and alice's", got)
	}
	id := idOf(by(model.of("A").read, "another agent")) // alice's
	person := idOf(toolOf(t, s, "tasks", `{}`))
	model.then(map[string][][2]string{"BOB": {
		start("bob"), list, {"task_output", `{"id":"` + person + `"}`}, {"task_cancel", `{"id":"` + person + `"}`}, {"task_output", `{"id":"` + id + `"}`}, {"task_cancel", `{"id":"` + id + `"}`},
	}})
	callerRuns(t, s, "BOB go")
	bob := model.of("BOB").everRead
	if len(bob) < 4 {
		t.Fatalf("bob read %q", bob)
	}
	if commands(bob[1]) != 1 || strings.Contains(bob[1], "started by") || strings.Contains(bob[1], daxa2a.AgentSendTool) {
		t.Errorf("bob's tasks = %q, want his command alone", bob[1])
	}
	for _, out := range bob[2:] {
		if strings.Contains(out, "of main") || strings.Contains(out, "of alice") || strings.Contains(out, "[cancelled]") {
			t.Errorf("bob reached another's command: %q", out)
		}
	}
	if !runs(mine) || !runs(pidIn(t, filepath.Join(dir, "alice"))) {
		t.Error("bob stopped another's command")
	}
	if got := mainRead(t, s, model, list); commands(got) != 1 || strings.Contains(got, "started by") || strings.Contains(got, daxa2a.AgentSendTool) {
		t.Errorf("the person's tasks = %q, want the person's command alone", got)
	}
	for _, u := range model.of("main").users {
		if strings.Contains(u, "started by the agent") {
			t.Errorf("the person's note %q tells of a caller's task", u)
		}
	}
}

// mainRead is mainCall where work of the main agent's goes on.
func mainRead(t *testing.T, s *agent.Session, model *roles, call [2]string) string {
	t.Helper()
	model.then(map[string][][2]string{"main": {call}})
	return begun(t, s)[0]
}

// callerFront serves s to A2A callers, as dax serve does.
func callerFront(t *testing.T, s *agent.Session, opts ...fronta2a.Option) *fronta2a.Executor {
	exec := fronta2a.New(s.PeerConfig(), append(opts, fronta2a.WithRecorderFor(func(ctx context.Context, _ string, a *agentturn.Agent) (context.Context, func(), error) {
		p, err := s.OpenPeer(ctx, "")
		if err != nil {
			return nil, nil, err
		}
		return p.Attach(ctx, a, "A2A caller")
	}))...)
	t.Cleanup(func() { _ = exec.Close(context.Background()) })
	return exec
}

func callerSends(t *testing.T, h a2asrv.RequestHandler, blocking bool) *a2a.Task {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	res, err := h.OnSendMessage(ctx, &a2a.MessageSendParams{
		Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.TextPart{Text: "ALICE go"}),
		Config:  &a2a.MessageSendConfig{Blocking: &blocking},
	})
	if err != nil {
		t.Fatal(err)
	}
	task, ok := res.(*a2a.Task)
	if !ok {
		t.Fatalf("the answer is a %T", res)
	}
	return task
}

// What an A2A caller's agent left running is stopped when the caller's task ends, and
// when it is cancelled.
func TestACallersEndStopsWhatItsPeerLeftRunning(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"ended", "cancelled"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			pidfile := filepath.Join(t.TempDir(), "pid")
			model := script(map[string][][2]string{
				"ALICE": {makesWith("helper", "A", "background"), sendAgent("helper", "go")},
				"A":     {startIn(serving(pidfile))},
			})
			closed := how == "ended"
			if closed {
				// The agent gone, the caller's holds no task and its task ends:
				// nothing but the session's list holds the command.
				model.calls["ALICE"] = append(model.calls["ALICE"], dropping("helper"))
				model.hook = func(_ context.Context, role, _ string, outs []string) error {
					if role == "ALICE" && len(outs) == 2 {
						waitUntil(t, "the agent's command", func() bool { return len(model.of("A").everRead) > 0 })
					}
					return nil
				}
			}
			edits := []func(*agent.Options){executing(t)}
			if closed {
				edits = append(edits, goesOn) // it closes the agent at work
			}
			s, _, _ := rolesSession(t, model, edits...)
			h := callerFront(t, s).RequestHandler()
			task := callerSends(t, h, closed)
			pid := pidIn(t, pidfile)
			if closed && task.Status.State != a2a.TaskStateCompleted {
				t.Fatalf("the task is %s, want completed; outputs %q", task.Status.State, model.of("ALICE").everRead)
			}
			if !closed {
				// The command runs before its call has handed the task back.
				waitUntil(t, "the agent's call to answer", func() bool { return len(model.of("A").everRead) > 0 })
				if !runs(pid) {
					t.Fatal("the command ended before the cancel")
				}
				if _, err := h.OnCancelTask(t.Context(), &a2a.TaskIDParams{ID: task.ID}); err != nil {
					t.Fatal(err)
				}
			}
			waitUntil(t, "the caller's agent's command to be stopped", func() bool { return !runs(pid) })
		})
	}
}

// A caller's task whose agent waits for an answer is parked with its work; when the
// park ends, what that agent left running is stopped.
func TestAParkedCallersCommandStopsWhenItsParkEnds(t *testing.T) {
	t.Parallel()
	pidfile := filepath.Join(t.TempDir(), "pid")
	model := script(map[string][][2]string{"ALICE": {startIn(serving(pidfile)), {"ask_me", `{}`}}})
	s, _, _ := rolesSession(t, model, executing(t))
	// A tool of the caller's own, which only its answer answers.
	exec := callerFront(t, s, fronta2a.WithCallerTools(&openresponses.FunctionTool{Name: "ask_me", Parameters: json.RawMessage(`{"type":"object"}`)}))
	if task := callerSends(t, exec.RequestHandler(), true); task.Status.State != a2a.TaskStateInputRequired {
		t.Fatalf("the answer is %+v, want a task that waits", task)
	}
	pid := pidIn(t, pidfile)
	if !runs(pid) {
		t.Fatal("the parked caller's command is not running")
	}
	if err := exec.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the command to end with the park", func() bool { return !runs(pid) })
}

// The ids that agent_send, agent_read and agent_cancel take are found again once
// the result that first gave them is folded away: tasks lists the work, the first
// line of task_output has them, and a message with them joins that work. So with an
// agent made here and a configured one.
func TestAnAgentsTaskIsFoundAgainAfterAFold(t *testing.T) {
	t.Parallel()
	working := make(reporting)
	up := serve(t, working)
	t.Cleanup(func() { close(working) })
	for _, name := range []string{"scout", "painter"} {
		t.Run(name, func(t *testing.T) {
			calls := [][2]string{sendAgent(name, "look around")}
			if name == "scout" {
				calls = append([][2]string{made(name, "S", "")}, calls...)
			}
			model := script(map[string][][2]string{"main": calls, "S": nil})
			s, _, free := heldAt(t, model, "S", always, func(o *agent.Options) {
				o.Policy.User.Allow = append(o.Policy.User.Allow, "peer(painter)")
				o.Extensions = []extension.Extension{coding.New(0), tasks.New(),
					daxa2a.New(daxa2a.Options{Subagent: scriptedSub, Remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, CardTimeout: patience})}
			})
			defer free()
			sent := begun(t, s)
			if name == "painter" {
				waitUntil(t, "what it said so far", func() bool { return model.told("main", "so far") })
			}
			if err := s.Agent().WaitForIdle(t.Context()); err != nil {
				t.Fatal(err)
			}
			first := sent[len(sent)-1]
			if err := s.Agent().SetTranscript(nil); err != nil {
				t.Fatal(err)
			}
			// The agent works on, so no call waits for the session to rest.
			call := func(tool, args string) string {
				model.then(map[string][][2]string{"main": {{tool, args}}})
				return begun(t, s)[0]
			}
			row := regexp.MustCompile(`(?m)^  (\w{8})  +\d+s  "` + name + `: look around"`).FindStringSubmatch(call("tasks", `{}`))
			if row == nil {
				t.Fatalf("tasks does not list the work: %q", model.of("main").read)
			}
			head, _, _ := strings.Cut(call("task_output", `{"id":"`+row[1]+`"}`), "\n")
			task, at := taskID.FindStringSubmatch(head), contextID.FindStringSubmatch(head)
			if task == nil || at == nil || task[1] != taskID.FindStringSubmatch(first)[1] || at[1] != contextID.FindStringSubmatch(first)[1] {
				t.Fatalf("the first line of task_output is %q, want the ids of %q", head, first)
			}
			if name == "painter" {
				// The agent behind it takes one message at a time.
				has(t, "agent_read", call(daxa2a.AgentReadTool, `{"agent":"painter","task":"`+task[1]+`"}`), `task "`+task[1]+`" working`)
				return
			}
			has(t, "agent_send", call(daxa2a.AgentSendTool, agentCall(name, "and more", `,"task":"`+task[1]+`"`)), "Sent. The answer comes with the task already running.")
		})
	}
}
