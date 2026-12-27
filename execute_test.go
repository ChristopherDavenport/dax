package dax

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agenttool/mcpclient"
	"github.com/ChristopherDavenport/agentturn"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/facts/factspolicy"
	"github.com/ChristopherDavenport/dax/tool"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/handshake"
)

// The test binary is also the servers the tests start, told which by its
// arguments, which no parallel test need set a variable for.
const (
	// testServerArg makes it a stdio MCP server (serveTestMCP); the words
	// after it only tell one command line from another.
	testServerArg = "dax-test-mcp"
	// testExecutorArg, with a directory or a link to one after it, makes it
	// `dax execute` over that directory, with the words after that added.
	testExecutorArg = "dax-test-executor"
	// staysArg makes it an MCP server that ignores the end of its input.
	staysArg = "mcp-that-stays"
	// runDaxEnv has it be dax, whose arguments are its own.
	runDaxEnv = "DAX_TEST_RUN_DAX"
)

// testServer is the test MCP server's command line.
func testServer() string { return os.Args[0] + " " + testServerArg }

// testExecutorArgv is the command of `dax execute` over dir, then more.
func testExecutorArgv(dir string, more ...string) []string {
	return append([]string{os.Args[0], testExecutorArg, dir}, more...)
}

// testImage and testInstance are the image digest and the container
// ID the test's executor says it serves, as a box host's does; its
// project is "box".
const (
	testImage    = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	testInstance = "c0ffee000001"
)

// TestMain lets the test binary be what a test starts: the servers above,
// the executor with an extension whose tool prints to standard output as a
// careless tool might, or dax itself.
func TestMain(m *testing.M) {
	// A program built with -race sleeps a second as it exits, and the children
	// these tests start are this program. A race a child hits while it runs is
	// still printed; one its goroutines would reach in that second is not. This
	// process read GORACE as it started, and sleeps.
	os.Setenv("GORACE", strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	if len(os.Args) == 3 && os.Args[1] == staysArg {
		if os.WriteFile(os.Args[2], []byte(strconv.Itoa(os.Getpid())), 0o600) == nil {
			serveTestMCP()
			time.Sleep(time.Hour)
		}
		os.Exit(1)
	}
	if len(os.Args) > 1 && os.Args[1] == testServerArg {
		os.Exit(serveTestMCP())
	}
	if len(os.Args) > 1 && os.Args[1] == testExecutorArg {
		if len(os.Args) < 3 {
			os.Exit(2) // and not run the tests
		}
		dir := os.Args[2]
		if to, err := os.Readlink(dir); err == nil {
			dir = to
		}
		args := []string{"execute", "--root", dir, "--kind", "container", "--ref", testImage, "--instance", testInstance, "--project", "box"}
		args = append(args, os.Args[3:]...)
		os.Exit(Main(context.Background(), args, WithExtension(stray)))
	}
	// Its own children inherit the variable, so one told nothing by its arguments
	// is dax too, on purpose, and never the tests again. fakeSSH unsets it.
	if os.Getenv(runDaxEnv) == "1" {
		os.Exit(Main(context.Background(), os.Args[1:]))
	}
	if os.Getenv(workspaceMCPEnv) == "1" {
		os.Exit(Main(context.Background(), os.Args[1:], WithExtension(stray)))
	}
	// What a fake ssh runs of this binary's copy (ssh_test.go), which unsets
	// runDaxEnv as ssh carries no variables: a child told nothing but dax's own
	// command is dax, on purpose.
	if len(os.Args) > 1 && os.Args[1] == workspaceMCPWord {
		os.Exit(Main(context.Background(), os.Args[1:]))
	}
	// The tests may run in a herdr pane: no front of theirs reports to it.
	herdrGetenv = func(string) string { return "" }
	// Nor does one serve with a token of the person's.
	os.Unsetenv(serveTokenEnv)
	os.Unsetenv(a2aTokenEnv)
	restore, err := ownHome()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	restore()
	os.Exit(code)
}

// ownHome gives the tests an empty home, so that none reads the person's files
// or writes among them, and returns what removes it. Go's own directories stay
// where they were: the tests' go commands build with what is there. A test that
// puts files in its home, or looks for what was put there, takes one of its own
// (home).
func ownHome() (remove func(), err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	cfg, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return nil, err
	}
	for k, v := range map[string]string{
		"GOENV": filepath.Join(cfg, "go", "env"), "GOCACHE": filepath.Join(cache, "go-build"), "GOPATH": filepath.Join(home, "go"),
	} {
		if os.Getenv(k) == "" {
			os.Setenv(k, v)
		}
	}
	h, err := os.MkdirTemp("", "dax-test-home")
	if err != nil {
		return nil, err
	}
	os.Setenv("HOME", h)
	os.Setenv("XDG_CONFIG_HOME", filepath.Join(h, ".config"))
	os.Setenv("XDG_CACHE_HOME", filepath.Join(h, ".cache"))
	return func() { os.RemoveAll(h) }, nil
}

