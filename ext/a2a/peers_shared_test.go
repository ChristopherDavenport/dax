package a2a_test

// The session's one list of what runs in the workspace, over an executor
// served in this process: who sees whose task, what outlives a peer, and
// what an A2A caller's end stops.

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/a2aproject/a2a-go/a2a"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/tool"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/offer"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"
)

// teamScript is the model of every agent of a session. A request is of the
// peer whose marker its instructions hold, else of the A2A caller its first
// user message names (ALICE, BOB), else of the main agent. Each makes its
// calls in order, one a request, and then answers "ok". "$ID" in a call's
// arguments is the first background task its outputs name.
type teamScript struct {
	mu    sync.Mutex
	calls map[string][][2]string
	// outs are the outputs each agent's last request held, and input its
	// last request's messages.
	outs  map[string][]string
	input map[string][]string
}

func (s *teamScript) add(who, name, args string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.calls == nil {
		s.calls = map[string][][2]string{}
	}
	s.calls[who] = append(s.calls[who], [2]string{name, args})
}

func (s *teamScript) outputsOf(who string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.outs[who])
}

// lastInput is the messages of who's last request.
func (s *teamScript) lastInput(who string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.input[who])
}

var backgroundLine = regexp.MustCompile(`\[([^\]\s]+)\] background \(call `)

func (s *teamScript) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	var outs, users []string
	made := 0
	for _, it := range sentInput(req) {
		switch v := it.(type) {
		case *openresponses.Message:
			if v.Role == openresponses.RoleUser {
				users = append(users, v.Text())
			}
		case *openresponses.FunctionCall:
			made++
		case *openresponses.FunctionCallOutput:
			outs = append(outs, v.Output.Text)
		}
	}
	who := ""
	for _, m := range []string{"AAA-MARKER", "BBB-MARKER"} {
		if strings.Contains(fmt.Sprint(req.Instructions), m) {
			who = m[:3]
		}
	}
	if who == "" {
		who = "main"
		if len(users) > 0 {
			for _, c := range []string{"ALICE", "BOB"} {
				if strings.HasPrefix(users[0], c) {
					who = c
				}
			}
		}
	}
	s.mu.Lock()
	if s.outs == nil {
		s.outs, s.input = map[string][]string{}, map[string][]string{}
	}
	s.outs[who], s.input[who] = outs, users
	var next *[2]string
	if calls := s.calls[who]; made < len(calls) {
		next = &calls[made]
	}
	s.mu.Unlock()

	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	if next != nil {
		args := next[1]
		if strings.Contains(args, "$ID") {
			if m := backgroundLine.FindStringSubmatch(strings.Join(outs, "\n")); m != nil {
				args = strings.ReplaceAll(args, "$ID", m[1])
			}
		}
		c, err := em.FunctionCall("", next[0])
		if err != nil {
			return err
		}
		if err := c.Arguments(args); err != nil {
			return err
		}
		if err := c.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text("ok"); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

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
	ex, err := agent.ConnectExecutor(ctx, ct, agent.ExecutorOptions{Name: "dax", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ex.Close() })
	return ex
}

// teamSession is a session over model whose tools run in a served
// executor, every call the tests make allowed.
func teamSession(t *testing.T, model *teamScript, with ...func(*agent.Options)) *agent.Session {
	t.Helper()
	o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	o.Policy.User.Allow = append(o.Policy.User.Allow, "background", "bash", "task_cancel", daxa2a.CloseTool)
	o.Extensions = append(o.Extensions, tasks.New())
	o.Executor = servedExecutor(t)
	for _, fn := range with {
		fn(&o)
	}
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess
}

func createPeer(name, marker, more string) string {
	return `{"name":"` + name + `","description":"works","instructions":"You are the ` + marker + ` peer."` + more + `}`
}

func startCommand(command string) string {
	args, _ := json.Marshal(map[string]string{"action": "start", "command": command})
	return string(args)
}

// drive runs the main agent on text, and returns its calls' outputs.
func drive(t *testing.T, sess *agent.Session, text string) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText(text))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run of %q: %+v, %v", text, end, err)
	}
	var out []string
	for _, it := range end.Items {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			if _, late := agentsession.LateOf(o); !late {
				out = append(out, o.Output.Text)
			}
		}
	}
	return out
}

