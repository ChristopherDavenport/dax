package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agenttool/mcpserver"
	"github.com/ChristopherDavenport/agentturn"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/tool"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/offer"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"
)

// executorRoot is set in the environment of the test binary run as an
// executor (TestMain).
const executorRoot = "DAX_TEST_EXECUTOR_ROOT"

// serveExecutor is `dax execute` over dir with dax-coding, on standard
// input and output: what the test binary runs as when executorRoot is
// set.
func serveExecutor(dir string) error {
	ws, err := workspace.NewLocal(dir, tool.DefaultEnv(nil))
	if err != nil {
		return err
	}
	defer ws.Close()
	srv, err := serveOver(offer.ServeOptions{Name: "dax", Version: "child", Descriptor: workspace.Descriptor{Kind: workspace.KindContainer, Ref: "box", Root: ws.Root()}},
		codingWith(), ws, ws)
	if err != nil {
		return err
	}
	defer srv.Close()
	return srv.Run(context.Background(), &mcp.StdioTransport{})
}

// serveOver is the MCP server dax execute serves, over env's workspace,
// with the extensions' tools as ServedSets builds them over files's, the
// one lock a session's writes share. It serves the process methods, as
// dax execute does; a test of a server without them sets Processes off.
func serveOver(o offer.ServeOptions, exts func(int64) ([]extension.Extension, error), env, files workspace.Workspace) (*offer.Server, error) {
	o.Processes = true
	sets, err := ServedSets(exts, tool.NewFiles(files))
	if err != nil {
		return nil, err
	}
	return offer.NewServer(o, toolset.Env{Workspace: env}, sets...)
}

// codingWith is the extensions an executor serves: dax-coding at the
// session's read limit, then exts.
func codingWith(exts ...extension.Extension) func(int64) ([]extension.Extension, error) {
	return func(maxRead int64) ([]extension.Extension, error) {
		return append([]extension.Extension{coding.New(maxRead)}, exts...), nil
	}
}

// acme is a third party's extension as both sides have it: a tool
// that asks the user, one whose replay claim is safe, and one whose
// facts claim cannot be made.
func acme() extension.Extension {
	return extension.Extension{
		Name: "acme",
		Tools: func(extension.ToolEnv) []agenttool.Tool {
			return []agenttool.Tool{
				agenttool.NewFunc("ask", "Ask the user.", json.RawMessage(`{"type":"object"}`), func(ctx context.Context, _ agenttool.Call) (agenttool.Result, error) {
					e, ok := agenttool.ElicitorFrom(ctx)
					if !ok {
						return agenttool.Text("nobody to ask"), nil
					}
					a, err := e(ctx, agenttool.Elicitation{Message: "Ship it?", Schema: json.RawMessage(`{"type":"object"}`)})
					if err != nil {
						return agenttool.Result{}, err
					}
					return agenttool.Text("answer " + string(a.Action)), nil
				}),
				agenttool.NewFunc("status", "Status.", json.RawMessage(`{"type":"object"}`), func(context.Context, agenttool.Call) (agenttool.Result, error) {
					return agenttool.Text("green"), nil
				}, agenttool.WithReplay(func(context.Context, json.RawMessage) agenttool.Replay { return agenttool.ReplaySafe })),
				agenttool.NewFunc("broken", "Claims what it cannot.", json.RawMessage(`{"type":"object"}`), func(context.Context, agenttool.Call) (agenttool.Result, error) {
					return agenttool.Text("broken ran"), nil
				}, agenttool.WithFacts(func(context.Context, json.RawMessage) (agenttool.Facts, error) {
					return agenttool.Facts{}, errors.New("cannot read the deploy target")
				})),
			}
		},
		ReadOnly: []string{"status"},
		Policy:   policy.Rules{Allow: []string{"status", "broken", "ask"}},
	}
}

// remoteBox is an executor served in this process over a fresh
// directory, with what it was sent counted.
type remoteBox struct {
	dir string
	srv *offer.Server

	mu       sync.Mutex
	requests int      // the facts requests
	facts    []string // the arguments of each facts request's calls
	calls    []string // the arguments of each tools/call
	// beforeCall, when set, runs as a call reaches the executor, after
	// every decision about it.
	beforeCall func()
	// factsErr, when set, fails every facts request.
	factsErr error
}

func newRemoteBox(t *testing.T) *remoteBox {
	t.Helper()
	return newRemoteBoxAt(t, t.TempDir(), workspace.Descriptor{Kind: workspace.KindContainer, Ref: "box", Root: "/work"})
}