// stray is an extension whose tool prints to os.Stdout.
var stray = extension.Extension{Name: "stray", Tools: func(extension.ToolEnv) []agenttool.Tool {
	return []agenttool.Tool{agenttool.NewFunc("shout", "Print to standard output.", nil, func(context.Context, agenttool.Call) (agenttool.Result, error) {
		fmt.Println("stray output")
		return agenttool.Text("shouted"), nil
	})}
}}

// patience is how long a test waits for what it knows will come. It is there
// for what never does, and is no claim of how soon: tests beside each other on a
// loaded machine take several times as long as alone.
const patience = time.Minute

// lockedBuffer is a buffer two goroutines may use.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// `dax execute` in another process: its standard output carries MCP and
// nothing else, a stray print included; its tools' processes read no
// standard input; it says where it runs as the flags told it; and a
// stamp this process minted, of a bash plan or of a file tool's facts,
// is refused there, because the key that signs stamps is the
// executor's own. The executor's own stamp runs.
func TestExecuteServesTheToolsOverStdio(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("notes\n"), 0o644)

	argv := testExecutorArgv(dir)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr, seen lockedBuffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	reader := struct {
		io.Reader
		io.Closer
	}{io.TeeReader(stdout, &seen), stdout}
	r, err := mcpclient.Connect(ctx, &sdk.IOTransport{Reader: reader, Writer: stdin}, mcpclient.WithClaims(), mcpclient.WithNotificationGrace(0))
	if err != nil {
		t.Fatalf("connect: %v\nstderr: %s", err, stderr.String())
	}
	closed := false
	defer func() {
		if !closed {
			r.Close()
			cmd.Wait()
		}
	}()
	byName := map[string]agenttool.Tool{}
	for _, tl := range r.Tools() {
		byName[tl.Name()] = tl
	}
	run := func(name, args string) (string, error) {
		t.Helper()
		tl, ok := byName[name]
		if !ok {
			t.Fatalf("no tool %s", name)
		}
		res, err := tl.Execute(ctx, agenttool.Call{ID: "c", Args: json.RawMessage(args)})
		return res.Output.String(), err
	}

	raw, _ := json.Marshal(r.Session().InitializeResult().Capabilities.Experimental[handshake.Key])
	var c struct {
		Descriptor struct{ Kind, Ref, Root, Instance string }
		Project    string
		Sets       []struct{ ID string }
	}
	json.Unmarshal(raw, &c)
	// The served sets are the tool sets of the extensions with Tools:
	// dax-coding's (the standard set) and stray's.
	var ids []string
	for _, s := range c.Sets {
		ids = append(ids, s.ID)
	}
	// The digest and the instance are recorded as given (#203).
	if c.Descriptor.Kind != workspace.KindContainer || c.Descriptor.Ref != testImage || c.Descriptor.Instance != testInstance || c.Project != "box" || c.Descriptor.Root != dir ||
		strings.Join(ids, " ") != "workspace-mcp/standard dax/stray" {
		t.Errorf("capability %s", raw)
	}

	// Standard input is not the tools' to read: cat gets end of file.
	if out, err := run("bash", `{"command":"cat"}`); err != nil || !strings.Contains(out, "[exit 0]") {
		t.Errorf("cat = %q, %v", out, err)
	}
	if out, err := run("shout", `{}`); err != nil || out != "shouted" {
		t.Errorf("shout = %q, %v", out, err)
	}

	// A stamp minted here is no stamp there.
	ws, err := workspace.NewLocal(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	files := tool.NewFiles(ws)
	mine, changed, err := tool.StampArgs(ctx, &tool.Analyzer{Files: files}, json.RawMessage(`{"command":"cat notes.txt"}`))
	if err != nil || !changed {
		t.Fatalf("StampArgs = %s, %v, %v", mine, changed, err)
	}
	if out, err := run("bash", string(mine)); err == nil || !strings.Contains(err.Error()+out, "ask again") {
		t.Errorf("bash with this process's stamp = %q, %v; want it refused", out, err)
	}
	read := tool.Read(files)
	d, err := factspolicy.Hook([]agenttool.Tool{read})(ctx, agentturn.ToolCallInfo{Call: &openresponses.FunctionCall{Name: "read", Arguments: `{"path":"notes.txt"}`}, Args: json.RawMessage(`{"path":"notes.txt"}`)})
	if err != nil || d == nil || !strings.Contains(string(d.Args), `"stamp"`) {
		t.Fatalf("read not stamped here: %+v, %v", d, err)
	}
	if out, err := run("read", string(d.Args)); err == nil || !strings.Contains(err.Error()+out, "ask again") {
		t.Errorf("read with this process's stamp = %q, %v; want it refused", out, err)
	}

	// The executor's own stamp, from its facts claim, runs.
	f, _, err := agenttool.FactsOf(ctx, byName["bash"], json.RawMessage(`{"command":"cat notes.txt"}`))
	if err != nil || f.Rewrite == nil {
		t.Fatalf("facts = %+v, %v", f, err)
	}
	if out, err := run("bash", string(f.Rewrite)); err != nil || !strings.Contains(out, "notes") {
		t.Errorf("bash with the executor's stamp = %q, %v", out, err)
	}

	r.Close()
	if err := cmd.Wait(); err != nil {
		t.Errorf("execute exited: %v\nstderr: %s", err, stderr.String())
	}
	closed = true
	sc := bufio.NewScanner(strings.NewReader(seen.String()))
	sc.Buffer(nil, 1<<20)
	lines := 0
	for sc.Scan() {
		var msg struct {
			JSONRPC string `json:"jsonrpc"`
		}
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil || msg.JSONRPC != "2.0" {
			t.Errorf("standard output carried %q", sc.Text())
		}
		lines++
	}
	if lines == 0 {
		t.Error("standard output carried nothing")
	}
	if !strings.Contains(stderr.String(), "stray output") {
		t.Errorf("the stray print is not on standard error: %q", stderr.String())
	}
}

