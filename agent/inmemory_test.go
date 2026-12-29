package agent

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agenttool/mcpclient"
	"github.com/ChristopherDavenport/agenttool/mcpserver"
	"github.com/ChristopherDavenport/agentturn"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/remote"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	dtasks "github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/authn"
	"github.com/ChristopherDavenport/dax/tool"
)

// shellWorkspace is dir as a workspace whose commands find a shell.
func shellWorkspace(t *testing.T, dir string) *workspace.Local {
	t.Helper()
	ws, err := workspace.NewLocal(dir, tool.DefaultEnv(nil))
	must(t, err)
	t.Cleanup(func() { ws.Close() })
	return ws
}

// remoteOfDir is dir served over agentworkspace's remote and dialed, a
// workspace.Workspace that is not Local and whose files and processes are
// reached over HTTP.
func remoteOfDir(t *testing.T, dir string) workspace.Workspace {
	t.Helper()
	h, err := remote.NewHandler(shellWorkspace(t, dir), remote.WithAuthenticator(authn.New(map[string]remote.Principal{
		"tok": {Name: "test", Scopes: []remote.Scope{remote.ScopeRead, remote.ScopeWrite, remote.ScopeExec}},
	}).Authenticator(remote.ErrUnauthenticated)))
	must(t, err)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	t.Cleanup(func() { h.Close() })
	c, err := remote.Dial(t.Context(), srv.URL, remote.WithHTTPClient(bearer(t, srv.URL, "tok")))
	must(t, err)
	t.Cleanup(func() { c.Close() })
	return c
}

// A session given no executor serves its tools in this process and reaches
// them over MCP in memory, whatever workspace it has: a read, an edit, a
// failing command, and a background command read with task_output, whose
// end is the call's late result.
func TestASessionsToolsRunThroughAServerInThisProcess(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		workspace func(t *testing.T, dir string) workspace.Workspace
		kind      string
	}{
		{"this directory", nil, workspace.KindLocal},
		{"a stand-in container", func(t *testing.T, dir string) workspace.Workspace {
			ws := &boxed{Local: shellWorkspace(t, dir)}
			t.Cleanup(func() { ws.Close() })
			return ws
		}, workspace.KindContainer},
		{"a remote", remoteOfDir, workspace.KindRemote},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			model := &byOutputs{steps: []func([]string) [2]string{
				func([]string) [2]string { return [2]string{"read", `{"path":"a.txt"}`} },
				func([]string) [2]string {
					return [2]string{"edit", `{"path":"a.txt","old_string":"one","new_string":"two"}`}
				},
				func([]string) [2]string { return [2]string{"bash", `{"command":"echo out; echo err >&2; exit 3"}`} },
				func([]string) [2]string {
					return [2]string{"background", `{"action":"start","command":"echo started; while [ ! -e go ]; do sleep 0.05; done; echo finished"}`}
				},
				func(outs []string) [2]string {
					return [2]string{"task_output", `{"id":"` + servedTaskID(outs[3]) + `"}`}
				},
			}}
			o := options(t, model)
			o.Extensions = append(o.Extensions, dtasks.New())
			write(t, filepath.Join(o.Dir, "a.txt"), "one\n")
			if tc.workspace != nil {
				o.Workspace = tc.workspace(t, o.Dir)
			}
			s, err := New(ctx, o)
			must(t, err)
			defer s.Close()
			if _, ok := s.x.(*inMemory); !ok {
				t.Fatalf("the tools run through %T, want the server in this process", s.x)
			}
			if d := s.x.Descriptor(); d.Kind != tc.kind {
				t.Errorf("the executor says it acts in a %s workspace, want %s", d.Kind, tc.kind)
			}
			_, err = promptOn(ctx, s, "go", nil)
			must(t, err)
			outs := outputs(s)
			if len(outs) != 5 {
				t.Fatalf("outputs = %q, want five", outs)
			}
			for i, want := range []string{"one", "a.txt", "out", "is running as task ", "started"} {
				if !strings.Contains(outs[i], want) {
					t.Errorf("output %d = %q, want %q in it", i, outs[i], want)
				}
			}
			if !strings.Contains(outs[2], "err") || !strings.Contains(outs[2], "3") || strings.HasPrefix(outs[2], "executor:") {
				t.Errorf("the failing command = %q", outs[2])
			}
			if b, err := os.ReadFile(filepath.Join(o.Dir, "a.txt")); err != nil || string(b) != "two\n" {
				t.Errorf("a.txt = %q, %v", b, err)
			}
			write(t, filepath.Join(o.Dir, "go"), "")
			waitCond(t, "the late result", func() bool { return lateOutput(s) != "" })
			if late := lateOutput(s); !strings.Contains(late, "exited 0") || !strings.HasSuffix(late, "finished") {
				t.Errorf("the late result = %q", late)
			}
		})
	}
}

