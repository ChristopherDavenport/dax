package dax

// A box server over a fake place maker that keeps peers' places, for the tests of a
// created peer in a place of its own. Each place is a directory of its own and its
// offering an offer server over it, dialed in memory; a derived place is a copy of its
// source's directory, git repository included, and bringing its work is a fetch of
// its branch into another place under brought/<as>/.

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/ChristopherDavenport/workspace-mcp/offer"
	"github.com/ChristopherDavenport/workspace-mcp/tools"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type fakePeerPlace struct {
	id, dir, parent string
	state           workspace.DerivedState
	reason          string
	held            []workspace.BroughtRepo
	inner           *offer.Server
}

// The ids of the fake maker's places: the session's, and the first two derived from it.
const (
	mainPlace = "0000000000a1"
	p1        = "00000000b001"
	p2        = "00000000b002"
)

// peerFakeMaker is a place maker with the session's place and the places derived from it.
type peerFakeMaker struct {
	t    *testing.T
	root string

	mu       sync.Mutex
	n, mains int
	places   map[string]*fakePeerPlace
	order    []string
	// limit is how many places derived from one may be working or resting at
	// once; zero is four.
	limit int
	// refuse is how many of the next Reopens say the place is not resting.
	refuse int
	// dead are the places whose dax died holding them: a Sweep has them rest.
	dead map[string]bool
	// failReturn and failAbandon are how many of the next Returns and Abandons of
	// a derived place fail.
	failReturn, failAbandon int
	// slots is the most derived places the box's sessions hold at once; zero is its
	// default.
	slots int
	// found is the parent place a persistent make finds again, as a new process finds the
	// running persistent place of its location; "" finds none.
	found string
	// eco makes the parent place a Go module and the box derive its ecosystem checks.
	eco bool
	// runs are the places a plan ran over, in order.
	runs []string
	// onBring runs as a bring begins.
	onBring func()
}

func peerGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newPeerFakeMaker(t *testing.T) *peerFakeMaker {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &peerFakeMaker{t: t, root: root, places: map[string]*fakePeerPlace{}, dead: map[string]bool{}}
}

func (m *peerFakeMaker) newPlace(parent string, from string) *fakePeerPlace {
	var id string
	if from == "" {
		m.mains++
		id = fmt.Sprintf("%012x", 0xa0+m.mains)
	} else {
		m.n++
		id = fmt.Sprintf("%012x", 0xb000+m.n)
	}
	// Not named by the id: a place's directory is in what its session is told.
	dir := filepath.Join(m.root, fmt.Sprintf("tree-%d", len(m.order)))
	if from == "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			m.t.Fatal(err)
		}
		peerGit(m.t, dir, "init", "-q", "-b", "main")
		if err := os.WriteFile(filepath.Join(dir, "README"), []byte("the project\n"), 0o644); err != nil {
			m.t.Fatal(err)
		}
		if m.eco {
			if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.test/m\n"), 0o644); err != nil {
				m.t.Fatal(err)
			}
		}
		peerGit(m.t, dir, "add", ".")
		peerGit(m.t, dir, "commit", "-q", "-m", "init")
	} else {
		if out, err := exec.Command("cp", "-a", from, dir).CombinedOutput(); err != nil {
			m.t.Fatalf("copying the place: %v\n%s", err, out)
		}
	}
	ws, err := workspace.NewLocal(dir, tools.DefaultEnv(nil))
	if err != nil {
		m.t.Fatal(err)
	}
	inner, err := offer.NewServer(offer.ServeOptions{Name: "place", Version: "test", Processes: true, Descriptor: workspace.Descriptor{Kind: workspace.KindContainer, Ref: "sha256:fake", Instance: id, Root: dir}},
		toolset.Env{Workspace: ws, Files: tools.NewFiles(ws)}, toolset.Standard())
	if err != nil {
		m.t.Fatal(err)
	}
	m.t.Cleanup(func() { inner.Close(); ws.Close() })
	p := &fakePeerPlace{id: id, dir: dir, parent: parent, state: workspace.StateWorking, inner: inner}
	m.places[id] = p
	m.order = append(m.order, id)
	return p
}

func (m *peerFakeMaker) place(id string) *fakePeerPlace {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.places[id]
}

// dirOf is the directory of the place id.
func (m *peerFakeMaker) dirOf(id string) string { return m.place(id).dir }

func peerPlaceStatement() workspace.Place {
	return workspace.Place{Network: &workspace.Network{Source: workspace.SourceMade, Mode: workspace.NetworkNone}}
}

