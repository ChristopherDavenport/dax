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

	"github.com/ChristopherDavenport/dax/internal/boxconfig"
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
		groups         bool
		wantRW         bool
		wantPersistent bool
	}{
		{name: "clone, not persistent", mode: agentworkspace.ModeClone},
		{name: "clone, the host config allows groups", mode: agentworkspace.ModeClone, groups: true},
		{name: "rw", mode: agentworkspace.ModeRW, wantRW: true},
		{name: "clone, persistent", mode: agentworkspace.ModeClone, persistent: true, wantPersistent: true},
		{name: "rw, persistent", mode: agentworkspace.ModeRW, persistent: true, wantRW: true, wantPersistent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := Options{Mode: tc.mode, Persistent: tc.persistent, Project: "app", Host: boxconfig.HostConfig{Groups: tc.groups}}
			s := ServerSettings{Name: "dax", Version: "v1", Sets: sets, MaxReadBytes: 4096}
			got := serverOptions(fakeServerMaker{}, req, o, s)

			if want := (box.Allow{RW: tc.wantRW, Persistent: tc.wantPersistent, Groups: tc.groups}); got.Allow != want {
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
	return agentworkspace.Made{ID: "place-1", Descriptor: agentworkspace.Descriptor{Instance: "c1"}}, true, nil
}

// The advice for a persistent place another dax made is something the user
// can do: copy that dax out of the container and run it.
func TestTheAdviceForAnotherDaxsPlace(t *testing.T) {
	const older = "box: the persistent place place-1 was made by an older dax, whose tools are not this one's. To keep its work, copy that dax out with `docker exec c1 cat /usr/local/bin/workspace-offer > <file> && chmod +x <file>`, write a config file holding only {\"box\":{\"lifetime\":\"persistent\",\"mode\":\"rw\"}}, run `<file> --config <that file> --box` in this directory, then /return or /abandon the place there. Nothing in the place was changed. If that fails, see docs/sandbox.md."
	if got := anotherDax("dax", "place-1", "c1", "", agentworkspace.ModeRW, nil).Error(); got != older {
		t.Errorf("an older dax:\n%s\nwant\n%s", got, older)
	}
	cause := errors.New("make place: the place's offering's tool \"read\" is not the one this server relays")
	got := anotherDax("dax", "place-1", "", "v0.0.80", "", cause)
	for _, want := range []string{"made by dax v0.0.80, whose", "docker exec <the place's container> cat ", `"mode":"clone"}}`, "see docs/sandbox.md. The cause: make place: "} {
		if !strings.Contains(got.Error(), want) {
			t.Errorf("%q does not say %q", got, want)
		}
	}
	if !errors.Is(got, cause) {
		t.Errorf("the cause is lost: %v", got)
	}
}

// A persistent place keeps the binary of the dax that made it mounted, so
// after an upgrade its offering may have no workspace-mcp command: it is
// refused with the advice. Another version that has the command is taken,
// and a make that then fails is explained by it; one of this version, or one
// whose version nothing learned, is not.
func TestAPersistentPlaceOfAnotherDax(t *testing.T) {
	failed := errors.New("make place: it did not serve")
	for _, tc := range []struct {
		name    string
		out     string
		err     error
		refused bool
		by      string // who Explain says made it; "" leaves the error alone
	}{
		{name: "this dax's", out: "dax workspace-mcp v1\n"},
		{name: "another version's", out: "WARNING: something of docker's\ndax workspace-mcp v0.9\n", by: "dax v0.9"},
		{name: "a version no terminal is given", out: "dax workspace-mcp \x1b[2J\n", by: "dax of another version"},
		{name: "an older dax's", out: "dax: unknown command \"workspace-mcp\" for \"dax\"\n", err: errors.New("exit status 1"), refused: true},
		{name: "a docker that failed", out: "Cannot connect to the Docker daemon", err: errors.New("exit status 1")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ran []string
			var learned FoundPlace
			var said []string
			o := Options{Found: &learned, Say: func(line string) { said = append(said, line) }, Run: func(_ context.Context, argv []string) ([]byte, error) {
				ran = argv
				return []byte(tc.out), tc.err
			}}
			got := serverOptions(foundMaker{}, agentworkspace.MakeRequest{Location: "/home/me/app"}, o, ServerSettings{Name: "dax", Version: "v1"})
			made, found, err := got.Persistent(t.Context(), "/home/me/app")
			if want := []string{"exec", "place-1", "false", OfferPath, "workspace-mcp", "version"}; !slices.Equal(ran, want) {
				t.Errorf("asked %q, want %q", ran, want)
			}
			if tc.refused {
				want := anotherDax("dax", "place-1", "c1", "", "", nil).Error()
				if found || made.ID != "" || err == nil || err.Error() != want {
					t.Errorf("Persistent = %+v, %v, %v; want %q", made, found, err, want)
				}
				return
			}
			if err != nil || !found || made.ID != "place-1" {
				t.Errorf("Persistent = %+v, %v, %v; want the place", made, found, err)
			}
			// Another version is said once, and only that.
			var line []string
			if tc.by != "" {
				line = []string{"box: the persistent place place-1 was made by " + tc.by + " and runs its tools and their safety checks, not this dax's: return or abandon it (/return or /abandon) and make a new one to get these"}
			}
			if !slices.Equal(said, line) {
				t.Errorf("said %q, want %q", said, line)
			}
			explained := learned.Explain(failed)
			switch {
			case tc.by == "" && explained != failed:
				t.Errorf("Explain = %v, want the error as it was", explained)
			case tc.by != "" && explained.Error() != anotherDax("dax", "place-1", "c1", strings.TrimPrefix(tc.by, "dax "), "", failed).Error():
				t.Errorf("Explain = %v, want it made by %s", explained, tc.by)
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
	argv     []string
}

// newPlaceMaker is a place maker over a fresh directory, whose offering serves
// the standard set there.
func newPlaceMaker(t *testing.T) *placeMaker { return newPlaceMakerWith(t) }

// newPlaceMakerWith is newPlaceMaker whose offering serves more sets than the
// standard one, as the place's program does when the box asks for them.
func newPlaceMakerWith(t *testing.T, more ...toolset.Builder) *placeMaker {
	t.Helper()
	dir := t.TempDir()
	ws, err := agentworkspace.NewLocal(dir, tools.DefaultEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	inner, err := offer.NewServer(offer.ServeOptions{Name: "place", Version: "test", Processes: true},
		toolset.Env{Workspace: ws, Files: tools.NewFiles(ws)}, append([]toolset.Builder{toolset.Standard()}, more...)...)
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

func (p *placeMaker) ExecArgv(_ context.Context, id string, req checkout.ExecRequest) ([]string, error) {
	p.mu.Lock()
	p.argv = append([]string(nil), req.Argv...)
	p.mu.Unlock()
	return []string{"inner", id}, nil
}

// lastArgv is the command the last place's program was asked to run as.
func (p *placeMaker) lastArgv() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.argv...)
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

// foundPlaceMaker is placeMaker with a running persistent place over every
// location, place-9.
type foundPlaceMaker struct{ *placeMaker }

func (p foundPlaceMaker) Persistent(context.Context, string) (agentworkspace.Made, bool, error) {
	return agentworkspace.Made{ID: "place-9", Workdir: p.dir, Persistent: true, Descriptor: agentworkspace.Descriptor{Instance: "c9"}}, true, nil
}

// A make over a found place whose dax serves other tools fails through the
// box server and its client, and Explain says what to do with the
// place, the cause after it.
func TestAMakeOverAnotherDaxsPlaceSaysWhatToDo(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	p := foundPlaceMaker{newPlaceMaker(t)}
	var learned FoundPlace
	o := Options{Mode: agentworkspace.ModeClone, Persistent: true, Found: &learned, Run: func(context.Context, []string) ([]byte, error) {
		return []byte("dax workspace-mcp v0\n"), nil
	}}
	// The server relays a read tool at a limit the place's offering, which
	// keeps the default, does not serve.
	bo := serverOptions(p, agentworkspace.MakeRequest{Location: p.dir}, o,
		ServerSettings{Name: "dax", Version: "v1", Sets: []toolset.Builder{toolset.Standard()}, MaxReadBytes: 4 << 20})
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
	_, err = connect.NewBox(r).Make(ctx, connect.BoxMake{Mode: agentworkspace.ModeClone, Persistent: true})
	if err == nil {
		t.Fatal("the make succeeded")
	}
	got := learned.Explain(err).Error()
	for _, want := range []string{"the persistent place place-9 was made by dax v0,", "docker exec c9 cat ", "The cause: ", err.Error()} {
		if !strings.Contains(got, want) {
			t.Errorf("Explain = %q, want %q", got, want)
		}
	}
	if err := srv.Close(); err != nil {
		t.Errorf("closing the server: %v", err)
	}
}

// TestABoxServerIsDrivenByItsClient is the box server built by serverOptions
// and served in process, driven through connect.Box over a connected client: the
// sweep, a make, and a return that reaches the place maker's Return.
func TestABoxServerIsDrivenByItsClient(t *testing.T) {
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
	r, err := connect.Connect(ctx, ct, connect.ConnectOptions{Name: "harness", Version: "test", Sets: []string{box.PlacesSetID}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	l := connect.NewBox(r)
	if _, err := l.Sweep(ctx); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	made, err := l.Make(ctx, connect.BoxMake{Mode: agentworkspace.ModeClone})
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
