package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/remote"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

func TestGrantsInForce(t *testing.T) {
	a := grantServer{Origin: originAdd, Name: "p", Declaration: "a"}
	b := grantServer{Origin: originAdd, Name: "p", Declaration: "b"}
	kept := func(allow []string, mcp ...mcpGrant) keptGrants { return keptGrants{allow: allow, mcp: mcp} }
	of := func(rule string, s grantServer) mcpGrant { return mcpGrant{Rule: rule, Server: s} }
	for _, c := range []struct {
		name    string
		kept    keptGrants
		servers map[string]*grantServer
		want    []string
		held    []heldGrant
	}{
		{name: "rules of no MCP server", kept: kept([]string{"bash(make *)", "write"}), want: []string{"bash(make *)", "write"}},
		{name: "its server", kept: kept(nil, of("mcp__p__ping", a)), servers: map[string]*grantServer{"p": &a}, want: []string{"mcp__p__ping"}},
		{name: "another server", kept: kept(nil, of("mcp__p__ping", a)), servers: map[string]*grantServer{"p": &b},
			held: []heldGrant{{rule: "mcp__p__ping"}}},
		{name: "one that cannot be identified", kept: kept(nil, of("mcp__p__ping", a)), servers: map[string]*grantServer{"p": nil},
			held: []heldGrant{{rule: "mcp__p__ping"}}},
		{name: "no server of the name", kept: kept(nil, of("mcp__p__ping", a)), servers: map[string]*grantServer{"q": &a}},
		{name: "kept for both", kept: kept(nil, of("mcp__p__ping", a), of("mcp__p__ping", b)), servers: map[string]*grantServer{"p": &b},
			want: []string{"mcp__p__ping"}},
		{name: "a server glob, kept with its server", kept: kept(nil, of("mcp__p__*", a)), servers: map[string]*grantServer{"p": &a}, want: []string{"mcp__p__*"}},
		{name: "saved by name", kept: kept([]string{"mcp__p__ping", "mcp__p__*", "mcp__*"}), servers: map[string]*grantServer{"p": &a},
			held: []heldGrant{{"mcp__p__ping", true}, {"mcp__p__*", true}, {"mcp__*", true}}},
		{name: "saved by name, its server absent", kept: kept([]string{"mcp__p__ping"}), held: []heldGrant{{"mcp__p__ping", true}}},
		{name: "saved by name and with its server", kept: kept([]string{"mcp__p__ping"}, of("mcp__p__ping", a)), servers: map[string]*grantServer{"p": &a},
			want: []string{"mcp__p__ping"}},
		{name: "in mcp, naming no one server", kept: kept(nil, of("mcp__*", a), of("bash", a)), servers: map[string]*grantServer{"*": &a}},
	} {
		got, held := grantsInForce(c.kept, c.servers)
		if !slices.Equal(got, c.want) || !slices.Equal(held, c.held) {
			t.Errorf("%s: in force %v held %+v, want %v and %+v", c.name, got, held, c.want, c.held)
		}
	}
}

// side is one way a session comes to have a server: under sets the
// options, and after starts it once the session is open.
type side struct {
	under func(o *Options)
	after func(t *testing.T, s *Session)
}