func (m *peerFakeMaker) made(p *fakePeerPlace) workspace.Made {
	workdir := p.dir
	if m.eco {
		// A place at its location, as the real maker's: only then are checks derived.
		workdir = ""
	}
	return workspace.Made{ID: p.id, Workdir: workdir, Descriptor: workspace.Descriptor{Kind: workspace.KindContainer, Ref: "sha256:fake", Instance: p.id, Root: p.dir}, Place: peerPlaceStatement()}
}

func (m *peerFakeMaker) Make(_ context.Context, _ workspace.MakeRequest) (workspace.Made, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.made(m.newPlace("", "")), nil
}

func (m *peerFakeMaker) Fetch(context.Context, string, workspace.FetchRequest) (workspace.FetchResult, error) {
	return workspace.FetchResult{}, nil
}

func (m *peerFakeMaker) Discards(context.Context, string) (workspace.DiscardList, error) {
	return workspace.DiscardList{}, nil
}

func (m *peerFakeMaker) Status(context.Context, string) (workspace.PlaceStatus, error) {
	return workspace.PlaceStatus{}, nil
}

// KeptRuns, Run and Tree make the maker a plan runner: a plan passes, and the place it
// ran over is recorded.
func (m *peerFakeMaker) KeptRuns() int { return 8 }

func (m *peerFakeMaker) Run(_ context.Context, from string, _ workspace.Plan) (workspace.RunResult, error) {
	m.mu.Lock()
	m.runs = append(m.runs, from)
	m.mu.Unlock()
	return workspace.RunResult{Run: workspace.StepResult{Ran: true, Commands: []workspace.CommandResult{{Ran: true}}}, Trees: []workspace.RepoTree{{Path: ".", Tree: "tree-" + from}}}, nil
}

func (m *peerFakeMaker) Tree(_ context.Context, from string) ([]workspace.RepoTree, error) {
	return []workspace.RepoTree{{Path: ".", Tree: "tree-" + from}}, nil
}

func (m *peerFakeMaker) ranOver() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.runs...)
}

func (m *peerFakeMaker) Sweep(context.Context) ([]workspace.Swept, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id := range m.dead {
		if p := m.places[id]; p.state == workspace.StateWorking {
			p.state = workspace.StateResting
		}
		delete(m.dead, id)
	}
	return nil, nil
}

func (m *peerFakeMaker) Persistent(context.Context, string) (workspace.Made, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.found != "" {
		return m.made(m.places[m.found]), true, nil
	}
	return workspace.Made{}, false, nil
}

// Derive copies the place from, as it stands, into a place of its own.
func (m *peerFakeMaker) Derive(_ context.Context, from string, _ workspace.DeriveRequest) (workspace.Made, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	src := m.places[from]
	if src == nil {
		return workspace.Made{}, workspace.ErrNotDerivable
	}
	live := 0
	for _, p := range m.places {
		if p.parent == from && (p.state == workspace.StateWorking || p.state == workspace.StateResting) {
			live++
		}
	}
	if max := cmp.Or(m.limit, 4); live >= max {
		return workspace.Made{}, workspace.ErrTooManyPlaces
	}
	return m.made(m.newPlace(from, src.dir)), nil
}

func (m *peerFakeMaker) Rest(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.places[id]; p != nil && p.state == workspace.StateWorking {
		p.state = workspace.StateResting
	}
	return nil
}

func (m *peerFakeMaker) Reopen(_ context.Context, id string) (workspace.Made, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.places[id]
	if p == nil {
		return workspace.Made{}, workspace.ErrPlaceGone
	}
	if m.refuse > 0 {
		m.refuse--
		return workspace.Made{}, fmt.Errorf("%w: not yet", workspace.ErrNotResting)
	}
	if p.state != workspace.StateResting {
		return workspace.Made{}, fmt.Errorf("%w: %s", workspace.ErrNotResting, p.state)
	}
	p.state = workspace.StateWorking
	return m.made(p), nil
}

func (m *peerFakeMaker) Drop(_ context.Context, id string) (workspace.Dropped, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.places[id]
	if p == nil || p.state == workspace.StateGone {
		return workspace.Dropped{}, workspace.ErrPlaceGone
	}
	d := workspace.Dropped{ID: id, State: p.state, Held: p.held}
	p.state, p.reason, p.held = workspace.StateGone, "dropped", nil
	return d, nil
}

func (m *peerFakeMaker) Derived(_ context.Context, parent string) (out []workspace.DerivedChild, _ error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range m.order {
		if p := m.places[id]; p.parent == parent {
			out = append(out, workspace.DerivedChild{ID: id, State: p.state, Reason: p.reason, Held: p.held})
		}
	}
	return out, nil
}

