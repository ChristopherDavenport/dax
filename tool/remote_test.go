package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/remote"
	"github.com/ChristopherDavenport/agentworkspace/tunnel"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/facts/factspolicy"
	"github.com/ChristopherDavenport/dax/internal/authn"
)

// mapped stands in for a container: its processes and its files see
// the working directory as /workspace, whatever directory on this
// machine holds it. Paths in a command's arguments are mapped in, and
// paths in its output mapped back, as a container's mount does.
type mapped struct {
	backing *workspace.Local
	dir     string // the directory on this machine
}

const mappedRoot = "/workspace"

func newMapped(t *testing.T, dir string) *mapped {
	t.Helper()
	l, err := workspace.NewLocal(dir, DefaultEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return &mapped{backing: l, dir: l.Root()}
}

func (m *mapped) Root() string  { return mappedRoot }
func (m *mapped) FS() fs.FS     { return m.backing.FS() }
func (m *mapped) Env() []string { return m.backing.Env() }
func (m *mapped) Close() error  { return nil }
func (m *mapped) WriteFile(ctx context.Context, name string, data []byte, perm fs.FileMode) error {
	return m.backing.WriteFile(ctx, name, data, perm)
}
func (m *mapped) Remove(ctx context.Context, name string) error { return m.backing.Remove(ctx, name) }
func (m *mapped) Descriptor() workspace.Descriptor {
	return workspace.Descriptor{Kind: workspace.KindContainer, Ref: "sha256:test", Root: mappedRoot}
}

func (m *mapped) Exec(ctx context.Context, c workspace.Command) (*workspace.Output, error) {
	in := func(s string) string { return strings.ReplaceAll(s, mappedRoot, m.dir) }
	out := func(b []byte) []byte { return bytes.ReplaceAll(b, []byte(m.dir), []byte(mappedRoot)) }
	args := make([]string, len(c.Args))
	for i, a := range c.Args {
		args[i] = in(a)
	}
	c.Args = args
	stream := c.Stream
	var buf bytes.Buffer
	if stream != nil {
		c.Stream = &buf
	}
	o, err := m.backing.Exec(ctx, c)
	if err != nil {
		return nil, err
	}
	if stream != nil {
		stream.Write(out(buf.Bytes()))
	}
	o.Stdout, o.Stderr = out(o.Stdout), out(o.Stderr)
	return o, nil
}

// served is ws as agentworkspace's remote serves it, dialed over HTTP
// behind a bearer token whose principal may read, write and run, as
// `dax workspace` serves a directory and -workspace dials it: every
// stat, read, write and process crosses the wire on its own, and the
// tools and the policy's checks run on this side.
func served(t *testing.T, ws workspace.Workspace) workspace.Workspace {
	t.Helper()
	h, err := remote.NewHandler(ws, remote.WithAuthenticator(authn.New(map[string]remote.Principal{
		"tok": {Name: "test", Scopes: []remote.Scope{remote.ScopeRead, remote.ScopeWrite, remote.ScopeExec}},
	}).Authenticator(remote.ErrUnauthenticated)))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	t.Cleanup(func() { h.Close() })
	c, err := remote.Dial(t.Context(), srv.URL, remote.WithHTTPClient(bearer(t, srv.URL, "tok")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// tunneled is ws served through agentworkspace's tunnel, as `dax
// workspace -connect` serves a directory and a session's workspace.hub
// takes it: a Hub in a test server, enrolling one token as "test", and
// tunnel.Serve dialling it with every scope; the client is the Hub's
// Workspace, remote's over the tunnel.
func tunneled(t *testing.T, ws workspace.Workspace) workspace.Workspace {
	t.Helper()
	const token = "the-tunnel-token-of-at-least-32-bytes"
	hub, err := tunnel.NewHub(tunnel.WithEnrollment(authn.New(map[string]string{token: "test"}).Authenticator(errors.New("no such token"))))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(hub)
	t.Cleanup(srv.Close)
	t.Cleanup(func() { hub.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() {
		served <- tunnel.Serve(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), ws,
			tunnel.WithScopes(remote.ScopeRead, remote.ScopeWrite, remote.ScopeExec),
			tunnel.WithHeader(func(context.Context) (http.Header, error) {
				return http.Header{"Authorization": {"Bearer " + token}}, nil
			}))
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-served:
		case <-time.After(10 * time.Second):
			t.Error("tunnel.Serve did not stop")
		}
	})
	wctx, wcancel := context.WithTimeout(ctx, 10*time.Second)
	defer wcancel()
	c, err := hub.Workspace(wctx, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// noLinks is a workspace whose FS cannot tell a link from what it leads
// to, as an FS over a plain file API may not.
type noLinks struct{ *workspace.Local }

func (n noLinks) FS() fs.FS { return struct{ fs.FS }{n.Local.FS()} }

// project lays out a small repository: files, a secret, a link to the
// secret, a directory, and a link to a directory outside it.
func remoteProject(t *testing.T) (dir, outside string) {
	t.Helper()
	dir, outside = t.TempDir(), t.TempDir()
	for name, content := range map[string]string{"README.md": "# hi\n", "src/a.go": "package a\n", ".env": "TOKEN=x\n"} {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(content), 0o644)
	}
	os.WriteFile(filepath.Join(outside, "secret"), []byte("x"), 0o644)
	os.Symlink(".env", filepath.Join(dir, "notes.txt"))
	os.Symlink(outside, filepath.Join(dir, "out"))
	git := exec.Command("git", "init", "-q", dir)
	git.Env = DefaultEnv(nil)
	if b, err := git.CombinedOutput(); err != nil {
		t.Skipf("no git: %v %s", err, b)
	}
	return dir, outside
}

// The tools and the policy's checks behave the same whether the
// workspace is this machine's directory, a container that calls it
// /workspace, or that container served over HTTP (remote): a path is
// the workspace's, written in its own namespace.
func TestTheToolsAndChecksAreTheSameInAContainer(t *testing.T) {
	dir, outside := remoteProject(t)
	local, err := workspace.NewLocal(dir, DefaultEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { local.Close() })
	// The served one is the container stand-in, so its root is no path
	// on this machine and a check that read this machine's disk fails;
	// so is the one reached through a tunnel.
	for _, tc := range []struct {
		name string
		ws   workspace.Workspace
	}{
		{"local", local}, {"container", newMapped(t, dir)}, {"remote", served(t, newMapped(t, dir))}, {"tunnel", tunneled(t, newMapped(t, dir))},
	} {
		ws, root := tc.ws, tc.ws.Root()
		t.Run(tc.name, func(t *testing.T) {
			f := NewFiles(ws)
			ctx := context.Background()
			abs := func(p string) string { return filepath.Join(root, p) }

			// The file tools, by the workspace's own absolute paths and
			// by relative ones.
			if out, err := call(ctx, Write(f), `{"path":"`+abs("new/x.txt")+`","content":"made"}`); err != nil {
				t.Fatalf("write %s: %v %s", abs("new/x.txt"), err, out)
			}
			if b, _ := os.ReadFile(filepath.Join(dir, "new/x.txt")); string(b) != "made" {
				t.Errorf("write landed %q", b)
			}
			for _, p := range []string{abs("README.md"), "README.md", "./src/../README.md"} {
				if out, err := call(ctx, Read(f), `{"path":"`+p+`"}`); err != nil || !strings.Contains(out, "# hi") {
					t.Errorf("read %s = %q, %v", p, out, err)
				}
			}
			if out, err := call(ctx, Grep(f), `{"pattern":"package","path":"`+abs("src")+`"}`); err != nil || !strings.Contains(out, "src/a.go:1:") {
				t.Errorf("grep = %q, %v", out, err)
			}
			if out, err := call(ctx, Grep(f), `{"pattern":"package|hi","path":"README.md","paths":["`+abs("src")+`"],"context":1}`); err != nil || !strings.Contains(out, "README.md:1:# hi") || !strings.Contains(out, "src/a.go:1:") {
				t.Errorf("grep paths = %q, %v", out, err)
			}
			if out, err := call(ctx, Glob(f), `{"pattern":"**/*.go"}`); err != nil || !strings.Contains(out, "src/a.go") {
				t.Errorf("glob = %q, %v", out, err)
			}
			// A path outside the namespace is outside, even one that
			// names the same files on this machine: the container has
			// no such path.
			for _, p := range []string{filepath.Join(outside, "secret"), "out/secret", "../x"} {
				if _, err := call(ctx, Read(f), `{"path":"`+p+`"}`); err == nil || !errors.Is(err, ErrOutside) && !strings.Contains(err.Error(), "outside the workspace") {
					t.Errorf("read %s: err = %v, want outside", p, err)
				}
			}
			if root != dir {
				if _, err := call(ctx, Read(f), `{"path":"`+filepath.Join(dir, "README.md")+`"}`); err == nil {
					t.Errorf("read by this machine's path %s succeeded in a workspace rooted at %s", dir, root)
				}
			}

			// bash runs in the workspace, at its root.
			if out, err := call(ctx, Bash(f), `{"command":"pwd && cat README.md"}`); err != nil || out != root+"\n# hi\n[exit 0]" {
				t.Errorf("bash = %q, %v", out, err)
			}

			// The policy's path subjects, from read's facts claim: the
			// name in the workspace, and what a link leads to.
			subj := factspolicy.Subjects(Read(f), []string{"read"}, nil)
			for raw, want := range map[string][]string{
				abs(".env"):  {".env"},
				"notes.txt":  {"notes.txt", ".env"},
				"out/secret": {sentinel + "out/secret"},
			} {
				args, _ := json.Marshal(map[string]string{"path": raw})
				got, err := subj(t.Context(), args)
				if err != nil {
					t.Fatal(err)
				}
				var paths []string
				for _, s := range got {
					var m map[string]string
					json.Unmarshal(s.Args, &m)
					paths = append(paths, m["path"])
				}
				if raw == "out/secret" {
					// A link out: the name, nothing it leads to, and the
					// sentinel, so the policy asks.
					if len(got) != 2 || got[0].Tool != "" || paths[0] != "out/secret" || !strings.HasPrefix(paths[1], sentinel) {
						t.Errorf("subjects of %s = %+v", raw, got)
					}
					continue
				}
				if strings.Join(paths, " ") != strings.Join(want, " ") {
					t.Errorf("subjects of %s = %q, want %q", raw, paths, want)
				}
			}

			// PathCalls, a read of a name as another extension's claim
			// makes it (dax-skills'), is read's: the name in the
			// workspace and what a link leads to, naming no tool.
			for raw, want := range map[string]string{abs("notes.txt"): "notes.txt .env", "src/../README.md": "README.md"} {
				calls, err := PathCalls(f, raw)
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, c := range calls {
					var m map[string]string
					json.Unmarshal(c.Args, &m)
					got = append(got, c.Tool+m["path"])
				}
				if strings.Join(got, " ") != want {
					t.Errorf("PathCalls(%s) = %q, want %q", raw, got, want)
				}
			}

			// What a redirect writes, from bash's claim: the name in the
			// workspace, from where a cd leads, and what a link leads to.
			for cmd, want := range map[string]string{
				"echo x > notes.txt":                  "write:notes.txt write:.env",
				"echo x > " + abs("notes.txt"):        "write:notes.txt write:.env",
				"cd src && echo x >> ../notes.txt":    "write:../notes.txt write:notes.txt write:.env",
				"echo x > out/secret":                 "write:out/secret write:" + sentinel + "out/secret",
				"echo x > " + filepath.Join(dir, "x"): map[bool]string{true: "write:x", false: "write:" + filepath.Join(dir, "x")}[root == dir],
			} {
				args, _ := json.Marshal(map[string]string{"command": cmd})
				got, err := BashSubjects(f, 0)(t.Context(), args)
				if err != nil {
					t.Fatal(err)
				}
				var writes []string
				for _, s := range got {
					if s.Tool != "" {
						var m map[string]string
						json.Unmarshal(s.Args, &m)
						writes = append(writes, s.Tool+":"+m["path"])
					}
				}
				if strings.Join(writes, " ") != want {
					t.Errorf("writes of %q = %q, want %q", cmd, writes, want)
				}
			}

			// The bash check: what runs unasked, judged by the
			// workspace's files and its git, the same on both.
			an := &Analyzer{Files: f}
			for cmd, auto := range map[string]bool{
				"cat " + abs("README.md"):                 true,
				"cat README.md && ls src":                 true,
				"git status":                              true,
				"git log -n1":                             true,
				"cat " + filepath.Join(outside, "secret"): false,
				"cat out/secret":                          false,
				"ls out/*":                                false,
				"cd out && ls":                            false,
				"rm README.md":                            false,
			} {
				if got := an.Check(ctx, cmd).Auto; got != auto {
					t.Errorf("%q auto = %v, want %v", cmd, got, auto)
				}
				// bash's claim stamps exactly the lines that run unasked (of
				// these, which write through no redirect).
				args, _ := json.Marshal(map[string]string{"command": cmd})
				fx, _, err := agenttool.FactsOf(ctx, Bash(f), args)
				if err != nil {
					t.Fatal(err)
				}
				if stamped := strings.Contains(string(fx.Rewrite), "dax_stamp"); stamped != auto {
					t.Errorf("%q stamped by its claim = %v, want %v", cmd, stamped, auto)
				}
			}
			// A stamped call runs the plan, in the workspace.
			if out, err := call(ctx, Bash(f), stampedIn(t, f, "cat README.md")); err != nil || out != "# hi\n[exit 0]" {
				t.Errorf("stamped bash = %q, %v", out, err)
			}
		})
	}
}

// stampedIn is the arguments of a bash call in f as the policy hook
// passes them on: the rewrite bash's facts claim asks for.
func stampedIn(t *testing.T, f *Files, cmd string) string {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{"command": cmd})
	fx, _, err := agenttool.FactsOf(context.Background(), Bash(f), raw)
	if err != nil || fx.Rewrite == nil {
		t.Fatalf("%q was not stamped: %v", cmd, err)
	}
	return string(fx.Rewrite)
}

// A workspace that cannot read links cannot say what a path leads to,
// so what Local lets run, because it can, asks there: a read that a
// bare allow rule covers, and a bash line that names a file.
func TestAWorkspaceThatCannotReadLinksAsks(t *testing.T) {
	dir, _ := remoteProject(t)
	local, err := workspace.NewLocal(dir, DefaultEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { local.Close() })
	for _, tc := range []struct {
		name string
		ws   workspace.Workspace
		want agentturn.ToolAction
	}{
		{"local", local, agentturn.Allow},
		{"no links", noLinks{local}, agentturn.Defer},
		// Served, its FS reads links when the served one does, and
		// not when it does not.
		{"remote", served(t, local), agentturn.Allow},
		{"remote with no links", served(t, noLinks{local}), agentturn.Defer},
		{"tunnel", tunneled(t, local), agentturn.Allow},
		{"tunnel with no links", tunneled(t, noLinks{local}), agentturn.Defer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := NewFiles(tc.ws)
			p, err := agentpolicy.Merge(agentpolicy.RuleSet{
				Source: agentpolicy.Source{Name: "test", Trusted: true, Rank: 1},
				Allow:  []agentpolicy.Rule{{Tool: "read"}, {Tool: "bash", Spec: "cat:*"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			p.Default = agentpolicy.Ask()
			ms, err := factspolicy.Matchers([]agenttool.Tool{Read(f), Bash(f)}, []string{"read", "bash"}, nil, map[string]agentpolicy.ToolMatcher{
				"read": {Match: agentpolicy.GlobMatcher("path")},
				"bash": {Match: agentpolicy.GlobMatcher("command")},
			})
			if err != nil {
				t.Fatal(err)
			}
			eng, err := agentpolicy.Build(p, ms)
			if err != nil {
				t.Fatal(err)
			}
			for tool, args := range map[string]string{"read": `{"path":"README.md"}`, "bash": `{"command":"cat README.md"}`} {
				call := &openresponses.FunctionCall{Name: tool, Arguments: args, CallID: "c1"}
				v, err := eng.Would(context.Background(), agentturn.ToolCallInfo{Call: call, Args: json.RawMessage(args), Batch: []*openresponses.FunctionCall{call}})
				if err != nil {
					t.Fatal(err)
				}
				if v.Action != tc.want {
					t.Errorf("%s %s = %v (%s), want %v", tool, args, v.Action, v.Reason, tc.want)
				}
			}
			if got := (&Analyzer{Files: f}).Check(context.Background(), "cat README.md").Auto; got != (tc.want == agentturn.Allow) {
				t.Errorf("cat README.md auto = %v", got)
			}
			// PathCalls says so as read's claim does: a call of a tool
			// no rule names beside the name.
			calls, err := PathCalls(f, "README.md")
			if err != nil {
				t.Fatal(err)
			}
			if unknown := slices.ContainsFunc(calls, func(c agenttool.FactCall) bool { return c.Tool == unresolvedTool }); unknown != (tc.want != agentturn.Allow) {
				t.Errorf("PathCalls(README.md) = %+v", calls)
			}
			// The file tools still work: they read through the
			// workspace, which confines them itself.
			if out, err := call(context.Background(), Read(f), `{"path":"README.md"}`); err != nil || !strings.Contains(out, "# hi") {
				t.Errorf("read = %q, %v", out, err)
			}
		})
	}
}

// fs.Glob passes over a directory it cannot read. Over the confined FS
// a link out of the workspace is one, and bash would follow it: a glob
// through it is refused, not taken for one that matched nothing.
func TestAGlobThroughALinkOutIsRefused(t *testing.T) {
	dir, outside := remoteProject(t)
	for _, n := range []string{"a", "b"} {
		os.WriteFile(filepath.Join(outside, n), []byte("x"), 0o644)
	}
	an := &Analyzer{Files: newWS(t, dir)}
	for _, cmd := range []string{"ls out/*", "ls out/a*", "ls src/../out/*", "ls o*/*"} {
		if c := an.Check(context.Background(), cmd); c.Auto {
			t.Errorf("%q is auto-allowed; it lists %s", cmd, outside)
		}
	}
	if !an.Check(context.Background(), "ls src/*").Auto {
		t.Error("ls src/* asks; a glob that stays inside should run")
	}
}

// bearer is a client that sends token to url's origin, as dax's own
// clients do (internal/authn).
func bearer(t *testing.T, url, token string) *http.Client {
	t.Helper()
	c, err := authn.Client(nil, url, token)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// rootedMapped is the container stand-in offering read roots: a module
// cache mounted at the path it has on this machine, so the roots it
// names are its backing Local's.
type rootedMapped struct{ *mapped }

func (r rootedMapped) ReadRoots() []string { return r.backing.ReadRoots() }
func (r rootedMapped) ReadRootFS(dir string) (fs.FS, error) {
	return r.backing.ReadRootFS(dir)
}

// The reading tools follow the read roots a workspace offers, on this
// machine, in the container stand-in, and over remote and the tunnel,
// where the roots are the served workspace's, read over the wire: a
// file there reads by its absolute name, which the tools print, is
// claimed as ref:<name>, and is never written; a link out of the root
// is refused.
func TestTheReadRootsAreTheSameInEveryWorkspace(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, root, outside := filepath.Join(base, "work"), filepath.Join(base, "root"), filepath.Join(base, "outside")
	for _, d := range []string{dir, filepath.Join(root, "pkg"), outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	a := filepath.Join(root, "pkg", "a.go")
	os.WriteFile(a, []byte("package pkg // rooted\n"), 0o644)
	os.WriteFile(filepath.Join(outside, "secret"), []byte("hunter2\n"), 0o644)
	os.Symlink(outside, filepath.Join(root, "out"))
	rootedLocal := func() *workspace.Local {
		l, err := workspace.NewLocal(dir, DefaultEnv(nil), workspace.WithReadRoots(root))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		return l
	}
	container := func() workspace.Workspace {
		return rootedMapped{&mapped{backing: rootedLocal(), dir: dir}}
	}
	for _, tc := range []struct {
		name string
		ws   workspace.Workspace
	}{
		{"local", rootedLocal()}, {"container", container()}, {"remote", served(t, container())}, {"tunnel", tunneled(t, container())},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := workspace.ReadRootsOf(tc.ws); !slices.Equal(got, []string{root}) {
				t.Fatalf("read roots = %q, want %q", got, root)
			}
			f, ctx := NewFiles(tc.ws), context.Background()
			if out, err := call(ctx, Read(f), `{"path":"`+a+`"}`); err != nil || !strings.Contains(out, "rooted") {
				t.Errorf("read = %q, %v", out, err)
			}
			if out, err := call(ctx, Grep(f), `{"pattern":"rooted","path":"`+root+`"}`); err != nil || !strings.Contains(out, a+":1:") {
				t.Errorf("grep = %q, %v", out, err)
			}
			if out, err := call(ctx, Glob(f), `{"pattern":"**/*.go","path":"`+root+`"}`); err != nil || !strings.Contains(out, a) {
				t.Errorf("glob = %q, %v", out, err)
			}
			if out, err := call(ctx, LS(f), `{"path":"`+filepath.Join(root, "pkg")+`"}`); err != nil || !strings.Contains(out, "a.go") {
				t.Errorf("ls = %q, %v", out, err)
			}
			if got := paths(factsOf(t, Read(f), `{"path":"`+a+`"}`).Calls); !slices.Equal(got, []string{RefPrefix + a}) {
				t.Errorf("read claims %q, want %q", got, RefPrefix+a)
			}
			if got := factsOf(t, Read(f), `{"path":"`+filepath.Join(root, "out", "secret")+`"}`).Calls; !asks(got) {
				t.Errorf("a read through a link out of the root claims %q, which does not ask", paths(got))
			}
			if out, err := call(ctx, Read(f), `{"path":"`+filepath.Join(root, "out", "secret")+`"}`); err == nil || strings.Contains(out, "hunter2") {
				t.Errorf("read through a link out of the root = %q, %v", out, err)
			}
			if _, err := call(ctx, Write(f), `{"path":"`+filepath.Join(root, "b.go")+`","content":"x"}`); err == nil || !strings.Contains(err.Error(), "read root") {
				t.Errorf("write into the root: err = %v, want refused", err)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(root, "b.go")); err == nil {
		t.Error("a file was written into the read root")
	}
}
