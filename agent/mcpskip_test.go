package agent

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/remote"
	"github.com/ChristopherDavenport/openresponses/echo"

	"github.com/ChristopherDavenport/dax/extension"
)

// A server that cannot start is skipped with a note, one line, and the
// session goes on with the others, wherever the server was to run.
func TestAServerThatCannotStartIsSkipped(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	missing := filepath.Join(t.TempDir(), "no-such-server")
	for _, tc := range []struct {
		name string
		bad  string // the bad server's command
		set  func(t *testing.T, o *Options)
	}{
		{"a command that does not exist", missing, func(*testing.T, *Options) {}},
		{"on this machine", missing, func(_ *testing.T, o *Options) {
			for i := range o.MCP {
				o.MCP[i].Host = true
			}
		}},
		{"in a workspace that starts processes", missing, func(t *testing.T, o *Options) {
			local, err := workspace.NewLocal(o.Dir, []string{"DAX_TEST_MCP_SERVER=1"})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { local.Close() })
			o.Workspace = &starter{Local: local}
		}},
		{"a server that starts and ends before it initializes", "true", func(*testing.T, *Options) {}},
		{"a trusted project's", missing, func(_ *testing.T, o *Options) {
			o.TrustMCP = true
			for i := range o.MCP {
				o.MCP[i].Project = true
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got syncBuffer
			defer CaptureWarnings(&got)()
			o := options(t, &echo.Adapter{})
			o.MCP = []MCPServer{{Name: "bad", Command: tc.bad}, {Name: "good", Command: os.Args[0]}}
			tc.set(t, &o)
			s, err := New(t.Context(), o)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			defer s.Close()
			names := toolNames(s)
			if !slices.Contains(names, "mcp__good__leak") {
				t.Errorf("the good server's tools are missing: %v", names)
			}
			for _, n := range names {
				if strings.HasPrefix(n, "mcp__bad__") {
					t.Errorf("the skipped server offers %s", n)
				}
			}
			var listed []string
			for _, m := range s.Info().MCP {
				listed = append(listed, m.Name)
			}
			if !slices.Equal(listed, []string{"good"}) {
				t.Errorf("Info.MCP lists %v", listed)
			}
			if n := strings.Count(got.String(), "mcp bad: did not start: "); n != 1 {
				t.Errorf("the note was written %d times: %q", n, got.String())
			}
			if !strings.Contains(got.String(), "; the session goes on without it\n") {
				t.Errorf("note: %q", got.String())
			}
		})
	}
}

// What is refused before anything starts still ends the session.
func TestARefusedServerStillEndsTheSession(t *testing.T) {
	o := options(t, &echo.Adapter{})
	o.MCP = []MCPServer{{Name: "p", Command: "x", SecretEnv: []string{"S"}}}
	if s, err := New(t.Context(), o); err == nil {
		s.Close()
		t.Fatal("a secret_env server in the workspace started")
	}
	o = options(t, &echo.Adapter{})
	o.MCP = []MCPServer{{Name: "a", Command: "x"}, {Name: "a", Command: "y"}}
	if s, err := New(t.Context(), o); err == nil {
		s.Close()
		t.Fatal("two servers named alike started")
	}
}

// An offered server that cannot start, without tool_search, is skipped
// too.
func TestAnOfferedServerThatCannotStartIsSkipped(t *testing.T) {
	var got syncBuffer
	defer CaptureWarnings(&got)()
	file := filepath.Join(t.TempDir(), "servers.json")
	write(t, file, `{"mcp_servers": {"p": {"command": "`+filepath.Join(t.TempDir(), "no-such-server")+`", "description": "broken"}}}`)
	o := options(t, &scripted{})
	o.TrustMCP = true
	o.Workspace = serveWS(t, offeringOf(t, t.TempDir(), file), remote.ScopeServers)
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()
	if len(s.Info().MCP) != 0 {
		t.Errorf("Info.MCP = %+v", s.Info().MCP)
	}
	if n := strings.Count(got.String(), "mcp p: did not start: "); n != 1 {
		t.Errorf("note written %d times: %q", n, got.String())
	}
}