// ask opens a session under o with the side's server, has the model call
// tool once, answers an ask with grant, and returns whether it was asked
// and whether "always" was offered.
func (x side) ask(t *testing.T, o Options, tool string, grant GrantKind) (asked, always bool) {
	t.Helper()
	x.under(&o)
	o.Streamer = &scripted{calls: [][2]string{{tool, `{}`}}}
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if x.after != nil {
		x.after(t, s)
	}
	if _, err := Drive(t.Context(), s, Rules{Permit: func(c *openresponses.FunctionCall, _ string) PermitAnswer {
		asked = true
		g := s.GrantOffer(t.Context(), c.CallID)
		always = g.Saved
		if grant == GrantSaved && !g.Saved {
			return PermitAnswer{Allow: true}
		}
		return PermitAnswer{Allow: true, Grant: grant, Rule: g.Rule}
	}}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	return asked, always
}

// A saved grant holds for its server and no other, whichever of two
// servers of one name it was given to.
func TestASavedGrantIsItsServersAlone(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	command := os.Args[0]
	configured := func(m MCPServer) side {
		return side{under: func(o *Options) { o.MCP, o.TrustMCP = []MCPServer{m}, true }}
	}
	mine := MCPServer{Name: "p", Command: command, Host: true}
	project := MCPServer{Name: "p", Command: command, Project: true}
	flag := MCPServer{Name: "p", Command: command, Flag: true}
	v2 := func(m MCPServer) MCPServer { m.Command += " v2"; return m }
	added := func(command string) side {
		return side{under: func(*Options) {}, after: func(t *testing.T, s *Session) {
			if _, err := s.AddMCP(t.Context(), "p", command); err != nil {
				t.Fatal(err)
			}
		}}
	}
	editors := func(args ...string) side {
		return side{under: func(*Options) {}, after: func(t *testing.T, s *Session) {
			if _, err := s.AddEditorMCP(t.Context(), "p", command, args, nil); err != nil {
				t.Fatal(err)
			}
		}}
	}
	workspaces := func() side {
		sw := serveWS(t, offeringOf(t, t.TempDir(), serversFile(t)), remote.ScopeServers)
		return side{under: func(o *Options) { o.ServersWorkspace, o.TrustMCP = sw, true }}
	}
	web := func() side {
		srv := mcp.NewServer(&mcp.Implementation{Name: "w", Version: "1"}, nil)
		mcp.AddTool(srv, &mcp.Tool{Name: "ping", Description: "ping"},
			func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, struct{}, error) {
				return &mcp.CallToolResult{}, struct{}{}, nil
			})
		h := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
		t.Cleanup(h.Close)
		return configured(MCPServer{Name: "p", URL: h.URL})
	}
	for _, c := range []struct {
		name string
		a, b side
		same bool
	}{
		{name: "your own, a new version", a: configured(mine), b: configured(v2(mine)), same: true},
		{name: "your own, another URL", a: web(), b: web()},
		{name: "your own and a project's", a: configured(mine), b: configured(project)},
		{name: "a project's, another command", a: configured(project), b: configured(v2(project))},
		{name: "--mcp, another command", a: configured(flag), b: configured(v2(flag))},
		{name: "/mcp add, another command", a: added(command), b: added(command + " v2")},
		{name: "/mcp add and your own", a: added(command), b: configured(mine)},
		{name: "an editor's, other arguments", a: editors(), b: editors("v2")},
		{name: "an editor's and /mcp add", a: editors(), b: added(command)},
		{name: "offered at another address", a: workspaces(), b: workspaces()},
		{name: "offered and your own", a: workspaces(), b: configured(mine)},
	} {
		for _, dir := range []struct {
			way  string
			x, y side
		}{{"", c.a, c.b}, {", the other way", c.b, c.a}} {
			t.Run(c.name+dir.way, func(t *testing.T) {
				o := options(t, nil)
				o.Policy = confirmPolicy(t)
				const tool = "mcp__p__ping"
				if asked, always := dir.x.ask(t, o, tool, GrantSaved); !asked || !always {
					t.Fatalf("the first call: asked %v, always offered %v", asked, always)
				}
				if asked, _ := dir.x.ask(t, o, tool, GrantOnce); asked {
					t.Error("asked again of the server granted")
				}
				if asked, _ := dir.y.ask(t, o, tool, GrantOnce); asked == c.same {
					t.Errorf("the other server: asked %v, want %v", asked, !c.same)
				}
				if asked, _ := dir.x.ask(t, o, tool, GrantOnce); asked {
					t.Error("asked of the server granted, after the other had the name")
				}
			})
		}
	}
}