// mainCall has the main agent make one call, and returns its output.
func mainCall(t *testing.T, sess *agent.Session, model *teamScript, name, args string) string {
	t.Helper()
	// The script's next call is the one after those the transcript holds.
	made := 0
	for _, it := range sess.Agent().State().Transcript {
		if _, ok := it.(*openresponses.FunctionCall); ok {
			made++
		}
	}
	model.mu.Lock()
	n := len(model.calls["main"])
	model.mu.Unlock()
	if n != made {
		t.Fatalf("the script has %d calls of the main agent and it made %d", n, made)
	}
	model.add("main", name, args)
	out := drive(t, sess, "do it")
	if len(out) != 1 {
		t.Fatalf("%s answered %q", name, out)
	}
	return out[0]
}

func stopped(command string) bool {
	for wait := time.Now().Add(10 * time.Second); time.Now().Before(wait); time.Sleep(50 * time.Millisecond) {
		if !running(command) {
			return true
		}
	}
	return false
}

// lineOf is the line of a tasks output that holds mark, "" for none.
func lineOf(list, mark string) string {
	for _, l := range strings.Split(list, "\n") {
		if strings.Contains(l, mark) {
			return l
		}
	}
	return ""
}

// A peer's command is on the session's list: it runs on when the peer is
// closed, the main agent's tasks lists it as the peer's, task_output reads
// it, the note names it once, and task_cancel stops it, promising no late
// result. A peer's own peer's the same.
func TestAClosedPeersCommandStaysListed(t *testing.T) {
	for _, tc := range []struct {
		name, by, command string
		script            func(m *teamScript, command string)
	}{
		{"a peer's", "builder", "echo one; sleep 41.1931", func(m *teamScript, command string) {
			m.add("AAA", "background", startCommand(command))
		}},
		{"a nested peer's", "digger", "echo one; sleep 41.2932", func(m *teamScript, command string) {
			m.add("AAA", daxa2a.CreateTool, createPeer("digger", "BBB-MARKER", `,"tools":["background"]`))
			m.add("AAA", daxa2a.SendTool, `{"peer":"digger","input":"go"}`)
			m.add("BBB", "background", startCommand(command))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := &teamScript{}
			model.add("main", daxa2a.CreateTool, createPeer("builder", "AAA-MARKER", `,"tools":["background","peer_create","peer_send"]`))
			model.add("main", daxa2a.SendTool, `{"peer":"builder","input":"go"}`)
			tc.script(model, tc.command)
			sess := teamSession(t, model)
			out := drive(t, sess, "go")
			sleep := tc.command[strings.Index(tc.command, "sleep"):]
			if !running(sleep) {
				t.Fatalf("the command is not running; outputs %q", out)
			}

			closed := mainCall(t, sess, model, daxa2a.CloseTool, `{"name":"builder","drop_work":true}`)
			t.Logf("peer_close: %q", closed)
			if !running(sleep) {
				t.Fatalf("closing the peer stopped its command")
			}

			list := mainCall(t, sess, model, "tasks", `{}`)
			t.Logf("tasks: %q", list)
			line := lineOf(list, "(started by the peer "+tc.by+")")
			if !strings.Contains(line, "] background (call ") || !strings.Contains(line, ") working for ") {
				t.Fatalf("tasks = %q, want the command as the peer %s's", list, tc.by)
			}
			var note string
			for _, u := range model.lastInput("main") {
				if strings.HasPrefix(u, "[Background, still running]") {
					note = u
				}
			}
			t.Logf("note: %q", note)
			if n := strings.Count(note, "(started by the peer "+tc.by+")"); n != 1 || strings.Count(note, "- background ") != 1 {
				t.Errorf("the note = %q, want the peer's command once", note)
			}

			id := backgroundLine.FindStringSubmatch(line)[1]
			read := mainCall(t, sess, model, "task_output", `{"id":"`+id+`"}`)
			if !strings.HasSuffix(read, "\none") {
				t.Errorf("task_output = %q, want what the command printed", read)
			}
			answer := mainCall(t, sess, model, "task_cancel", `{"id":"`+id+`"}`)
			t.Logf("task_cancel: %q", answer)
			if !strings.HasSuffix(answer, "\n[cancelled]") || strings.Contains(answer, "late result") {
				t.Errorf("task_cancel = %q, want only that it was cancelled", answer)
			}
			if !stopped(sleep) {
				t.Errorf("the command still runs after task_cancel")
			}
		})
	}
}