// ownMCP is an extension that adds an MCP server of its own to the kit.
func ownMCP(command string) extension.Extension {
	return extension.Extension{Name: "own-mcp", Kit: func(extension.Env) ([]agentkit.Option, error) {
		return []agentkit.Option{agentkit.WithMCP(command)}, nil
	}}
}

// The kit numbers its servers in option order, so an extension's own MCP
// server must not shift which configured server is blamed.
func TestAnExtensionsMCPServerDoesNotShiftTheSkippedLane(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	missing := filepath.Join(t.TempDir(), "no-such-server")
	t.Run("a configured server fails", func(t *testing.T) {
		var got syncBuffer
		defer CaptureWarnings(&got)()
		o := options(t, &echo.Adapter{})
		o.Extensions = append(o.Extensions, ownMCP(os.Args[0]))
		o.MCP = []MCPServer{{Name: "good", Command: os.Args[0]}, {Name: "bad", Command: missing}}
		s, err := New(t.Context(), o)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		defer s.Close()
		if !slices.Contains(toolNames(s), "mcp__good__leak") || !slices.Contains(toolNames(s), "leak") {
			t.Errorf("tools: %v", toolNames(s))
		}
		if strings.Count(got.String(), "mcp bad: did not start: ") != 1 || strings.Contains(got.String(), "mcp good: did not start") {
			t.Errorf("notes: %q", got.String())
		}
	})
	t.Run("the extension's own server fails", func(t *testing.T) {
		var got syncBuffer
		defer CaptureWarnings(&got)()
		o := options(t, &echo.Adapter{})
		o.Extensions = append(o.Extensions, ownMCP(missing))
		o.MCP = []MCPServer{{Name: "good", Command: os.Args[0]}, {Name: "good2", Command: os.Args[0]}}
		if s, err := New(t.Context(), o); err == nil {
			s.Close()
			t.Fatal("an extension's own failing server did not end the session")
		}
		if strings.Contains(got.String(), "did not start") {
			t.Errorf("a lane was skipped: %q", got.String())
		}
	})
}

// fakeOffers is a workspace's server list, as it stands at each start.
type fakeOffers struct {
	list []workspace.Server
	err  error
}

func (f *fakeOffers) Servers(context.Context) ([]workspace.Server, error) { return f.list, f.err }
func (f *fakeOffers) StartServer(context.Context, string, io.Writer) (workspace.Process, error) {
	return nil, workspace.ErrNoServer
}

// A changed declaration is a trust refusal and ends the session; a
// listing that fails is a start failure and is skipped.
func TestAnOfferedServersDeclarationAndListing(t *testing.T) {
	for _, tc := range []struct {
		name  string
		offer *fakeOffers
		fatal bool
	}{
		{"offered no longer", &fakeOffers{}, true},
		{"declaration changed", &fakeOffers{list: []workspace.Server{{Name: "p", Description: "other"}}}, true},
		{"listing fails", &fakeOffers{err: errors.New("the workspace is gone")}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got syncBuffer
			defer CaptureWarnings(&got)()
			o := options(t, &scripted{})
			o.MCP = []MCPServer{{Name: "p", declared: "p", Description: "d", offeredBy: tc.offer, offeredAs: PlacedOffered, offeredAt: "there"}}
			s, err := New(t.Context(), o)
			if tc.fatal {
				if err == nil {
					s.Close()
					t.Fatal("a changed declaration did not end the session")
				}
				return
			}
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			defer s.Close()
			if n := strings.Count(got.String(), "mcp p: did not start: listing the workspace's servers"); n != 1 {
				t.Errorf("note: %q", got.String())
			}
		})
	}
}

