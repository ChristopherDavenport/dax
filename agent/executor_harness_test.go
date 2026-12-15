package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses/echo"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/executor"
	"github.com/ChristopherDavenport/dax/tool"
)

// harnessGit runs git in dir with a fixed identity and returns its
// output, failing the test on an error.
func harnessGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=dax", "-c", "user.email=dax@example.invalid"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// serveRepo makes dir a repository on branch with one commit, then
// changes it: a tracked file edited and an untracked one added, so the
// change and the dirty state are both there.
func serveRepo(t *testing.T, dir, branch string) {
	t.Helper()
	harnessGit(t, dir, "init", "-q", "-b", branch)
	write(t, filepath.Join(dir, "a.txt"), "one\n")
	harnessGit(t, dir, "add", "-A")
	harnessGit(t, dir, "commit", "-q", "-m", "one")
	write(t, filepath.Join(dir, "a.txt"), "two two\n")
	write(t, filepath.Join(dir, "b.txt"), "new\n")
}

// noProcesses is a workspace that cannot start a process, as an older
// `dax execute` serves: no start in its capability, so no process method.
type noProcesses struct{ workspace.Workspace }

// harnessExecutor is an executor serving dir's workspace, dialed in
// memory, with the coding extensions and acme built where the executor
// runs them. wrap, when set, makes the workspace it serves.
func harnessExecutor(t *testing.T, dir string, wrap func(workspace.Workspace) workspace.Workspace) *Executor {
	t.Helper()
	ws, err := workspace.NewLocal(dir, tool.DefaultEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	served := workspace.Workspace(ws)
	if wrap != nil {
		served = wrap(ws)
	}
	d := workspace.Descriptor{Kind: workspace.KindContainer, Ref: "box", Root: ws.Root()}
	srv, err := executor.NewServer(executor.ServeOptions{Name: "dax", Version: "box", Descriptor: d},
		codingWith(acme()), extension.ToolEnv{Workspace: served, Files: tool.NewFiles(served)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	ex, err := connectExecutor(ctx, dialOnce(ct), executor.ConnectOptions{Name: "dax", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ex.Close() })
	return ex
}

// harnessSession is a session over ex whose own project is a repository
// on another branch, clean, so a read that reached this machine would
// show it instead of the executor's.
func harnessSession(t *testing.T, ex *Executor) *Session {
	t.Helper()
	ctx := context.Background()
	o := remoteOptions(t, &echo.Adapter{}, ex)
	harnessGit(t, o.Dir, "init", "-q", "-b", "client")
	harnessGit(t, o.Dir, "add", "-A")
	harnessGit(t, o.Dir, "commit", "-q", "-m", "project")
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// Behind an executor, the harness's own git reads run where the tools
// act: the status line, a snapshot's change and a checkout's state are
// the served repository's, not the project's on this machine.
func TestTheHarnessGitReadsTheServedWorkspace(t *testing.T) {
	ctx := context.Background()
	served := t.TempDir()
	serveRepo(t, served, "served")
	s := harnessSession(t, harnessExecutor(t, served, nil))
	head := harnessGit(t, served, "rev-parse", "HEAD")
	top, err := filepath.EvalSymlinks(served)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name  string
		check func(t *testing.T)
	}{
		{"the status line's git", func(t *testing.T) {
			g, err := s.Git(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !g.Repo || g.Branch != "served" || !g.Dirty {
				t.Errorf("git %+v, want the served branch, dirty", g)
			}
		}},
		{"a snapshot's change", func(t *testing.T) {
			c, err := tool.GitDiff(ctx, s.files, "", 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			data := string(c.Data)
			if !c.Repo || c.Base != head || !strings.Contains(data, "+two two") || !strings.Contains(data, "+++ b/b.txt") {
				t.Errorf("change against %s: %q", c.Base, data)
			}
		}},
		{"a checkout's state", func(t *testing.T) {
			c, err := tool.ReadCheckout(ctx, s.files, ".")
			if err != nil {
				t.Fatal(err)
			}
			if c.Top != top || c.Branch != "served" || c.Revision != head || !c.Dirty {
				t.Errorf("checkout %+v, want %s on the served branch at %s, dirty", c, top, head)
			}
		}},
		{"the record's root checkout", func(t *testing.T) {
			_, root, rooted, ok := s.readCheckouts(ctx)
			if !ok || !rooted || root == nil || root.Revision != head || !root.Dirty {
				t.Errorf("root vcs %+v (ok %v, rooted %v), want the served commit, dirty", root, ok, rooted)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { tc.check(t) })
	}
}

// The person's `!` command line runs where the tools act, behind an
// executor: in the served directory, and with the output and the status
// its own command gave, as a local one's do.
func TestAUserCommandRunsWhereTheToolsAct(t *testing.T) {
	ctx := context.Background()
	served := t.TempDir()
	top, err := filepath.EvalSymlinks(served)
	if err != nil {
		t.Fatal(err)
	}
	s := harnessSession(t, harnessExecutor(t, served, nil))
	cases := []struct {
		name   string
		line   string
		output string
		status int
	}{
		{"its output and status", "echo from-the-served-box; exit 3", "from-the-served-box", 3},
		{"the directory it runs in", "pwd", top, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := s.RunUserCommand(ctx, tc.line)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.TrimSpace(c.Output); got != tc.output || c.ExitCode != tc.status {
				t.Errorf("output %q, status %d; want %q, status %d", got, c.ExitCode, tc.output, tc.status)
			}
		})
	}
	if _, err := s.RunUserCommand(ctx, "touch made-by-the-person"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(served, "made-by-the-person")); err != nil {
		t.Errorf("the command did not run in the served directory: %v", err)
	}
}

// A served repository's own config that runs a program (a clean filter,
// an fsmonitor) is handled over the wire as it is locally: a filter makes
// each git read say which key withheld it (Withheld), and an fsmonitor is
// neutralised by the environment the commands run in, so no read says so;
// in both the program never runs.
func TestTheHarnessGitWithholdsARepositoryConfigThatRunsAProgramOverTheWire(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name       string
		key, value string
		attributes bool
		// withheld is the key each read says withheld it, "" for none.
		withheld string
	}{
		{"a clean filter the repository sets", "filter.x.clean", "touch %s; cat", true, "filter.x.clean"},
		{"an fsmonitor the repository sets", "core.fsmonitor", "touch %s; echo", false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			served := t.TempDir()
			serveRepo(t, served, "served")
			mark := filepath.Join(t.TempDir(), "ran")
			harnessGit(t, served, "config", tc.key, fmt.Sprintf(tc.value, mark))
			if tc.attributes {
				write(t, filepath.Join(served, ".gitattributes"), "*.txt filter=x\n")
			}
			s := harnessSession(t, harnessExecutor(t, served, nil))
			// Withheld reads "key (set in .git/config)", so it is matched by prefix.
			if g, err := s.Git(ctx); err != nil || !g.Repo || !strings.HasPrefix(g.Withheld, tc.withheld) || (tc.withheld == "" && g.Withheld != "") {
				t.Errorf("git %+v, err %v; want withheld %q", g, err, tc.withheld)
			}
			if c, err := tool.GitDiff(ctx, s.files, "", 1<<20); err != nil || !c.Repo || !strings.HasPrefix(c.Withheld, tc.withheld) || (tc.withheld == "" && c.Withheld != "") || (tc.withheld != "" && c.Data != nil) {
				t.Errorf("change %+v, err %v; want withheld %q", c, err, tc.withheld)
			}
			if c, err := tool.ReadCheckout(ctx, s.files, "."); err != nil || !strings.HasPrefix(c.Withheld, tc.withheld) || (tc.withheld == "" && c.Withheld != "") {
				t.Errorf("checkout %+v, err %v; want withheld %q", c, err, tc.withheld)
			}
			if _, err := os.Stat(mark); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the repository's program ran: %v", err)
			}
		})
	}
}

// A server without the process extension leaves the harness's git
// reads off: each is refused as unsupported, nothing runs on this
// machine in its place, and the project's own repository is not read.
func TestWithoutTheProcessExtensionTheHarnessGitStaysOff(t *testing.T) {
	ctx := context.Background()
	served := t.TempDir()
	serveRepo(t, served, "served")
	s := harnessSession(t, harnessExecutor(t, served, func(ws workspace.Workspace) workspace.Workspace { return noProcesses{ws} }))
	cases := []struct {
		name  string
		check func(t *testing.T)
	}{
		{"the status line's git", func(t *testing.T) {
			g, err := s.Git(ctx)
			if !errors.Is(err, errors.ErrUnsupported) || g.Repo || g.Branch != "" {
				t.Errorf("git %+v, err %v; want unsupported and nothing read", g, err)
			}
		}},
		{"a snapshot's change", func(t *testing.T) {
			c, err := tool.GitDiff(ctx, s.files, "", 1<<20)
			if !errors.Is(err, errors.ErrUnsupported) || c.Repo || c.Data != nil {
				t.Errorf("change %+v, err %v; want unsupported and nothing read", c, err)
			}
		}},
		{"a checkout's state", func(t *testing.T) {
			c, err := tool.ReadCheckout(ctx, s.files, ".")
			if !errors.Is(err, errors.ErrUnsupported) || c.Repo || c.Branch != "" {
				t.Errorf("checkout %+v, err %v; want unsupported and nothing read", c, err)
			}
		}},
		{"a run's start snapshot", func(t *testing.T) {
			if err := s.StartSnapshot(ctx, 0); !errors.Is(err, errors.ErrUnsupported) {
				t.Errorf("start snapshot: %v, want unsupported", err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { tc.check(t) })
	}
}
