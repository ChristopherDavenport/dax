package agent

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	mcpclient "github.com/ChristopherDavenport/agenttool/mcpclient"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// Two declarations are one server only when what identifies them agrees:
// for the user's own, the name and the URL, not the command; for every
// other declarer, the command, the URL and the placement too.
func TestADeclaredServersIdentity(t *testing.T) {
	t.Parallel()
	user := MCPServer{Name: "p", Command: "srv 1.0", URL: ""}
	project := MCPServer{Name: "p", Command: "srv 1.0", Project: true}
	id := func(m MCPServer) grantServer { return declaredServer(m) }
	with := func(m MCPServer, f func(*MCPServer)) MCPServer { f(&m); return m }
	for _, c := range []struct {
		name string
		a, b MCPServer
		same bool
	}{
		{"the user's, a new version", user, with(user, func(m *MCPServer) { m.Command = "srv 2.0" }), true},
		{"the user's, another placement", user, with(user, func(m *MCPServer) { m.Host = true }), true},
		{"the user's, a URL now", user, with(user, func(m *MCPServer) { m.Command, m.URL = "", "https://a.test/mcp" }), false},
		{"the user's, another URL", MCPServer{Name: "p", URL: "https://a.test/mcp"}, MCPServer{Name: "p", URL: "https://b.test/mcp"}, false},
		{"the user's, one URL spelled twice", MCPServer{Name: "p", URL: "https://a.test/"}, MCPServer{Name: "p", URL: "HTTPS://A.test"}, true},
		{"the user's, another name", user, with(user, func(m *MCPServer) { m.Name = "q" }), false},
		{"the project's, unchanged", project, project, true},
		{"the project's, another command", project, with(project, func(m *MCPServer) { m.Command = "srv 2.0" }), false},
		{"the project's, another placement", project, with(project, func(m *MCPServer) { m.Host = true }), false},
		{"the project's, another URL", project, with(project, func(m *MCPServer) { m.URL = "https://a.test" }), false},
		{"the project's and the user's", project, user, false},
		{"--mcp and the user's", with(user, func(m *MCPServer) { m.Flag = true }), user, false},
		{"--mcp and /mcp add", with(user, func(m *MCPServer) { m.Flag = true }), with(user, func(m *MCPServer) { m.origin = originAdd }), false},
		{"/mcp add and an editor's", with(user, func(m *MCPServer) { m.origin = originAdd }), with(user, func(m *MCPServer) { m.origin = originEditor }), false},
		{"/mcp add, another command", with(user, func(m *MCPServer) { m.origin = originAdd }), with(user, func(m *MCPServer) { m.origin, m.Command = originAdd, "other" }), false},
	} {
		if got := id(c.a) == id(c.b); got != c.same {
			t.Errorf("%s: same %v, want %v (%+v, %+v)", c.name, got, c.same, id(c.a), id(c.b))
		}
	}
}

// An offered server is known by its workspace, the address it was reached
// at and its declared name; a box's unit by its name; and one offered over
// a program's own transport, with no address, by nothing.
func TestAnOfferedServersIdentity(t *testing.T) {
	t.Parallel()
	at := func(from, address string) workspaceServers { return workspaceServers{from: from, address: address} }
	id := func(o Options, l workspaceServers, name string) *grantServer { return offeredIdentity(o, l, name) }
	var o Options
	base := id(o, at("s", "a1"), "p")
	if base == nil || *base != (grantServer{Origin: originOffered, Name: "p", From: "s", Address: "a1"}) {
		t.Fatalf("an offered server: %+v", base)
	}
	for _, other := range []*grantServer{id(o, at("", "a1"), "p"), id(o, at("t", "a1"), "p"), id(o, at("s", "a2"), "p"), id(o, at("s", "a1"), "q")} {
		if other == nil || *other == *base {
			t.Errorf("%+v is taken for %+v", other, base)
		}
	}
	if got := id(o, at("", ""), "p"); got != nil {
		t.Errorf("a server with no address was identified: %+v", got)
	}
	box := Options{Executor: &Executor{made: true}}
	if got := id(box, at("", ""), "u"); got == nil || *got != (grantServer{Origin: originBox, Name: "u"}) {
		t.Errorf("a box's unit: %+v", got)
	}
	// A servers workspace beside a box is not the box.
	if got := id(box, at("s", "a1"), "p"); got == nil || got.Origin != originOffered {
		t.Errorf("a servers workspace's beside a box: %+v", got)
	}
}