// Skips with a retry: each good server's tools are there once, a good
// server the retry closed leaves no process behind, and the numbers stay
// right after an earlier skip.
func TestSkippedServersLeaveTheOthersWhole(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	missing := filepath.Join(t.TempDir(), "no-such-server")
	for _, tc := range []struct {
		name  string
		order []string // "good", "bad"
	}{
		{"good then bad", []string{"good", "bad"}},
		{"good, bad, good", []string{"good", "bad", "good"}},
		{"bad, good, bad", []string{"bad", "good", "bad"}},
		{"bad, bad, good, bad", []string{"bad", "bad", "good", "bad"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got syncBuffer
			defer CaptureWarnings(&got)()
			o := options(t, &echo.Adapter{})
			local, err := workspace.NewLocal(o.Dir, []string{"DAX_TEST_MCP_SERVER=1"})
			if err != nil {
				t.Fatal(err)
			}
			defer local.Close()
			ws := &starter{Local: local}
			o.Workspace = ws
			var goods, bads []string
			for i, kind := range tc.order {
				name := kind + strconv.Itoa(i)
				cmd := os.Args[0]
				if kind == "bad" {
					cmd = missing
					bads = append(bads, name)
				} else {
					goods = append(goods, name)
				}
				o.MCP = append(o.MCP, MCPServer{Name: name, Command: cmd})
			}
			s, err := New(t.Context(), o)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			closed := false
			defer func() {
				if !closed {
					s.Close()
				}
			}()
			names := toolNames(s)
			for _, g := range goods {
				if n := strings.Count(strings.Join(names, " ")+" ", "mcp__"+g+"__leak "); n != 1 {
					t.Errorf("%s's leak tool is offered %d times: %v", g, n, names)
				}
			}
			for _, b := range bads {
				if n := strings.Count(got.String(), "mcp "+b+": did not start: "); n != 1 {
					t.Errorf("%s named %d times: %q", b, n, got.String())
				}
			}
			if strings.Contains(got.String(), "session ended") {
				t.Errorf("a server closed by the retry was reported as ended: %q", got.String())
			}
			// Every process the failed tries started is gone but the
			// ones the session holds: one for each good server.
			ws.mu.Lock()
			procs := slices.Clone(ws.procs)
			ws.mu.Unlock()
			if len(procs) != len(goods) {
				t.Fatalf("%d processes started for %d good servers: each is started exactly once", len(procs), len(goods))
			}
			gone := 0
			for _, p := range procs {
				done := make(chan struct{})
				go func() { p.Wait(); close(done) }()
				select {
				case <-done:
					gone++
				case <-time.After(300 * time.Millisecond):
				}
			}
			if live := len(procs) - gone; live != len(goods) {
				t.Errorf("%d processes alive after New, want %d (one a good server)", live, len(goods))
			}
			closed = true
			s.Close()
		})
	}
}

// A server that starts and does not speak MCP fails its initialize, and
// its process is ended, not kept for the session.
func TestAServerThatFailsInitializeIsEnded(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	var got syncBuffer
	defer CaptureWarnings(&got)()
	o := options(t, &echo.Adapter{})
	o.MCP = []MCPServer{{Name: "mute", Host: true, Command: "sh -c 'echo $$ > " + pidFile + "; echo not-json; exec sleep 300'"}}
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()
	if !strings.Contains(got.String(), "mcp mute: did not start: ") {
		t.Fatalf("note: %q", got.String())
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("the server never ran: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("process %d is alive after its server was skipped", pid)
		}
	}
}

// A URL that fails to connect says so without its query, its path or its
// user info.
func TestASkippedURLServersNoteHoldsNoToken(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close() // nothing listens there now
	for _, tc := range []struct {
		name, path string
		secrets    []string
	}{
		{"query", "/mcp/path?token=SECRET", []string{"SECRET", "token="}},
		{"path", "/t/SECRET/mcp", []string{"SECRET"}},
	} {
		t.Run(tc.name, func(t *testing.T) { urlNote(t, "http://"+addr+tc.path, tc.secrets) })
	}
	t.Run("user info", func(t *testing.T) { urlNote(t, "http://user:pass@"+addr+"/mcp", []string{"pass", "user:"}) })
}

func urlNote(t *testing.T, url string, secrets []string) {
	var got syncBuffer
	defer CaptureWarnings(&got)()
	o := options(t, &echo.Adapter{})
	o.MCP = []MCPServer{{Name: "web", URL: url}}
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()
	out := got.String()
	if !strings.Contains(out, "mcp web: did not start: ") {
		t.Fatalf("note: %q", out)
	}
	for _, sec := range secrets {
		if strings.Contains(out, sec) {
			t.Errorf("the note holds %q: %q", sec, out)
		}
	}
}
