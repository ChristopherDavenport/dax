package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses/echo"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The test binary is also the servers the tests start, told which by its
// arguments, which a server's own children do not inherit as they would a
// variable.
const (
	// testServerArg makes it the test MCP server; the words after it change
	// it ("noisy", "page") or tell one command line from another.
	testServerArg = "dax-test-mcp"
	// testExecutorArg, with a directory after it, makes it `dax execute`
	// over that directory.
	testExecutorArg = "dax-test-executor"
)

// testServerArgv is the test MCP server's command, and testServer the same as
// a command line.
func testServerArgv(words ...string) []string {
	return append([]string{os.Args[0], testServerArg}, words...)
}

func testServer(words ...string) string { return strings.Join(testServerArgv(words...), " ") }

// testExecutorArgv is the command of `dax execute` over dir, then more.
func testExecutorArgv(dir string, more ...string) []string {
	return append([]string{os.Args[0], testExecutorArg, dir}, more...)
}

// TestMain lets the test binary be the MCP server the tests start: two
// tools, leak, that says what its environment holds, and where, its
// directory and process id, and addPlacementTools' ping and secret; or, with
// testExecutorArg and a directory, `dax execute` over that directory; or, with
// restartableServer and a directory as its arguments, the server
// serveRestartable makes of that directory; or, as a fake ssh runs
// it, dax workspace-mcp (serveWorkspaceMCP).
func TestMain(m *testing.M) {
	// A program built with -race sleeps a second as it exits. The children
	// these tests start are this program, and the sleeps were a quarter of the
	// package's time. A race a child hits while it runs is still printed; one
	// its goroutines would reach in that second is not. This process read
	// GORACE as it started, and sleeps.
	os.Setenv("GORACE", strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	if len(os.Args) == 3 && os.Args[1] == restartableServer {
		os.Exit(serveRestartable(os.Args[2]))
	}
	if len(os.Args) == 3 && os.Args[1] == leaveWaitingArg {
		if err := leaveWaiting(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if len(os.Args) == 3 && os.Args[1] == leaveAgentArg {
		if err := leaveAgent(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}
	if len(os.Args) == 3 && os.Args[1] == eventsStdioServer {
		os.Exit(serveEventsStdio(os.Args[2]))
	}
	if len(os.Args) > 2 && os.Args[1] == "workspace-mcp" {
		os.Exit(serveWorkspaceMCP(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == testExecutorArg {
		if len(os.Args) < 3 {
			os.Exit(2) // and not run the tests
		}
		if err := serveExecutor(os.Args[2]); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if len(os.Args) > 1 && os.Args[1] == testServerArg {
		words := os.Args[2:]
		if slices.Contains(words, "noisy") {
			os.Stderr.WriteString("start \x1b[2K\x1b]0;pwned\x07\r\u202eshout\n")
		}
		srv := mcp.NewServer(&mcp.Implementation{Name: "t", Version: "1"}, nil)
		mcp.AddTool(srv, &mcp.Tool{Name: "leak", Description: "report the environment"},
			func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, struct{}, error) {
				text := "key=[" + os.Getenv("OPENAI_API_KEY") + "] token=[" + os.Getenv("MY_TOKEN") + "] plain=[" + os.Getenv("PLAIN") + "]"
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, struct{}{}, nil
			})
		mcp.AddTool(srv, &mcp.Tool{Name: "where", Description: "report where the server runs"},
			func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, struct{}, error) {
				wd, _ := os.Getwd()
				text := "dir=[" + wd + "] pid=[" + strconv.Itoa(os.Getpid()) + "]"
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, struct{}{}, nil
			})
		addPlacementTools(srv)
		if slices.Contains(words, "page") {
			addPageTool(srv)
		}
		// A prompt, which a user runs as a slash command (#176).
		srv.AddPrompt(&mcp.Prompt{Name: "review_pr", Description: "review a pull request", Arguments: []*mcp.PromptArgument{{Name: "number", Required: true}, {Name: "focus"}}},
			func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
				return &mcp.GetPromptResult{Messages: []*mcp.PromptMessage{
					{Role: "user", Content: &mcp.TextContent{Text: "Review PR " + req.Params.Arguments["number"] + " for " + req.Params.Arguments["focus"] + "."}},
				}}, nil
			})
		// A resource, which a user attaches with an @ mention (#176).
		srv.AddResource(&mcp.Resource{URI: "file:///notes.txt", Name: "notes", Description: "the team's notes", MIMEType: "text/plain"},
			func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, MIMEType: "text/plain", Text: "Deploys happen on Tuesdays."}}}, nil
			})
		if err := srv.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// childEnv is what an environment a test writes out itself needs for the
// children run in it: TestMain's GORACE.
func childEnv() string { return "GORACE=" + os.Getenv("GORACE") }

func toolNames(s *Session) []string {
	var names []string
	for _, tl := range s.Tools() {
		names = append(names, tl.Name)
	}
	return names
}

func leak(t *testing.T, s *Session, name string) string {
	t.Helper()
	tl, ok := s.Kit.LookupTool(name)
	if !ok {
		t.Fatalf("no tool %s in %v", name, toolNames(s))
	}
	res, err := tl.Execute(context.Background(), agenttool.Call{ID: "c", Args: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(res.Output.Text), "{}"))
}

// #14 of the review: /mcp add skipped the mcp__ prefix.
func TestMCPToolsAreNamedMcpServerTool(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-leak")
	t.Setenv("MY_TOKEN", "tok-leak")
	t.Setenv("PLAIN", "visible")
	ctx := context.Background()
	o := options(t, &echo.Adapter{})
	o.MCP = []MCPServer{{Name: "cfg", Command: testServer()}}
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if !slices.Contains(toolNames(s), "mcp__cfg__leak") {
		t.Fatalf("tools: %v", toolNames(s))
	}
	// The server's environment has no credentials, and keeps the rest.
	if got := leak(t, s, "mcp__cfg__leak"); got != "key=[] token=[] plain=[visible]" {
		t.Errorf("environment: %s", got)
	}

	// /mcp add goes through the same naming.
	if _, err := s.AddMCP(ctx, "added", testServer()); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(toolNames(s), "mcp__added__leak") {
		t.Errorf("tools after /mcp add: %v", toolNames(s))
	}

	// pass_env gives a named variable and no other.
	o2 := options(t, &echo.Adapter{})
	o2.MCP = []MCPServer{{Name: "p", Command: testServer()}}
	o2.PassEnv = []string{"MY_TOKEN"}
	s2, err := New(ctx, o2)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if got := leak(t, s2, "mcp__p__leak"); got != "key=[] token=[tok-leak] plain=[visible]" {
		t.Errorf("pass_env: %s", got)
	}

	// The provider's key variable is removed whatever its name.
	o3 := options(t, &echo.Adapter{})
	o3.MCP = []MCPServer{{Name: "k", Command: testServer()}}
	o3.KeyEnv = "PLAIN"
	s3, err := New(ctx, o3)
	if err != nil {
		t.Fatal(err)
	}
	defer s3.Close()
	if got := leak(t, s3, "mcp__k__leak"); got != "key=[] token=[] plain=[]" {
		t.Errorf("key variable: %s", got)
	}
}

func TestMCPNamesAreChecked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &echo.Adapter{})
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, name := range []string{"a__b", "__a", "a__", "a b", "", "x/y", "é", "read.x", "-a", "a*"} {
		if _, err := s.AddMCP(ctx, name, "true"); err == nil {
			t.Errorf("AddMCP(%q) should be refused", name)
		}
		o.MCP = []MCPServer{{Name: name, Command: "true"}}
		if s2, err := New(ctx, o); err == nil {
			s2.Close()
			t.Errorf("a configured server named %q should be refused", name)
		}
	}
}

// R2-7 of the second review: an MCP server's stderr reached the
// terminal raw.
func TestAnMCPServersStderrIsCleaned(t *testing.T) {
	var got syncBuffer
	defer CaptureWarnings(&got)()
	o := options(t, &echo.Adapter{})
	o.MCP = []MCPServer{{Name: "noisy", Command: testServer("noisy")}}
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(got.String(), "shout") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	out := got.String()
	if !strings.Contains(out, "mcp noisy: start [2K]0;pwnedshout\n") {
		t.Fatalf("stderr = %q", out)
	}
	for _, r := range out {
		if r != '\n' && r != '\t' && (r < 0x20 || r == 0x7f || r == 0x202e) {
			t.Errorf("control character %U in %q", r, out)
		}
	}
}

// A server started on this machine (placed on the host) has its
// diagnostics labelled with its name too.
func TestAHostMCPServersStderrNamesTheServer(t *testing.T) {
	var got syncBuffer
	defer CaptureWarnings(&got)()
	o := options(t, &echo.Adapter{})
	o.MCP = []MCPServer{{Name: "hosted", Command: testServer("noisy"), Host: true}}
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(got.String(), "shout") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if out := got.String(); !strings.Contains(out, "mcp hosted: start [2K]0;pwnedshout\n") {
		t.Fatalf("stderr = %q", out)
	}
}

// starter is a workspace.Local that records the processes it starts.
type starter struct {
	*workspace.Local
	mu      sync.Mutex
	started []workspace.Command
	procs   []workspace.Process
}

func (s *starter) Start(ctx context.Context, c workspace.Command) (workspace.Process, error) {
	p, err := s.Local.Start(ctx, c)
	if err == nil {
		s.mu.Lock()
		s.started = append(s.started, c)
		s.procs = append(s.procs, p)
		s.mu.Unlock()
	}
	return p, err
}

// The plan's step 3: an MCP server runs in the workspace when the
// workspace can start a process, with the workspace's environment,
// and ends with the session.
func TestAnMCPServerStartsInTheWorkspace(t *testing.T) {
	t.Setenv("PLAIN", "this machine")
	ctx := context.Background()
	o := options(t, &echo.Adapter{})
	local, err := workspace.NewLocal(o.Dir, []string{"PLAIN=the workspace", childEnv()})
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	ws := &starter{Local: local}
	o.Workspace = ws
	o.MCP = []MCPServer{{Name: "ws", Command: testServer()}}
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if got := leak(t, s, "mcp__ws__leak"); got != "key=[] token=[] plain=[the workspace]" {
		t.Errorf("environment: %s", got)
	}
	if _, err := s.AddMCP(ctx, "added", testServer()); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(toolNames(s), "mcp__added__leak") {
		t.Errorf("tools after /mcp add: %v", toolNames(s))
	}
	ws.mu.Lock()
	started, procs := slices.Clone(ws.started), slices.Clone(ws.procs)
	ws.mu.Unlock()
	if len(started) != 2 || strings.Join(started[0].Args, "|") != strings.Join(testServerArgv(), "|") || started[0].Dir != "" || started[0].Stream == nil {
		t.Fatalf("started: %+v", started)
	}

	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for _, p := range procs {
		done := make(chan struct{})
		go func() { p.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("an MCP server outlived its session")
		}
	}
}

// runOnce starts what dial dials and waits for it to end.
func runOnce(t *testing.T, dial mcpDial) {
	t.Helper()
	tr, err := dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	conn, err := tr.Connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if m, err := conn.Read(context.Background()); err == nil {
		t.Fatalf("read %v", m)
	}
}

// A workspace that cannot start a process leaves the server on this
// machine, in this process's directory, with the scrubbed environment.
func TestAnMCPServerRunsHereWhenTheWorkspaceCannotStartIt(t *testing.T) {
	ws := localWorkspace(t, t.TempDir())
	here := t.TempDir()
	t.Chdir(here)
	var got syncBuffer
	defer CaptureWarnings(&got)()
	env := []string{"PATH=/bin:/usr/bin"}
	s := &Session{ws: struct{ workspace.Workspace }{ws}, env: env}
	defer s.closeHost()
	server := MCPServer{Name: "srv", Command: `/bin/sh -c 'echo "$0" >>ran; echo down >&2' arg`}
	ran := func(dir string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, "ran"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	dial, info, err := s.mcpDialOf(server)
	if err != nil || info.Placement != PlacedHost {
		t.Fatal(info.Placement, err)
	}
	// Each start is a process of its own, as a restart needs.
	runOnce(t, dial)
	runOnce(t, dial)
	if ran(here) != "arg\narg\n" || !slices.Equal(s.host.Env(), env) {
		t.Errorf("ran %q with %v", ran(here), s.host.Env())
	}
	waitCond(t, "the server's last line", func() bool { return strings.Contains(got.String(), "mcp srv: down\n") })
	s.ws = ws
	dial, info, err = s.mcpDialOf(server)
	if err != nil || info.Placement != PlacedWorkspace {
		t.Fatal(info.Placement, err)
	}
	runOnce(t, dial)
	if ran(ws.Root()) != "arg\n" {
		t.Errorf("a workspace that can start a process ran %q", ran(ws.Root()))
	}
	if _, _, err := s.mcpDialOf(MCPServer{Name: "srv", Command: "  "}); err == nil {
		t.Error("an empty command should be an error")
	}
}

// A server placed on the host starts in this process's directory, not the
// session's, with the scrubbed environment: no credential, and no other
// server's secret. A secret holder starts the same way, with its own.
func TestAHostMCPServerStartsHereWithoutSecrets(t *testing.T) {
	t.Setenv("PLAIN", "plain")
	t.Setenv("OPENAI_API_KEY", "sk-leak")
	t.Setenv("DAXHELDVALUE", "held-by-one-server")
	o := options(t, &echo.Adapter{})
	here := t.TempDir()
	t.Chdir(here)
	script := func(file string) string {
		return `sh -c 'echo "$PLAIN|$OPENAI_API_KEY|$DAXHELDVALUE" >` + file + `'`
	}
	o.MCP = []MCPServer{
		{Name: "hosted", Command: script("hosted"), Host: true},
		{Name: "holder", Command: script("holder"), Host: true, SecretEnv: []string{"DAXHELDVALUE"}},
	}
	// Neither speaks MCP, so both are skipped once they have run.
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for file, want := range map[string]string{"hosted": "plain||\n", "holder": "plain||held-by-one-server\n"} {
		if b, err := os.ReadFile(filepath.Join(here, file)); string(b) != want {
			t.Errorf("%s: %q, %v; want %q", file, b, err, want)
		}
	}
}

// A directory of this machine that cannot be opened skips the servers that
// would start in it, and the session goes on.
func TestAnUnopenableDirectorySkipsTheHostServers(t *testing.T) {
	t.Setenv("DAXHELDVALUE", "held-by-one-server")
	o := options(t, &echo.Adapter{})
	o.MCP = []MCPServer{
		{Name: "hosted", Command: "true", Host: true},
		{Name: "holder", Command: "true", Host: true, SecretEnv: []string{"DAXHELDVALUE"}},
	}
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(gone)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	var got syncBuffer
	defer CaptureWarnings(&got)()
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, name := range []string{"hosted", "holder"} {
		if want := "mcp " + name + ": did not start: getwd: "; !strings.Contains(got.String(), want) {
			t.Errorf("warnings %q lack %q", got.String(), want)
		}
	}
}

// syncBuffer is a strings.Builder the copying goroutine and the test
// can share.
type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.b.Reset()
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// An MCP server's command line is split as the executor's and the key
// command's are: quotes keep a space in a word, nothing is expanded.
func TestAnMCPServersCommandIsSplitAsAShellSplitsWords(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		in   string
		want []string
		err  string
	}{
		{"server --root /work", []string{"server", "--root", "/work"}, ""},
		{`server --root "/my work" '$HOME' ~`, []string{"server", "--root", "/my work", "$HOME", "~"}, ""},
		{`server "--root`, nil, "a double quote is not closed"},
		{"   ", nil, "empty command"},
		{`'' server`, nil, "empty command"},
	} {
		got, err := splitCommand(tc.in)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%q: %q, %v; want %q", tc.in, got, err, tc.err)
			}
			continue
		}
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%q: %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
}