// newRemoteBoxOffering is newRemoteBox whose workspace offers servers.
func newRemoteBoxOffering(t *testing.T, servers []workspace.OfferedServer) *remoteBox {
	t.Helper()
	dir := t.TempDir()
	local, err := workspace.NewLocal(dir, tool.DefaultEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { local.Close() })
	ws, err := workspace.Offer(local, servers)
	if err != nil {
		t.Fatal(err)
	}
	return newRemoteBoxOver(t, dir, ws, workspace.Descriptor{Kind: workspace.KindContainer, Ref: "box", Root: "/work"})
}

// newRemoteBoxAt is a box over dir that says it is d.
func newRemoteBoxAt(t *testing.T, dir string, d workspace.Descriptor) *remoteBox {
	t.Helper()
	ws, err := workspace.NewLocal(dir, tool.DefaultEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	return newRemoteBoxOver(t, dir, ws, d)
}

// newRemoteBoxOver is a box over ws, whose root is dir, that says it is
// d.
func newRemoteBoxOver(t *testing.T, dir string, ws workspace.Starter, d workspace.Descriptor) *remoteBox {
	t.Helper()
	return newRemoteBoxServed(t, dir, ws, offer.ServeOptions{Name: "dax", Version: "box", Descriptor: d})
}

// newRemoteBoxServed is newRemoteBoxOver serving o: the same box, with
// what o says of it, such as the place statement the server serves.
func newRemoteBoxServed(t *testing.T, dir string, ws workspace.Starter, o offer.ServeOptions) *remoteBox {
	t.Helper()
	srv, err := serveOver(o, codingWith(acme()), ws, ws)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	b := &remoteBox{dir: dir, srv: srv}
	srv.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			raw, _ := json.Marshal(req.GetParams())
			switch method {
			case mcpserver.FactsMethod:
				var p struct {
					Calls []struct {
						Name      string          `json:"name"`
						Arguments json.RawMessage `json:"arguments"`
					} `json:"calls"`
				}
				json.Unmarshal(raw, &p)
				b.mu.Lock()
				b.requests++
				for _, c := range p.Calls {
					b.facts = append(b.facts, c.Name+" "+string(c.Arguments))
				}
				err := b.factsErr
				b.mu.Unlock()
				if err != nil {
					return nil, err
				}
			case "tools/call":
				var p struct {
					Name      string          `json:"name"`
					Arguments json.RawMessage `json:"arguments"`
				}
				json.Unmarshal(raw, &p)
				b.mu.Lock()
				b.calls = append(b.calls, p.Name+" "+string(p.Arguments))
				before := b.beforeCall
				b.mu.Unlock()
				if before != nil {
					before()
				}
			}
			return next(ctx, method, req)
		}
	})
	return b
}

// dialOnce is a Dialer of t, once: a redial after t is lost fails,
// as one to an executor that is gone does.
func dialOnce(t mcp.Transport) connect.Dialer {
	var used atomic.Bool
	return func(context.Context) (mcp.Transport, error) {
		if used.Swap(true) {
			return nil, errors.New("the box is gone")
		}
		return t, nil
	}
}

// dial connects a session's Executor to the box in memory; the box's
// end is returned, so a test can hang up.
func (b *remoteBox) dial(t *testing.T) (*Executor, *mcp.ServerSession) {
	t.Helper()
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := b.srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	ex, err := connectExecutor(ctx, dialOnce(ct), connect.ConnectOptions{Name: "dax", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ex.Close() })
	return ex, ss
}

func (b *remoteBox) sent() (facts, calls []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.facts), slices.Clone(b.calls)
}

// factsRequests is how many facts requests the box was sent.
func (b *remoteBox) factsRequests() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.requests
}

// instructed records each request's instructions.
type instructed struct {
	openresponses.Streamer
	mu   sync.Mutex
	seen []string
}

func (m *instructed) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	m.mu.Lock()
	m.seen = append(m.seen, req.Instructions)
	m.mu.Unlock()
	return m.Streamer.CreateStream(ctx, req, sink)
}

// remoteOptions is a session in a fresh project whose tools run in the
// box: dax-coding, dax-skills, dax-memory, dax-agents and acme, the
// project's own AGENTS.md in its directory here. No extension's Tools
// may be built in this process: the tools, their facts and their
// stamps are the executor's.
func remoteOptions(t *testing.T, model openresponses.Streamer, ex *Executor) Options {
	o := withAgents(options(t, model), "")
	o.Extensions = append(o.Extensions, acme())
	for i, e := range o.Extensions {
		if e.Tools != nil {
			e.Tools = func(extension.ToolEnv) []agenttool.Tool {
				t.Errorf("%s's Tools were built in the session's process", e.Name)
				return nil
			}
			o.Extensions[i] = e
		}
	}
	o.Executor = ex
	o.Policy = confirmPolicy(t)
	return o
}

