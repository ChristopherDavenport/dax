package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/remote"
	"github.com/ChristopherDavenport/openresponses"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/toolsearch"
)

// countedOffer is a workspace offering the test server as p, in memory,
// whose starts are counted. A start fails while failures are left, waits
// for hold when it has one, and the server's description can be changed.
type countedOffer struct {
	workspace.Workspace
	servers workspace.ServerProvider

	mu          sync.Mutex
	description string
	starts      int
	failures    int
	hold        chan struct{}
	gone        bool          // it lists no server
	entered     chan struct{} // told, when it has one, of a start entered
}

func (c *countedOffer) Servers(context.Context) ([]workspace.Server, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gone {
		return nil, nil
	}
	return []workspace.Server{{Name: "p", Description: c.description}}, nil
}

func (c *countedOffer) StartServer(ctx context.Context, name string, stderr io.Writer) (workspace.Process, error) {
	c.mu.Lock()
	c.starts++
	fail, hold := c.failures > 0, c.hold
	c.failures--
	entered := c.entered
	c.mu.Unlock()
	select {
	case entered <- struct{}{}:
	default:
	}
	if hold != nil {
		<-hold
	}
	if fail {
		return nil, errors.New("the server is not there yet")
	}
	return c.servers.StartServer(ctx, name, stderr)
}

func (c *countedOffer) started() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.starts
}

func (c *countedOffer) change(description string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.description = description
}

// firstUseOptions are a session with tool_search whose workspace offers p,
// trusted, and records each request.
func firstUseOptions(t *testing.T, calls ...[2]string) (Options, *countedOffer, *firstUseModel) {
	t.Helper()
	local, err := workspace.NewLocal(t.TempDir(), servedEnv())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { local.Close() })
	offered, err := workspace.Offer(local, []workspace.OfferedServer{{Server: workspace.Server{Name: "p"}, Command: workspace.Command{Args: []string{os.Args[0]}}}})
	if err != nil {
		t.Fatal(err)
	}
	ws := &countedOffer{Workspace: struct{ workspace.Workspace }{local}, servers: offered, description: "the test server"}
	model := &firstUseModel{requestLog: requestLog{scripted: &scripted{calls: calls}}}
	o := options(t, model)
	o.Dir, o.Workspace, o.TrustMCP = "", ws, true
	o.Extensions = append(o.Extensions, toolsearch.New())
	return o, ws, model
}

// firstUseModel records each request's instructions beside its tools.
type firstUseModel struct {
	requestLog
	saidMu sync.Mutex
	said   []string
}

func (m *firstUseModel) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	m.saidMu.Lock()
	m.said = append(m.said, req.Instructions)
	m.saidMu.Unlock()
	return m.requestLog.CreateStream(ctx, req, sink)
}

var loadPing = [2]string{agentkit.ToolSearchTool, `{"query":"select:mcp__p__ping"}`}

// server is p as s lists it.
func server(t *testing.T, s *Session) MCPServerInfo {
	t.Helper()
	l := s.Info().MCP
	if len(l) != 1 || l[0].Name != "p" {
		t.Fatalf("the session lists %+v", l)
	}
	return l[0]
}

// load runs tool_search over s as a run of the model's would.
func load(ctx context.Context, s *Session, query string) (string, error) {
	res, err := s.Kit.ToolSearch().Tool().Execute(ctx, agenttool.Call{ID: "load", Args: []byte(`{"query":"` + query + `"}`)})
	return res.Output.Text, err
}

