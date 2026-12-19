package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ChristopherDavenport/agentturn"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/ext/toolsearch"
	"github.com/ChristopherDavenport/dax/internal/config"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/offer"
)

// madePlace is a place as a maker states it: runtime, network and files, each
// made. edit changes it.
func madePlace(edit func(*workspace.Place)) workspace.Place {
	p := workspace.Place{
		Isolation: &workspace.Isolation{Source: workspace.SourceMade, Runtime: workspace.RuntimeRunsc},
		Network:   &workspace.Network{Source: workspace.SourceMade, Mode: workspace.NetworkNone},
		Files: &workspace.Files{Source: workspace.SourceMade, Mounts: []workspace.Mount{
			{Path: "/tmp", Access: workspace.AccessRW, Role: workspace.RoleTmp},
		}},
	}
	if edit != nil {
		edit(&p)
	}
	return p
}

// unitStatements are units a box place might offer, by name, one of which is
// qualified; "bare" has no statement.
func unitStatements() (map[string]workspace.Place, []string) {
	m := map[string]workspace.Place{
		"files": madePlace(nil),
		"weak":  madePlace(func(p *workspace.Place) { p.Isolation.Runtime = workspace.RuntimeRunc }),
		"open": madePlace(func(p *workspace.Place) {
			p.Network = &workspace.Network{Source: workspace.SourceMade, Mode: workspace.NetworkAllow, Hosts: []string{"api.github.com"}}
		}),
		"keyed": madePlace(func(p *workspace.Place) {
			p.Secrets = &workspace.Secrets{Source: workspace.SourceMade, Names: []string{"TOKEN"}}
		}),
		"tree": madePlace(func(p *workspace.Place) {
			p.Files.Mounts = append(p.Files.Mounts, workspace.Mount{Path: "/src", Access: workspace.AccessRW, Role: workspace.RoleProject})
		}),
		"nonet":   madePlace(func(p *workspace.Place) { p.Network = nil }),
		"nofiles": madePlace(func(p *workspace.Place) { p.Files = nil }),
		"noiso":   madePlace(func(p *workspace.Place) { p.Isolation = nil }),
	}
	names := []string{"bare"}
	for n := range m {
		names = append(names, n)
	}
	slices.Sort(names)
	return m, names
}

// startCounting is an offering whose starts of a server are counted.
type startCounting struct {
	*workspace.Offering
	starts atomic.Int32
}

func (c *startCounting) StartServer(ctx context.Context, name string, stderr io.Writer) (workspace.Process, error) {
	c.starts.Add(1)
	return c.Offering.StartServer(ctx, name, stderr)
}

// placeSession is a session over a box place this process serves: its
// workspace states place (nil for none), and it offers each of names as the
// test binary's MCP server, with statements' statements. trust is
// ExecutorOptions.TrustPlace.
func placeSession(t *testing.T, trust bool, place *workspace.Place, statements map[string]workspace.Place, names []string, mode string, edit func(*Options)) (*Session, *startCounting) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	local, err := workspace.NewLocal(dir, servedEnv())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { local.Close() })
	if err := os.MkdirAll(dir+"/src", 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, dir+"/src/a.go", "package a\n")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var offered []workspace.OfferedServer
	for _, n := range names {
		offered = append(offered, workspace.OfferedServer{Server: workspace.Server{Name: n},
			Command: workspace.Command{Args: []string{self}, Env: []string{"DAX_TEST_MCP_SERVER=1"}}})
	}
	of, err := workspace.Offer(local, offered)
	if err != nil {
		t.Fatal(err)
	}
	counted := &startCounting{Offering: of}
	b := newRemoteBoxServed(t, dir, counted, offer.ServeOptions{
		Name: "dax", Version: "box", Descriptor: workspace.Descriptor{Kind: workspace.KindContainer, Ref: "box", Root: "/work"},
		Place: place, ServerStatements: statements,
	})
	st, ct := mcp.NewInMemoryTransports()
	ss, err := b.srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	ex, err := ConnectExecutor(ctx, ct, ExecutorOptions{Name: "dax", Version: "test", TrustPlace: trust})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ex.Close() })
	o := remoteOptions(t, &scripted{}, ex)
	o.BoxConfine = mode
	// An executor that is not this program's place needs its servers trusted.
	o.TrustMCP = !trust
	if edit != nil {
		edit(&o)
	}
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, counted
}