// A peer sees another agent's task only when it holds the tool that started
// it, and two agents that read one task each get the whole of its output.
func TestAPeerSeesWhatItHoldsTheToolOf(t *testing.T) {
	const command = "echo one; sleep 41.3933"
	model := &teamScript{}
	model.add("main", "background", startCommand(command))
	model.add("main", "tasks", `{}`)
	model.add("main", "task_output", `{"id":"$ID"}`)
	model.add("main", daxa2a.CreateTool, createPeer("reader", "AAA-MARKER", `,"tools":["read"]`))
	model.add("main", daxa2a.SendTool, `{"peer":"reader","input":"look"}`)
	model.add("main", daxa2a.CreateTool, createPeer("runner", "BBB-MARKER", `,"tools":["background"]`))
	model.add("main", daxa2a.SendTool, `{"peer":"runner","input":"look"}`)
	model.add("AAA", "tasks", `{}`)
	model.add("BBB", "tasks", `{}`)
	model.add("BBB", "task_output", `{"id":"$ID"}`)
	model.add("BBB", "task_output", `{"id":"$ID"}`)
	sess := teamSession(t, model)
	out := drive(t, sess, "go")
	if len(out) != 7 || !strings.HasSuffix(out[2], "\none") {
		t.Fatalf("the main agent's outputs %q, want its read of the command", out)
	}
	if got := model.outputsOf("AAA"); len(got) != 1 || got[0] != "no tasks" {
		t.Errorf("a peer without the tool reads %q, want no tasks", got)
	}
	got := model.outputsOf("BBB")
	if len(got) != 3 || !strings.Contains(got[0], "(started by the main agent)") {
		t.Fatalf("a peer with the tool reads %q, want the main agent's command", got)
	}
	if !strings.HasSuffix(got[1], "\none") || !strings.HasSuffix(got[2], "\n[no new output]") {
		t.Errorf("the peer's reads %q, want the whole output and then nothing new", got[1:])
	}
}

// ownPlace derives the one place ex serves.
type ownPlace struct {
	agent.PeerPlaces
	ex *agent.Executor
}

func (p ownPlace) Derive(context.Context) (agent.PeerPlace, error) { return ownPlaceOf{p.ex}, nil }
func (ownPlace) Keep() bool                                        { return false }
func (ownPlace) State(context.Context, string) (string, error)     { return "working", nil }

type ownPlaceOf struct{ ex *agent.Executor }

func (ownPlaceOf) Handle() string               { return "p1" }
func (p ownPlaceOf) Executor() connect.Executor { return p.ex.Backend() }
func (ownPlaceOf) Return(context.Context) error { return nil }
func (ownPlaceOf) Drop(context.Context) error   { return nil }
func (ownPlaceOf) Close() error                 { return nil }

// A peer in a place of its own and the main agent see their own place's
// tasks alone.
func TestAPeerInItsOwnPlaceSeesItsPlaceAlone(t *testing.T) {
	const mine, its = "sleep 41.4934", "sleep 41.5935"
	model := &teamScript{}
	model.add("main", "background", startCommand(mine))
	model.add("main", daxa2a.CreateTool, createPeer("copy", "AAA-MARKER", `,"tools":["background"],"place":"clone"`))
	model.add("main", daxa2a.SendTool, `{"peer":"copy","input":"go"}`)
	model.add("AAA", "background", startCommand(its))
	model.add("AAA", "tasks", `{}`)
	place := servedExecutor(t)
	sess := teamSession(t, model, func(o *agent.Options) { o.PeerPlaces = ownPlace{ex: place} })
	out := drive(t, sess, "go")
	if !running(mine) || !running(its) {
		t.Fatalf("the commands are not running; outputs %q", out)
	}
	got := model.outputsOf("AAA")
	if len(got) != 2 || strings.Count(got[1], "] background (call ") != 1 || strings.Contains(got[1], "started by") {
		t.Errorf("the peer's tasks = %q, want its own command alone", got)
	}
	list := mainCall(t, sess, model, "tasks", `{}`)
	if strings.Count(list, "] background (call ") != 1 || strings.Contains(list, "started by") {
		t.Errorf("the main agent's tasks = %q, want its own command and nothing of the peer's place", list)
	}
	for _, u := range model.lastInput("main") {
		if strings.Contains(u, "started by the peer") {
			t.Errorf("the note %q tells of a task of the peer's place", u)
		}
	}
}