// An offered server starts when the model loads it and not before, and a
// resumed session that loaded one of its tools starts it before the first
// request.
func TestAnOfferedServerStartsAtItsFirstUse(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	o, ws, model := firstUseOptions(t, loadPing, [2]string{"mcp__p__ping", `{}`})
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	if ws.started() != 0 {
		t.Fatalf("%d starts at the open", ws.started())
	}
	if got := server(t, s); got.State != "not started" || got.Placement != PlacedOffered || got.Deferred != 0 {
		t.Errorf("listed %+v", got)
	}
	if _, err := s.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	if ws.started() != 1 {
		t.Errorf("%d starts once loaded", ws.started())
	}
	if out := outputs(s); len(out) != 2 || !strings.HasPrefix(out[1], "pong") {
		t.Errorf("outputs %q", out)
	}
	if got := server(t, s); got.State != "live" || got.Deferred == 0 || got.Loaded != 1 {
		t.Errorf("listed %+v once started", got)
	}
	if said := model.said[0]; !strings.Contains(said, "- mcp__p (server, not started): offered by the workspace: the test server") {
		t.Errorf("the first request lists no server to load: %q", said)
	}
	if first := model.tools[0]; slices.Contains(first, "mcp__p__ping") {
		t.Errorf("the first request offers %v", first)
	}
	id := s.ID()
	s.Close()

	model.tools, model.calls = nil, nil
	r, err := Resume(t.Context(), o, id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if ws.started() != 2 {
		t.Errorf("%d starts after the resume, want one more before any request", ws.started())
	}
	if _, err := r.Prompt(t.Context(), openresponses.UserText("again")); err != nil {
		t.Fatal(err)
	}
	if first := model.tools[0]; !slices.Contains(first, "mcp__p__ping") {
		t.Errorf("the resumed session's first request offers %v", first)
	}
}

// Without tool_search nothing could load a server, and it is connected when
// the session opens.
func TestWithoutToolSearchAnOfferedServerIsConnectedAtOpen(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	o, ws, _ := firstUseOptions(t)
	o.Extensions = o.Extensions[:len(o.Extensions)-1]
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if ws.started() != 1 || !slices.Contains(toolNames(s), "mcp__p__ping") {
		t.Errorf("%d starts, tools %v", ws.started(), toolNames(s))
	}
}

// Two loads at once start a server once.
func TestTwoLoadsStartAServerOnce(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	o, ws, _ := firstUseOptions(t)
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ws.hold = make(chan struct{})
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if out, err := load(t.Context(), s, "select:mcp__p__ping"); err != nil || !strings.Contains(out, "mcp__p__ping") {
				t.Errorf("load: %q, %v", out, err)
			}
		}()
	}
	// Both are waiting on the one start before it goes on.
	time.Sleep(200 * time.Millisecond)
	close(ws.hold)
	wg.Wait()
	if ws.started() != 1 {
		t.Errorf("%d starts", ws.started())
	}
}

// A start that fails is said and listed, and the next load tries again.
func TestAFailedStartIsSaidAndTriedAgain(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	var warned syncBuffer
	defer CaptureWarnings(&warned)()
	o, ws, _ := firstUseOptions(t)
	ws.failures = 1
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if out, err := load(t.Context(), s, "select:mcp__p__ping"); err == nil || !strings.Contains(err.Error(), "did not start") {
		t.Fatalf("the first load: %q, %v", out, err)
	}
	said := waitFor(t, &warned, "loading it again tries again")
	if !strings.Contains(said, "dax: MCP server p did not start: ") {
		t.Errorf("said %q", said)
	}
	if got := server(t, s); got.State != "not started" || !strings.Contains(got.Failure, "did not start") && !strings.Contains(got.Failure, "not there yet") {
		t.Errorf("listed %+v", got)
	}
	if out, err := load(t.Context(), s, "select:mcp__p__ping"); err != nil || !strings.Contains(out, "mcp__p__ping") {
		t.Fatalf("the second load: %q, %v", out, err)
	}
	if got := server(t, s); ws.started() != 2 || got.State != "live" || got.Failure != "" {
		t.Errorf("%d starts, listed %+v", ws.started(), got)
	}
}

// A server its workspace no longer lists as it did when the session opened
// is not started.
func TestAChangedServerIsNotStarted(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	var warned syncBuffer
	defer CaptureWarnings(&warned)()
	o, ws, _ := firstUseOptions(t)
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ws.change("something else")
	if _, err := load(t.Context(), s, "select:mcp__p__ping"); err == nil || !strings.Contains(err.Error(), "its declaration changed") {
		t.Errorf("load of a changed server: %v", err)
	}
	if ws.started() != 0 {
		t.Errorf("%d starts", ws.started())
	}
	// Loading it again would not mend it, and it says so.
	said := waitFor(t, &warned, "restart dax, and trust the list again")
	if strings.Contains(said, "loading it again tries again") {
		t.Errorf("said %q", said)
	}
	if got := server(t, s); got.State != "changed" {
		t.Errorf("listed %+v", got)
	}
	ws.change("the test server")
	if _, err := load(t.Context(), s, "select:mcp__p__ping"); err != nil || ws.started() != 1 {
		t.Errorf("as it was again: %v, %d starts", err, ws.started())
	}
}

