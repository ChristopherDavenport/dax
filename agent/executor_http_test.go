package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/tool"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/offer"
)

// URLWorkspace reaches `dax execute --listen` over HTTP, and it is checked
// as one a command starts is; nothing listening there is an error that says
// so.
func TestURLWorkspace(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	b := newRemoteBox(t)
	os.WriteFile(filepath.Join(b.dir, "notes.txt"), []byte("notes\n"), 0o644)
	done := make(chan struct{})
	ts := httptest.NewServer(offer.Handler(b.srv, done))
	t.Cleanup(func() {
		close(done)
		ts.CloseClientConnections()
		ts.Close()
	})
	ex, err := OpenWorkspace(ctx, URLWorkspace(ts.URL), testClient)
	if err != nil {
		t.Fatal(err)
	}
	defer ex.Close()
	if name, version := ex.Server(); name != "dax" || version != "box" {
		t.Errorf("server %s %s", name, version)
	}
	if root := ex.Workspace().Root(); root != "/work" {
		t.Errorf("root %q", root)
	}
	if got, err := fs.ReadFile(ex.Workspace().FS(), "notes.txt"); err != nil || string(got) != "notes\n" {
		t.Errorf("a file through it: %q, %v", got, err)
	}

	gone := httptest.NewServer(nil)
	url := gone.URL
	gone.Close()
	if _, err := OpenWorkspace(ctx, URLWorkspace(url), testClient); err == nil || !strings.Contains(err.Error(), "executor") {
		t.Errorf("nothing listening: %v", err)
	}
}

// Over HTTP no call makes a task, so the background tool itself lists, reads
// and stops what it started.
func TestAProcessOverHTTPIsReachedByTheToolThatStartedIt(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	b := newRemoteBox(t)
	done := make(chan struct{})
	ts := httptest.NewServer(offer.Handler(b.srv, done))
	t.Cleanup(func() {
		close(done)
		ts.CloseClientConnections()
		ts.Close()
	})
	ex, err := OpenWorkspace(ctx, URLWorkspace(ts.URL), testClient)
	if err != nil {
		t.Fatal(err)
	}
	defer ex.Close()
	for _, step := range []struct{ args, want string }{
		{`{"action":"start","command":"echo serving; exec sleep 60"}`, "[1]"},
		{`{"action":"list"}`, "echo serving"},
		{`{"action":"wait","id":1,"timeout_seconds":1}`, "[still running after 1s]"},
		{`{"action":"stop","id":1}`, "[1] exited"},
	} {
		res, err := ex.r.Call(ctx, connect.Call{Tool: "background", Call: agenttool.Call{Args: json.RawMessage(step.args)}})
		if out := tool.Text(res); err != nil || !strings.Contains(out, step.want) {
			t.Fatalf("%s = %q, %v; want it to say %q", step.args, out, err, step.want)
		}
	}
}

// Client.MaxReadBytes is the session's read limit as the
// executor's tools take it, capped at the executor's own; a cap below
// it is a warning naming the flag that would lift it.
func TestTheExecutorsToolsReadTheSessionsLimit(t *testing.T) {
	for _, tc := range []struct {
		name  string
		asked int64
		cut   int64  // where read stops in big.txt
		warns string // "" for none
	}{
		{"below the default", 4096, 4096, ""},
		{"the default", 0, tool.DefaultMaxRead, ""},
		{"above the box's ceiling", 3 << 20, tool.DefaultMaxRead, "(for dax execute, its read ceiling is --max-read-bytes)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got syncBuffer
			defer CaptureWarnings(&got)()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			b := newRemoteBox(t)
			const size = 3 << 20 // a multiple of the line's 64 bytes
			os.WriteFile(filepath.Join(b.dir, "big.txt"), []byte(strings.Repeat(strings.Repeat("x", 63)+"\n", size/64)), 0o644)
			done := make(chan struct{})
			ts := httptest.NewServer(offer.Handler(b.srv, done))
			t.Cleanup(func() {
				close(done)
				ts.CloseClientConnections()
				ts.Close()
			})
			ex, err := OpenWorkspace(ctx, URLWorkspace(ts.URL), Client{Name: "dax", Version: "test", MaxReadBytes: tc.asked})
			if err != nil {
				t.Fatal(err)
			}
			defer ex.Close()
			res, err := ex.r.Call(ctx, connect.Call{Tool: "read", Call: agenttool.Call{Args: json.RawMessage(`{"path":"big.txt"}`)}})
			if err != nil {
				t.Fatal(err)
			}
			if out, want := tool.Text(res), fmt.Sprintf("stopped after the first %d of %d bytes", tc.cut, size); !strings.Contains(out, want) {
				t.Errorf("read: %q, want %q", out[max(0, len(out)-200):], want)
			}
			switch w := got.String(); {
			case tc.warns == "" && w != "":
				t.Errorf("warned %q", w)
			case tc.warns != "" && (!strings.HasPrefix(w, "dax: the session's read limit is 3145728, but the executor (dax box) caps it at") || !strings.Contains(w, tc.warns)):
				t.Errorf("warned %q, want it to say %q", w, tc.warns)
			}
		})
	}
}
