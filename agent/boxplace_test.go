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

	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/ext/toolsearch"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/handshake"
	"github.com/ChristopherDavenport/workspace-mcp/offer"
)

// codingExtension names dax-coding among a session's extensions.
const codingExtension = "dax-coding"

// boxHostAnswer is the client's end of a connection to an executor, with the
// handshake's answer given box under the executor's capability, as a
// box host's relay gives it.
type boxHostAnswer struct {
	mcp.Transport
	box json.RawMessage
}

func (b boxHostAnswer) Connect(ctx context.Context) (mcp.Connection, error) {
	c, err := b.Transport.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return boxHostConn{Connection: c, box: b.box}, nil
}

type boxHostConn struct {
	mcp.Connection
	box json.RawMessage
}

func (c boxHostConn) Read(ctx context.Context) (jsonrpc.Message, error) {
	m, err := c.Connection.Read(ctx)
	if r, ok := m.(*jsonrpc.Response); ok && len(r.Result) > 0 {
		var res map[string]any
		if json.Unmarshal(r.Result, &res) == nil {
			if caps, ok := res["capabilities"].(map[string]any); ok {
				if exp, ok := caps["experimental"].(map[string]any); ok {
					if x, ok := exp[handshake.Key].(map[string]any); ok {
						var box any
						json.Unmarshal(c.box, &box)
						x["box"] = box
						r.Result, _ = json.Marshal(res)
					}
				}
			}
		}
	}
	return m, err
}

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

// startCounting is an offering whose starts of a server are counted.
type startCounting struct {
	*workspace.Offering
	starts atomic.Int32
}

func (c *startCounting) StartServer(ctx context.Context, name string, stderr io.Writer) (workspace.Process, error) {
	c.starts.Add(1)
	return c.Offering.StartServer(ctx, name, stderr)
}

// placeOptions are the options of a session over a box place this process
// serves: its workspace states place (nil for none), and it offers each of
// names as the test binary's MCP server, with statements' statements. trust is
// Workspace.Made.
func placeOptions(t *testing.T, trust bool, place *workspace.Place, statements map[string]workspace.Place, names []string) (Options, *startCounting) {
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
	ex, err := OpenWorkspace(ctx, Workspace{Dial: transportDial(ct), Once: true, Made: trust}, testClient)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ex.Close() })
	o := remoteOptions(t, &scripted{}, ex)
	// An executor that is not this program's place needs its servers trusted.
	o.TrustMCP = !trust
	return o, counted
}

// placeSession is the session of placeOptions, edited.
func placeSession(t *testing.T, trust bool, place *workspace.Place, statements map[string]workspace.Place, names []string, edit func(*Options)) (*Session, *startCounting) {
	t.Helper()
	o, counted := placeOptions(t, trust, place, statements, names)
	if edit != nil {
		edit(&o)
	}
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, counted
}

// A server whose tools would be named as a unit's is refused, so a rule for
// a unit's tools is always the unit's.
func TestAServerCannotTakeAUnitsName(t *testing.T) {
	s, _ := placeSession(t, true, nil, nil, []string{"files"}, nil)
	for _, name := range []string{"files", "files_"} {
		if _, err := s.AddMCP(context.Background(), name, "server"); err == nil || !strings.Contains(err.Error(), "server files") {
			t.Errorf("/mcp add %s: %v", name, err)
		}
	}
	if !collidesWithOffered("files_", "files") || collidesWithOffered("files-x", "files") || collidesWithOffered("file", "files") {
		t.Error("collidesWithOffered")
	}
}

// An executor that answers as a box host did is an ordinary executor: its
// tools ask, its units' servers need trust like any other's, and nothing it
// says is a made fact of the session's place.
func TestAnExecutorThatSaysItIsABoxIsAnOrdinaryExecutor(t *testing.T) {
	const answer = `{"profile":"default","units":[
		{"name":"workspace","kind":"workspace","runtime":"runsc","files":"project rw","internet":"off","guard":"on: .git read-only","place":{"isolation":{"source":"made","runtime":"runsc"},"network":{"source":"made","mode":"none"}}},
		{"name":"files","kind":"mcp","runtime":"runsc","files":"none","internet":"off","place":{"isolation":{"source":"made","runtime":"runsc"},"network":{"source":"made","mode":"none"},"files":{"source":"made","mounts":[]}}}]}`
	for _, trust := range []bool{false, true} {
		t.Run(map[bool]string{false: "untrusted", true: "--trust-mcp"}[trust], func(t *testing.T) {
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
			o.TrustMCP = trust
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
				if got := would(t, s, name, args); got != ask {
					t.Errorf("%s: %v, want ask", name, got)
				}
			}
			if p := s.place; p.Isolation != nil || p.Network != nil || p.Files != nil || p.Secrets != nil || p.Limits != nil || len(p.Notes) != 0 {
				t.Errorf("the session's place holds made members: %+v", p)
			}
		})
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
			ex, err := OpenWorkspace(ctx, Workspace{Dial: transportDial(ct), Once: true, Made: true, ServerFailure: tc.failure}, testClient)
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
