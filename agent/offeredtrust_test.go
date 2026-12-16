package agent

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/remote"
)

// Offered lists are connected only once trusted, each for its project,
// the machine that is on and the workspace that offers it; trusting one
// keeps every other's, and a project's.
func TestOfferedListsNeedTrust(t *testing.T) {
	var warned syncBuffer
	defer CaptureWarnings(&warned)()
	file := filepath.Join(t.TempDir(), "dax", "mcp-trust.json")
	project := workspace.Descriptor{Kind: workspace.KindLocal, Ref: "ssh://box", Host: "box", Root: "/srv/app"}
	servers := func(names ...string) []MCPServer {
		var out []MCPServer
		for _, n := range names {
			out = append(out, MCPServer{Name: n, declared: n})
		}
		return out
	}
	list := func(from, hash string, names ...string) workspaceServers {
		by := "the workspace"
		if from != "" {
			by = "the servers workspace " + from
		}
		return workspaceServers{from: from, by: by, hash: hash, address: "at-" + from, servers: servers(names...)}
	}
	// connected are the servers trust leaves of lists, from/name.
	connected := func(o Options, d workspace.Descriptor, lists ...workspaceServers) string {
		var out []string
		for _, l := range trustOffered(o, d, lists, &unreadTrust{}).lists {
			for _, m := range l.servers {
				out = append(out, l.from+"/"+m.declared)
			}
		}
		return strings.Join(out, " ")
	}
	trust := Options{MCPTrustFile: file, TrustMCP: true}
	plain := Options{MCPTrustFile: file}
	own, a, b := list("", "h1", "x", "w"), list("a", "h2", "y"), list("b", "h3", "z")
	at := func(l workspaceServers, address string) workspaceServers {
		l.address = address
		return l
	}

	if got := connected(plain, project, own, a, b); got != "" {
		t.Errorf("untrusted: %q connected", got)
	}
	said := warned.String()
	for _, want := range []string{
		"declares in its ~/.config/workspace-mcp/servers.json (w, x)",
		"the servers workspace a offers (y)",
		"the servers workspace b offers (z)",
		"--trust-mcp",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("the lines lack %q: %q", want, said)
		}
	}
	if strings.Contains(said, ".dax/config.json") || strings.Count(said, "\n") != 3 {
		t.Errorf("the lines: %q", said)
	}
	if _, err := os.Stat(file); err == nil {
		t.Error("a trust file was written without --trust-mcp")
	}

	if got := connected(trust, project, own, a); got != "/x /w a/y" {
		t.Errorf("with --trust-mcp: %q", got)
	}
	warned.Reset()
	if got := connected(plain, project, own, a); got != "/x /w a/y" || warned.String() != "" {
		t.Errorf("trusted before: %q, said %q", got, warned.String())
	}
	// Another servers workspace's trust, and a project's, evict none of
	// them, nor are they evicted.
	connected(trust, project, b)
	key := recordedWorkspace{Kind: project.Kind, Ref: project.Ref, Root: project.Root}
	if err := recordTrust(file, key, "project-hash", nil); err != nil {
		t.Fatal(err)
	}
	connected(trust, project, own)
	if got := connected(plain, project, own, a, b); got != "/x /w a/y b/z" {
		t.Errorf("after other trust was recorded: %q", got)
	}
	kept, err := readTrust(file)
	if err != nil || len(kept.Offered) != 3 || !slices.Equal(kept.Projects, []trustedProject{{Workspace: key, Servers: "project-hash"}}) {
		t.Errorf("the trust file: %+v, %v", kept, err)
	}
	for _, e := range kept.Offered {
		if e.Workspace != (recordedWorkspace{Kind: project.Kind, Ref: project.Ref, Root: project.Root, Host: "box"}) {
			t.Errorf("an entry is keyed %+v", e.Workspace)
		}
	}

	// A changed list is untrusted again, alone; so are another machine,
	// another directory and another workspace offering the same.
	for _, c := range []struct {
		name  string
		d     workspace.Descriptor
		lists []workspaceServers
		want  string
	}{
		{"a changed list", project, []workspaceServers{list("", "h1-changed", "x", "w"), a}, "a/y"},
		{"another machine", workspace.Descriptor{Kind: project.Kind, Ref: project.Ref, Host: "other", Root: project.Root}, []workspaceServers{own, a}, ""},
		{"another directory", workspace.Descriptor{Kind: project.Kind, Ref: project.Ref, Host: project.Host, Root: "/srv/other"}, []workspaceServers{own, a}, ""},
		{"another workspace's", project, []workspaceServers{list("c", "h2", "y")}, ""},
		{"another address", project, []workspaceServers{at(own, "elsewhere"), at(a, "elsewhere")}, ""},
		{"no address", project, []workspaceServers{at(own, ""), a}, "a/y"},
		{"the session's list as a servers workspace's", project, []workspaceServers{list("", "h2", "y")}, ""},
	} {
		if got := connected(plain, c.d, c.lists...); got != c.want {
			t.Errorf("%s: %q connected, want %q", c.name, got, c.want)
		}
	}

	// With no trust file (--bare), --trust-mcp is for the session alone.
	bare := Options{NoMCPTrustFile: true}
	if got := connected(bare, project, own); got != "" {
		t.Errorf("--bare: %q", got)
	}
	bare.TrustMCP = true
	if got := connected(bare, project, list("", "bare-hash", "x")); got != "/x" {
		t.Errorf("--bare --trust-mcp: %q", got)
	}
	if got := connected(plain, project, list("", "bare-hash", "x")); got != "" {
		t.Errorf("--bare --trust-mcp kept its trust: %q", got)
	}

	// A box's place is served by this program: its units are the user's
	// own, and need none.
	place := Options{MCPTrustFile: file, Executor: &Executor{trustPlace: true}}
	warned.Reset()
	if got := connected(place, project, list("", "u", "unit"), list("s", "v", "q")); got != "/unit" || strings.Count(warned.String(), "\n") != 1 {
		t.Errorf("a box's place: %q, said %q", got, warned.String())
	}
}

