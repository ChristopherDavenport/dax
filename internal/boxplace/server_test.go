package boxplace

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/checkout"
	"github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/offer"
	"github.com/ChristopherDavenport/workspace-mcp/tools"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// fakeServerMaker is the part of the place maker a box server uses, with no
// docker. Its ExecArgv answers the place and the request it was given, and its
// Persistent finds no place. Its other methods are the embedded maker's, which
// a test of the options does not call.
type fakeServerMaker struct{ agentworkspace.Maker }

func (fakeServerMaker) ExecArgv(_ context.Context, id string, req checkout.ExecRequest) ([]string, error) {
	return append([]string{"exec", id, fmt.Sprint(req.Interactive)}, req.Argv...), nil
}

func (fakeServerMaker) Persistent(context.Context, string) (agentworkspace.Made, bool, error) {
	return agentworkspace.Made{}, false, nil
}

// serverMade is a made place over the location /home/me/app, with a host.
func serverMade() agentworkspace.Made {
	return agentworkspace.Made{Descriptor: agentworkspace.Descriptor{Kind: "container", Ref: "sha256:abc", Instance: "c1", Root: "/home/me/app", Host: "box.example"}}
}

func TestServerOptions(t *testing.T) {
	// The request a make starts from carries a mode and persistence the server
	// must not keep: a make chooses them.
	req := agentworkspace.MakeRequest{Location: "/home/me/app", Image: "img", Mode: agentworkspace.ModeRW, Persistent: true}
	sets := []toolset.Builder{toolset.Standard()}
	for _, tc := range []struct {
		name           string
		mode           agentworkspace.MakeMode
		persistent     bool
		wantRW         bool
		wantPersistent bool
	}{
		{name: "clone, not persistent", mode: agentworkspace.ModeClone},
		{name: "rw", mode: agentworkspace.ModeRW, wantRW: true},
		{name: "clone, persistent", mode: agentworkspace.ModeClone, persistent: true, wantPersistent: true},
		{name: "rw, persistent", mode: agentworkspace.ModeRW, persistent: true, wantRW: true, wantPersistent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := Options{Mode: tc.mode, Persistent: tc.persistent, Project: "app"}
			s := ServerSettings{Name: "dax", Version: "v1", Sets: sets, MaxReadBytes: 4096}
			got := serverOptions(fakeServerMaker{}, req, o, s)

			if want := (box.Allow{RW: tc.wantRW, Persistent: tc.wantPersistent}); got.Allow != want {
				t.Errorf("Allow = %+v, want %+v", got.Allow, want)
			}
			if got.Request.Mode != "" || got.Request.Persistent {
				t.Errorf("Request mode %q persistent %v, want none and false", got.Request.Mode, got.Request.Persistent)
			}
			if got.Request.Location != req.Location || got.Request.Image != req.Image {
				t.Errorf("Request = %+v, want the location and image of the plan", got.Request)
			}
			argv := got.Offer(serverMade())
			if want := OfferArgs(serverMade(), "app", 4096); !slices.Equal(argv, want) {
				t.Errorf("Offer = %q, want %q", argv, want)
			}
			if got.Name != "dax" || got.Version != "v1" || got.MaxReadBytes != 4096 {
				t.Errorf("name %q version %q max read %d, want dax, v1, 4096", got.Name, got.Version, got.MaxReadBytes)
			}
			if len(got.Sets) != 1 {
				t.Errorf("Sets has %d builders, want the one given", len(got.Sets))
			}
			exec, err := got.ExecArgv(context.Background(), "place-1", []string{"workspace-offer", "execute"})
			if err != nil {
				t.Fatal(err)
			}
			if want := []string{"exec", "place-1", "true", "workspace-offer", "execute"}; !slices.Equal(exec, want) {
				t.Errorf("ExecArgv = %q, want %q", exec, want)
			}
			if got.Persistent == nil {
				t.Error("Persistent is nil; the maker's lookup is not passed through")
			}
			if _, err := box.NewServer(got); err != nil {
				t.Errorf("box.NewServer over the options: %v", err)
			}
		})
	}
}

// TestOfferArgs is the box server's offering command: dax's workspace-mcp
// serve with the descriptor, --host and --project when there are any,
// --observe, the read limit when there is one, and no --place-json.
func TestOfferArgs(t *testing.T) {
	made := serverMade()
	noHost := serverMade()
	noHost.Descriptor.Host = ""
	base := []string{OfferPath, "workspace-mcp", "serve", "--dir=/home/me/app", "--processes", "--kind=container", "--ref=sha256:abc", "--instance=c1"}
	for _, tc := range []struct {
		name    string
		made    agentworkspace.Made
		project string
		maxRead int64
		want    []string // after base
	}{
		{name: "no host, no project", made: noHost, want: []string{"--observe"}},
		{name: "a project", made: noHost, project: "app", want: []string{"--project=app", "--observe"}},
		{name: "a host and a project", made: made, project: "app", want: []string{"--host=box.example", "--project=app", "--observe"}},
		{name: "a read limit", made: noHost, maxRead: 4096, want: []string{"--observe", "--max-read=4096"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := append(slices.Clone(base), tc.want...)
			if got := OfferArgs(tc.made, tc.project, tc.maxRead); !slices.Equal(got, want) {
				t.Errorf("OfferArgs =\n%q\nwant\n%q", got, want)
			}
		})
	}
}

// foundMaker is a place maker with a persistent place over every location.
type foundMaker struct{ fakeServerMaker }

func (foundMaker) Persistent(context.Context, string) (agentworkspace.Made, bool, error) {
	return agentworkspace.Made{ID: "place-1"}, true, nil
}