// box.confine over the place dax serves reads each unit's and the workspace's
// statement, claims only what a statement qualifies, under the unit's final
// name, and starts nothing for it. No other connection's statement is read.
func TestBoxConfineByThePlacesStatements(t *testing.T) {
	statements, names := unitStatements()
	// The workspace's served statement, with what was observed in it beside
	// its made members.
	place := madePlace(nil)
	verdicts := func(t *testing.T, s *Session) map[string]agentturn.ToolAction {
		out := map[string]agentturn.ToolAction{}
		for _, n := range names {
			out[n] = would(t, s, "", "mcp__"+n+"__ping", `{}`)
		}
		out["go test"] = would(t, s, "", "bash", bashArgs("go test ./..."))
		out["write"] = would(t, s, "", "write", `{"path":"src/a.go","content":"x"}`)
		out["task write"] = would(t, s, "task", "write", `{"path":"src/a.go","content":"x"}`)
		out["write .git"] = would(t, s, "", "write", `{"path":".git/config","content":"x"}`)
		return out
	}
	// want is every call asked but those named.
	want := func(allowed ...string) map[string]agentturn.ToolAction {
		out := map[string]agentturn.ToolAction{}
		for _, n := range append([]string{"go test", "write", "task write", "write .git"}, names...) {
			out[n] = ask
		}
		for _, n := range allowed {
			out[n] = allow
		}
		return out
	}
	const rw = "dax: box.confine workspace does nothing here: this is an rw place, "
	const unknown = "dax: box.confine workspace does nothing here: the mode of this place is not known, "
	for _, tc := range []struct {
		name  string
		trust bool
		place *workspace.Place
		mode  string
		// placeMode is what the program says the place was made in, clone
		// when "none" is not set.
		placeMode workspace.MakeMode
		none      bool
		// said is the line at the start about the place's mode, "" for none.
		said string
		want map[string]agentturn.ToolAction
	}{
		{name: "units", trust: true, place: &place, mode: config.ConfineUnits, want: want("files")},
		{name: "workspace of a clone", trust: true, place: &place, mode: config.ConfineWorkspace, want: want("files", "go test", "write")},
		{name: "workspace of an rw place", trust: true, place: &place, mode: config.ConfineWorkspace, placeMode: workspace.ModeRW, said: rw, want: want("files")},
		{name: "workspace of a place of no said mode", trust: true, place: &place, mode: config.ConfineWorkspace, none: true, said: unknown, want: want("files")},
		{name: "workspace of a place of a mode there is not", trust: true, place: &place, mode: config.ConfineWorkspace, placeMode: "overlay", said: unknown, want: want("files")},
		{name: "units of an rw place", trust: true, place: &place, mode: config.ConfineUnits, placeMode: workspace.ModeRW, want: want("files")},
		{name: "workspace under runc", trust: true, mode: config.ConfineWorkspace, want: want("files"),
			place: ptr(madePlace(func(p *workspace.Place) { p.Isolation.Runtime = workspace.RuntimeRunc }))},
		{name: "workspace with network", trust: true, mode: config.ConfineWorkspace, want: want("files"),
			place: ptr(madePlace(func(p *workspace.Place) {
				p.Network = &workspace.Network{Source: workspace.SourceMade, Mode: workspace.NetworkAllow, Hosts: []string{"example.com"}}
			}))},
		{name: "workspace that states nothing", trust: true, mode: config.ConfineWorkspace, want: want("files")},
		{name: "off", trust: true, place: &place, mode: config.ConfineOff, want: want()},
		{name: "a place not trusted is not read", place: &place, mode: config.ConfineWorkspace, want: want()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var warned syncBuffer
			restore := CaptureWarnings(&warned)
			defer restore()
			s, counted := placeSession(t, tc.trust, tc.place, statements, names, tc.mode, func(o *Options) {
				// With tool_search no server starts until it is loaded.
				o.Extensions = append(o.Extensions, toolsearch.New())
				made := tc.placeMode
				if made == "" && !tc.none {
					made = workspace.ModeClone
				}
				o.Executor.SetPlaceMode(made)
			})
			if tc.said == "" && strings.Contains(warned.String(), "box.confine workspace does nothing") {
				t.Errorf("warned %q of the place's mode", warned.String())
			}
			if tc.said != "" && strings.Count(warned.String(), tc.said) != 1 {
				t.Errorf("warned %q, want %q once", warned.String(), tc.said)
			}
			for k, got := range verdicts(t, s) {
				if got != tc.want[k] {
					t.Errorf("%s: %v, want %v", k, got, tc.want[k])
				}
			}
			if n := counted.starts.Load(); n != 0 {
				t.Errorf("%d starts for the claim", n)
			}
			const bare = "dax: box.confine: the unit bare's place statement is not read, so its tools ask as without it: it says none\n"
			if read := tc.trust && tc.mode != config.ConfineOff; strings.Contains(warned.String(), bare) != read {
				t.Errorf("warned %q, want the unit with no statement said: %v", warned.String(), read)
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }

// A configured server and a unit of one declared name end as two names: the
// configured server's tools are not claimed, and the unit's, renamed, are.
func TestAConfiguredServerAndAPlacesUnitOfOneNameAreTwo(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	statements := map[string]workspace.Place{"files": madePlace(nil)}
	s, _ := placeSession(t, true, nil, statements, []string{"files"}, config.ConfineUnits, func(o *Options) {
		o.MCP = []MCPServer{{Name: "files", Command: os.Args[0], Host: true}}
	})
	if got := would(t, s, "", "mcp__files__ping", `{}`); got != ask {
		t.Errorf("the configured server's tool: %v, want ask", got)
	}
	if got := would(t, s, "", "mcp__files-ws__ping", `{}`); got != allow {
		t.Errorf("the unit's tool: %v, want allow: it is claimed under its final name", got)
	}
}

// An executor that answers as a box host did is an ordinary executor: nothing
// of its box is claimed, its units' servers need trust like any other's, and
// nothing it says is a made fact of the session's place.
func TestAnExecutorThatSaysItIsABoxIsAnOrdinaryExecutor(t *testing.T) {
	const answer = `{"profile":"default","units":[
		{"name":"workspace","kind":"workspace","runtime":"runsc","files":"project rw","internet":"off","guard":"on: .git read-only","place":{"isolation":{"source":"made","runtime":"runsc"},"network":{"source":"made","mode":"none"}}},
		{"name":"files","kind":"mcp","runtime":"runsc","files":"none","internet":"off","place":{"isolation":{"source":"made","runtime":"runsc"},"network":{"source":"made","mode":"none"},"files":{"source":"made","mounts":[]}}}]}`
	for _, mode := range []string{config.ConfineUnits, config.ConfineWorkspace} {
		for _, trust := range []bool{false, true} {
			t.Run(mode+map[bool]string{false: "", true: ", --trust-mcp"}[trust], func(t *testing.T) {
				ctx := context.Background()
				var warned syncBuffer
				defer CaptureWarnings(&warned)()
				dir := t.TempDir()
				local, err := workspace.NewLocal(dir, servedEnv())
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { local.Close() })
				self, err := os.Executable()
				if err != nil {
					t.Fatal(err)
				}
				of, err := workspace.Offer(local, []workspace.OfferedServer{{Server: workspace.Server{Name: "files"},
					Command: workspace.Command{Args: []string{self}, Env: []string{"DAX_TEST_MCP_SERVER=1"}}}})
				if err != nil {
					t.Fatal(err)
				}
				// Its served statements say what a box place's would.
				place := madePlace(nil)
				b := newRemoteBoxServed(t, dir, of, offer.ServeOptions{
					Name: "dax", Version: "box", Descriptor: workspace.Descriptor{Kind: workspace.KindContainer, Ref: "box", Root: "/work"},
					Place: &place, ServerStatements: map[string]workspace.Place{"files": madePlace(nil)},
				})
				st, ct := mcp.NewInMemoryTransports()
				ss, err := b.srv.Connect(ctx, st, nil)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { ss.Close() })
				ex, err := connectExecutor(ctx, dialOnce(boxHostAnswer{Transport: ct, box: json.RawMessage(answer)}), connect.ConnectOptions{Name: "dax", Version: "test"})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { ex.Close() })
				if len(ex.r.Box()) == 0 {
					t.Fatal("the executor gave no box")
				}
				ex.SetPlaceMode(workspace.ModeClone)
				o := remoteOptions(t, &scripted{}, ex)
				o.BoxConfine, o.TrustMCP = mode, trust
				s, err := New(ctx, o)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { s.Close() })
				if got := slices.Contains(toolNames(s), "mcp__files__ping"); got != trust {
					t.Errorf("the unit's tool is offered: %v, want %v", got, trust)
				}
				if got := strings.Contains(warned.String(), "not starting the MCP servers"); got == trust {
					t.Errorf("said %q", warned.String())
				}
				for name, args := range map[string]string{"mcp__files__ping": `{}`, "bash": bashArgs("go test ./..."), "write": `{"path":"a.go","content":"x"}`} {
					if got := would(t, s, "", name, args); got != ask {
						t.Errorf("%s: %v, want ask", name, got)
					}
				}
				if p := s.place; p.Isolation != nil || p.Network != nil || p.Files != nil || p.Secrets != nil || p.Limits != nil || len(p.Notes) != 0 {
					t.Errorf("the session's place holds made members: %+v", p)
				}
			})
		}
	}
}