// listOffer offers what it is given, with a digest when it has one.
type listOffer struct {
	workspace.Workspace
	digest string
}

func (listOffer) Servers(context.Context) ([]workspace.Server, error) { return nil, nil }

func (listOffer) StartServer(context.Context, string, io.Writer) (workspace.Process, error) {
	return nil, io.EOF
}

func (l listOffer) ServersDigest() string { return l.digest }

// A list is known by its declaration's digest when its workspace says one,
// and otherwise by what it lists; neither is ever the other.
func TestOfferedHash(t *testing.T) {
	a := MCPServer{declared: "a", Description: "one"}
	b := MCPServer{declared: "b"}
	hash := func(digest string, l ...MCPServer) string { return offeredHash(listOffer{digest: digest}, l) }
	listed := hash("", a, b)
	if !strings.HasPrefix(listed, "list:") || listed != hash("", b, a) {
		t.Errorf("listing %q, in another order %q", listed, hash("", b, a))
	}
	for what, other := range map[string]string{
		"a name":        hash("", a, MCPServer{declared: "c"}),
		"a description": hash("", MCPServer{declared: "a", Description: "two"}, b),
		"secrets":       hash("", MCPServer{declared: "a", Description: "one", offeredSecrets: true}, b),
		"a server more": hash("", a, b, MCPServer{declared: "c"}),
		"a server less": hash("", a),
	} {
		if other == listed {
			t.Errorf("%s leaves the hash", what)
		}
	}
	// The session's names for them are no part of it.
	renamed := MCPServer{Name: "a-ws", declared: "a", Description: "one"}
	if got := hash("", renamed, b); got != listed {
		t.Errorf("a renamed server changes the hash: %q", got)
	}
	declared := hash("sha256:abc", a, b)
	if declared != "decl:sha256:abc" || hash("sha256:abd", a, b) == declared || hash("sha256:abc", a) != declared {
		t.Errorf("by digest: %q", declared)
	}
}

// changingOffer is a workspace offering one server, whose description can
// be changed between two openings.
type changingOffer struct {
	workspace.Workspace
	servers workspace.ServerProvider

	mu          sync.Mutex
	description string
}

func (c *changingOffer) Servers(context.Context) ([]workspace.Server, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return []workspace.Server{{Name: "p", Description: c.description}}, nil
}