// A persistent place keeps the binary of the dax that made it mounted, so
// after an upgrade its offering may have no workspace-mcp command. It is
// refused, saying which dax ends it, and only that dax's answer refuses: any
// other failure is left to the offering's start.
func TestAPersistentPlaceOfAnOlderDaxIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name    string
		out     string
		err     error
		refused bool
	}{
		{name: "this dax's", out: "dax workspace-mcp v1\n"},
		{name: "an older dax's", out: "dax: unknown command \"workspace-mcp\" for \"dax\"\n", err: errors.New("exit status 1"), refused: true},
		{name: "a docker that failed", out: "Cannot connect to the Docker daemon", err: errors.New("exit status 1")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ran []string
			o := Options{Run: func(_ context.Context, argv []string) ([]byte, error) {
				ran = argv
				return []byte(tc.out), tc.err
			}}
			got := serverOptions(foundMaker{}, agentworkspace.MakeRequest{Location: "/home/me/app"}, o, ServerSettings{Name: "dax"})
			made, found, err := got.Persistent(t.Context(), "/home/me/app")
			if want := []string{"exec", "place-1", "false", OfferPath, "workspace-mcp", "version"}; !slices.Equal(ran, want) {
				t.Errorf("asked %q, want %q", ran, want)
			}
			if !tc.refused {
				if err != nil || !found || made.ID != "place-1" {
					t.Errorf("Persistent = %+v, %v, %v; want the place", made, found, err)
				}
				return
			}
			if found || made.ID != "" {
				t.Errorf("Persistent = %+v, %v; want no place", made, found)
			}
			for _, want := range []string{"place place-1 was made by an older dax", "return or abandon it", "of the dax that made it"} {
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("error = %v, want %q", err, want)
				}
			}
		})
	}
}

// placeMaker is a fake place maker over one directory: each Make makes a place
// whose work is that directory, and whose offering is an offer server over it,
// dialed in memory. It records what the server asks of it. Its methods the
// lifecycle test does not call are the embedded maker's, which are nil.
type placeMaker struct {
	agentworkspace.Maker
	dir   string
	inner *offer.Server

	mu       sync.Mutex
	made     []string
	returned []string
}

// newPlaceMaker is a place maker over a fresh directory, whose offering serves
// the standard set there.
func newPlaceMaker(t *testing.T) *placeMaker {
	t.Helper()
	dir := t.TempDir()
	ws, err := agentworkspace.NewLocal(dir, tools.DefaultEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	inner, err := offer.NewServer(offer.ServeOptions{Name: "place", Version: "test", Processes: true},
		toolset.Env{Workspace: ws, Files: tools.NewFiles(ws)}, toolset.Standard())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { inner.Close() })
	return &placeMaker{dir: dir, inner: inner}
}

func (p *placeMaker) Make(_ context.Context, req agentworkspace.MakeRequest) (agentworkspace.Made, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	id := fmt.Sprintf("place-%d", len(p.made)+1)
	p.made = append(p.made, id)
	return agentworkspace.Made{ID: id, Workdir: p.dir, Persistent: req.Persistent}, nil
}

func (p *placeMaker) Return(_ context.Context, id string) (agentworkspace.Returned, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.returned = append(p.returned, id)
	return agentworkspace.Returned{}, nil
}

func (p *placeMaker) Sweep(context.Context) ([]agentworkspace.Swept, error) { return nil, nil }

func (p *placeMaker) ExecArgv(_ context.Context, id string, _ checkout.ExecRequest) ([]string, error) {
	return []string{"inner", id}, nil
}

func (p *placeMaker) Persistent(context.Context, string) (agentworkspace.Made, bool, error) {
	return agentworkspace.Made{}, false, nil
}

// dial connects the place's offering in memory. Its argv names no process.
func (p *placeMaker) dial(_ context.Context, _ []string) (sdk.Transport, error) {
	st, ct := sdk.NewInMemoryTransports()
	if _, err := p.inner.Connect(context.Background(), st, nil); err != nil {
		return nil, err
	}
	return ct, nil
}

// TestTheLifecycleClientDrivesABoxServer is the box server built by serverOptions
// and served in process, driven through Lifecycle over a connected client: the
// sweep, a make, and a return that reaches the place maker's Return.
func TestTheLifecycleClientDrivesABoxServer(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	p := newPlaceMaker(t)
	bo := serverOptions(p, agentworkspace.MakeRequest{Location: p.dir}, Options{Mode: agentworkspace.ModeClone},
		ServerSettings{Name: "dax", Version: "test", Sets: []toolset.Builder{toolset.Standard()}})
	bo.Dial = p.dial
	srv, err := box.NewServer(bo)
	if err != nil {
		t.Fatal(err)
	}
	st, ct := sdk.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, st); err != nil {
		t.Fatal(err)
	}
	r, err := connect.Connect(ctx, ct, connect.ConnectOptions{Name: "harness", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	l := NewLifecycle(r)
	if _, err := l.Sweep(ctx); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	made, _, err := l.Make(ctx, agentworkspace.ModeClone, false)
	if err != nil {
		t.Fatalf("Make: %v", err)
	}
	if made.ID != "place-1" || made.Workdir != p.dir {
		t.Errorf("Make = %+v, want place-1 over %s", made, p.dir)
	}
	if _, err := l.Return(ctx); err != nil {
		t.Fatalf("Return: %v", err)
	}
	p.mu.Lock()
	returned := slices.Clone(p.returned)
	p.mu.Unlock()
	if !slices.Equal(returned, []string{"place-1"}) {
		t.Errorf("the place maker's Return saw %q, want place-1", returned)
	}
	if err := srv.Close(); err != nil {
		t.Errorf("closing the server: %v", err)
	}
}
