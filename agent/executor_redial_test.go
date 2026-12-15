package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/tool"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/offer"
)

// DialExecutor's command is started again when the process it started
// dies: a read of the workspace's files after the kill goes on over a
// new process of the same executor, a call runs there, and the
// reconnection is one of dax's warnings.
func TestAKilledExecutorIsStartedAgain(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	root := t.TempDir()
	must(t, os.WriteFile(filepath.Join(root, "notes.txt"), []byte("notes\n"), 0o644))
	t.Setenv(executorRoot, root)
	var held syncBuffer
	defer CaptureWarnings(&held)()
	ex, err := DialExecutor(ctx, []string{os.Args[0]}, ExecutorOptions{Name: "dax", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer ex.Close()
	// pid is the executor's process, the parent of bash's.
	pid := func() int {
		t.Helper()
		res, err := ex.r.Call(ctx, connect.Call{Tool: "bash", Call: agenttool.Call{ID: "b", Args: json.RawMessage(`{"command":"echo $PPID"}`)}})
		if err != nil {
			t.Fatal(err)
		}
		line, _, _ := strings.Cut(res.Output.String(), "\n")
		n, err := strconv.Atoi(strings.TrimSpace(line))
		if err != nil {
			t.Fatalf("bash said %q", res.Output.String())
		}
		return n
	}
	first := pid()
	must(t, syscall.Kill(first, syscall.SIGKILL))
	if b, err := fs.ReadFile(ex.Workspace().FS(), "notes.txt"); err != nil || string(b) != "notes\n" {
		t.Fatalf("a read after the kill: %q, %v", b, err)
	}
	if second := pid(); second == first {
		t.Errorf("the call ran in the killed process %d", first)
	}
	if got := held.String(); !strings.Contains(got, "dax: executor connection lost; reconnected to dax child") {
		t.Errorf("warned %q", got)
	}
}

// redialBox serves a box in memory over dir, with ceiling as its read
// ceiling (zero is the default). It returns the server's
// session, which a test closes to lose the connection, and the client's
// end of a new connection to it.
func redialBox(t *testing.T, dir string, ceiling int64) (*mcp.ServerSession, mcp.Transport) {
	t.Helper()
	ws, err := workspace.NewLocal(dir, tool.DefaultEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	srv, err := serveOver(offer.ServeOptions{Name: "dax", Version: "box", MaxReadBytes: ceiling,
		Descriptor: workspace.Descriptor{Kind: workspace.KindContainer, Ref: "box", Root: ws.Root()}},
		codingWith(), ws, ws)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	st, ct := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(context.Background(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	return ss, ct
}

// A connection lost and redialed to an executor whose read ceiling
// differs is warned with the restart advice in place of the library's
// "start the session again", once, and the request that found it lost
// fails as the reconnect did.
func TestAChangedExecutorOnRedialIsWarnedWithTheRestartAdvice(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var held syncBuffer
	defer CaptureWarnings(&held)()
	// The first box's ceiling is the default, which the session's 4096
	// is under; the second caps it at 2048, so its tools differ.
	dir := t.TempDir()
	first, firstClient := redialBox(t, dir, 0)
	_, secondClient := redialBox(t, dir, 2048)
	var dials atomic.Int32
	dial := func(context.Context) (mcp.Transport, error) {
		switch dials.Add(1) {
		case 1:
			return firstClient, nil
		case 2:
			return secondClient, nil
		}
		return nil, errors.New("no box")
	}
	ex, err := connectExecutor(ctx, dial, connect.ConnectOptions{Name: "dax", Version: "test", MaxReadBytes: 4096})
	if err != nil {
		t.Fatal(err)
	}
	defer ex.Close()
	// Losing the first box's session is the connection lost; the read
	// that follows redials the second box, which the session refuses.
	must(t, first.Close())
	_, err = fs.ReadFile(ex.Workspace().FS(), "notes.txt")
	if !errors.Is(err, connect.ErrChanged) {
		t.Errorf("a read after the redial: %v, want the executor changed", err)
	}
	got := held.String()
	const advice = "restart dax and resume it (--resume)"
	if n := strings.Count(got, advice); n != 1 {
		t.Errorf("the advice appears %d times, want once: %q", n, got)
	}
	if strings.Contains(got, "start the session again") {
		t.Errorf("the library's advice is still there: %q", got)
	}
	if !strings.Contains(got, "the executor changed: its tools read up to 2048 bytes of a file, not 4096") {
		t.Errorf("warned %q, want the read ceiling change", got)
	}
}