func (c *changingOffer) StartServer(ctx context.Context, name string, stderr io.Writer) (workspace.Process, error) {
	return c.servers.StartServer(ctx, name, stderr)
}

func (c *changingOffer) change(to string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.description = to
}

// --trust-mcp trusts the lists as they are when the program starts: a /new
// takes the same list still, from the file or, with none, from the start,
// and one that changed is untrusted.
func TestTrustMCPIsNotCarriedToAChangedList(t *testing.T) {
	for _, bare := range []bool{false, true} {
		t.Run(map[bool]string{false: "with a trust file", true: "bare"}[bare], func(t *testing.T) {
			var warned syncBuffer
			defer CaptureWarnings(&warned)()
			local, err := workspace.NewLocal(t.TempDir(), servedEnv())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { local.Close() })
			offered, err := workspace.Offer(local, []workspace.OfferedServer{{Server: workspace.Server{Name: "p"}, Command: workspace.Command{Args: []string{os.Args[0]}}}})
			if err != nil {
				t.Fatal(err)
			}
			ws := &changingOffer{Workspace: struct{ workspace.Workspace }{local}, servers: offered, description: "as trusted"}
			o := options(t, &scripted{})
			o.Dir, o.Workspace, o.TrustMCP, o.NoMCPTrustFile = "", ws, true, bare

			has := func(s *Session) bool { return slices.Contains(toolNames(s), "mcp__p__ping") }
			s, err := New(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if !has(s) {
				t.Fatalf("--trust-mcp: tools %v", toolNames(s))
			}
			n, err := s.Reopen(t.Context(), "")
			if err != nil {
				t.Fatal(err)
			}
			defer n.Close()
			if !has(n) {
				t.Errorf("/new over the same list: tools %v; said %q", toolNames(n), warned.String())
			}
			ws.change("something else")
			warned.Reset()
			n2, err := n.Reopen(t.Context(), "")
			if err != nil {
				t.Fatal(err)
			}
			defer n2.Close()
			if has(n2) || !strings.Contains(warned.String(), "you have not trusted this list") {
				t.Errorf("/new over a changed list: tools %v; said %q", toolNames(n2), warned.String())
			}
		})
	}
}

// A served workspace's list, trusted once, starts in later sessions; until
// then none of it does, and the session goes on.
func TestAServedListIsTrustedOnce(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	var warned syncBuffer
	defer CaptureWarnings(&warned)()
	o := options(t, &scripted{})
	o.ServersWorkspace = serveWS(t, offeringOf(t, t.TempDir(), serversFile(t)), remote.ScopeServers)
	var id string
	for _, step := range []struct {
		name         string
		trust, tools bool
	}{
		{"untrusted", false, false},
		{"--trust-mcp", true, true},
		{"trusted", false, true},
	} {
		warned.Reset()
		o.TrustMCP = step.trust
		var (
			s   *Session
			err error
		)
		if id == "" {
			s, err = New(t.Context(), o)
		} else {
			// A session goes on without what is not trusted, and with it
			// once it is.
			s, err = Resume(t.Context(), o, id)
		}
		if err != nil {
			t.Fatal(err)
		}
		id = s.ID()
		if got := slices.Contains(toolNames(s), "mcp__p__ping"); got != step.tools || len(s.Info().MCP) > 0 != step.tools {
			t.Errorf("%s: tools %v, listed %+v", step.name, toolNames(s), s.Info().MCP)
		}
		if got := strings.Contains(warned.String(), "not starting the MCP servers"); got == step.tools {
			t.Errorf("%s: said %q", step.name, warned.String())
		}
		s.Close()
	}
}

// A box host's units need no trust when the session was told to use it;
// an executor that says it is one, but was not, offers a list like any
// other.
func TestOnlyAConfiguredBoxHostsUnitsNeedNoTrust(t *testing.T) {
	for _, configured := range []bool{true, false} {
		var warned syncBuffer
		restore := CaptureWarnings(&warned)
		o := confineOptions(t, confineBoxJSON, "", nil, nil)
		o.Executor.boxHost = configured
		s, err := New(t.Context(), o)
		if err != nil {
			restore()
			t.Fatal(err)
		}
		got := slices.Contains(toolNames(s), "mcp__files__ping")
		s.Close()
		restore()
		if got != configured || strings.Contains(warned.String(), "not starting the MCP servers") == configured {
			t.Errorf("a configured box host %v: the unit's tools %v, said %q", configured, got, warned.String())
		}
	}
}

