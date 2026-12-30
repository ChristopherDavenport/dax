package dax

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses/echo"
	wsbox "github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/offer"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/boxplace"
	"github.com/ChristopherDavenport/dax/internal/config"
	"github.com/ChristopherDavenport/dax/tool"
)

// testPlaceDescriptor is the made place's descriptor: a container, its ref the
// image's digest, which dax execute serves as --ref.
var testPlaceDescriptor = workspace.Descriptor{
	Kind:     workspace.KindContainer,
	Ref:      "sha256:" + strings.Repeat("a", 64),
	Instance: "abc",
	Root:     "/work",
}

// fakePlaces is the place maker under a box server: Make makes the one place
// over dir, whose offering serves dir, and Return records the place it
// returns. Its other methods are the embedded maker's, which nothing here
// calls.
type fakePlaces struct {
	workspace.Maker
	dir string
	// root is the descriptor's root where it is not testPlaceDescriptor's:
	// an offering run for it serves that directory.
	root string

	mu       sync.Mutex
	returned []string
}

func (f *fakePlaces) Make(context.Context, workspace.MakeRequest) (workspace.Made, error) {
	d := testPlaceDescriptor
	if f.root != "" {
		d.Root = f.root
	}
	return workspace.Made{ID: "place-1", Workdir: f.dir, Descriptor: d}, nil
}

func (f *fakePlaces) Sweep(context.Context) ([]workspace.Swept, error) { return nil, nil }

func (f *fakePlaces) Return(_ context.Context, id string) (workspace.Returned, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.returned = append(f.returned, id)
	return workspace.Returned{}, nil
}

func (f *fakePlaces) Abandon(context.Context, string) (workspace.Returned, error) {
	return workspace.Returned{}, nil
}

// The command a box's place is run by, workspace-mcp's box server's, is one dax
// takes, and what it serves is what the box relays: a make checks every
// tool's definition, the read tool's limit among them, so a session's
// max_read_bytes over the default makes a place too.
func TestThePlacesOfferingIsDaxWorkspaceMCPServe(t *testing.T) {
	t.Parallel()
	for _, maxRead := range []int64{0, 1 << 20, 4 << 20} {
		t.Run(fmt.Sprint(maxRead), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("from the place"), 0o644); err != nil {
				t.Fatal(err)
			}
			p := program{name: "dax", ext: []extension.Extension{stray}}
			sets, err := agent.ServedSets(p.servedExtensions, nil)
			if err != nil {
				t.Fatal(err)
			}
			// The place's program is this test binary as dax, which TestMain
			// gives the same extension.
			var stderr lockedBuffer
			dial := func(_ context.Context, argv []string) (mcp.Transport, error) {
				if argv[0] != boxplace.OfferPath {
					return nil, fmt.Errorf("the offering is %q", argv[0])
				}
				cmd := asDax(ctx, argv[1:]...)
				cmd.Stderr = &stderr
				return &mcp.CommandTransport{Command: cmd}, nil
			}
			box, err := wsbox.NewServer(wsbox.Options{
				Name: "dax", Version: "test",
				Maker:    &fakePlaces{dir: dir, root: dir},
				ExecArgv: func(_ context.Context, _ string, argv []string) ([]string, error) { return argv, nil },
				Request:  workspace.MakeRequest{Location: dir},
				Offer: func(made workspace.Made) []string {
					argv := []string{boxplace.OfferPath, boxplace.Word, "serve", "--dir", made.Descriptor.Root, "--processes", "--observe"}
					if maxRead > 0 {
						argv = append(argv, "--max-read", strconv.FormatInt(maxRead, 10))
					}
					return argv
				},
				Sets:         sets,
				MaxReadBytes: maxRead,
				Dial:         dial,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := box.Close(); err != nil {
					t.Errorf("closing the box server: %v", err)
				}
			}()
			st, ct := mcp.NewInMemoryTransports()
			if _, err := box.Connect(ctx, st); err != nil {
				t.Fatal(err)
			}
			ex, err := agent.OpenWorkspace(ctx, boxWorkspace(ct, boxAskedSets), agent.Client{Name: "dax", Version: "test", MaxReadBytes: maxRead})
			if err != nil {
				t.Fatal(err)
			}
			defer ex.Close()
			var out strings.Builder
			if _, err := startPlace(ctx, connect.NewBox(ex), config.BoxSettings{Mode: config.BoxModeClone, Lifetime: config.BoxLifetimeSession}, &out); err != nil {
				t.Fatalf("startPlace: %v\nthe offering said: %s", err, stderr.String())
			}
			if b, err := fs.ReadFile(ex.Workspace().FS(), "hello.txt"); err != nil || string(b) != "from the place" {
				t.Errorf("the place's file reads %q, %v", b, err)
			}
		})
	}
}