// What is not trusted is never given to the kit: no listing, no load and no
// resume starts it.
func TestAnUntrustedServerIsNeverGivenToTheKit(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	o, ws, model := firstUseOptions(t, loadPing)
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	id := s.ID()
	s.Close()
	if ws.started() != 1 {
		t.Fatalf("%d starts", ws.started())
	}

	// The list changed: untrusted again, though the record loaded a tool.
	ws.change("something else")
	o.TrustMCP = false
	model.said, model.tools, model.calls = nil, nil, nil
	r, err := Resume(t.Context(), o, id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if out, _ := load(t.Context(), r, "select:mcp__p__ping,mcp__p"); strings.Contains(out, "- mcp__p__ping") {
		t.Errorf("an untrusted server's tool was loaded: %q", out)
	}
	if _, err := r.Prompt(t.Context(), openresponses.UserText("again")); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(model.said[0], "server, not started") || slices.Contains(model.tools[0], "mcp__p__ping") {
		t.Errorf("an untrusted server is listed or offered: %v", model.tools[0])
	}
	if ws.started() != 1 || len(r.Info().MCP) != 0 {
		t.Errorf("%d starts, listed %+v", ws.started(), r.Info().MCP)
	}
}

// A session closed while a server starts leaves nothing waiting: the start
// ends, and what would hear of it does nothing.
func TestClosingWhileAServerStarts(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	var warned syncBuffer
	defer CaptureWarnings(&warned)()
	o, ws, _ := firstUseOptions(t)
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	ws.hold = make(chan struct{})
	done := make(chan error, 1)
	ctx := t.Context()
	go func() {
		_, err := load(ctx, s, "select:mcp__p__ping")
		done <- err
	}()
	for deadline := time.Now().Add(30 * time.Second); ws.started() == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the server was never started")
		}
	}
	closed := make(chan struct{})
	go func() {
		s.Close()
		close(closed)
	}()
	for deadline := time.Now().Add(30 * time.Second); !s.shut.Load(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("Close never began")
		}
	}
	close(ws.hold)
	select {
	case <-closed:
	case <-time.After(30 * time.Second):
		t.Fatal("Close did not return")
	}
	select {
	case err := <-done:
		if err == nil {
			t.Error("a load on a closed session succeeded")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the load did not return")
	}
	// A start heard of after the close, as the kit may tell it, says and
	// lists nothing.
	s.firstStarted("p", errors.New("heard late"))
	if said := warned.String(); strings.Contains(said, "did not start") {
		t.Errorf("said %q after the close", said)
	}
	s.serversMu.Lock()
	defer s.serversMu.Unlock()
	if got := s.servers[0]; got.State != "not started" || got.Failure != "" {
		t.Errorf("listed %+v after the close", got)
	}
}