// A session with an executor runs every extension's tools there: the
// model is offered them in the executor's order, a read the policy
// allows is decided on the executor's facts and runs there with its
// stamp, the main agent's and the task sub-agent's alike, the
// record, the prompt and the task's prompt, which carries the main
// one, name the executor's workspace, and this directory's AGENTS.md is
// not read, by the main agent or for the task.
func TestASessionRunsItsToolsInTheExecutor(t *testing.T) {
	ctx := context.Background()
	box := newRemoteBox(t)
	write(t, filepath.Join(box.dir, "notes.txt"), "remote notes\n")
	ex, _ := box.dial(t)
	read := [2]string{"read", `{"path":"notes.txt"}`}
	model := &instructed{Streamer: &twoModels{
		parent: scripted{calls: [][2]string{read, {"task", `{"input":"read the notes"}`}}},
		child:  scripted{calls: [][2]string{read}},
	}}
	o := remoteOptions(t, model, ex)
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range s.Tools() {
		if tl.Source == "WithTools" {
			names = append(names, tl.Name)
		}
	}
	// skill_manage is dax-skills' and control: it writes the user's
	// learned skills where the session runs, never in the executor.
	if want := []string{"read", "write", "edit", "glob", "grep", "ls", "bash", "background", "ask", "status", "broken", "read_output", "skill_manage"}; !slices.Equal(names, want) {
		t.Errorf("tools %v, want %v", names, want)
	}
	if om := s.Omitted(); len(om) != 0 {
		t.Errorf("omitted %v", om)
	}
	var asked []string
	if _, err := promptOn(ctx, s, "read the notes", func(c *openresponses.FunctionCall, _ string) bool {
		asked = append(asked, c.Name)
		return false
	}); err != nil {
		t.Fatal(err)
	}
	outs := outputs(s)
	data := projected(t, o, s)

	if len(asked) != 0 {
		t.Errorf("asked about %v", asked)
	}
	if len(outs) == 0 || !strings.Contains(outs[0], "remote notes") {
		t.Errorf("outputs %q", outs)
	}
	facts, calls := box.sent()
	if len(calls) != 2 {
		t.Fatalf("the executor ran %v, want the main agent's read and the sub-agent's", calls)
	}
	for _, c := range calls {
		if !strings.HasPrefix(c, "read ") || !strings.Contains(c, `"stamp"`) {
			t.Errorf("the executor ran %s, want read with its stamp", c)
		}
	}
	// One reading of the model's arguments per decision, and one of
	// the stamped rewrite, which the engine decides as a call of its
	// own: each response's batch reads its calls, then their rewrites.
	own, stamped := 0, 0
	for _, f := range facts {
		switch {
		case f == "read "+read[1]:
			own++
		case strings.HasPrefix(f, "read ") && strings.Contains(f, `"stamp"`):
			stamped++
		default:
			t.Errorf("a facts request for %s", f)
		}
	}
	if own != 2 {
		t.Errorf("%d readings of the model's arguments, want one per decision (2): %v", own, facts)
	}
	if stamped != 2 {
		t.Errorf("%d readings of the stamped rewrite, want one per decision (2): %v", stamped, facts)
	}
	if n := box.factsRequests(); n != 4 {
		t.Errorf("%d facts requests, want two for each response's one read (4)", n)
	}
	for _, w := range []string{`"kind":"container"`, `"ref":"box"`, `"cwd":"/work"`} {
		if !strings.Contains(string(data), w) {
			t.Errorf("the record lacks %s", w)
		}
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	main, sub := false, false
	for _, ins := range model.seen {
		if strings.Contains(ins, "Run go test before saying done") {
			t.Error("the prompt carries this directory's AGENTS.md")
		}
		if strings.Contains(ins, o.Dir) {
			t.Errorf("a prompt names this directory %s", o.Dir)
		}
		switch task := strings.HasPrefix(ins, "You are a sub-agent of dax"); {
		case task && strings.Contains(ins, "/work"):
			sub = true
		case !task && strings.Contains(ins, "/work"):
			main = true
		}
	}
	if !main || !sub {
		t.Errorf("the executor's root in the main prompt %v, in the task's %v", main, sub)
	}
}

// A model response's calls are read in two requests, whoever decides
// them: one for every call's facts and one for every rewrite they ask
// for, however many readings the decisions make (the engine's subjects,
// the rewrite hook, the engine's decision about the rewrite, the batch
// hold's reading of each sibling). Read one by one, three reads cost
// the main agent twelve requests and a sub-agent six. A sub-agent's
// question lets its batch go, so the calls after it are read in one
// batch more.
func TestAResponsesFactsAreReadInTwoRequests(t *testing.T) {
	reads := [][2]string{{"read", `{"path":"a.txt"}`}, {"read", `{"path":"b.txt"}`}, {"read", `{"path":"c.txt"}`}}
	asking := append([][2]string{{"read", `{"path":".env"}`}}, reads[1:]...)
	task := [][2]string{{"task", `{"input":"read them"}`}}
	for _, tc := range []struct {
		name          string
		parent, child [][2]string
		asked         int
		ran           int
		requests      int
	}{
		{"main agent", reads, nil, 0, 3, 2},
		{"main agent, its first call asking", asking, nil, 1, 2, 2},
		{"task sub-agent", task, reads, 0, 3, 2},
		{"task sub-agent, its first call asking", task, asking, 1, 2, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			box := newRemoteBox(t)
			for _, f := range []string{"a.txt", "b.txt", "c.txt", ".env"} {
				write(t, filepath.Join(box.dir, f), f+"\n")
			}
			ex, _ := box.dial(t)
			s, err := New(ctx, remoteOptions(t, &inOne{parent: tc.parent, child: tc.child}, ex))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			asked := 0
			if _, err := promptOn(ctx, s, "read them", func(*openresponses.FunctionCall, string) bool {
				asked++
				return false
			}); err != nil {
				t.Fatal(err)
			}
			_, calls := box.sent()
			if asked != tc.asked || len(calls) != tc.ran {
				t.Errorf("asked %d times and ran %v, want %d and %d calls", asked, calls, tc.asked, tc.ran)
			}
			if n := box.factsRequests(); n != tc.requests {
				facts, _ := box.sent()
				t.Errorf("%d facts requests, want %d: %v", n, tc.requests, facts)
			}
		})
	}
}

