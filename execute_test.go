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

// executeRoot is set in the environment of the test binary run as
// `dax execute`.
const executeRoot = "DAX_TEST_EXECUTE_ROOT"

// executeListen, set with executeRoot, has the test binary serve over
// HTTP at that address.
const executeListenEnv = "DAX_TEST_EXECUTE_LISTEN"

// TestMain lets the test binary be `dax execute` over the directory in
// DAX_TEST_EXECUTE_ROOT, with an extension whose tool prints to
// standard output as a careless tool might; or, with
// DAX_TEST_MCP_SERVER=1, a stdio MCP server (serveTestMCP).
// testImage and testInstance are the image digest and the container
// ID the test's executor says it serves, as a box host's does; its
// project is "box".
const (
	testImage    = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	testInstance = "c0ffee000001"
)

func TestMain(m *testing.M) {
	if os.Getenv(testMCPServerEnv) == "1" {
		os.Exit(serveTestMCP())
	}
	if dir := os.Getenv(executeRoot); dir != "" {
		args := []string{"execute", "--root", dir, "--kind", "container", "--ref", testImage, "--instance", testInstance, "--project", "box"}
		if addr := os.Getenv(executeListenEnv); addr != "" {
			args = append(args, "--listen", addr)
		}
		os.Exit(Main(context.Background(), args, WithExtension(stray)))
	}
	if os.Getenv(workspaceMCPEnv) == "1" {
		os.Exit(Main(context.Background(), os.Args[1:], WithExtension(stray)))
	}
	// What a fake ssh runs of this binary's copy (ssh_test.go).
	if len(os.Args) > 1 && os.Args[1] == workspaceMCPWord {
		os.Exit(Main(context.Background(), os.Args[1:]))
	}
	// The tests may run in a herdr pane: no front of theirs reports to it.
	herdrGetenv = func(string) string { return "" }
	os.Exit(m.Run())
}

// stray is an extension whose tool prints to os.Stdout.
var stray = extension.Extension{Name: "stray", Tools: func(extension.ToolEnv) []agenttool.Tool {
	return []agenttool.Tool{agenttool.NewFunc("shout", "Print to standard output.", nil, func(context.Context, agenttool.Call) (agenttool.Result, error) {
		fmt.Println("stray output")
		return agenttool.Text("shouted"), nil
	})}
}}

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
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("notes\n"), 0o644)

	cmd := exec.CommandContext(ctx, os.Args[0])
	cmd.Env = append(os.Environ(), executeRoot+"="+dir)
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
		{[]string{"execute", "--place-json", "{"}, "execute: --place-json:"},
		{[]string{"execute", "--place-json", `{"notes":[{"source":"declared","text":"x"}]}`}, `source "declared" is not made`},
		{[]string{"execute", "--place-json", `{"network":{"source":"made","mode":"allow"}}`}, "network: mode allow names no hosts"},
	} {
		if err := run(context.Background(), tc.args, program{name: "dax"}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: err = %v, want %q", tc.args, err, tc.want)
		}
	}
}

// executePlace is --place-json's made part: empty is none, a made
// statement is taken, and one that is not JSON, is not valid, or names an
// observed or declared member is refused.
func TestExecutePlace(t *testing.T) {
	for _, tc := range []struct {
		name string
		data string
		want bool // a statement comes back
		err  string
	}{
		{name: "none", data: ""},
		{name: "a made statement", data: `{"isolation":{"source":"made","runtime":"runsc","user":"1000:1000"}}`, want: true},
		{name: "not JSON", data: "{", err: "execute: --place-json:"},
		{name: "not valid", data: `{"network":{"source":"made","mode":"allow"}}`, err: "network: mode allow names no hosts"},
		{name: "a declared note", data: `{"notes":[{"source":"declared","text":"x"}]}`, err: `source "declared" is not made`},
		{name: "an observed toolchain", data: `{"toolchains":[{"source":"observed","name":"go","version":"1.26"}]}`, err: "toolchains"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := executePlace(tc.data)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("executePlace error = %v, want one naming %q", err, tc.err)
				}
				return
			}
			if err != nil || (got != nil) != tc.want {
				t.Fatalf("executePlace = %+v, %v; want a statement %v", got, err, tc.want)
			}
		})
	}
}

// --place-json and --observe are execute's flags, and a refused place
// statement exits 2, as a refused start does, not 1.
func TestExecuteTakesThePlaceFlags(t *testing.T) {
	cmd := newExecuteCmd(program{name: "dax"})
	if err := cmd.ParseFlags([]string{"--place-json", `{"notes":[{"source":"made","text":"x"}]}`, "--observe"}); err != nil {
		t.Fatal(err)
	}
	if v, _ := cmd.Flags().GetBool("observe"); !v {
		t.Error("--observe is not set")
	}
	if v, _ := cmd.Flags().GetString("place-json"); v != `{"notes":[{"source":"made","text":"x"}]}` {
		t.Errorf("--place-json = %q", v)
	}
	if got := Main(context.Background(), []string{"execute", "--place-json", "{"}); got != 2 {
		t.Errorf("Main with a refused --place-json = %d, want 2", got)
	}
}

// `dax execute --listen` serves over HTTP at the address it says on
// standard error, to more than one session; a signal ends it and the
// processes it started.
func TestExecuteServesOverHTTP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("notes\n"), 0o644)
	cmd := exec.CommandContext(ctx, os.Args[0])
	cmd.Env = append(os.Environ(), executeRoot+"="+dir, executeListenEnv+"=127.0.0.1:0")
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
	case <-time.After(20 * time.Second):
		t.Fatal("execute did not exit at the signal")
	}
	if exec.Command("kill", "-0", pid).Run() == nil {
		exec.Command("kill", pid).Run()
		t.Errorf("process %s outlived the executor", pid)
	}
}

// --listen takes a loopback address, or any with --insecure-no-auth.
func TestExecuteListensOnLoopbackUnlessTold(t *testing.T) {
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
func TestExecuteEndsItsProcessesAtASignal(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	dir := t.TempDir()
	cmd := exec.CommandContext(ctx, os.Args[0])
	cmd.Env = append(os.Environ(), executeRoot+"="+dir)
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
	case <-time.After(20 * time.Second):
		cmd.Process.Kill()
		t.Fatalf("execute did not exit at the signal\nstderr: %s", stderr.String())
	}
	if exec.Command("kill", "-0", pid).Run() == nil {
		t.Errorf("process %s outlived the executor", pid)
	}
}