func TestNamesMCPTool(t *testing.T) {
	t.Parallel()
	for rule, want := range map[string]bool{
		"mcp__p__ping": true, "mcp__p__*": true, "mcp__*": true, "*": true, "m*": true, "mcp__p": true,
		"bash(rm *)": false, "task": false, "bash(echo mcp__p__x)": false, "read*": false, "peer(mcp__p__x)": false,
	} {
		if got := namesMCPTool(rule); got != want {
			t.Errorf("namesMCPTool(%q) = %v, want %v", rule, got, want)
		}
	}
}

// The grants file keeps an MCP tool's rule with its server, in mcp, in
// place of the one saved by name alone, leaves the other rules in allow,
// and writes no command or URL.
func TestTheGrantsFileKeepsTheServer(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "kept", "grants.json")
	d := workspace.Descriptor{Kind: workspace.KindLocal, Root: "/w"}
	write(t, file, `{"projects":[{"workspace":{"kind":"local","root":"/w"},"allow":["mcp__p__ping","mcp__p__*","bash(make *)"]}]}`)
	if err := os.Chmod(file, 0o600); err != nil {
		t.Fatal(err)
	}
	server := declaredServer(MCPServer{Name: "p", Command: "run --token=hunter2", URL: "https://h.test/k3y", Project: true})
	for range 2 {
		if err := saveGrant(file, d, "mcp__p__ping", &server); err != nil {
			t.Fatal(err)
		}
	}
	if err := saveGrant(file, d, "bash(rm *)", nil); err != nil {
		t.Fatal(err)
	}
	kept, err := readGrants(file, d)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"mcp__p__*", "bash(make *)", "bash(rm *)"}; !slices.Equal(kept.allow, want) {
		t.Errorf("allow %v, want %v", kept.allow, want)
	}
	if want := []mcpGrant{{Rule: "mcp__p__ping", Server: server}}; !slices.Equal(kept.mcp, want) {
		t.Errorf("mcp %+v, want %+v", kept.mcp, want)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"hunter2", "h.test", "k3y"} {
		if strings.Contains(string(b), private) {
			t.Errorf("the file holds %q: %s", private, b)
		}
	}
	// A rule of an MCP server's tool is kept only with its server, and no
	// other rule with one.
	if err := saveGrant(file, d, "mcp__p__pong", nil); err == nil {
		t.Error("an MCP rule was saved with no server")
	}
	if err := saveGrant(file, d, "bash(ls)", &server); err == nil {
		t.Error("a bash rule was saved with a server")
	}
}

// "Yes, always" keeps the server it was answered for, and is not offered
// for the tool of a server dax cannot identify, one a program connects
// over a transport of its own, which is offered for the session alone.
func TestAGrantRecordsItsServer(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	srv := mcp.NewServer(&mcp.Implementation{Name: "x", Version: "1"}, nil)
	mcp.AddTool(srv, &mcp.Tool{Name: "ping", Description: "ping"},
		func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, struct{}, error) {
			return &mcp.CallToolResult{}, struct{}{}, nil
		})
	st, ct := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })

	model := &scripted{calls: [][2]string{{"mcp__p__ping", `{}`}, {"mcp__added__ping", `{}`}, {"mcp__ext__ping", `{}`}}}
	o := options(t, model)
	o.Policy = confirmPolicy(t)
	mine := MCPServer{Name: "p", Command: testServer(), Host: true}
	o.MCP = []MCPServer{mine}
	o.Extensions = append(o.Extensions, extension.Extension{Name: "own-mcp", Kit: func(extension.Env) ([]agentkit.Option, error) {
		return []agentkit.Option{agentkit.WithMCPTransport(ct, mcpclient.WithPrefix("mcp__ext"))}, nil
	}})
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.AddMCP(ctx, "added", testServer()); err != nil {
		t.Fatal(err)
	}
	offered := map[string]bool{}
	if _, err := Drive(ctx, s, Rules{Permit: func(c *openresponses.FunctionCall, _ string) PermitAnswer {
		g := s.GrantOffer(t.Context(), c.CallID)
		offered[c.Name] = g.Saved
		if !g.Saved {
			if err := s.Grant(t.Context(), c.CallID, GrantSaved, g.Rule); err == nil {
				t.Errorf("%s was kept for the project", c.Name)
			}
			return PermitAnswer{Allow: true, Grant: GrantSession, Rule: g.Rule}
		}
		return PermitAnswer{Allow: true, Grant: GrantSaved, Rule: g.Rule}
	}}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	// The session grant of the server with no identity is in force.
	var granted []string
	for _, g := range s.policyInfo().Grants {
		if g.Source == policy.SourceSession {
			granted = append(granted, g.Allow...)
		}
	}
	if !slices.Equal(granted, []string{"mcp__ext__ping"}) {
		t.Errorf("granted for the session: %v", granted)
	}
	want := map[string]bool{"mcp__p__ping": true, "mcp__added__ping": true, "mcp__ext__ping": false}
	for name, saved := range want {
		if got, ok := offered[name]; !ok || got != saved {
			t.Errorf("%s: asked %v, offered always %v, want %v", name, ok, got, saved)
		}
	}
	kept, err := readGrants(DefaultGrantsFile(o.UserDir), s.ws.Descriptor())
	if err != nil {
		t.Fatal(err)
	}
	wantKept := []mcpGrant{
		{Rule: "mcp__p__ping", Server: declaredServer(mine)},
		{Rule: "mcp__added__ping", Server: declaredServer(MCPServer{Name: "added", Command: testServer(), origin: originAdd})},
	}
	if !slices.Equal(kept.mcp, wantKept) || len(kept.allow) != 0 {
		t.Errorf("kept %+v and %v, want %+v", kept.mcp, kept.allow, wantKept)
	}
}