// execute takes its own flags and refuses what it cannot serve.
func TestExecuteRefusesBadFlags(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"execute", "--kind", "vm"}, `execute: --kind "vm": want one of`},
		// A container's ref is its image's digest (agentworkspace RFC
		// 0001 §12): a name, or none, is refused (#203).
		{[]string{"execute", "--kind", "container", "--ref", "mybox"}, `--kind container needs --ref`},
		{[]string{"execute", "--kind", "container"}, "not none: pass the container's ID as --instance"},
		{[]string{"execute", "--kind", "container", "--ref", "sha256:abc"}, `not "sha256:abc"`},
		{[]string{"execute", "--max-read-bytes", "-1"}, "execute: --max-read-bytes: want a positive number"},
		{[]string{"execute", "--pass-env", "A=B"}, `execute: --pass-env: "A=B" is not a variable name`},
		{[]string{"execute", "extra"}, `execute: unexpected argument "extra"`},
		{[]string{"execute", "--root", filepath.Join(t.TempDir(), "missing")}, "workspace:"},
		{[]string{"execute", "--nonsense"}, "unknown flag: --nonsense"},
		{[]string{"execute", "-root", "/w"}, "-root: flags take two dashes now: --root"},
		// Only the box host passed it, and it is gone with it.
		{[]string{"execute", "--place-json", "{}"}, "unknown flag: --place-json"},
	} {
		if err := run(context.Background(), tc.args, program{name: "dax"}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: err = %v, want %q", tc.args, err, tc.want)
		}
	}
}

