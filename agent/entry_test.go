package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/tool"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/offer"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"
)

// testClient is what the tests' sessions are to a workspace they open.
var testClient = Client{Name: "dax", Version: "test"}

// transportDial is a Workspace.Dial of t, a transport already made.
func transportDial(t mcp.Transport) func(context.Context) (mcp.Transport, error) {
	return func(context.Context) (mcp.Transport, error) { return t, nil }
}

// dialOnce is a Dialer of t, once, for a test that connects without an entry.
func dialOnce(t mcp.Transport) connect.Dialer { return onceDial(transportDial(t)) }

// openCommand opens the workspace the command argv serves.
func openCommand(ctx context.Context, argv []string, o LaunchOptions, c Client) (*Executor, error) {
	w, err := CommandWorkspace(argv, o)
	if err != nil {
		return nil, err
	}
	return OpenWorkspace(ctx, w, c)
}

// openSSH opens the directory over ssh target.
func openSSH(ctx context.Context, target connect.SSHTarget, o SSHOptions, c Client) (*Executor, error) {
	w, err := SSHWorkspace(target, o)
	if err != nil {
		return nil, err
	}
	return OpenWorkspace(ctx, w, c)
}

// servedOverMemory serves the standard set over memory, in this process, and
// gives the client's end of the pair and a function that ends the server's.
func servedOverMemory(t *testing.T) (mcp.Transport, func()) {
	t.Helper()
	ws, err := workspace.NewLocal(t.TempDir(), tool.DefaultEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	srv, err := offer.NewServer(inMemoryServe(), toolset.Env{Workspace: ws}, toolset.Standard())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	st, ct := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(context.Background(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	return ct, func() { ss.Close() }
}

// ranThere runs a command in the executor, and says whether it ran.
func ranThere(ctx context.Context, ex *Executor) (string, bool) {
	res, err := ex.Call(ctx, connect.Call{Tool: "bash", Call: agenttool.Call{ID: "b", Args: json.RawMessage(`{"command":"echo ran-$((6*7))"}`)}})
	if err != nil {
		return err.Error(), false
	}
	out := tool.Text(res)
	return out, strings.Contains(out, "ran-42")
}

// OpenWorkspace refuses an entry that cannot be opened before it connects.
func TestOpenWorkspaceRefuses(t *testing.T) {
	var dialed atomic.Int32
	dial := func(context.Context) (mcp.Transport, error) {
		dialed.Add(1)
		return nil, errors.New("dialed")
	}
	fail := func(string) error { return nil }
	for _, tc := range []struct {
		name string
		w    Workspace
		want string
	}{
		{"no Dial", Workspace{}, "a workspace with no Dial cannot be reached"},
		{"an empty set ID hidden", Workspace{Dial: dial, Hide: []string{"a/set", ""}}, "an empty set ID cannot be hidden"},
		{"a set asked for and not hidden", Workspace{Dial: dial, Ask: []string{"a/set", "b/set"}, Hide: []string{"a/set"}}, `the harness set "b/set" is asked for and not hidden`},
		{"Made with an Address", Workspace{Dial: dial, Made: true, Address: "there"}, "Made is for a place this program made, which has no Address"},
		{"ServerFailure with an Address", Workspace{Dial: dial, ServerFailure: fail, Address: "there"}, "ServerFailure is for a server this program serves itself, which has no Address"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ex, err := OpenWorkspace(context.Background(), tc.w, testClient)
			if err == nil {
				ex.Close()
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want it to say %q", err, tc.want)
			}
		})
	}
	if n := dialed.Load(); n != 0 {
		t.Errorf("a refused workspace was dialed %d times", n)
	}
}

// A workspace said to be dialed Once is lost for good: the model is told it is
// gone, and Dial is not called again. Without it, Dial is called again after a
// loss, and the call that follows goes on over what it makes.
func TestAWorkspaceIsDialedAgainUnlessOnce(t *testing.T) {
	for _, tc := range []struct {
		name  string
		once  bool
		words string
	}{
		{"once", true, "The workspace connection (where the tools act) is gone; its tools fail from now on."},
		{"again", false, "The workspace connection (where the tools act) " + wordsSilent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			first, drop := servedOverMemory(t)
			second, _ := servedOverMemory(t)
			var dials atomic.Int32
			var down atomic.Bool
			ex, err := OpenWorkspace(ctx, Workspace{Once: tc.once, Dial: func(context.Context) (mcp.Transport, error) {
				if dials.Add(1) == 1 {
					return first, nil
				}
				if down.Load() {
					return nil, errors.New("not answering yet")
				}
				return second, nil
			}}, testClient)
			if err != nil {
				t.Fatal(err)
			}
			defer ex.Close()
			model := &watchedModel{}
			s, err := New(ctx, offeredOptions(t, model, ex))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			down.Store(true)
			drop()
			model.calls = [][2]string{{"read", `{"path":"notes.txt"}`}}
			if _, err := promptOn(ctx, s, "read", nil); err != nil {
				t.Fatal(err)
			}
			model.calls = nil
			if _, err := promptOn(ctx, s, "and now?", nil); err != nil {
				t.Fatal(err)
			}
			if seen := model.lastInput(); !strings.Contains(seen, tc.words) {
				t.Errorf("the model was not told %q: %s", tc.words, seen)
			}
			down.Store(false)
			out, ran := ranThere(ctx, ex)
			switch {
			case tc.once && (ran || dials.Load() != 1):
				t.Errorf("the call after the loss: %q, dialed %d times; want it refused and one dial", out, dials.Load())
			case !tc.once && (!ran || dials.Load() < 2):
				t.Errorf("the call after the loss: %q, dialed %d times; want it run over a new connection", out, dials.Load())
			}
		})
	}
}

// The prompt's Workspaces: section calls a workspace ssh when dax reached it
// over ssh, and not for what an executor reports of itself.
func TestOnlyAWorkspaceOpenedOverSSHIsCalledSSH(t *testing.T) {
	for _, tc := range []struct {
		name string
		open func(t *testing.T) *Executor
		ssh  bool
	}{
		{"opened over ssh", func(t *testing.T) *Executor {
			fakeSSH(t)
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			return dialFake(t, "ssh://box"+dir, SSHOptions{})
		}, true},
		{"an executor reporting an ssh ref", func(t *testing.T) *Executor {
			serve := withToolchain(inMemoryServe())
			serve.Descriptor = workspace.Descriptor{Kind: workspace.KindLocal, Ref: "ssh://host:22", Host: "host", Root: "/srv/app"}
			return inMemoryExecutor(t, Workspace{}, serve)
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			ex := tc.open(t)
			model := &sentLog{}
			s, err := New(ctx, overExecutor(t, model, ex))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if _, err := promptOn(ctx, s, "hi", nil); err != nil {
				t.Fatal(err)
			}
			instructions, _ := model.last()
			section := sectionOf(instructions)
			root := ex.Workspace().Root()
			called := strings.Contains(section, "(yours; ssh, "+root+")")
			plain := strings.Contains(section, "(yours; "+root+")")
			if called != tc.ssh || plain == tc.ssh {
				t.Errorf("called ssh %v, want %v:\n%s", called, tc.ssh, section)
			}
		})
	}
}

// Each kind of workspace that needs no docker and no real ssh is opened by the
// one function and does the same: its tools are listed to the model, a call
// runs, and the header holds the mark of its address exactly when the entry
// has an Address.
func TestEachKindOfWorkspaceOpensAlike(t *testing.T) {
	for _, tc := range []struct {
		name  string
		entry func(t *testing.T) Workspace
	}{
		{"served in process", func(t *testing.T) Workspace {
			ct, _ := servedOverMemory(t)
			return Workspace{Dial: transportDial(ct), Once: true, Made: true}
		}},
		{"a command", func(t *testing.T) Workspace {
			t.Setenv(executorRoot, t.TempDir())
			w, err := CommandWorkspace([]string{os.Args[0]}, LaunchOptions{})
			if err != nil {
				t.Fatal(err)
			}
			return w
		}},
		{"a URL", func(t *testing.T) Workspace {
			b := newRemoteBox(t)
			done := make(chan struct{})
			ts := httptest.NewServer(offer.Handler(b.srv, done))
			t.Cleanup(func() {
				close(done)
				ts.CloseClientConnections()
				ts.Close()
			})
			return URLWorkspace(ts.URL)
		}},
		{"ssh", func(t *testing.T) Workspace {
			fakeSSH(t)
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			target, err := connect.ParseSSH("ssh://box" + dir)
			if err != nil {
				t.Fatal(err)
			}
			w, err := SSHWorkspace(target, SSHOptions{Name: "dax", Version: "test"})
			if err != nil {
				t.Fatal(err)
			}
			return w
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			w := tc.entry(t)
			ex, err := OpenWorkspace(ctx, w, testClient)
			if err != nil {
				t.Fatal(err)
			}
			defer ex.Close()
			o := options(t, &scripted{})
			o.Extensions, o.Executor = []extension.Extension{coding.New(0)}, ex
			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if names := toolNames(s); !slices.Contains(names, "read") || !slices.Contains(names, "bash") {
				t.Errorf("tools %v", names)
			}
			if out, ran := ranThere(ctx, ex); !ran {
				t.Errorf("a call: %q", out)
			}
			if _, err := s.Prompt(ctx, openresponses.UserText("hello")); err != nil {
				t.Fatal(err)
			}
			h, _ := headerOf(t, o.Root, s)
			got, marked := h.Extra[headerExecutor]
			if marked != (w.Address != "") {
				t.Fatalf("the header's mark %s, for the address %q", got, w.Address)
			}
			if marked {
				var mark executorMark
				if err := json.Unmarshal(got, &mark); err != nil || mark.SHA256 != hashAddress(w.Address) {
					t.Errorf("%s = %s, want the hash of the address (%v)", headerExecutor, got, err)
				}
			}
		})
	}
}