// One name is one connected server's: /mcp add and an editor are refused
// a name another server has, whatever its tools, so the identity kept
// under the name is that server's, and removing it is what frees it.
func TestOneNameIsOneConnectedServers(t *testing.T) {
	t.Parallel()
	command := testServer()
	// Another server, with other tools.
	dir, other := restartable(t, "other")
	added := func(line string) func(*testing.T, *Session) (string, error) {
		return func(t *testing.T, s *Session) (string, error) { return s.AddMCP(t.Context(), "p", line) }
	}
	editors := func(args ...string) func(*testing.T, *Session) (string, error) {
		return func(t *testing.T, s *Session) (string, error) {
			return s.AddEditorMCP(t.Context(), "p", os.Args[0], args, nil)
		}
	}
	for _, c := range []struct {
		name          string
		first, second func(*testing.T, *Session) (string, error)
	}{
		{"/mcp add twice", added(command), added(other)},
		{"/mcp add, then an editor's", added(command), editors(restartableServer, dir)},
		{"an editor's, then /mcp add", editors(testServerArg), added(other)},
		{"two of an editor's", editors(testServerArg), editors(restartableServer, dir)},
	} {
		t.Run(c.name, func(t *testing.T) {
			o := options(t, &scripted{})
			o.Policy = confirmPolicy(t)
			o.MCP = []MCPServer{{Name: "cfg", Command: command, Host: true}}
			s, err := New(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			label, err := c.first(t, s)
			if err != nil {
				t.Fatal(err)
			}
			first := s.identities()["p"]
			if _, err := c.second(t, s); err == nil || !strings.Contains(err.Error(), "/mcp remove "+label) {
				t.Fatalf("a second server of the name: %v, want refused", err)
			}
			if got := s.identities()["p"]; first == nil || got == nil || *got != *first {
				t.Errorf("the name's identity: %+v, want the first's %+v", got, first)
			}
			if names := toolNames(s); !slices.Contains(names, "mcp__p__ping") || slices.Contains(names, "mcp__p__other") {
				t.Errorf("tools with the second refused: %v", names)
			}
			// No label is no server: the configured one stays.
			if err := s.RemoveMCP(""); err == nil {
				t.Error("removed a server by no label")
			}
			if s.identities()["cfg"] == nil || len(s.Info().MCP) != 2 {
				t.Errorf("after removing no label: %+v", s.Info().MCP)
			}
			if err := s.RemoveMCP(label); err != nil {
				t.Fatal(err)
			}
			if got := s.identities()["p"]; got != nil {
				t.Errorf("a removed server's identity is kept: %+v", got)
			}
			if _, err := c.second(t, s); err != nil {
				t.Errorf("the name, once free: %v", err)
			}
		})
	}
}