// `dax execute --listen` serves over HTTP at the address it says on
// standard error, to more than one session; a signal ends it and the
// processes it started.
func TestExecuteServesOverHTTP(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("notes\n"), 0o644)
	argv := testExecutorArgv(dir, "--listen", "127.0.0.1:0")
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
	}()
	lines := bufio.NewReader(stderr)
	line, err := lines.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	_, url, ok := strings.Cut(strings.TrimSpace(line), " at ")
	if !ok || !strings.HasPrefix(url, "http://127.0.0.1:") {
		t.Fatalf("where it serves: %q", line)
	}
	go io.Copy(io.Discard, lines)
	dial := func() *connect.Remote {
		t.Helper()
		r, err := connect.Connect(ctx, connect.HTTPTransport(url), connect.ConnectOptions{Name: "dax", Version: "test"})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	a, b := dial(), dial()
	defer a.Close()
	defer b.Close()
	if d := a.Descriptor(); d.Kind != workspace.KindContainer || d.Ref != testImage {
		t.Errorf("descriptor %+v", d)
	}
	res, err := b.Call(ctx, connect.Call{Tool: "read", Call: agenttool.Call{ID: "r", Args: json.RawMessage(`{"path":"notes.txt"}`)}})
	if err != nil || !strings.Contains(res.Output.String(), "notes") {
		t.Errorf("read through the second session: %q, %v", res.Output.String(), err)
	}
	p, err := a.Start(ctx, workspace.Command{Args: []string{"sh", "-c", "echo $$; exec sleep 1000"}})
	if err != nil {
		t.Fatal(err)
	}
	out := bufio.NewReader(p.Stdout())
	pidLine, err := out.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	pid := strings.TrimSpace(pidLine)
	go io.Copy(io.Discard, out)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case err := <-exited:
		if err != nil {
			t.Errorf("execute exited: %v", err)
		}
	case <-time.After(patience):
		t.Fatal("execute did not exit at the signal")
	}
	if exec.Command("kill", "-0", pid).Run() == nil {
		exec.Command("kill", pid).Run()
		t.Errorf("process %s outlived the executor", pid)
	}
}

// --listen takes a loopback address, or any with --insecure-no-auth.
func TestExecuteListensOnLoopbackUnlessTold(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		addr     string
		insecure bool
		want     string // "" listens
	}{
		{"127.0.0.1:0", false, ""},
		{"[::1]:0", false, ""},
		{"localhost:0", false, ""},
		{":0", false, "listens on loopback only"},
		{"0.0.0.0:0", false, "listens on loopback only"},
		{"box.example:7777", false, "ssh -L 7777:127.0.0.1:7777"},
		{":0", true, ""},
		{"0.0.0.0:0", true, ""},
		{"7777", false, "missing port"},
	} {
		ln, err := executeListen(tc.addr, tc.insecure)
		if ln != nil {
			ln.Close()
		}
		switch {
		case tc.want == "" && err != nil && strings.Contains(err.Error(), "address not available"):
			// No IPv6 loopback here.
		case tc.want == "" && err != nil:
			t.Errorf("%s (insecure %v): %v", tc.addr, tc.insecure, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s (insecure %v): err = %v, want %q", tc.addr, tc.insecure, err, tc.want)
		}
	}
	if err := run(context.Background(), []string{"execute", "--insecure-no-auth"}, program{name: "dax"}); err == nil || !strings.Contains(err.Error(), "--insecure-no-auth goes with --listen") {
		t.Errorf("--insecure-no-auth alone: %v", err)
	}
}

// A signal to `dax execute` ends the processes it started for the
// session, a read waiting on one included, and then the executor: the
// session's close does not wait on the read.
// Serial: the read has 50 ms to be waiting when the signal comes.
func TestExecuteEndsItsProcessesAtASignal(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	dir := t.TempDir()
	argv := testExecutorArgv(dir)
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr lockedBuffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	r, err := connect.Connect(ctx, &sdk.IOTransport{Reader: stdout, Writer: stdin}, connect.ConnectOptions{Name: "dax", Version: "test"})
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		t.Fatalf("connect: %v\nstderr: %s", err, stderr.String())
	}
	defer r.Close()
	p, err := r.Start(ctx, workspace.Command{Args: []string{"sh", "-c", "echo $$; exec sleep 1000"}})
	if err != nil {
		t.Fatal(err)
	}
	out := bufio.NewReader(p.Stdout())
	line, err := out.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	pid := strings.TrimSpace(line)
	go io.Copy(io.Discard, out) // a read waiting for output
	time.Sleep(50 * time.Millisecond)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case err := <-exited:
		if err != nil {
			t.Errorf("execute exited: %v\nstderr: %s", err, stderr.String())
		}
	case <-time.After(patience):
		cmd.Process.Kill()
		t.Fatalf("execute did not exit at the signal\nstderr: %s", stderr.String())
	}
	if exec.Command("kill", "-0", pid).Run() == nil {
		t.Errorf("process %s outlived the executor", pid)
	}
}