// A box's unit and a workspace's offered server are each their own: the
// address dax reached the workspace at tells offered ones apart, one over
// a transport with no address is granted for the session alone, and a
// server of yours of the same name is neither.
func TestASavedGrantOfABoxsOrAnExecutorsServer(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	box := newRemoteBoxOffering(t, []workspace.OfferedServer{{Server: workspace.Server{Name: "p"},
		Command: workspace.Command{Args: []string{os.Args[0]}, Env: []string{"DAX_TEST_MCP_SERVER=1"}}}})
	bare := newRemoteBox(t)
	over := func(address string, place bool) side {
		return side{under: func(o *Options) {
			ex, _ := box.dial(t)
			ex.addr, ex.trustPlace = address, place
			o.Executor, o.TrustMCP = ex, true
		}}
	}
	yours := side{under: func(o *Options) {
		ex, _ := bare.dial(t)
		o.Executor, o.MCP = ex, []MCPServer{{Name: "p", Command: os.Args[0], Host: true}}
	}}
	one, other := over(executorCommandID([]string{"one"}), false), over(executorCommandID([]string{"other"}), false)
	unit := over("", true)
	const tool = "mcp__p__ping"
	for _, c := range []struct {
		name string
		x, y side
	}{
		{"one address, then another", one, other},
		{"another, then one", other, one},
		{"a box's unit, then yours", unit, yours},
		{"yours, then a box's unit", yours, unit},
		{"a box's unit, then an offered server", unit, one},
		{"an offered server, then a box's unit", one, unit},
	} {
		t.Run(c.name, func(t *testing.T) {
			o := remoteOptions(t, &scripted{}, nil)
			o.Policy = confirmPolicy(t)
			if asked, always := c.x.ask(t, o, tool, GrantSaved); !asked || !always {
				t.Fatalf("the first call: asked %v, always offered %v", asked, always)
			}
			if asked, _ := c.x.ask(t, o, tool, GrantOnce); asked {
				t.Error("asked again of the server granted")
			}
			if asked, _ := c.y.ask(t, o, tool, GrantOnce); !asked {
				t.Error("not asked of another server")
			}
		})
	}
	t.Run("a program's transport", func(t *testing.T) {
		o := remoteOptions(t, &scripted{}, nil)
		o.Policy = confirmPolicy(t)
		if asked, always := over("", false).ask(t, o, tool, GrantSaved); !asked || always {
			t.Errorf("asked %v, always offered %v; want an ask with no always", asked, always)
		}
		if asked, _ := over("", false).ask(t, o, tool, GrantSession); !asked {
			t.Error("kept without a server to keep it for")
		}
	})
}

// savedOf are the saved rules in force in e.
func savedOf(e *agentpolicy.Engine) []string {
	var out []string
	for _, r := range e.Policy().Allow {
		if r.Source.Name == policy.SourceSaved {
			out = append(out, r.String())
		}
	}
	slices.Sort(out)
	return out
}