// A resume does not start a server for tools loaded from another that had
// its name; a load after does.
func TestAMovedNamesLoadedToolsAreNotStarted(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	o, ws, model := firstUseOptions(t, loadPing)
	yes := true
	o.MCP = []MCPServer{{Name: "p", Command: os.Args[0], Host: true, Defer: &yes}}
	offering := o.Workspace
	o.Workspace, o.Dir = nil, t.TempDir()
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	id := s.ID()
	s.Close()

	o.MCP, o.Workspace, o.Dir = nil, offering, ""
	model.tools, model.calls = nil, nil
	r, err := Resume(t.Context(), o, id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if ws.started() != 0 {
		t.Errorf("%d starts at the resume", ws.started())
	}
	if _, err := r.Prompt(t.Context(), openresponses.UserText("again")); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(model.tools[0], "mcp__p__ping") {
		t.Errorf("the first request offers %v", model.tools[0])
	}
	if _, err := load(t.Context(), r, "select:mcp__p__ping"); err != nil || ws.started() != 1 {
		t.Errorf("a load after: %v, %d starts", err, ws.started())
	}
}

// An A2A caller's conversation, attached again, has the servers of its
// loaded tools started before its run.
func TestACallersConversationStartsWhatItLoaded(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	o, ws, model := firstUseOptions(t, loadPing)
	var id string
	for i := range 2 {
		s, err := New(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		p, err := s.OpenPeer(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		id = p.ID()
		a := agentturn.New(s.PeerConfig())
		model.tools = nil
		callerPrompts(t, t.Context(), p, a, "go")
		if ws.started() != i+1 {
			t.Errorf("session %d: %d starts", i, ws.started())
		}
		if i == 1 && !slices.Contains(model.tools[0], "mcp__p__ping") {
			t.Errorf("the conversation's first request offers %v", model.tools[0])
		}
		s.Close()
	}
}

// A sub-agent given a tool of a server not started yet starts it; a server
// that does not start, a name it has no tool of, and one the policy leaves
// out of what is offered are said as such, the last starting nothing.
func TestAGrantStartsAnOfferedServer(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	o, ws, _ := firstUseOptions(t)
	parent := &requestLog{scripted: &scripted{calls: askPeer("ping it", map[string]any{"tools": []string{"read", "mcp__p__ping"}})}}
	child := &taskModels{child: scripted{calls: [][2]string{{"mcp__p__ping", `{}`}}}}
	o.Streamer = splitModels{parent: parent, child: child}
	o = withAgents(o, "")
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if ws.started() != 0 {
		t.Fatalf("%d starts at the open", ws.started())
	}
	if _, err := s.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	if err := answeredPeers(t.Context(), s, Rules{}); err != nil {
		t.Fatal(err)
	}
	child.mu.Lock()
	defer child.mu.Unlock()
	if ws.started() != 1 || len(child.childReqs) != 2 {
		t.Fatalf("%d starts, %d peer requests; the main agent was told %q", ws.started(), len(child.childReqs), itemsOutputsOf(s))
	}
	var sent []string
	for _, tl := range child.childReqs[0].Tools {
		if f, ok := tl.(*openresponses.FunctionTool); ok {
			sent = append(sent, f.Name)
		}
	}
	if !slices.Contains(sent, "mcp__p__ping") {
		t.Errorf("the peer was sent %v", sent)
	}
}

func TestStartTool(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	for _, c := range []struct {
		name     string
		deny     []string
		failures int
		tool     string
		starts   int
		got      bool
		err      string
	}{
		{name: "a tool of a server not started", tool: "mcp__p__ping", starts: 1, got: true},
		{name: "no tool of the server's", tool: "mcp__p__nothing", starts: 1, err: "the MCP server p has no tool mcp__p__nothing"},
		{name: "a server that does not start", failures: 1, tool: "mcp__p__ping", starts: 1, err: "the MCP server p did not start: "},
		{name: "a name under no server", tool: "mcp__other__ping"},
		{name: "a tool that is there", tool: "read", got: true},
		{name: "a server the policy denies", deny: []string{"mcp__p__*"}, tool: "mcp__p__ping"},
		{name: "a tool the policy denies", deny: []string{"mcp__p__ping"}, tool: "mcp__p__ping"},
	} {
		t.Run(c.name, func(t *testing.T) {
			o, ws, _ := firstUseOptions(t)
			o.Policy = confirmPolicy(t)
			o.Policy.User.Deny = c.deny
			ws.failures = c.failures
			s, err := New(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			tool, err := (&sessionEnv{s: s}).StartTool(t.Context(), c.tool)
			if (tool != nil) != c.got || (err != nil) != (c.err != "") || err != nil && !strings.Contains(err.Error(), c.err) {
				t.Errorf("StartTool(%s) = %v, %v", c.tool, tool, err)
			}
			if tool != nil && tool.Name() != c.tool {
				t.Errorf("gave %s", tool.Name())
			}
			if ws.started() != c.starts {
				t.Errorf("%d starts, want %d", ws.started(), c.starts)
			}
		})
	}
}

// offerCommand offers the server p, run by args, over a directory of its
// own.
func offerCommand(t *testing.T, args ...string) workspace.ServerProvider {
	t.Helper()
	local, err := workspace.NewLocal(t.TempDir(), servedEnv())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { local.Close() })
	offered, err := workspace.Offer(local, []workspace.OfferedServer{{Server: workspace.Server{Name: "p"}, Command: workspace.Command{Args: args}}})
	if err != nil {
		t.Fatal(err)
	}
	return offered
}

// A resume says once which tools the record loaded that it goes on without,
// and why, and records them; a resume with all of them says nothing.
func TestAResumeSaysWhichLoadedToolsAreGone(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	// fromConfig has the session load p's tool from a server of the
	// config's, its workspace offering none; offeredNow then offers p in
	// its place.
	fromConfig := func(t *testing.T, o *Options) {
		yes := true
		o.MCP = []MCPServer{{Name: "p", Command: os.Args[0], Host: true, Defer: &yes}}
		o.Workspace, o.Dir = nil, t.TempDir()
	}
	offeredNow := func(_ *testing.T, o *Options, ws *countedOffer) { o.MCP, o.Workspace, o.Dir = nil, ws, "" }
	var tools string // the restartable server's directory
	for _, c := range []struct {
		name        string
		first, then func(t *testing.T, o *Options, ws *countedOffer)
		want        string // "" for no line
	}{
		{name: "all there"},
		{
			name: "not trusted",
			then: func(_ *testing.T, o *Options, ws *countedOffer) { o.TrustMCP = false; ws.change("something else") },
			want: "mcp__p__ping (its server is not trusted)",
		},
		{
			name: "does not start",
			then: func(_ *testing.T, _ *Options, ws *countedOffer) { ws.failures = 1 },
			want: "mcp__p__ping (its server did not start)",
		},
		{
			name: "not offered",
			then: func(_ *testing.T, _ *Options, ws *countedOffer) { ws.gone = true },
			want: "mcp__p__ping (its server is not offered)",
		},
		{
			name: "no such tool",
			first: func(t *testing.T, _ *Options, ws *countedOffer) {
				tools, _ = restartable(t, "ping")
				ws.servers = offerCommand(t, os.Args[0], restartableServer, tools)
			},
			then: func(t *testing.T, _ *Options, _ *countedOffer) {
				write(t, filepath.Join(tools, "tools"), "pong")
			},
			want: "mcp__p__ping (its server has no such tool now)",
		},
		{
			// The record names another offered server, so it has a map
			// that does not show p as offered.
			name: "another server's name now",
			first: func(t *testing.T, o *Options, _ *countedOffer) {
				fromConfig(t, o)
				o.ServersWorkspace = serveWS(t, offeringOf(t, t.TempDir(), serversFileNamed(t, "q")), remote.ScopeServers)
			},
			then: offeredNow,
			want: "mcp__p__ping (its server's name is another server's now)",
		},
		{
			name:  "a record that does not say",
			first: func(t *testing.T, o *Options, _ *countedOffer) { fromConfig(t, o) },
			then:  offeredNow,
			want:  "mcp__p__ping (the record does not say which server it was; load it again)",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			var warned syncBuffer
			defer CaptureWarnings(&warned)()
			o, ws, _ := firstUseOptions(t, loadPing, [2]string{"mcp__p__ping", `{}`})
			if c.first != nil {
				c.first(t, &o, ws)
			}
			s, err := New(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			id := s.ID()
			s.Close()

			if c.then != nil {
				c.then(t, &o, ws)
			}
			warned.Reset()
			r, err := Resume(t.Context(), o, id)
			if err != nil {
				t.Fatal(err)
			}
			said := warned.String()
			list := r.unavail.text()
			r.Close()
			// The model reads the same, in the statement.
			if c.want == "" {
				if list != "" {
					t.Errorf("the statement lists %q", list)
				}
			} else if name, reason, _ := strings.Cut(strings.TrimSuffix(c.want, ")"), " ("); list != "Not available:\n  mcp p: "+name+": "+reason {
				t.Errorf("the statement lists %q, want %s: %s", list, name, reason)
			}
			if c.want == "" {
				if strings.Contains(said, "goes on without") {
					t.Errorf("said %q", said)
				}
			} else if strings.Count(said, "goes on without") != 1 || !strings.Contains(said, c.want) {
				t.Errorf("said %q, want %q", said, c.want)
			}
			path, err := Project(t.Context(), o.Root, id, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			record, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(string(record), `"kind":"servers"`); got != (c.want != "") {
				t.Errorf("an entry of kind servers: %v", got)
			}
		})
	}
}

// A created peer built again from the record is not given a tool of a server
// whose name means another one now; one created after the resume may be.
func TestARebuiltPeerIsNotGivenAMovedName(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	o, ws, _ := firstUseOptions(t)
	offering := o.Workspace
	yes := true
	o.Workspace, o.Dir = nil, t.TempDir()
	o.MCP = []MCPServer{{Name: "p", Command: os.Args[0], Host: true, Defer: &yes}}
	parent := &requestLog{scripted: &scripted{calls: askPeer("look", map[string]any{"tools": []string{"read", "mcp__p__ping"}})}}
	o.Streamer = splitModels{parent: parent, child: &taskModels{}}
	o = withAgents(o, "")
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	id := s.ID()
	s.Close()

	o.MCP, o.Workspace, o.Dir = nil, offering, ""
	parent.calls = [][2]string{
		{"agent_send", `{"agent":"worker","input":"again"}`},
		{"peer_create", `{"name":"anew","description":"does the work","tools":["mcp__p__ping"]}`},
	}
	r, err := Resume(t.Context(), o, id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if ws.started() != 0 {
		t.Errorf("%d starts at the resume", ws.started())
	}
	if _, err := r.Prompt(t.Context(), openresponses.UserText("again")); err != nil {
		t.Fatal(err)
	}
	said := strings.Join(outputs(r), "\n")
	for _, want := range []string{"the peer worker could not be built again", "mcp__p__ping: the record does not show", "Created the peer anew"} {
		if !strings.Contains(said, want) {
			t.Errorf("the calls said %q, want %q", said, want)
		}
	}
	// The new peer's grant is what started it.
	if ws.started() != 1 {
		t.Errorf("%d starts", ws.started())
	}
}

// An A2A caller's conversation goes on without the tools it loaded from
// another server of a name, and starts no server for them, until it loads
// one again: that is the new server's, and stays.
func TestACallersConversationGoesOnWithoutAMovedNamesTools(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	for _, c := range []struct {
		name string
		// mapped has the record name another offered server, so that it
		// has a map, which does not show p as one.
		mapped bool
		said   string
	}{
		{"a record with a map", true, "loaded from another server of that name, until it loads it again"},
		{"a record with none", false, "the record does not say which server it was; it may load it again"},
	} {
		t.Run(c.name, func(t *testing.T) {
			o, ws, model := firstUseOptions(t)
			offering := o.Workspace
			yes := true
			o.Workspace, o.Dir = nil, t.TempDir()
			o.MCP = []MCPServer{{Name: "p", Command: os.Args[0], Host: true, Defer: &yes}}
			if c.mapped {
				o.ServersWorkspace = serveWS(t, offeringOf(t, t.TempDir(), serversFileNamed(t, "q")), remote.ScopeServers)
			}
			var logged syncBuffer
			o.Log = func(format string, args ...any) { fmt.Fprintf(&logged, format+"\n", args...) }
			again := [][2]string{loadPing, {"mcp__p__ping", `{}`}}
			var id string
			for i, task := range []struct {
				calls [][2]string
				// first and last say whether the task's first and last
				// requests offer p's ping.
				first, last bool
				starts      int
			}{
				{calls: [][2]string{loadPing}, last: true}, // the config's server
				{},                                    // p is offered now
				{},                                    // and the tool still held back
				{calls: again, last: true, starts: 1}, // loaded again
				{first: true, last: true, starts: 2},  // and kept
			} {
				if i == 1 {
					o.MCP, o.Workspace, o.Dir = nil, offering, ""
				}
				model.calls, model.tools = task.calls, nil
				s, err := New(t.Context(), o)
				if err != nil {
					t.Fatal(err)
				}
				p, err := s.OpenPeer(t.Context(), id)
				if err != nil {
					t.Fatal(err)
				}
				id = p.ID()
				a := agentturn.New(s.PeerConfig())
				callerPrompts(t, t.Context(), p, a, "go")
				first, last := model.tools[0], model.tools[len(model.tools)-1]
				if slices.Contains(first, "mcp__p__ping") != task.first || slices.Contains(last, "mcp__p__ping") != task.last {
					t.Errorf("task %d: the first request offers %v and the last %v", i, first, last)
				}
				if ws.started() != task.starts {
					t.Errorf("task %d: %d starts, want %d", i, ws.started(), task.starts)
				}
				if len(task.calls) == 2 {
					var answered bool
					for _, it := range a.State().Transcript {
						if out, ok := it.(*openresponses.FunctionCallOutput); ok && strings.HasPrefix(out.Output.Text, "pong") {
							answered = true
						}
					}
					if !answered {
						t.Errorf("task %d: the tool loaded again did not answer: %v", i, a.State().Transcript)
					}
				}
				s.Close()
			}
			if got := logged.String(); strings.Count(got, "goes on without mcp__p__ping") != 1 || !strings.Contains(got, c.said) {
				t.Errorf("logged %q, want once, with %q", got, c.said)
			}
			path, err := Project(t.Context(), o.Root, id, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			record, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			// The list, then the shorter one.
			held, none := strings.Index(string(record), `"dax:held_tools":["mcp__p__ping"]`), strings.LastIndex(string(record), `"dax:held_tools":[]`)
			if held < 0 || none < held {
				t.Errorf("the record holds the list at %d and the empty one at %d", held, none)
			}
		})
	}
}

// roleModels answers the main agent and two created peers, told apart by the
// instructions they were created with.
type roleModels struct {
	parent, outer, inner scripted
	mu                   sync.Mutex
	outerReqs, innerReqs []openresponses.Request
}

func (m *roleModels) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	switch {
	case strings.Contains(req.Instructions, "ROLE-INNER"):
		m.mu.Lock()
		m.innerReqs = append(m.innerReqs, req)
		m.mu.Unlock()
		return m.inner.CreateStream(ctx, req, sink)
	case strings.Contains(req.Instructions, "ROLE-OUTER"):
		m.mu.Lock()
		m.outerReqs = append(m.outerReqs, req)
		m.mu.Unlock()
		return m.outer.CreateStream(ctx, req, sink)
	}
	return m.parent.CreateStream(ctx, req, sink)
}

// A peer's own peer is given a tool of an offered server it holds the name
// of.
func TestAPeersOwnPeerIsGivenAnOfferedServersTool(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	o, ws, _ := firstUseOptions(t)
	models := &roleModels{
		parent: scripted{calls: [][2]string{
			{"peer_create", `{"name":"outer","description":"d","instructions":"ROLE-OUTER","tools":["peer_create","agent_send","mcp__p__ping"]}`},
			{"agent_send", `{"agent":"outer","input":"go"}`},
		}},
		outer: scripted{calls: [][2]string{
			{"peer_create", `{"name":"inner","description":"d","instructions":"ROLE-INNER","tools":["mcp__p__ping"]}`},
			{"agent_send", `{"agent":"inner","input":"ping"}`},
		}},
		inner: scripted{calls: [][2]string{{"mcp__p__ping", `{}`}}},
	}
	o.Streamer = models
	o = withAgents(o, "")
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	if err := answeredPeers(t.Context(), s, Rules{}); err != nil {
		t.Fatal(err)
	}
	models.mu.Lock()
	defer models.mu.Unlock()
	if len(models.innerReqs) != 2 || ws.started() != 1 {
		t.Fatalf("%d requests of the inner peer, %d starts; the main agent was told %q", len(models.innerReqs), ws.started(), outputs(s))
	}
	var answered bool
	for _, it := range models.innerReqs[1].Input {
		if out, ok := it.(*openresponses.FunctionCallOutput); ok && strings.HasPrefix(out.Output.Text, "pong") {
			answered = true
		}
	}
	if !answered {
		t.Errorf("the inner peer's call did not answer: %v", models.innerReqs[1].Input)
	}
}

// createOuter creates a peer that may create its own and holds p's ping, and
// createInner is what it creates.
var (
	createOuter = [2]string{"peer_create", `{"name":"outer","description":"d","instructions":"ROLE-OUTER","tools":["peer_create","agent_send","mcp__p__ping"]}`}
	createInner = [2]string{"peer_create", `{"name":"inner","description":"d","instructions":"ROLE-INNER","tools":["mcp__p__ping"]}`}
)

// A peer's own peer, built again from the peer's record, is not given a tool
// of a server whose name means another one now.
func TestARebuiltPeersOwnPeerIsNotGivenAMovedName(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	o, ws, _ := firstUseOptions(t)
	offering := o.Workspace
	yes := true
	o.Workspace, o.Dir = nil, t.TempDir()
	o.MCP = []MCPServer{{Name: "p", Command: os.Args[0], Host: true, Defer: &yes}}
	o.Streamer = &roleModels{
		parent: scripted{calls: [][2]string{createOuter, {"agent_send", `{"agent":"outer","input":"go"}`}}},
		outer:  scripted{calls: [][2]string{createInner, {"agent_send", `{"agent":"inner","input":"ping"}`}}},
	}
	o = withAgents(o, "")
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	if err := answeredPeers(t.Context(), s, Rules{}); err != nil {
		t.Fatal(err)
	}
	id := s.ID()
	s.Close()

	// The outer peer is refused too, and created anew: its conversation,
	// gone on with by its context, holds the inner one's definition.
	m := regexp.MustCompile(`context "(peer_outer_\w+)"`).FindStringSubmatch(strings.Join(outputs(s), "\n"))
	if m == nil {
		t.Fatalf("no context of the outer peer's: %q", outputs(s))
	}
	o.MCP, o.Workspace, o.Dir = nil, offering, ""
	models := &roleModels{
		parent: scripted{calls: [][2]string{{"agent_send", `{"agent":"outer","input":"again"}`}, createOuter, {"agent_send", `{"agent":"outer","input":"once more","context":"` + m[1] + `"}`}}},
		outer:  scripted{calls: [][2]string{{"agent_send", `{"agent":"inner","input":"ping again"}`}}},
	}
	o.Streamer = models
	r, err := Resume(t.Context(), o, id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Prompt(t.Context(), openresponses.UserText("again")); err != nil {
		t.Fatal(err)
	}
	if err := answeredPeers(t.Context(), r, Rules{}); err != nil {
		t.Fatal(err)
	}
	if said := strings.Join(outputs(r), "\n"); !strings.Contains(said, "the peer outer could not be built again") {
		t.Errorf("the main agent's calls said %q", said)
	}
	models.mu.Lock()
	defer models.mu.Unlock()
	if len(models.innerReqs) != 0 || len(models.outerReqs) == 0 {
		t.Fatalf("%d requests of the inner peer, %d of the outer; the main agent was told %q", len(models.innerReqs), len(models.outerReqs), outputs(r))
	}
	var told string
	for _, it := range models.outerReqs[len(models.outerReqs)-1].Input {
		if out, ok := it.(*openresponses.FunctionCallOutput); ok {
			told = out.Output.Text
		}
	}
	for _, want := range []string{"the peer inner could not be built again", "mcp__p__ping: the record does not show"} {
		if !strings.Contains(told, want) {
			t.Errorf("the outer peer was told %q, want %q", told, want)
		}
	}
	// The outer peer's new grant alone started p.
	if ws.started() != 1 {
		t.Errorf("%d starts", ws.started())
	}
}

// Two peer_creates that both pass the first check, one while the other
// resolves its tools, are told apart by the second.
func TestPeerCreateChecksAgainAfterResolvingItsTools(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	for _, c := range []struct {
		name   string
		seeded int    // peers the record holds already
		second string // the name of the create that goes past the first
		want   string
	}{
		{"one name", 0, "w", "a peer named w exists"},
		{"the last slot", 255, "other", "this session has created 256 peers"},
	} {
		t.Run(c.name, func(t *testing.T) {
			o, ws, _ := firstUseOptions(t)
			o = withAgents(o, "")
			s, err := New(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			for i := range c.seeded {
				def := daxa2a.Definition{Name: fmt.Sprintf("p%d", i), Description: "works"}
				if _, err := s.Kit.Recorder().Annotate(t.Context(), daxa2a.PeerNS, def); err != nil {
					t.Fatal(err)
				}
			}
			create, ok := s.Kit.LookupTool(daxa2a.CreateTool)
			if !ok {
				t.Fatal("no peer_create")
			}
			ctx := t.Context()
			run := func(args string) <-chan error {
				done := make(chan error, 1)
				go func() {
					_, err := create.Execute(ctx, agenttool.Call{ID: args, Args: []byte(args)})
					done <- err
				}()
				return done
			}
			wait := func(what string, done <-chan error) error {
				t.Helper()
				select {
				case err := <-done:
					return err
				case <-time.After(30 * time.Second):
					t.Fatalf("%s did not return", what)
					return nil
				}
			}
			ws.hold, ws.entered = make(chan struct{}), make(chan struct{}, 1)
			defer func() {
				if ws.hold != nil {
					close(ws.hold)
				}
			}()
			first := run(`{"name":"w","description":"d","tools":["mcp__p__ping"]}`)
			select {
			case <-ws.entered:
			case <-time.After(30 * time.Second):
				t.Fatal("the first create started no server")
			}
			// The second is not held up by the first's start.
			if err := wait("the second create", run(`{"name":"`+c.second+`","description":"d","tools":["read"]}`)); err != nil {
				t.Fatalf("the second create: %v", err)
			}
			close(ws.hold)
			ws.hold = nil
			if err := wait("the first create", first); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("the first create: %v, want %q", err, c.want)
			}
		})
	}
}