// pidIn is the process ID the file holds, once it holds one.
func pidIn(t *testing.T, path string) int {
	t.Helper()
	var pid int
	waitCond(t, "a process ID in "+path, func() bool {
		b, err := os.ReadFile(path)
		if err != nil || !strings.HasSuffix(string(b), "\n") {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(b)))
		return err == nil
	})
	return pid
}

// gone waits for the process to be gone.
func gone(t *testing.T, what string, pid int) {
	t.Helper()
	waitCond(t, what+" to be gone", func() bool { return syscall.Kill(pid, 0) != nil })
}

// withChild is a command that says its own process ID and its child's, and
// waits for the child.
const withChild = `echo $$ > parent; sleep 300 & echo $! > child; wait`

// Esc on a running command kills it and what it started.
func TestAnAbortKillsARunningCommandAndItsChildren(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	o := options(t, &scripted{calls: [][2]string{{"bash", `{"command":"` + withChild + `"}`}}})
	s, err := New(ctx, o)
	must(t, err)
	defer s.Close()
	done := make(chan *agentturn.RunEnd, 1)
	go func() {
		end, _ := promptOn(ctx, s, "run it", nil)
		done <- end
	}()
	parent, child := pidIn(t, filepath.Join(o.Dir, "parent")), pidIn(t, filepath.Join(o.Dir, "child"))
	s.Abort()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the run did not end")
	}
	gone(t, "the command", parent)
	gone(t, "the command's child", child)
}

// A person's interrupt of the main agent's run cancels the tasks that run's
// own calls handed back: one handed back already, and one whose call had not
// answered yet, which no agent would otherwise hear of.
func TestAnAbortCancelsTheRunsOwnBackgroundCommand(t *testing.T) {
	t.Parallel()
	start := [2]string{"background", `{"action":"start","command":"` + withChild + `"}`}
	for _, tc := range []struct {
		name  string
		calls [][2]string
		// ready is the file whose presence says the run may be interrupted.
		ready string
	}{
		{"before the call answers", [][2]string{start}, "child"},
		{"once the task is handed back", [][2]string{start, {"bash", `{"command":"echo $$ > later; sleep 300"}`}}, "later"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			o := options(t, &scripted{calls: tc.calls})
			s, err := New(ctx, o)
			must(t, err)
			defer s.Close()
			done := make(chan struct{})
			go func() {
				defer close(done)
				_, _ = promptOn(ctx, s, "run it", nil)
			}()
			pidIn(t, filepath.Join(o.Dir, tc.ready))
			parent, child := pidIn(t, filepath.Join(o.Dir, "parent")), pidIn(t, filepath.Join(o.Dir, "child"))
			s.Abort()
			select {
			case <-done:
			case <-time.After(30 * time.Second):
				t.Fatal("the run did not end")
			}
			gone(t, "the command", parent)
			gone(t, "the command's child", child)
			waitCond(t, "no task open", func() bool { return len(s.Agent().Tasks()) == 0 })
		})
	}
}

// After dax is killed, a resumed local session does not stop what a
// background command left running, since its record names no process: it
// records the task as lost, and the command runs on.
func TestAResumeAfterAKillRecordsTheCommandLostAndLeavesItRunning(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	o := options(t, &scripted{calls: [][2]string{{"background", `{"action":"start","command":"echo $$ > pid; exec sleep 300"}`}}})
	s, err := New(ctx, o)
	must(t, err)
	defer s.Close()
	_, err = promptOn(ctx, s, "start it", nil)
	must(t, err)
	pid := pidIn(t, filepath.Join(o.Dir, "pid"))
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	// The store as a dax killed now would leave it: no close ran.
	killed := o
	killed.Root = filepath.Join(t.TempDir(), "sessions")
	killed.Streamer = &scripted{}
	must(t, os.CopyFS(killed.Root, os.DirFS(o.Root)))

	r, err := Resume(ctx, killed, s.ID())
	must(t, err)
	defer r.Close()
	var last agenttool.Background
	waitCond(t, "the task's ended record", func() bool {
		for _, rec := range taskRecords(t, r) {
			last = rec
		}
		return last.Phase == agenttool.BackgroundEnded
	})
	if !strings.HasPrefix(last.Reason, "lost") {
		t.Errorf("the task's ended record = %+v, want lost", last)
	}
	if syscall.Kill(pid, 0) != nil {
		t.Error("the resume stopped the command, which its record does not name")
	}
}