// TestTheSessionGoesByThePlacesIdentity is a box server built as --box builds
// it, over a fake maker and served in process. Until the place is made the
// executor names the box; after startPlace and Adopt it names the place as
// dax execute named it (its kind, ref, instance and root), with the project as
// its ref, and its tools read the place's files. The session's tools hide the
// lifecycle tools, and the place is returned at the end.
func TestTheSessionGoesByThePlacesIdentity(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	const project = "app"
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("from the place"), 0o644); err != nil {
		t.Fatal(err)
	}
	local, err := workspace.NewLocal(dir, tool.DefaultEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { local.Close() })
	sets, err := agent.ServedSets(func(maxRead int64) ([]extension.Extension, error) {
		return []extension.Extension{coding.New(maxRead)}, nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The place's offering: dax execute's sets over the place's directory,
	// named as the place's descriptor and project.
	dial := func(context.Context, []string) (mcp.Transport, error) {
		srv, err := offer.NewServer(offer.ServeOptions{Name: "dax", Version: "test", Descriptor: testPlaceDescriptor, Project: project, Processes: true},
			toolset.Env{Workspace: local}, sets...)
		if err != nil {
			return nil, err
		}
		t.Cleanup(func() { srv.Close() })
		st, ct := mcp.NewInMemoryTransports()
		if _, err := srv.Connect(ctx, st, nil); err != nil {
			return nil, err
		}
		return ct, nil
	}
	places := &fakePlaces{dir: dir}
	box, err := wsbox.NewServer(wsbox.Options{
		Name: "dax", Version: "test",
		Maker:    places,
		ExecArgv: func(_ context.Context, _ string, argv []string) ([]string, error) { return argv, nil },
		Request:  workspace.MakeRequest{Location: dir},
		Offer:    func(workspace.Made) []string { return []string{"dax", "execute"} },
		Sets:     sets,
		Dial:     dial,
	})
	if err != nil {
		t.Fatal(err)
	}
	st, ct := mcp.NewInMemoryTransports()
	if _, err := box.Connect(ctx, st); err != nil {
		t.Fatal(err)
	}
	ex, err := agent.OpenWorkspace(ctx, boxWorkspace(ct, boxAskedSets), testClient)
	if err != nil {
		t.Fatal(err)
	}
	if got := ex.Workspace().Descriptor(); got.Kind != "box" {
		t.Errorf("before the place is made the workspace is %+v, want the box's own", got)
	}

	lc := connect.NewBox(ex)
	var out strings.Builder
	placed, err := startPlace(ctx, lc, config.BoxSettings{Mode: config.BoxModeClone, Lifetime: config.BoxLifetimeSession}, &out)
	if err != nil {
		t.Fatalf("startPlace: %v", err)
	}
	ex.Adopt(placeDescriptor(placed), project)

	got := ex.Workspace().Descriptor()
	if got.Kind != workspace.KindContainer || got.Ref != project || got.Instance != testPlaceDescriptor.Instance || got.Root != testPlaceDescriptor.Root {
		t.Errorf("the workspace is %+v, want kind container, ref %q (the project), instance %q, root %q", got, project, testPlaceDescriptor.Instance, testPlaceDescriptor.Root)
	}
	if want := testPlaceDescriptor.Ref; placeDescriptor(placed).Ref != want {
		t.Errorf("placeDescriptor's ref is %q, want the image digest %q", placeDescriptor(placed).Ref, want)
	}
	b, err := fs.ReadFile(ex.Workspace().FS(), "hello.txt")
	if err != nil {
		t.Fatalf("reading the place's file: %v", err)
	}
	if string(b) != "from the place" {
		t.Errorf("the place's file reads %q", b)
	}

	s, err := agent.New(ctx, agent.Options{Model: "echo", Streamer: &echo.Adapter{}, Dir: dir, Root: filepath.Join(t.TempDir(), "sessions"), UserDir: t.TempDir(), Executor: ex})
	if err != nil {
		t.Fatalf("the session did not start: %v", err)
	}
	var names []string
	for _, tl := range s.Tools() {
		names = append(names, tl.Name)
	}
	for _, n := range []string{"make", "return", "abandon", "sweep"} {
		if slices.Contains(names, n) {
			t.Errorf("the session offers the lifecycle tool %s: %v", n, names)
		}
	}
	if err := s.Close(); err != nil {
		t.Errorf("closing the session: %v", err)
	}

	var end strings.Builder
	endPlace(ctx, lc, placed.ID, &placeEnd{}, false, &end)
	places.mu.Lock()
	returned := slices.Clone(places.returned)
	places.mu.Unlock()
	if !slices.Equal(returned, []string{"place-1"}) {
		t.Errorf("the place maker's Return saw %q, want place-1; endPlace said %q", returned, end.String())
	}
	if err := ex.Close(); err != nil {
		t.Errorf("closing the executor: %v", err)
	}
	if err := box.Close(); err != nil {
		t.Errorf("closing the box server: %v", err)
	}
}
