package agent

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/remote"
	"github.com/ChristopherDavenport/openresponses/echo"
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