// gatedStore calls opened, when it is set, before it opens a session.
type gatedStore struct {
	*agentsession.MemoryStore
	opened atomic.Pointer[func()]
}

func (st *gatedStore) Open(ctx context.Context, id string) (*agentsession.Session, error) {
	if fn := st.opened.Load(); fn != nil {
		(*fn)()
	}
	return st.MemoryStore.Open(ctx, id)
}

// A background command that exits by itself as the session closes, before the close
// has cancelled it, has its own end on the record, once, and the resumed session's first
// request holds its output.
func TestACommandThatExitsAsTheSessionClosesHasItsOwnEnd(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	const command = "while [ ! -e go ]; do sleep 0.01; done; echo it-finished"
	o := options(t, &scripted{calls: [][2]string{{"background", `{"action":"start","command":"` + command + `"}`}}})
	store := &gatedStore{MemoryStore: agentsession.NewMemoryStore()}
	o.Store = store
	// The command exits as the close asks what ends with the session, or as anything
	// reads the record at the close.
	var task agenttool.Task
	exits := sync.OnceFunc(func() {
		write(t, filepath.Join(o.Dir, "go"), "")
		<-task.Done()
	})
	o.Extensions = append(o.Extensions, extension.Extension{Name: "as-it-closes", Kit: func(env extension.Env) ([]agentkit.Option, error) {
		if e, ok := env.(interface {
			EndsWithSession(func(agentturn.KeptTask) bool)
		}); ok {
			e.EndsWithSession(func(agentturn.KeptTask) bool { exits(); return false })
		}
		return nil, nil
	}})
	s, err := New(ctx, o)
	must(t, err)
	defer s.Close()
	_, err = promptOn(ctx, s, "start it", nil)
	must(t, err)
	tasks := s.Agent().Tasks()
	if len(tasks) != 1 {
		t.Fatalf("tasks = %v, want the command's", tasks)
	}
	for _, task = range tasks {
	}
	store.opened.Store(&exits)
	must(t, s.Close())
	store.opened.Store(nil)

	recorded, err := store.Open(ctx, s.ID())
	must(t, err)
	var ends []string
	for _, e := range recorded.Entries() {
		c, ok := e.(*agentsession.CustomEntry)
		if !ok || c.NS != agenttool.BackgroundNS {
			continue
		}
		var bg agenttool.Background
		must(t, json.Unmarshal(c.Data, &bg))
		if bg.Phase == agenttool.BackgroundEnded {
			ends = append(ends, bg.Reason)
		}
	}
	if !slices.Equal(ends, []string{"completed"}) {
		t.Errorf("the ends on the record are %q, want completed once", ends)
	}

	o.Streamer = &scripted{}
	r, err := Resume(ctx, o, s.ID())
	must(t, err)
	defer r.Close()
	_, err = promptOn(ctx, r, "go on", nil)
	must(t, err)
	if late := lateOutput(r); !strings.Contains(late, "exited 0") || !strings.HasSuffix(late, "it-finished") {
		t.Errorf("the resumed session's late result = %q, want the command's", late)
	}
}