// An envelope is judged by its statement: a member the claim needs that is
// absent or not made refuses.
func TestAStatedEnvelopeNeedsMadeMembers(t *testing.T) {
	const observed = workspace.SourceObserved
	for _, tc := range []struct {
		name string
		edit func(*workspace.Place)
		want []bool // sandboxed, off the internet, no secrets, contained
	}{
		{name: "made", want: []bool{true, true, true, true}},
		{name: "kata", edit: func(p *workspace.Place) { p.Isolation.Runtime = workspace.RuntimeKata }, want: []bool{true, true, true, true}},
		{name: "runc", edit: func(p *workspace.Place) { p.Isolation.Runtime = workspace.RuntimeRunc }, want: []bool{false, true, true, true}},
		{name: "no runtime", edit: func(p *workspace.Place) { p.Isolation.Runtime = workspace.RuntimeNone }, want: []bool{false, true, true, true}},
		{name: "isolation observed", edit: func(p *workspace.Place) { p.Isolation.Source = observed }, want: []bool{false, true, true, true}},
		{name: "no isolation", edit: func(p *workspace.Place) { p.Isolation = nil }, want: []bool{false, true, true, true}},
		{name: "network observed", edit: func(p *workspace.Place) { p.Network.Source = observed }, want: []bool{true, false, true, true}},
		{name: "network internal", edit: func(p *workspace.Place) { p.Network.Mode = workspace.NetworkInternal }, want: []bool{true, true, true, true}},
		{name: "network allow", edit: func(p *workspace.Place) { p.Network.Mode = workspace.NetworkAllow }, want: []bool{true, false, true, true}},
		{name: "no network", edit: func(p *workspace.Place) { p.Network = nil }, want: []bool{true, false, true, true}},
		{name: "files observed", edit: func(p *workspace.Place) { p.Files.Source = observed }, want: []bool{true, true, true, false}},
		{name: "no files", edit: func(p *workspace.Place) { p.Files = nil }, want: []bool{true, true, true, false}},
		{name: "secrets observed", edit: func(p *workspace.Place) { p.Secrets = &workspace.Secrets{Source: observed} }, want: []bool{true, true, false, true}},
	} {
		e := placeEnvelope("u", "mcp", ptr(madePlace(tc.edit)))
		if got := []bool{e.isSandboxed(), e.offInternet(), e.noSecrets(), e.contained()}; !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// failingStart is an offering whose servers do not start, saying nothing the
// wire carries.
type failingStart struct {
	workspace.Starter
	mu     sync.Mutex
	starts int
}

func (f *failingStart) Servers(context.Context) ([]workspace.Server, error) {
	return []workspace.Server{{Name: "p", Description: "the test server"}}, nil
}

func (f *failingStart) StartServer(context.Context, string, io.Writer) (workspace.Process, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts++
	return nil, fs.ErrPermission
}

// The cause of a start that failed, which the wire does not carry, reaches the
// model and the person when the program serves the executor itself.
func TestAFailedStartInProcessSaysItsCause(t *testing.T) {
	// stale holds a cause from before the start, and records none for it.
	var taken atomic.Bool
	stale := func(string) error {
		if taken.Swap(true) {
			return nil
		}
		return errors.New("an old cause")
	}
	// recorded gives a cause once a start has failed, as the units do.
	var asked atomic.Int32
	recorded := func(name string) error {
		if asked.Add(1)%2 == 1 {
			return nil
		}
		return errors.New("unit " + name + ": secret TOKEN: env:TOKEN: not set")
	}
	for _, tc := range []struct {
		name    string
		failure func(string) error
		want    string
		not     string
	}{
		{name: "with none", want: "did not start: "},
		{name: "with the cause", failure: recorded, want: "unit p: secret TOKEN: env:TOKEN: not set"},
		{name: "a cause from before", failure: stale, want: "did not start: ", not: "an old cause"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			var warned syncBuffer
			defer CaptureWarnings(&warned)()
			dir := t.TempDir()
			local, err := workspace.NewLocal(dir, servedEnv())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { local.Close() })
			b := newRemoteBoxOver(t, dir, &failingStart{Starter: local}, workspace.Descriptor{Kind: workspace.KindContainer, Ref: "box", Root: "/work"})
			st, ct := mcp.NewInMemoryTransports()
			ss, err := b.srv.Connect(ctx, st, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { ss.Close() })
			ex, err := ConnectExecutor(ctx, ct, ExecutorOptions{Name: "dax", Version: "test", TrustPlace: true, ServerFailure: tc.failure})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { ex.Close() })
			o := remoteOptions(t, &scripted{}, ex)
			o.Extensions = append(o.Extensions, toolsearch.New())
			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			out, err := load(ctx, s, "select:mcp__p__ping")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("the load: %q, %v, want %q", out, err, tc.want)
			}
			said := waitFor(t, &warned, "loading it again tries again")
			if !strings.Contains(said, tc.want) {
				t.Errorf("said %q, want %q", said, tc.want)
			}
			if tc.not != "" && (strings.Contains(said, tc.not) || strings.Contains(err.Error(), tc.not)) {
				t.Errorf("said %q and %v, want no %q", said, err, tc.not)
			}
		})
	}
}