// Return of a derived place commits what it left uncommitted and holds its branch; of
// another it lands the branch.
func (m *peerFakeMaker) Return(_ context.Context, id string) (workspace.Returned, error) {
	p := m.place(id)
	if p == nil {
		return workspace.Returned{}, workspace.ErrPlaceGone
	}
	m.mu.Lock()
	fail := p.parent != "" && m.failReturn > 0
	if fail {
		m.failReturn--
	}
	m.mu.Unlock()
	if fail {
		return workspace.Returned{}, fmt.Errorf("checkout: the work tree is busy")
	}
	if p.parent == "" {
		return workspace.Returned{Repos: []workspace.ReturnedRepo{{Path: ".", Branch: "dax/main", Head: peerGit(m.t, p.dir, "rev-parse", "HEAD"), Commits: 1, Tree: peerGit(m.t, p.dir, "rev-parse", "HEAD^{tree}")}}}, nil
	}
	if peerGit(m.t, p.dir, "status", "--porcelain") != "" {
		peerGit(m.t, p.dir, "add", "-A")
		peerGit(m.t, p.dir, "commit", "-q", "-m", "work left uncommitted, committed for the peer")
	}
	oid := peerGit(m.t, p.dir, "rev-parse", "HEAD")
	m.mu.Lock()
	defer m.mu.Unlock()
	p.state = workspace.StateHeld
	p.held = []workspace.BroughtRepo{{Path: ".", Refs: []workspace.BroughtRef{{Name: "refs/returned/heads/main", OID: oid}}}}
	return workspace.Returned{Repos: []workspace.ReturnedRepo{{Path: ".", Head: oid, Held: true}}}, nil
}

func (m *peerFakeMaker) Abandon(_ context.Context, id string) (workspace.Returned, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.places[id]; p != nil && p.parent != "" {
		if m.failAbandon > 0 {
			m.failAbandon--
			return workspace.Returned{}, fmt.Errorf("checkout: the container would not stop")
		}
		p.state, p.reason, p.held = workspace.StateGone, "abandoned", nil
	}
	return workspace.Returned{}, nil
}

// BringAs fetches the held branch of the derived place from into the place into, as
// refs/heads/brought/<as>/main, and ends from.
func (m *peerFakeMaker) BringAs(_ context.Context, into, from, as string) (workspace.Brought, error) {
	if m.onBring != nil {
		m.onBring()
	}
	m.mu.Lock()
	child, target := m.places[from], m.places[into]
	if child == nil || target == nil || child.state != workspace.StateHeld {
		m.mu.Unlock()
		return workspace.Brought{}, fmt.Errorf("checkout: place %s is not a returned derived place", from)
	}
	child.state, child.reason = workspace.StateGone, "brought"
	m.mu.Unlock()
	ref := "refs/heads/brought/" + as + "/main"
	peerGit(m.t, target.dir, "fetch", "-q", child.dir, "main:"+ref)
	oid := peerGit(m.t, target.dir, "rev-parse", ref)
	return workspace.Brought{Repos: []workspace.BroughtRepo{{Path: ".", Refs: []workspace.BroughtRef{{Name: ref, OID: oid}}}}}, nil
}

// boxOver is a box server over the fake maker, whose places' offerings are dialed in
// memory.
func boxOver(t *testing.T, m *peerFakeMaker) *box.Server {
	t.Helper()
	return boxOverIn(t, m, "")
}

// boxOverIn is boxOver with a state directory, which lets a make choose a persistent
// place.
func boxOverIn(t *testing.T, m *peerFakeMaker, stateDir string) *box.Server {
	t.Helper()
	opts := box.Options{
		StateDir: stateDir, MaxDerived: m.slots,
		Name: "dax", Version: "test", Maker: m,
		ExecArgv: func(_ context.Context, id string, _ []string) ([]string, error) {
			return []string{"inner", id}, nil
		},
		Persistent: m.Persistent,
		KeptRuns:   m.KeptRuns(),
		Request:    workspace.MakeRequest{Location: m.root, Image: "fake"},
		Allow:      box.Allow{Persistent: stateDir != ""},
		Offer:      func(workspace.Made) []string { return []string{"workspace-offer", "workspace-mcp", "serve"} },
		Sets:       []toolset.Builder{toolset.Standard()},
		Dial: func(_ context.Context, argv []string) (sdk.Transport, error) {
			p := m.place(argv[1])
			if p == nil {
				return nil, fmt.Errorf("no place %s", argv[1])
			}
			st, ct := sdk.NewInMemoryTransports()
			if _, err := p.inner.Connect(context.Background(), st, nil); err != nil {
				return nil, err
			}
			return ct, nil
		},
	}
	if m.eco {
		opts.EcosystemChecks = box.EcosystemChecks{Enabled: []string{"go"}}
	}
	srv, err := box.NewServer(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	return srv
}