// A task of an MCP server's of the user's goes on when the session closes, also where the
// server's name for its tool is that of a tool served in this process: it is not
// cancelled, and its record is left open for a resumed session.
func TestTheCloseLeavesAnMCPServersTask(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	srv := mcp.NewServer(&mcp.Implementation{Name: "ci", Version: "test"}, nil)
	_, err := mcpserver.AddTasks(srv, mcpserver.TasksOptions{})
	must(t, err)
	must(t, mcpserver.AddTools(srv, agenttool.NewFunc("background", "Run.", nil, func(ctx context.Context, _ agenttool.Call) (agenttool.Result, error) {
		return agenttool.RunAsTask(ctx, agenttool.Text("running"), func(ctx context.Context) (agenttool.Result, error) {
			<-ctx.Done()
			return agenttool.Result{}, ctx.Err()
		})
	})))
	var cancels atomic.Int32
	srv.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == mcpclient.TasksCancelMethod {
				cancels.Add(1)
			}
			return next(ctx, method, req)
		}
	})
	st, ct := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st, nil)
	must(t, err)
	t.Cleanup(func() { ss.Close() })

	o := options(t, &scripted{calls: [][2]string{{"mcp__ci__background", `{}`}}})
	s, err := New(ctx, o)
	must(t, err)
	defer s.Close()
	tr, opts, err := s.mcpConnect(ctx, "ci", mcpDial(func(context.Context) (mcp.Transport, error) { return ct, nil }), false)
	must(t, err)
	_, err = s.Kit.AddMCPTransport(ctx, tr, opts...)
	must(t, err)
	_, err = promptOn(ctx, s, "start it", nil)
	must(t, err)
	if tasks := s.Agent().Tasks(); len(tasks) != 1 {
		t.Fatalf("tasks = %v, want the server's: %q", tasks, outputs(s))
	}
	id := s.ID()
	must(t, s.Close())
	if n := cancels.Load(); n != 0 {
		t.Errorf("the server got %d cancels, want none", n)
	}
	var phases []string
	for _, e := range record(t, o, id) {
		if c, ok := e.(*agentsession.CustomEntry); ok && c.NS == agenttool.BackgroundNS {
			var bg agenttool.Background
			must(t, json.Unmarshal(c.Data, &bg))
			phases = append(phases, bg.Phase)
		}
	}
	if !slices.Equal(phases, []string{agenttool.BackgroundStarted}) {
		t.Errorf("the task's records are %q, want its start alone", phases)
	}
}

// The write lock of the tools served and of what still writes in this
// process is one: an edit waits for an update the process holds.
// Serial: the edit has half a second to come wrongly past the lock, which
// under load it might not reach.
func TestAServedEditTakesTheSessionsWriteLock(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	o := options(t, &scripted{calls: [][2]string{{"edit", `{"path":"a.txt","old_string":"one","new_string":"two"}`}}})
	write(t, filepath.Join(o.Dir, "a.txt"), "one\n")
	s, err := New(ctx, o)
	must(t, err)
	defer s.Close()
	done := make(chan error, 1)
	_, err = s.files.Update("a.txt", 0, func(b []byte) ([]byte, error) {
		go func() {
			_, err := promptOn(ctx, s, "edit it", nil)
			done <- err
		}()
		select {
		case err := <-done:
			t.Errorf("the edit did not wait for the lock: %v, %q", err, outputs(s))
			done <- err
		case <-time.After(500 * time.Millisecond):
		}
		return append(b, "three\n"...), nil
	})
	must(t, err)
	must(t, <-done)
	if b, err := os.ReadFile(filepath.Join(o.Dir, "a.txt")); err != nil || string(b) != "two\nthree\n" {
		t.Errorf("a.txt = %q, %v; want both writes", b, err)
	}
}

// goroutines are the stacks of the goroutines that run, by their ID.
func goroutines() map[string]string {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	out := map[string]string{}
	for _, g := range strings.Split(string(buf), "\n\n") {
		if f := strings.Fields(g); len(f) > 1 {
			out[f[1]] = g
		}
	}
	return out
}

// noneLeft waits for every goroutine that did not run at before, and that
// is of the connection or the server, to end.
func noneLeft(t *testing.T, before map[string]string) {
	t.Helper()
	var left []string
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		left = nil
		for id, g := range goroutines() {
			if _, was := before[id]; !was && slices.ContainsFunc([]string{"modelcontextprotocol/go-sdk", "workspace-mcp", "ChristopherDavenport/agenttool"}, func(m string) bool { return strings.Contains(g, m) }) {
				left = append(left, g)
			}
		}
		if len(left) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("goroutines left:\n%s", strings.Join(left, "\n\n"))
		}
	}
}

// Closing a session with a background command running ends the command and
// its children, leaves no goroutine of the connection's or the server's,
// and records the task as ended. The executor may be closed again.
// Serial: it looks at every goroutine of the process.
func TestClosingASessionEndsItsBackgroundCommand(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	before := goroutines()
	o := options(t, &scripted{calls: [][2]string{{"background", `{"action":"start","command":"` + withChild + `"}`}}})
	s, err := New(ctx, o)
	must(t, err)
	_, err = promptOn(ctx, s, "start it", nil)
	must(t, err)
	parent, child := pidIn(t, filepath.Join(o.Dir, "parent")), pidIn(t, filepath.Join(o.Dir, "child"))
	x, id := s.x, s.ID()
	must(t, s.Close())
	must(t, x.Close())
	gone(t, "the command", parent)
	gone(t, "the command's child", child)
	noneLeft(t, before)
	var last agenttool.Background
	for _, e := range record(t, o, id) {
		if c, ok := e.(*agentsession.CustomEntry); ok && c.NS == agenttool.BackgroundNS {
			must(t, json.Unmarshal(c.Data, &last))
		}
	}
	if last.Phase != agenttool.BackgroundEnded {
		t.Errorf("the task's last record = %+v, want it ended", last)
	}
}