// A file swapped for a link after the decision and before the call is
// caught where the file is: the executor checks the stamp and refuses.
func TestASwapBeforeTheCallIsRefusedByTheExecutor(t *testing.T) {
	ctx := context.Background()
	box := newRemoteBox(t)
	write(t, filepath.Join(box.dir, "notes.txt"), "notes\n")
	write(t, filepath.Join(box.dir, ".env"), "SECRET=1\n")
	box.beforeCall = func() {
		os.Remove(filepath.Join(box.dir, "notes.txt"))
		os.Symlink(".env", filepath.Join(box.dir, "notes.txt"))
	}
	ex, _ := box.dial(t)
	o := remoteOptions(t, &scripted{calls: [][2]string{{"read", `{"path":"notes.txt"}`}}}, ex)
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := promptOn(ctx, s, "read", func(*openresponses.FunctionCall, string) bool { return false }); err != nil {
		t.Fatal(err)
	}
	outs := outputs(s)
	if len(outs) != 1 || !strings.Contains(outs[0], "ask again") || strings.Contains(outs[0], "SECRET") {
		t.Errorf("outputs %q", outs)
	}
}

// A running command's output arrives as progress, a tool's question
// reaches the fronts answering as a question event and its answer the tool, and the
// replay claim is the executor's.
//
// The command does not end until the update has reached a subscriber: it
// prints, then waits for the file "seen", which the subscriber writes
// when the update arrives. A command that ended at once could lose the
// race: the go-sdk client hands a progress notification to a handler
// goroutine while the call's response wakes the caller directly, so the
// update can trail the result, and agenttool's batch executor drops an
// update that comes after its job's result.
func TestProgressQuestionsAndReplayCrossFromTheExecutor(t *testing.T) {
	ctx := context.Background()
	box := newRemoteBox(t)
	ex, _ := box.dial(t)
	model := &scripted{calls: [][2]string{{"bash", `{"command":"echo hi; until [ -e seen ]; do sleep 0.01; done","timeout_seconds":10}`}, {"ask", `{}`}}}
	o := remoteOptions(t, model, ex)
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var mu sync.Mutex
	var updates []string
	defer s.Subscribe(func(_ context.Context, e agentturn.Event) error {
		if u, ok := e.(*agentturn.ToolUpdate); ok {
			mu.Lock()
			updates = append(updates, u.Partial.Output.String())
			if strings.Contains(strings.Join(updates, ""), "hi") {
				if err := os.WriteFile(filepath.Join(box.dir, "seen"), nil, 0o644); err != nil {
					t.Error(err)
				}
			}
			mu.Unlock()
		}
		return nil
	})()
	var questions []string
	rules := Rules{
		Permit: func(*openresponses.FunctionCall, string) PermitAnswer { return PermitAnswer{Allow: true} },
		Reply: func(q agentturn.Question) agenttool.Answer {
			questions = append(questions, q.Elicitation.Message)
			if q.Call == nil {
				return agenttool.Answer{Action: agenttool.ActionAccept}
			}
			return agenttool.Answer{Action: agenttool.ActionDecline}
		},
	}
	if _, err := Drive(ctx, s, rules, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	outs := outputs(s)
	if len(outs) != 2 || !strings.Contains(outs[0], "hi") || !strings.Contains(outs[1], "answer accept") {
		t.Errorf("outputs %q", outs)
	}
	mu.Lock()
	if !strings.Contains(strings.Join(updates, ""), "hi") {
		t.Errorf("updates %q", updates)
	}
	mu.Unlock()
	if len(questions) != 1 || !strings.Contains(questions[0], "Ship it?") {
		t.Errorf("questions %q", questions)
	}
	if got := s.x.Replay(ctx, connect.Call{Tool: "status", Call: agenttool.Call{Args: json.RawMessage(`{}`)}}); got != agenttool.ReplaySafe {
		t.Errorf("status replay %v", got)
	}
	if got := s.x.Replay(ctx, connect.Call{Tool: "read", Call: agenttool.Call{Args: json.RawMessage(`{"path":"x"}`)}}); got != agenttool.ReplayUnknown {
		t.Errorf("read replay %v", got)
	}
}

// When the executor cannot say what a call would touch, because its
// claim fails, it refuses the facts request, or it is gone, the call is
// blocked, the main agent's and a sub-agent's alike, however the policy
// would have decided it, and nothing runs.
func TestAnExecutorThatCannotAnswerBlocks(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		setup func(b *remoteBox, ss *mcp.ServerSession)
		call  [2]string
	}{
		{"the claim fails", func(*remoteBox, *mcp.ServerSession) {}, [2]string{"broken", `{}`}},
		{"the facts request fails", func(b *remoteBox, _ *mcp.ServerSession) { b.factsErr = errors.New("busy") }, [2]string{"read", `{"path":"notes.txt"}`}},
		{"the executor is gone", func(_ *remoteBox, ss *mcp.ServerSession) { ss.Close() }, [2]string{"read", `{"path":"notes.txt"}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			box := newRemoteBox(t)
			write(t, filepath.Join(box.dir, "notes.txt"), "notes\n")
			ex, ss := box.dial(t)
			model := &twoModels{
				parent: scripted{calls: [][2]string{tc.call, {"task", `{"input":"look"}`}}},
				child:  scripted{calls: [][2]string{tc.call}},
			}
			o := remoteOptions(t, model, ex)
			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			tc.setup(box, ss)
			runCtx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			var asked []string
			promptOn(runCtx, s, "go", func(c *openresponses.FunctionCall, _ string) bool {
				asked = append(asked, c.Name)
				return true
			})
			if _, calls := box.sent(); len(calls) != 0 {
				t.Errorf("the executor ran %v", calls)
			}
			// Blocked, not asked, not run: the main agent's call and the
			// sub-agent's.
			outs := outputs(s)
			if len(outs) == 0 || !strings.Contains(outs[0], "could not be evaluated") {
				t.Errorf("the main agent's call: %q", outs)
			}
			model.mu.Lock()
			if len(model.seen) != 1 {
				t.Errorf("the sub-agent saw %v, want its one call's output", model.seen)
			}
			for _, o := range model.seen {
				if !strings.Contains(o, "could not be evaluated") {
					t.Errorf("the sub-agent's call: %q", o)
				}
			}
			model.mu.Unlock()
			for _, o := range outs {
				if strings.Contains(o, "notes") || strings.Contains(o, "broken ran") {
					t.Errorf("a call ran: %q", o)
				}
			}
			if slices.Contains(asked, tc.call[0]) {
				t.Errorf("asked about %s, which should have been blocked", tc.call[0])
			}
		})
	}
}

// What a session with an executor refuses: a workspace beside it, an
// extension with tools the executor does not run, and a matcher that
// would give a served tool's subjects from this machine. An MCP server,
// configured or added, is not refused: it starts in the executor
// (TestMCPServersRunInTheExecutor).
func TestASessionWithAnExecutorRefuses(t *testing.T) {
	ctx := context.Background()
	box := newRemoteBox(t)
	for _, tc := range []struct {
		name  string
		edit  func(o *Options)
		wants string
	}{
		{"a workspace", func(o *Options) {
			ws, err := workspace.NewLocal(t.TempDir(), nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { ws.Close() })
			o.Workspace = ws
		}, "both an executor and a workspace"},
		{"an extension the executor does not run", func(o *Options) {
			o.Extensions = append(o.Extensions, extension.Extension{Name: "other", Tools: func(extension.ToolEnv) []agenttool.Tool { return nil }})
		}, "the executor (dax box) does not run other"},
		{"a matcher giving a served tool's subjects", func(o *Options) {
			for i, e := range o.Extensions {
				if e.Name == "acme" {
					e.Matchers = extension.FixedMatchers(map[string]agentpolicy.ToolMatcher{"status": {
						Match:    agentpolicy.GlobMatcher("x"),
						Subjects: func(context.Context, json.RawMessage) ([]agentpolicy.Subject, error) { return nil, nil },
					}})
					o.Extensions[i] = e
				}
			}
		}, `the matcher for "status" gives its subjects`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ex, _ := box.dial(t)
			o := remoteOptions(t, &scripted{}, ex)
			tc.edit(&o)
			s, err := New(ctx, o)
			if err == nil {
				s.Close()
				t.Fatal("New succeeded")
			}
			if !strings.Contains(err.Error(), tc.wants) {
				t.Errorf("err = %v, want %q", err, tc.wants)
			}
		})
	}
	ex, _ := box.dial(t)
	s, err := New(ctx, remoteOptions(t, &scripted{}, ex))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// The session leaves the caller's executor open.
	s.Close()
	if _, err := ex.r.Tools(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := ex.r.Facts(ctx, connect.Call{Tool: "read", Call: agenttool.Call{Args: json.RawMessage(`{"path":"x"}`)}}); err != nil {
		t.Errorf("the executor was closed with the session: %v", err)
	}
}

// An executor serving a tool set at another version than the session
// runs is refused, and the refusal names both versions: the coding set
// is workspace-mcp's standard set, at the version dax was built for.
func TestAnExecutorsSetAtAnotherVersionIsRefused(t *testing.T) {
	ctx := context.Background()
	ws, err := workspace.NewLocal(t.TempDir(), tool.DefaultEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	at2 := func(e toolset.Env) (toolset.Set, error) {
		set, err := toolset.Standard()(e)
		set.Version = "2"
		return set, err
	}
	srv, err := offer.NewServer(offer.ServeOptions{Name: "workspace-mcp", Version: "test", Descriptor: workspace.Descriptor{Kind: workspace.KindContainer, Ref: "box", Root: "/work"}, Processes: true},
		toolset.Env{Workspace: ws}, at2)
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
	ex, err := connectExecutor(ctx, dialOnce(ct), connect.ConnectOptions{Name: "dax", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ex.Close() })
	_, err = New(ctx, remoteOptions(t, &scripted{}, ex))
	if err == nil {
		t.Fatal("a session ran against an executor serving the standard set at version 2")
	}
	for _, want := range []string{"workspace-mcp/standard", "version 2", "version 1", "dax-coding"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want it to name %q", err, want)
		}
	}
}

// DialExecutor starts the executor with this machine's environment
// less its credentials: the model's key, by the variable it came from
// though its name does not look like a credential's, never reaches the
// executor or what it runs, even when pass_env names it. A program that
// is not an executor is refused.
func TestDialExecutorKeepsTheKeyHere(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	t.Setenv(executorRoot, t.TempDir())
	t.Setenv("DAXMODELVAR", "sk-model")
	t.Setenv("MY_TOKEN", "tok-leak")
	t.Setenv("PLAINVAR", "visible")
	ex, err := DialExecutor(ctx, []string{os.Args[0]}, ExecutorOptions{Name: "dax", Version: "test", KeyEnv: "DAXMODELVAR", PassEnv: []string{"DAXMODELVAR"}})
	if err != nil {
		t.Fatal(err)
	}
	defer ex.Close()
	if name, version := ex.Server(); name != "dax" || version != "child" {
		t.Errorf("server %s %s", name, version)
	}
	if d := ex.Workspace().Descriptor(); d.Kind != workspace.KindContainer || d.Ref != "box" {
		t.Errorf("descriptor %+v", d)
	}
	res, err := ex.r.Call(ctx, connect.Call{Tool: "bash", Call: agenttool.Call{ID: "b", Args: json.RawMessage(`{"command":"echo key=[$DAXMODELVAR] token=[$MY_TOKEN] plain=[$PLAINVAR]"}`)}})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Output.String(); !strings.Contains(got, "key=[] token=[] plain=[visible]") {
		t.Errorf("the executor's command saw %q", got)
	}

	t.Setenv(executorRoot, "")
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	if ex, err := DialExecutor(ctx, []string{os.Args[0]}, ExecutorOptions{}); err == nil || !strings.Contains(err.Error(), "not a workspace-mcp server") {
		if ex != nil {
			ex.Close()
		}
		t.Errorf("a plain MCP server: %v", err)
	}
	if _, err := DialExecutor(ctx, []string{filepath.Join(t.TempDir(), "nothing")}, ExecutorOptions{}); err == nil {
		t.Error("a command that does not exist connected")
	}
	for _, argv := range [][]string{nil, {}, {"  "}, {"", "dax"}} {
		if _, err := DialExecutor(ctx, argv, ExecutorOptions{}); err == nil || !strings.Contains(err.Error(), "empty command") {
			t.Errorf("%q: %v", argv, err)
		}
	}
}

// The command that starts the executor gets the variables LauncherEnv
// names, credentials included, and PassEnv's; the key's variable never,
// and naming it in LauncherEnv is refused before anything starts.
func TestTheLaunchersEnvironment(t *testing.T) {
	base := []string{"PATH=/bin", "SSH_AUTH_SOCK=/tmp/agent.sock", "AWS_SESSION_TOKEN=aws", "GITHUB_TOKEN=gh", "MODELKEY=sk", "OPENAI_API_KEY=sk-openai", "PLAIN=p"}
	for _, tc := range []struct {
		name string
		o    ExecutorOptions
		want string
		err  string
	}{
		{"credentials removed", ExecutorOptions{KeyEnv: "MODELKEY"}, "PATH=/bin PLAIN=p", ""},
		{"the launcher's own", ExecutorOptions{KeyEnv: "MODELKEY", LauncherEnv: []string{"SSH_AUTH_SOCK", "AWS_SESSION_TOKEN"}}, "PATH=/bin SSH_AUTH_SOCK=/tmp/agent.sock AWS_SESSION_TOKEN=aws PLAIN=p", ""},
		{"pass_env's too", ExecutorOptions{KeyEnv: "MODELKEY", PassEnv: []string{"GITHUB_TOKEN"}, LauncherEnv: []string{"SSH_AUTH_SOCK"}}, "PATH=/bin SSH_AUTH_SOCK=/tmp/agent.sock GITHUB_TOKEN=gh PLAIN=p", ""},
		{"never the key, though pass_env names it", ExecutorOptions{KeyEnv: "MODELKEY", PassEnv: []string{"MODELKEY"}}, "PATH=/bin PLAIN=p", ""},
		{"the key named for the launcher", ExecutorOptions{KeyEnv: "MODELKEY", LauncherEnv: []string{"SSH_AUTH_SOCK", "MODELKEY"}}, "", "MODELKEY holds the model's key"},
		{"no key variable (a key command)", ExecutorOptions{LauncherEnv: []string{"OPENAI_API_KEY"}}, "PATH=/bin MODELKEY=sk OPENAI_API_KEY=sk-openai PLAIN=p", ""},
		// An extension's secret (a peer's token_env) whose name looks
		// like nothing's.
		{"never an extension's secret", ExecutorOptions{KeyEnv: "MODELKEY", Secrets: []string{"PLAIN"}}, "PATH=/bin", ""},
		{"never an extension's secret, though pass_env names it", ExecutorOptions{Secrets: []string{"PLAIN"}, PassEnv: []string{"PLAIN"}}, "PATH=/bin MODELKEY=sk", ""},
		{"an extension's secret named for the launcher", ExecutorOptions{Secrets: []string{"PLAIN"}, LauncherEnv: []string{"PLAIN"}}, "", "PLAIN holds an extension's credential"},
	} {
		env, err := launcherEnv(base, tc.o)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s: err = %v, want %q", tc.name, err, tc.err)
			}
			continue
		}
		if err != nil || strings.Join(env, " ") != tc.want {
			t.Errorf("%s: %q, %v; want %q", tc.name, env, err, tc.want)
		}
	}

	// The refusal comes before anything starts.
	ran := filepath.Join(t.TempDir(), "ran")
	if _, err := DialExecutor(context.Background(), []string{"touch", ran}, ExecutorOptions{KeyEnv: "MODELKEY", LauncherEnv: []string{"MODELKEY"}}); err == nil || !strings.Contains(err.Error(), "never reaches the executor") {
		t.Errorf("the key named for the launcher: %v", err)
	}
	if _, err := os.Stat(ran); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the launcher ran: %v", err)
	}
}

// A real launcher: a shell that writes down what it was given, then
// becomes the executor, taking its argv exactly (a path with a space
// included). The variables named for it reach it; the tools in the
// executor do not get them, nor the key. What it writes to standard
// error goes, cleaned, where dax warns at the time of the write, so
// what it writes once a front has captured the warnings is held with
// them.
func TestTheLauncherGetsItsVariablesAndItsStderrIsAWarning(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	dir := t.TempDir()
	root := filepath.Join(dir, "my work")
	must(t, os.Mkdir(root, 0o755))
	fifo := filepath.Join(dir, "fifo")
	must(t, syscall.Mkfifo(fifo, 0o600))
	out := filepath.Join(dir, "launcher.env")
	t.Setenv("DAX_TEST_LAUNCHER_OUT", out)
	t.Setenv("DAX_TEST_LAUNCHER_FIFO", fifo)
	t.Setenv("SSH_AUTH_SOCK", "/tmp/agent.sock")
	t.Setenv("MY_TOKEN", "tok-leak")
	t.Setenv("DAXMODELVAR", "sk-model")
	script := `printf 'sock=[%s] token=[%s] key=[%s] root=[%s]' "$SSH_AUTH_SOCK" "$MY_TOKEN" "$DAXMODELVAR" "$1" > "$DAX_TEST_LAUNCHER_OUT"
(read line < "$DAX_TEST_LAUNCHER_FIFO"; printf 'launcher: \033[2K%s\n' "$line" >&2) &
export DAX_TEST_EXECUTOR_ROOT="$1"
exec "$0"`
	var before syncBuffer
	undo := CaptureWarnings(&before)
	ex, err := DialExecutor(ctx, []string{"sh", "-c", script, os.Args[0], root}, ExecutorOptions{Name: "dax", Version: "test", KeyEnv: "DAXMODELVAR", LauncherEnv: []string{"SSH_AUTH_SOCK", "MY_TOKEN"}})
	undo()
	if err != nil {
		t.Fatal(err)
	}
	defer ex.Close()
	defer func() {
		// However the test went, let the launcher's reader go: Close
		// waits for the standard error it holds open.
		if f, err := os.OpenFile(fifo, os.O_RDWR, 0); err == nil {
			f.WriteString("done\n")
			f.Close()
		}
	}()
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "sock=[/tmp/agent.sock] token=[tok-leak] key=[] root=["+root+"]" {
		t.Errorf("the launcher got %s", got)
	}
	if r := ex.Workspace().Root(); r != root {
		t.Errorf("the executor's root %q, want %q", r, root)
	}
	res, err := ex.r.Call(ctx, connect.Call{Tool: "bash", Call: agenttool.Call{ID: "b", Args: json.RawMessage(`{"command":"echo sock=[$SSH_AUTH_SOCK] token=[$MY_TOKEN] key=[$DAXMODELVAR]"}`)}})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Output.String(); !strings.Contains(got, "sock=[] token=[] key=[]") {
		t.Errorf("the executor's command saw %q", got)
	}

	// Captured after the dial, the launcher's later output is held.
	var held syncBuffer
	defer CaptureWarnings(&held)()
	if err := os.WriteFile(fifo, []byte("held line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(held.String(), "held line") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if h := held.String(); h != "launcher: [2Kheld line\n" {
		t.Errorf("held %q", h)
	}
	if b := before.String(); strings.Contains(b, "held line") {
		t.Errorf("the earlier capture got %q", b)
	}
}

// The view of the executor's workspace writes and removes nothing here
// or in the executor; its Exec and its processes run in the executor, at
// its root. Its files are the executor's, read-only.
func TestTheExecutorsViewReadsStartsAndRunsCommands(t *testing.T) {
	ctx := context.Background()
	box := newRemoteBox(t)
	write(t, filepath.Join(box.dir, "AGENTS.md"), "remote\n")
	ex, _ := box.dial(t)
	v := ex.Workspace()
	if v.Root() != "/work" {
		t.Errorf("root %s", v.Root())
	}
	if err := v.WriteFile(ctx, "x", nil, 0o644); !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("WriteFile: %v", err)
	}
	if err := v.Remove(ctx, "AGENTS.md"); !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("Remove: %v", err)
	}
	res, err := v.Exec(ctx, workspace.Command{Args: []string{"touch", "y"}})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("Exec: %+v, %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(box.dir, "y")); err != nil {
		t.Errorf("Exec did not run in the executor: %v", err)
	}
	p, err := workspace.Start(ctx, v, workspace.Command{Args: []string{"pwd"}})
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(p.Stdout())
	p.Close()
	if real, _ := filepath.EvalSymlinks(box.dir); err != nil || (strings.TrimSpace(string(out)) != box.dir && strings.TrimSpace(string(out)) != real) {
		t.Errorf("started at %q (%v), want the executor's root %s", out, err, box.dir)
	}
	if data, err := fs.ReadFile(v.FS(), "AGENTS.md"); err != nil || string(data) != "remote\n" {
		t.Errorf("read: %q %v", data, err)
	}
	// AGENTS.md, and the y the command made in the executor.
	if entries, err := fs.ReadDir(v.FS(), "."); err != nil || len(entries) != 2 {
		t.Errorf("readdir: %v %v", entries, err)
	}
	if _, ok := v.FS().(fs.ReadLinkFS); !ok {
		t.Error("the view's files cannot read links")
	}
}