// DialExecutor's command is a box host when it was asked for a box; no
// other dialer's peer is one.
func TestWhichExecutorIsABoxHost(t *testing.T) {
	t.Setenv(executorRoot, t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	for _, box := range []string{"", `{}`} {
		o := ExecutorOptions{Name: "dax", Version: "test"}
		if box != "" {
			o.Box = []byte(box)
		}
		ex, err := DialExecutor(ctx, []string{os.Args[0]}, o)
		if err != nil {
			t.Fatal(err)
		}
		if ex.boxHost != (box != "") {
			t.Errorf("asked for %q: a box host %v", box, ex.boxHost)
		}
		ex.Close()
	}
}

// A list trusted at one address is untrusted at another, though the
// descriptor and the list are the same: what a far side says of itself, any
// other could say too. Where dax has no address, nothing is kept.
func TestTrustIsForTheAddressDaxUsed(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	var warned syncBuffer
	defer CaptureWarnings(&warned)()
	// open is a session under o, and whether it holds p's ping.
	open := func(t *testing.T, o Options, trust bool) bool {
		t.Helper()
		o.TrustMCP = trust
		s, err := New(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		return slices.Contains(toolNames(s), "mcp__p__ping")
	}
	t.Run("a servers workspace", func(t *testing.T) {
		offering := offeringOf(t, t.TempDir(), serversFile(t))
		one, other := serveWS(t, offering, remote.ScopeServers), serveWS(t, offering, remote.ScopeServers)
		o := options(t, &scripted{})
		for i, step := range []struct {
			ws           remote.Workspace
			trust, tools bool
		}{
			{one, true, true},
			{one, false, true},
			{other, false, false},
			{one, false, true},
		} {
			o.ServersWorkspace = step.ws
			if got := open(t, o, step.trust); got != step.tools {
				t.Errorf("step %d, at %s: tools %v, want %v", i, step.ws.Descriptor().Ref, got, step.tools)
			}
		}
	})
	t.Run("an executor", func(t *testing.T) {
		box := newRemoteBoxOffering(t, []workspace.OfferedServer{{Server: workspace.Server{Name: "p"},
			Command: workspace.Command{Args: []string{os.Args[0]}, Env: []string{"DAX_TEST_MCP_SERVER=1"}}}})
		o := remoteOptions(t, &scripted{}, nil)
		for i, step := range []struct {
			command      string // "" for a transport with no address
			trust, tools bool
		}{
			{"one", true, true},
			{"one", false, true},
			{"other", false, false},
			{"one", false, true},
			{"", true, true},
			{"", false, false},
		} {
			ex, _ := box.dial(t)
			if step.command != "" {
				ex.addr = executorCommandID([]string{step.command})
			}
			o.Executor = ex
			if got := open(t, o, step.trust); got != step.tools {
				t.Errorf("step %d, the command %q: tools %v, want %v; said %q", i, step.command, got, step.tools, warned.String())
			}
		}
		kept, err := readTrust(o.MCPTrustFile)
		if err != nil || len(kept.Offered) != 1 || kept.Offered[0].Address != executorCommandID([]string{"one"}) {
			t.Errorf("the trust file: %+v, %v", kept, err)
		}
	})
}

// The far side reports its root, which the lines and errors that name it
// show cleaned and on one line.
func TestAFarSidesRootIsCleanedInLinesAndErrors(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a\x1b[2J\ndax: forged")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		set  func(o *Options, ws remote.Workspace)
		// refused is what New's error holds when the open fails.
		refused string
	}{
		{name: "the line that leaves a list out", set: func(o *Options, ws remote.Workspace) { o.Workspace = ws }},
		{name: "an error that names the list", set: func(o *Options, ws remote.Workspace) {
			o.Workspace, o.TrustMCP = ws, true
			o.MCP = []MCPServer{{Name: "p", Command: os.Args[0], Host: true}, {Name: "p-ws", Command: os.Args[0], Host: true}}
		}, refused: "cannot be called p-ws"},
	} {
		var warned syncBuffer
		restore := CaptureWarnings(&warned)
		o := options(t, &scripted{})
		ws := serveWS(t, offeringOf(t, dir, serversFile(t)), remote.ScopeRead, remote.ScopeWrite, remote.ScopeExec, remote.ScopeServers)
		if !strings.Contains(ws.Descriptor().Root, "\x1b") {
			t.Fatalf("the served root is %q", ws.Descriptor().Root)
		}
		c.set(&o, ws)
		s, err := New(t.Context(), o)
		restore()
		said := warned.String()
		if err == nil {
			s.Close()
		}
		if (err != nil) != (c.refused != "") {
			t.Fatalf("%s: New: %v", c.name, err)
		}
		if err != nil {
			said = err.Error()
			if !strings.Contains(said, c.refused) || strings.Contains(said, "\n") {
				t.Errorf("%s: %q", c.name, said)
			}
		} else if !strings.Contains(said, "not starting the MCP servers") || strings.Contains(said, "\ndax: forged") {
			t.Errorf("%s: %q", c.name, said)
		}
		if strings.Contains(said, "\x1b") {
			t.Errorf("%s holds an escape: %q", c.name, said)
		}
	}
}

// --trust-mcp says each list it trusts: its servers, who offers them and
// for which project.
func TestTrustMCPSaysWhatItTrusts(t *testing.T) {
	var warned syncBuffer
	defer CaptureWarnings(&warned)()
	project := workspace.Descriptor{Kind: workspace.KindLocal, Root: "/src/p"}
	lists := []workspaceServers{
		{by: "the workspace", address: "a", hash: "h", servers: []MCPServer{{declared: "x"}, {declared: "w"}}},
		{from: "s", by: "the servers workspace s", address: "b", hash: "i", servers: []MCPServer{{declared: "y"}}},
	}
	file := filepath.Join(t.TempDir(), "dax", "mcp-trust.json")
	trustOffered(Options{MCPTrustFile: file, TrustMCP: true}, project, lists, &unreadTrust{})
	want := "dax: --trust-mcp trusts the MCP servers the workspace offers (w, x) for /src/p\n" +
		"dax: --trust-mcp trusts the MCP servers the servers workspace s offers (y) for /src/p\n"
	if got := warned.String(); got != want {
		t.Errorf("said %q, want %q", got, want)
	}
	warned.Reset()
	trustOffered(Options{NoMCPTrustFile: true, TrustMCP: true}, project, lists[1:], &unreadTrust{})
	if got := warned.String(); got != "dax: --trust-mcp trusts the MCP servers the servers workspace s offers (y) for this session\n" {
		t.Errorf("--bare said %q", got)
	}
}

// A trust file that is corrupt, or that another account could have written,
// trusts no offered list; --trust-mcp trusts the lists as they are, writes
// the file anew, and says the file's trust is gone. Either way the trouble is
// said once.
func TestATrustFileThatCannotBeReadTrustsNoOfferedList(t *testing.T) {
	project := workspace.Descriptor{Kind: workspace.KindLocal, Root: "/src/p"}
	list := workspaceServers{by: "the workspace", address: "a", hash: "h", servers: []MCPServer{{declared: "x"}}}
	entry := func(root, hash string) trustedOffered {
		return trustedOffered{Workspace: recordedWorkspace{Kind: workspace.KindLocal, Root: root}, Address: "a", Servers: hash}
	}
	for _, c := range []struct {
		name  string
		spoil func(t *testing.T, file string)
		said  string
	}{
		{"corrupt", func(t *testing.T, file string) { write(t, file, "{") }, "trusting nothing in it"},
		{"writable by others", func(t *testing.T, file string) {
			if err := os.Chmod(file, 0o666); err != nil {
				t.Fatal(err)
			}
		}, "writable by other users"},
	} {
		for _, trust := range []bool{false, true} {
			t.Run(c.name+map[bool]string{false: "", true: ", --trust-mcp"}[trust], func(t *testing.T) {
				var warned syncBuffer
				defer CaptureWarnings(&warned)()
				file := filepath.Join(t.TempDir(), "dax", "mcp-trust.json")
				if err := recordOffered(file, []trustedOffered{entry("/src/p", "h"), entry("/src/q", "h")}, nil); err != nil {
					t.Fatal(err)
				}
				c.spoil(t, file)
				o := Options{MCPTrustFile: file, TrustMCP: trust}
				// A project's servers beside it read the same file.
				var unread unreadTrust
				got := trustOffered(o, project, []workspaceServers{list}, &unread).lists[0].servers
				trusted([]MCPServer{{Name: "lint", Command: "lint", Project: true}}, project, false, file, trust, &unread)
				said := warned.String()
				if (len(got) == 1) != trust {
					t.Errorf("connected %v", got)
				}
				if n := strings.Count(said, c.said); n != 1 {
					t.Errorf("said %d times: %q", n, said)
				}
				if got := strings.Contains(said, "the trust it held is gone"); got != trust {
					t.Errorf("said %q", said)
				}
				if trust {
					kept, err := readTrust(file)
					if err != nil || len(kept.Offered) != 1 || kept.Offered[0] != entry("/src/p", "h") {
						t.Errorf("written anew as %+v, %v", kept, err)
					}
				}
			})
		}
	}
}

// Two entries of one project and workspace in a file each trust their list,
// and recording one replaces both.
func TestTwoEntriesOfOneKey(t *testing.T) {
	file := filepath.Join(t.TempDir(), "dax", "mcp-trust.json")
	project := workspace.Descriptor{Kind: workspace.KindLocal, Root: "/src/p"}
	entry := func(hash string) trustedOffered {
		return trustedOffered{Workspace: recordedWorkspace{Kind: project.Kind, Root: project.Root}, Address: "a", Servers: hash}
	}
	if err := updateTrust(file, nil, func(t *mcpTrustFile) { t.Offered = []trustedOffered{entry("h"), entry("i")} }); err != nil {
		t.Fatal(err)
	}
	for _, hash := range []string{"h", "i", "j"} {
		list := workspaceServers{by: "the workspace", address: "a", hash: hash, servers: []MCPServer{{declared: "x"}}}
		a, err := admitOffered(Options{MCPTrustFile: file}, project, []workspaceServers{list})
		if err != nil || (len(a.left) == 0) != (hash != "j") {
			t.Errorf("%s: left %v, %v", hash, a.left, err)
		}
	}
	if err := recordOffered(file, []trustedOffered{entry("j")}, nil); err != nil {
		t.Fatal(err)
	}
	if kept, err := readTrust(file); err != nil || len(kept.Offered) != 1 || kept.Offered[0] != entry("j") {
		t.Errorf("the trust file: %+v, %v", kept, err)
	}
}

// A server a box host offers that is none of its units needs trust, as any
// other workspace's does.
func TestABoxHostsOtherServersNeedTrust(t *testing.T) {
	var warned syncBuffer
	defer CaptureWarnings(&warned)()
	offer := append(boxUnits(json.RawMessage(confineBoxJSON)), "extra")
	o := confineOptions(t, confineBoxJSON, "", nil, offer)
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	names := toolNames(s)
	if !slices.Contains(names, "mcp__files__ping") || slices.Contains(names, "mcp__extra__ping") {
		t.Errorf("tools %v", names)
	}
	if said := warned.String(); !strings.Contains(said, "offers (extra), since you have not trusted this list") {
		t.Errorf("said %q", said)
	}
}

// A record that holds a name that is no server's is refused.
func TestARecordedNameThatIsNoServersIsAnError(t *testing.T) {
	// The name and the origin are quoted, since the record holds what it
	// was given.
	for raw, want := range map[string]string{
		`[{"from":"","name":"p","as":"p__x"}]`:  `holds "p__x", of the origin "",`,
		`[{"from":"a b","name":"P","as":"p"}]`:  `holds "P", of the origin "a b",`,
		`[{"from":"a\nb","name":"P","as":"p"}]`: `of the origin "a\nb",`,
	} {
		h := agentsession.Header{Extra: map[string]json.RawMessage{headerServerNames: json.RawMessage(raw)}}
		if got, err := recordedNames(h, nil); err == nil || !strings.Contains(err.Error(), "not a server's name") || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, %v; want %s in the error", raw, got, err, want)
		}
	}
}