// caller is an A2A caller's conversation on sess, named by the first word
// of what it is sent.
func callerRuns(t *testing.T, sess *agent.Session, text string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	p, err := sess.OpenPeer(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	a := agentturn.New(sess.PeerConfig())
	rctx, detach, err := p.Attach(ctx, a, "A2A caller "+text)
	if err != nil {
		t.Fatal(err)
	}
	// The conversation's task is not over until the test is: its detach
	// stops what it left running.
	t.Cleanup(func() {
		cctx, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_, _ = a.CloseTasks(cctx)
		detach()
	})
	if _, err := a.Prompt(rctx, openresponses.UserText(text)); err != nil {
		t.Fatal(err)
	}
}

// Two A2A callers and the person each see their own work alone, a caller's
// peer's command among the caller's.
func TestCallersAndThePersonSeeTheirOwnTasks(t *testing.T) {
	model := &teamScript{}
	model.add("main", "background", startCommand("sleep 41.6936"))
	model.add("ALICE", "background", startCommand("sleep 41.7937"))
	model.add("ALICE", daxa2a.CreateTool, createPeer("helper", "AAA-MARKER", `,"tools":["background"]`))
	model.add("ALICE", daxa2a.SendTool, `{"peer":"helper","input":"go"}`)
	model.add("ALICE", "tasks", `{}`)
	model.add("AAA", "background", startCommand("sleep 41.8938"))
	model.add("AAA", "tasks", `{}`)
	model.add("BOB", "background", startCommand("sleep 41.9939"))
	model.add("BOB", "tasks", `{}`)
	sess := teamSession(t, model)
	drive(t, sess, "go")
	callerRuns(t, sess, "ALICE go")
	callerRuns(t, sess, "BOB go")

	commands := func(list string) int { return strings.Count(list, "] background (call ") }
	alice := model.outputsOf("ALICE")
	list := alice[len(alice)-1]
	if commands(list) != 2 || lineOf(list, "(started by the peer helper)") == "" {
		t.Errorf("alice's tasks = %q, want her command and her peer's", list)
	}
	helper := model.outputsOf("AAA")
	if list = helper[len(helper)-1]; commands(list) != 2 || lineOf(list, "(started by another agent)") == "" {
		t.Errorf("alice's peer's tasks = %q, want its own command and alice's", list)
	}
	bob := model.outputsOf("BOB")
	if list = bob[len(bob)-1]; commands(list) != 1 || strings.Contains(list, "started by") || strings.Contains(list, daxa2a.SendTool) {
		t.Errorf("bob's tasks = %q, want his command alone", list)
	}
	list = mainCall(t, sess, model, "tasks", `{}`)
	if commands(list) != 1 || strings.Contains(list, "started by") || strings.Contains(list, daxa2a.SendTool) {
		t.Errorf("the person's tasks = %q, want the person's command alone", list)
	}
	for _, u := range model.lastInput("main") {
		if strings.Contains(u, "started by the peer") {
			t.Errorf("the person's note %q tells of a caller's task", u)
		}
	}
}

// What an A2A caller's peer left running is stopped when the caller's task
// ends, and when it is cancelled, in a place of the peer's own too.
func TestACallersEndStopsWhatItsPeerLeftRunning(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		cancel, clone bool
	}{
		{"ended", "sleep 42.1941", false, false},
		{"cancelled", "sleep 42.2942", true, false},
		{"cancelled, in a place of the peer's own", "sleep 42.3943", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := &teamScript{}
			more, with := `,"tools":["background"]`, []func(*agent.Options){}
			if tc.clone {
				place := servedExecutor(t)
				more, with = more+`,"place":"clone"`, append(with, func(o *agent.Options) { o.PeerPlaces = ownPlace{ex: place} })
			}
			model.add("ALICE", daxa2a.CreateTool, createPeer("helper", "AAA-MARKER", more))
			model.add("ALICE", daxa2a.SendTool, `{"peer":"helper","input":"go"}`)
			if !tc.cancel {
				// The peer gone, the caller's agent holds no task and its task
				// ends: nothing but the session's list holds the command.
				model.add("ALICE", daxa2a.CloseTool, `{"name":"helper","drop_work":true}`)
			}
			model.add("AAA", "background", startCommand(tc.command))
			sess := teamSession(t, model, with...)
			ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
			defer cancel()
			exec := fronta2a.New(sess.PeerConfig(), fronta2a.WithRecorderFor(func(ctx context.Context, _ string, a *agentturn.Agent) (context.Context, func(), error) {
				p, err := sess.OpenPeer(ctx, "")
				if err != nil {
					return nil, nil, err
				}
				return p.Attach(ctx, a, "A2A caller")
			}))
			t.Cleanup(func() { _ = exec.Close(context.Background()) })
			blocking := !tc.cancel
			h := exec.RequestHandler()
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
			if tc.cancel {
				for wait := time.Now().Add(20 * time.Second); !running(tc.command); time.Sleep(50 * time.Millisecond) {
					if time.Now().After(wait) {
						t.Fatal("the peer's command never ran")
					}
				}
				// The command runs before its call has handed the task back.
				for wait := time.Now().Add(20 * time.Second); len(model.outputsOf("AAA")) == 0; time.Sleep(50 * time.Millisecond) {
					if time.Now().After(wait) {
						t.Fatal("the peer's call never answered")
					}
				}
				if _, err := h.OnCancelTask(ctx, &a2a.TaskIDParams{ID: task.ID}); err != nil {
					t.Fatal(err)
				}
			} else if task.Status.State != a2a.TaskStateCompleted {
				t.Fatalf("the task is %s, want completed; outputs %q", task.Status.State, model.outputsOf("ALICE"))
			}
			if len(model.outputsOf("AAA")) == 0 {
				t.Fatal("the peer's command was never started")
			}
			if !stopped(tc.command) {
				t.Errorf("the caller's peer's command still runs after the caller's task %s", tc.name)
			}
		})
	}
}