// As servers come and go in a session, the policy, the A2A callers' and
// Env.Rules hold the grant only while the server it was given to has the
// name. A bash grant stays throughout.
func TestSavedGrantsFollowTheServers(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	ctx := t.Context()
	command := os.Args[0]
	o := options(t, &scripted{calls: [][2]string{{"bash", `{"command":"echo hello"}`}, {"mcp__p__ping", `{}`}}})
	o.Policy = confirmPolicy(t)
	var atKit []string
	var env extension.Env
	saved := func() []string {
		var out []string
		for _, r := range env.Rules() {
			if r.Layer == "saved" {
				out = append(out, r.Text)
			}
		}
		slices.Sort(out)
		return out
	}
	o.Extensions = append(o.Extensions, extension.Extension{Name: "look", Kit: func(e extension.Env) ([]agentkit.Option, error) {
		env, atKit = e, nil
		for _, r := range e.Rules() {
			if r.Layer == "saved" {
				atKit = append(atKit, r.Text)
			}
		}
		slices.Sort(atKit)
		return nil, nil
	}})
	open := func() *Session {
		s, err := New(ctx, o)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	both := []string{"bash(echo hello)", "mcp__p__ping"}
	bash := []string{"bash(echo hello)"}
	check := func(s *Session, when string, want []string) {
		t.Helper()
		for what, got := range map[string][]string{"the policy": savedOf(s.Kit.Engine()), "the callers'": savedOf(s.modes.peers), "Env.Rules": saved()} {
			if !slices.Equal(got, want) {
				t.Errorf("%s, %s holds %v, want %v", when, what, got, want)
			}
		}
	}

	var label string
	add := func(s *Session, command string) {
		t.Helper()
		l, err := s.AddMCP(ctx, "p", command)
		if err != nil {
			t.Fatal(err)
		}
		label = l
	}
	remove := func(s *Session) {
		t.Helper()
		if err := s.RemoveMCP(label); err != nil {
			t.Fatal(err)
		}
	}

	s := open()
	add(s, command)
	var asked, offered []string
	if _, err := Drive(ctx, s, grantPermit(s, GrantSaved, &asked, &offered), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	check(s, "granted", both)
	remove(s)
	check(s, "removed", bash)
	add(s, command+" v2")
	check(s, "another server added", bash)
	// A mode switch builds the policy again from what is in force.
	if _, err := s.SetMode(ctx, policy.ModeAcceptEdits); err != nil {
		t.Fatal(err)
	}
	if got := savedOf(s.Kit.Engine()); !slices.Equal(got, bash) {
		t.Errorf("after a mode switch: %v", got)
	}
	remove(s)
	add(s, command)
	check(s, "the server granted added again", both)
	s.Close()

	// A new session: the server is not there at start, and one added
	// later has the grant only when it is the one granted.
	s = open()
	defer s.Close()
	check(s, "a new session", bash)
	if !slices.Equal(atKit, bash) {
		t.Errorf("at the extensions' Kit: %v", atKit)
	}
	l, err := s.AddEditorMCP(ctx, "p", command, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	label = l
	check(s, "an editor's server added", bash)
	remove(s)
	add(s, command)
	check(s, "added later", both)

	// A configured server's grant is there when the extensions' Kit runs.
	o.MCP = []MCPServer{{Name: "p", Command: command, Host: true}}
	if err := saveGrant(DefaultGrantsFile(o.UserDir), s.ws.Descriptor(), "mcp__p__ping", new(declaredServer(o.MCP[0]))); err != nil {
		t.Fatal(err)
	}
	s2 := open()
	defer s2.Close()
	if !slices.Equal(atKit, both) {
		t.Errorf("at the extensions' Kit, the server configured: %v, want %v", atKit, both)
	}
}

// A grants file from before grants recorded a server: its MCP rules are
// held back and asked again, saving one anew takes the old one's place,
// and its bash rule holds as before.
func TestAnOlderGrantsFile(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	o := options(t, &scripted{})
	o.Policy = confirmPolicy(t)
	o.MCP = []MCPServer{{Name: "p", Command: os.Args[0], Host: true}}
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	d := s.ws.Descriptor()
	s.Close()
	file := DefaultGrantsFile(o.UserDir)
	if err := saveGrant(file, d, "bash(echo hello)", nil); err != nil {
		t.Fatal(err)
	}
	g, err := readGrantsFile(file)
	if err != nil {
		t.Fatal(err)
	}
	g.Projects[0].Allow = append(g.Projects[0].Allow, "mcp__p__ping", "mcp__p__*")
	writeGrantsFile(t, file, g)

	mine := side{under: func(*Options) {}}
	bashed := o
	bashed.Streamer = &scripted{calls: [][2]string{{"bash", `{"command":"echo hello"}`}}}
	s, err = New(t.Context(), bashed)
	if err != nil {
		t.Fatal(err)
	}
	var asked, offered []string
	if _, err := Drive(t.Context(), s, grantPermit(s, GrantOnce, &asked, &offered), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if len(asked) != 0 {
		t.Errorf("a bash grant asked about %v", asked)
	}
	if asked, always := mine.ask(t, o, "mcp__p__ping", GrantSaved); !asked || !always {
		t.Fatalf("a rule saved by name: asked %v, always offered %v", asked, always)
	}
	if asked, _ := mine.ask(t, o, "mcp__p__ping", GrantOnce); asked {
		t.Error("asked again after saving anew")
	}
	kept, err := readGrants(file, d)
	if err != nil {
		t.Fatal(err)
	}
	// The start moved both aside, and saving one anew removed it.
	if !slices.Equal(kept.allow, []string{"bash(echo hello)"}) || !slices.Equal(kept.held, []string{"mcp__p__*"}) || len(kept.mcp) != 1 {
		t.Errorf("kept %v, held %v and %+v, want the bash rule, the glob held and one with its server", kept.allow, kept.held, kept.mcp)
	}
}

// A rule saved by name is told of at the first start and no later one,
// is listed as held back until it is saved anew, and is told of again
// where the file cannot be changed.
func TestARuleSavedByNameIsToldOnce(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	o := options(t, &scripted{})
	o.Policy = confirmPolicy(t)
	o.MCP = []MCPServer{{Name: "p", Command: os.Args[0], Host: true}}
	var warned syncBuffer
	defer CaptureWarnings(&warned)()
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	d := s.ws.Descriptor()
	s.Close()
	file := DefaultGrantsFile(o.UserDir)
	if err := saveGrant(file, d, "bash(echo hello)", nil); err != nil {
		t.Fatal(err)
	}
	byHand := func() {
		t.Helper()
		g, err := readGrantsFile(file)
		if err != nil {
			t.Fatal(err)
		}
		// Two of the project's entries hold the one rule.
		g.Projects = g.Projects[:1]
		g.Projects[0].Allow, g.Projects[0].Held = []string{"bash(echo hello)", "mcp__p__ping"}, nil
		g.Projects = append(g.Projects, savedGrants{Workspace: g.Projects[0].Workspace, Allow: []string{"mcp__p__ping"}})
		writeGrantsFile(t, file, g)
	}
	// start opens a session, and returns how often it named the rule and
	// what /permissions lists as held back.
	start := func() (int, []string) {
		t.Helper()
		warned.Reset()
		s, err := New(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		return strings.Count(warned.String(), "mcp__p__ping"), s.policyInfo().Held
	}
	held := []string{"mcp__p__ping"}

	byHand()
	if told, listed := start(); told != 1 || !slices.Equal(listed, held) {
		t.Errorf("the first start: told %d times, listed %v", told, listed)
	}
	if told, listed := start(); told != 0 || !slices.Equal(listed, held) {
		t.Errorf("the second start: told %d times, listed %v", told, listed)
	}
	kept, err := readGrants(file, d)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(kept.allow, []string{"bash(echo hello)"}) || !slices.Equal(kept.held, []string{"mcp__p__ping", "mcp__p__ping"}) {
		t.Errorf("after a start: allow %v, held %v", kept.allow, kept.held)
	}

	// Saved anew, it is held back nowhere.
	server := declaredServer(o.MCP[0])
	if err := saveGrant(file, d, "mcp__p__ping", &server); err != nil {
		t.Fatal(err)
	}
	if told, listed := start(); told != 0 || listed != nil {
		t.Errorf("saved anew: told %d times, listed %v", told, listed)
	}
	if kept, err = readGrants(file, d); err != nil || kept.held != nil || len(kept.mcp) != 1 {
		t.Errorf("saved anew: held %v, with servers %+v, %v", kept.held, kept.mcp, err)
	}

	// A directory where the lock goes: the file cannot be changed.
	byHand()
	g, err := readGrantsFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for i := range g.Projects {
		g.Projects[i].MCP = nil
	}
	writeGrantsFile(t, file, g)
	if err := os.RemoveAll(file + ".lock"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(file+".lock", 0o700); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if told, listed := start(); told != 1 || !slices.Equal(listed, held) {
			t.Errorf("a file that cannot be changed: told %d times, listed %v", told, listed)
		}
		if !strings.Contains(warned.String(), "could not be changed") {
			t.Errorf("not said that the file was not changed: %q", warned.String())
		}
	}
}

// writeGrantsFile replaces file with g, as a hand does.
func writeGrantsFile(t *testing.T, file string, g grantsFileData) {
	t.Helper()
	b, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// The start says, in one line, the saved grants it holds back and why, and
// says nothing of one whose server is only absent.
func TestTheStartLineNamesWhatIsHeld(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	o := options(t, &scripted{})
	o.Policy = confirmPolicy(t)
	o.MCP = []MCPServer{{Name: "p", Command: os.Args[0], Host: true}, {Name: "q", Command: os.Args[0], Host: true, Project: true}}
	o.TrustMCP = true
	var warned syncBuffer
	defer CaptureWarnings(&warned)()
	held := func() []string {
		t.Helper()
		warned.Reset()
		s, err := New(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
		var out []string
		for line := range strings.Lines(warned.String()) {
			if strings.Contains(line, "saved grants held back") {
				out = append(out, line)
			}
		}
		return out
	}
	if got := held(); got != nil {
		t.Fatalf("with no grants file: %q", got)
	}
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	d := s.ws.Descriptor()
	s.Close()
	file := DefaultGrantsFile(o.UserDir)
	mine, gone := declaredServer(o.MCP[0]), declaredServer(MCPServer{Name: "gone", Command: "x"})
	other := declaredServer(MCPServer{Name: "q", Command: "another", Project: true})
	for rule, server := range map[string]*grantServer{"mcp__p__ping": &mine, "mcp__gone__x": &gone, "bash(make *)": nil} {
		if err := saveGrant(file, d, rule, server); err != nil {
			t.Fatal(err)
		}
	}
	if got := held(); got != nil {
		t.Fatalf("with every grant in force or its server absent: %q", got)
	}
	if err := saveGrant(file, d, "mcp__q__ping", &other); err != nil {
		t.Fatal(err)
	}
	g, err := readGrantsFile(file)
	if err != nil {
		t.Fatal(err)
	}
	g.Projects[0].Allow = append(g.Projects[0].Allow, "mcp__p__*")
	writeGrantsFile(t, file, g)
	got := held()
	if len(got) != 1 {
		t.Fatalf("held lines: %q", got)
	}
	for _, want := range []string{"no server recorded: mcp__p__*", "another server has the name now: mcp__q__ping", "policy.allow", file} {
		if !strings.Contains(got[0], want) {
			t.Errorf("the line lacks %q: %s", want, got[0])
		}
	}
	for _, not := range []string{"gone", "mcp__p__ping", "bash"} {
		if strings.Contains(got[0], not) {
			t.Errorf("the line names %q: %s", not, got[0])
		}
	}
	// A rule the session's options allow is not held from it.
	g, err = readGrantsFile(file)
	if err != nil {
		t.Fatal(err)
	}
	g.Projects[0].Allow = append(g.Projects[0].Allow, "mcp__p__*")
	writeGrantsFile(t, file, g)
	allowed := *o.Policy
	allowed.Saved = []string{"mcp__p__*"}
	o.Policy = &allowed
	if got := held(); len(got) != 1 || strings.Contains(got[0], "mcp__p__*") {
		t.Errorf("with the options allowing it: %q", got)
	}
}