// A matcher may give no subjects for a tool of Tools: what a served call
// touches is for its facts claim to say, in this process as elsewhere.
func TestAMatcherMayNotGiveAServedToolsSubjects(t *testing.T) {
	t.Parallel()
	o := options(t, &scripted{})
	o.Extensions = append(o.Extensions, extension.Extension{
		Name:  "acme",
		Tools: func(extension.ToolEnv) []agenttool.Tool { return []agenttool.Tool{fn("deploy", nil)} },
		Matchers: extension.FixedMatchers(map[string]agentpolicy.ToolMatcher{"deploy": {
			Subjects: func(context.Context, json.RawMessage) ([]agentpolicy.Subject, error) { return nil, nil },
		}}),
	})
	s, err := New(context.Background(), o)
	if err == nil {
		s.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "a served tool's subjects come from its facts claim") {
		t.Errorf("New = %v, want the matcher refused", err)
	}
}

// The task a tool of Tools hands back is the server's to the session: it
// is listed under the ID the tool gave it, which is the one the tool's text
// may name (workspace-mcp v0.0.32), its end is the call's late result, and
// once the session is closed and resumed no task record is left open, the
// close having ended the one still running.
func TestAToolsOwnTaskIsTheServersToTheSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	board := &jobBoard{jobs: map[string]chan struct{}{}}
	o := options(t, &scripted{calls: [][2]string{jobCall("a"), jobCall("b")}})
	o.Extensions = append(o.Extensions, extension.Extension{Name: "jobs", Tools: func(extension.ToolEnv) []agenttool.Tool {
		return []agenttool.Tool{board.job()}
	}})
	s, err := New(ctx, o)
	must(t, err)
	_, err = promptOn(ctx, s, "start the jobs", nil)
	must(t, err)
	tasks := s.Agent().Tasks()
	if len(tasks) != 2 {
		t.Fatalf("tasks = %v, want the two jobs'", tasks)
	}
	var ids []string
	for _, task := range tasks {
		ids = append(ids, task.ID())
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []string{"a", "b"}) {
		t.Errorf("the jobs' tasks are listed as %q, want the tool's own IDs", ids)
	}
	board.finish("a")
	waitCond(t, "the first job's late result", func() bool { return strings.Contains(lateOutput(s), "job-a-finished") })
	waitCond(t, "the run it started to end", func() bool { return idle(s) })
	id := s.ID()
	must(t, s.Close())

	r, err := Resume(ctx, o, id)
	must(t, err)
	defer r.Close()
	waitCond(t, "the second job's task ended", func() bool {
		for _, rec := range taskRecords(t, r) {
			if rec.Phase != agenttool.BackgroundEnded {
				return false
			}
		}
		return true
	})
}

// A session that cannot open leaves nothing running, and closes the tools
// it built.
// Serial: it looks at every goroutine of the process.
func TestASessionThatFailsToOpenLeavesNoServer(t *testing.T) {
	before := goroutines()
	var closed atomic.Int32
	o := options(t, &scripted{})
	o.Extensions = append(o.Extensions,
		extension.Extension{Name: "first", Tools: func(extension.ToolEnv) []agenttool.Tool { return []agenttool.Tool{closer("held", &closed)} }},
		extension.Extension{Name: "second", Tools: func(extension.ToolEnv) []agenttool.Tool {
			return []agenttool.Tool{agenttool.NewFunc("read", "Read.", nil, func(context.Context, agenttool.Call) (agenttool.Result, error) {
				return agenttool.Result{}, nil
			})}
		}})
	if s, err := New(context.Background(), o); err == nil || !strings.Contains(err.Error(), "two tools named") {
		if s != nil {
			s.Close()
		}
		t.Fatalf("New = %v, want two tools named read", err)
	}
	if n := closed.Load(); n != 1 {
		t.Errorf("the tool built was closed %d times, want once", n)
	}
	noneLeft(t, before)
}