// A caller's task whose agent waits for an answer is parked with its work;
// when the park ends, what that agent left running is stopped.
func TestAParkedCallersCommandStopsWhenItsParkEnds(t *testing.T) {
	const command = "sleep 42.4944"
	model := &teamScript{}
	model.add("ALICE", "background", startCommand(command))
	model.add("ALICE", "ask_me", `{}`)
	sess := teamSession(t, model)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	exec := fronta2a.New(sess.PeerConfig(),
		// A tool of the caller's own, which only its answer answers.
		fronta2a.WithCallerTools(&openresponses.FunctionTool{Name: "ask_me", Parameters: json.RawMessage(`{"type":"object"}`)}),
		fronta2a.WithRecorderFor(func(ctx context.Context, _ string, a *agentturn.Agent) (context.Context, func(), error) {
			p, err := sess.OpenPeer(ctx, "")
			if err != nil {
				return nil, nil, err
			}
			return p.Attach(ctx, a, "A2A caller")
		}))
	t.Cleanup(func() { _ = exec.Close(context.Background()) })
	res, err := exec.RequestHandler().OnSendMessage(ctx, &a2a.MessageSendParams{
		Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.TextPart{Text: "ALICE go"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if task, ok := res.(*a2a.Task); !ok || task.Status.State != a2a.TaskStateInputRequired {
		t.Fatalf("the answer is %+v, want a task that waits", res)
	}
	if !running(command) {
		t.Fatal("the parked caller's command is not running")
	}
	if err := exec.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if !stopped(command) {
		t.Error("the command still runs after the park ended")
	}
}

// Where the tools run in dax's process, the agent whose command another
// cancels is told who did.
func TestTheOwnerIsToldWhoCancelledItsCommand(t *testing.T) {
	model := &teamScript{}
	model.add("main", "background", startCommand("sleep 42.5945"))
	model.add("main", daxa2a.CreateTool, createPeer("runner", "BBB-MARKER", `,"tools":["background"]`))
	model.add("main", daxa2a.SendTool, `{"peer":"runner","input":"stop it"}`)
	model.add("BBB", "tasks", `{}`)
	model.add("BBB", "task_cancel", `{"id":"$ID"}`)
	sess := teamSession(t, model, func(o *agent.Options) { o.Executor = nil })
	drive(t, sess, "go")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := sess.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	var late []string
	for _, it := range sess.Agent().State().Transcript {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			if _, is := agentsession.LateOf(o); is {
				late = append(late, o.Output.Text)
			}
		}
	}
	if len(late) != 1 || !strings.Contains(late[0], "by the peer runner") {
		t.Errorf("the main agent's late results %q, want one that says the peer cancelled it", late)
	}
}
