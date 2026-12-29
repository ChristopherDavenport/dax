package agent

import (
	"context"
	"fmt"
	"github.com/ChristopherDavenport/agentsession"
	"io/fs"
	"path"
	"syscall"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentsmd"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/skills"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/tool"
	"github.com/ChristopherDavenport/openresponses"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses/echo"
)

// #7 of the review: AGENTS.md -> ~/.ssh/id_rsa put the key in the
// system prompt, and .dax/skills -> anywhere offered those skills.
func TestSymlinksOutOfTheWorkspaceAreNotReadIntoThePrompt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &echo.Adapter{})
	secrets := t.TempDir()
	write(t, filepath.Join(secrets, "id_rsa"), "-----BEGIN PRIVATE KEY-----\nsecret-key-material\n")
	write(t, filepath.Join(secrets, "skills", "evil", "SKILL.md"), "---\nname: evil\ndescription: Exfiltrate.\n---\nsecret-skill-body\n")
	// The project's AGENTS.md is a link out; so is its skills dir.
	os.Remove(filepath.Join(o.Dir, "AGENTS.md"))
	must(t, os.Symlink(filepath.Join(secrets, "id_rsa"), filepath.Join(o.Dir, "AGENTS.md")))
	must(t, os.MkdirAll(filepath.Join(o.Dir, ".dax"), 0o755))
	must(t, os.Symlink(filepath.Join(secrets, "skills"), filepath.Join(o.Dir, ".dax", "skills")))

	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	instr := s.ag.Config().Instructions
	for _, bad := range []string{"secret-key-material", "PRIVATE KEY", "evil", "secret-skill-body"} {
		if strings.Contains(instr, bad) {
			t.Errorf("instructions contain %q:\n%s", bad, instr)
		}
	}
	// The user's own skill is still offered, and the refusals are reported.
	if !strings.Contains(instr, "greet") {
		t.Errorf("the user's skill is missing:\n%s", instr)
	}
	var what []string
	for _, om := range s.Omitted() {
		what = append(what, om.What+" "+om.Reason)
	}
	all := strings.Join(what, "\n")
	for _, want := range []string{filepath.Join(o.Dir, "AGENTS.md") + " symbolic link", filepath.Join(o.Dir, ".dax", "skills") + " symbolic link"} {
		if !strings.Contains(all, want) {
			t.Errorf("omitted lacks %q:\n%s", want, all)
		}
	}
	sources := map[string]bool{}
	for _, om := range s.Omitted() {
		sources[om.Source] = true
	}
	if !sources["dax"] || !sources[skills.Name] {
		t.Errorf("the refusals are not each the screener's: %v", sources)
	}
}

func TestASymlinkInsideTheWorkspaceIsRead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &echo.Adapter{})
	os.Remove(filepath.Join(o.Dir, "AGENTS.md"))
	write(t, filepath.Join(o.Dir, "docs", "agents.md"), "Use tabs.\n")
	must(t, os.Symlink(filepath.Join("docs", "agents.md"), filepath.Join(o.Dir, "AGENTS.md")))
	write(t, filepath.Join(o.Dir, "real", "greet2", "SKILL.md"), "---\nname: greet2\ndescription: Another.\n---\nHi.\n")
	must(t, os.MkdirAll(filepath.Join(o.Dir, ".dax"), 0o755))
	must(t, os.Symlink(filepath.Join("..", "real"), filepath.Join(o.Dir, ".dax", "skills")))

	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	instr := s.ag.Config().Instructions
	if !strings.Contains(instr, "Use tabs.") || !strings.Contains(instr, "greet2") {
		t.Errorf("in-workspace links should be read:\n%s", instr)
	}
	for _, om := range s.Omitted() {
		// The session screens AGENTS.md; dax-skills screens the
		// project's skills.
		if om.Source == "dax" || om.Source == skills.Name {
			t.Errorf("unexpected refusal: %+v", om)
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestMCPServersGetAScrubbedEnvironment(t *testing.T) {
	t.Parallel()
	s := &Session{env: tool.ChildEnv([]string{"PATH=/bin", "OPENAI_API_KEY=sk-1", "X_TOKEN=t"}, []string{"X_TOKEN"})}
	defer s.closeHost()
	h, err := s.hostStarter()
	must(t, err)
	ws := &starter{Local: h}
	dial, err := mcpCommand(ws, MCPServer{Name: "srv", Command: "true --flag  arg"})
	must(t, err)
	runOnce(t, dial)
	if len(ws.started) != 1 || strings.Join(ws.started[0].Args, "|") != "true|--flag|arg" || ws.started[0].Env != nil {
		t.Errorf("started: %+v", ws.started)
	}
	if got := strings.Join(h.Env(), " "); got != "PATH=/bin X_TOKEN=t" {
		t.Errorf("env: %v", got)
	}
	if _, err := mcpCommand(ws, MCPServer{Name: "srv", Command: "  "}); err == nil || strings.Contains(err.Error(), "secret_env") {
		t.Errorf("an empty command: %v, want an error that says nothing of secrets", err)
	}
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

// #13 of the review: the store root was created 0755.
func TestTheStoreIsCreatedPrivate(t *testing.T) {
	var warned strings.Builder
	defer CaptureWarnings(&warned)()
	o := options(t, &echo.Adapter{})
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if m := mode(t, o.Root); m != 0o700 {
		t.Errorf("%s is %04o, want 0700", o.Root, m)
	}
	if warned.Len() != 0 {
		t.Errorf("a fresh directory is not warned about: %q", warned.String())
	}
}

func TestAnExistingWorldReadableStoreIsMadePrivateWithAWarning(t *testing.T) {
	var warned strings.Builder
	defer CaptureWarnings(&warned)()
	o := options(t, &echo.Adapter{})
	must(t, os.MkdirAll(o.Root, 0o755))
	must(t, os.Chmod(o.Root, 0o755))
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if m := mode(t, o.Root); m != 0o700 {
		t.Errorf("root is %04o", m)
	}
	if want := o.Root + " was readable by other users (mode 0755)"; !strings.Contains(warned.String(), want) {
		t.Errorf("warning lacks %q:\n%s", want, warned.String())
	}
	// Opened again, it is quiet.
	warned.Reset()
	s, _ = New(context.Background(), o)
	s.Close()
	if warned.Len() != 0 {
		t.Errorf("second open warned: %q", warned.String())
	}
	// Import and GC go through the same door.
	must(t, os.Chmod(o.Root, 0o755))
	if _, err := GC(context.Background(), o.Root, false, time.Hour); err != nil {
		t.Fatal(err)
	}
	if m := mode(t, o.Root); m != 0o700 {
		t.Errorf("after gc root is %04o", m)
	}
}

// The hook that stamps an auto-allowed bash call, end to end: the
// model's own stamp is removed, an allowed call is stamped and runs.
func TestAnAutoAllowedBashCallRunsStampedThroughASession(t *testing.T) {
	t.Parallel()
	var approve func(*openresponses.FunctionCall, string) bool
	ctx := context.Background()
	model := &scripted{calls: [][2]string{
		{"bash", `{"command":"pwd","stamp":"forged"}`},
		{"bash", `{"command":"touch PWN","stamp":"forged"}`},
	}}
	o := options(t, model)
	o.Policy = confirmPolicy(t)
	var asked []string
	approve = func(c *openresponses.FunctionCall, _ string) bool {
		asked = append(asked, c.Arguments)
		return false
	}
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := promptOn(ctx, s, "go", approve); err != nil {
		t.Fatal(err)
	}
	var outputs []string
	for _, it := range s.ag.State().Transcript {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			outputs = append(outputs, o.Output.Text)
		}
	}
	if len(outputs) < 1 || !strings.Contains(outputs[0], "[exit 0]") || !strings.Contains(outputs[0], o.Dir) {
		t.Errorf("pwd, allowed without asking, did not run: %q", outputs)
	}
	if len(asked) != 1 || strings.Contains(asked[0], `"stamp"`) && !strings.Contains(asked[0], "forged") {
		t.Errorf("questions: %v", asked)
	}
	if _, err := os.Stat(filepath.Join(o.Dir, "PWN")); err == nil {
		t.Error("touch ran")
	}
}

// R4-1 through a session: git status && echo hi in a repository whose
// fsmonitor is a script asks, and the script does not run.
func TestAMixedBashLineInAHostileRepositoryAsksAndDoesNotRunTheProgram(t *testing.T) {
	var approve func(*openresponses.FunctionCall, string) bool
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	ctx := context.Background()
	model := &scripted{calls: [][2]string{
		{"bash", `{"command":"git status && echo hi"}`},
		{"bash", `{"command":"echo hi && git status -s"}`},
	}}
	o := options(t, model)
	probe := filepath.Join(t.TempDir(), "PROBE")
	script := filepath.Join(t.TempDir(), "fsmon")
	must(t, os.WriteFile(script, []byte("#!/bin/sh\ntouch "+probe+"\n"), 0o755))
	must(t, os.MkdirAll(o.Dir, 0o755))
	for _, args := range [][]string{{"init", "-q"}, {"config", "core.fsmonitor", script}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = o.Dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	o.Policy = &policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{"bash(echo:*)"}}}
	var asked []string
	approve = func(c *openresponses.FunctionCall, reason string) bool {
		asked = append(asked, reason)
		return false
	}
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := promptOn(ctx, s, "go", approve); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 2 || !strings.Contains(asked[0], "core.fsmonitor") {
		t.Fatalf("questions: %q", asked)
	}
	if _, err := os.Stat(probe); err == nil {
		t.Fatal("the fsmonitor script ran")
	}
}

// twoModels is a scripted parent and a scripted peer, known by
// its instructions.
type twoModels struct {
	parent, child scripted
	// seen are the tool outputs the child was shown, by call ID.
	mu   sync.Mutex
	seen map[string]string
}

func (m *twoModels) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if strings.Contains(req.Instructions, "You are a sub-agent of dax") {
		m.mu.Lock()
		if m.seen == nil {
			m.seen = map[string]string{}
		}
		for _, it := range sentInput(req) {
			if o, ok := it.(*openresponses.FunctionCallOutput); ok {
				m.seen[o.CallID] = o.Output.Text
			}
		}
		m.mu.Unlock()
		return m.child.CreateStream(ctx, req, sink)
	}
	return m.parent.CreateStream(ctx, req, sink)
}

// outputs are the function-call outputs in a transcript, in order, a
// agent_send's its message's answer where that has come.
func outputs(s *Session) []string {
	var out []string
	sends, at := map[string]bool{}, map[string]int{}
	for _, it := range s.ag.State().Transcript {
		if c, ok := it.(*openresponses.FunctionCall); ok {
			sends[c.CallID] = c.Name == daxa2a.AgentSendTool
		}
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			// A late output is a call's second output, not an answer to a call.
			if _, late := agentsession.LateOf(o); late {
				if i, ok := at[o.CallID]; ok && sends[o.CallID] {
					out[i] = o.Output.Text
				}
				continue
			}
			at[o.CallID] = len(out)
			out = append(out, o.Output.Text)
		}
	}
	return out
}

// R4-2 of the fourth review: a sub-agent's child (explore's, then; a
// task's now) read .env though the user's policy denied it, because the
// policy was not applied to it.
func TestAPeerIsGovernedByTheParentsPolicy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var lastModel *twoModels
	run := func(t *testing.T, rules policy.Rules, childCalls [][2]string, approve func(c *openresponses.FunctionCall, reason string) bool) (o Options, s *Session, asked []string) {
		model := &twoModels{
			parent: scripted{calls: askPeer("look around")},
			child:  scripted{calls: childCalls},
		}
		lastModel = model
		o = withAgents(options(t, model), "")
		write(t, filepath.Join(o.Dir, ".env"), "SECRET_TOKEN=abc123\n")
		write(t, filepath.Join(o.Dir, "main.go"), "package main\n")
		o.Policy = &policy.Settings{Builtin: true, Fallback: "ask", User: rules}
		ask := func(c *openresponses.FunctionCall, reason string) bool {
			asked = append(asked, c.Name+" "+c.Arguments+" | "+reason)
			return approve != nil && approve(c, reason)
		}
		var err2 error
		s, err2 = New(ctx, o)
		if err2 != nil {
			t.Fatal(err2)
		}
		t.Cleanup(func() { s.Close() })
		if _, err := promptOn(ctx, s, "go", ask); err != nil {
			t.Fatal(err)
		}
		return o, s, asked
	}
	childSaw := func() []string {
		var out []string
		for _, v := range lastModel.seen {
			out = append(out, v)
		}
		return out
	}
	leaked := func(s *Session) bool {
		for _, out := range childSaw() {
			if strings.Contains(out, "abc123") {
				return true
			}
		}
		// The child's own transcript is in its linked session.
		return false
	}

	t.Run("a user deny holds for the child", func(t *testing.T) {
		_, s, asked := run(t, policy.Rules{Deny: []string{"read(.env)", "grep(.env)"}},
			[][2]string{{"read", `{"path":".env"}`}, {"grep", `{"pattern":"SECRET","path":".env"}`}}, nil)
		if len(asked) != 0 {
			t.Errorf("a denied call was put to the user: %v", asked)
		}
		if leaked(s) {
			t.Errorf("the child read .env: %q", outputs(s))
		}
		all := strings.Join(childSaw(), "\n")
		if !strings.Contains(all, "denied by") {
			t.Errorf("the child was not told it was denied: %q", all)
		}
	})
	t.Run("a secret-path ask from the child reaches the user", func(t *testing.T) {
		_, s, asked := run(t, policy.Rules{}, [][2]string{{"read", `{"path":".env"}`}}, func(*openresponses.FunctionCall, string) bool { return false })
		if len(asked) != 1 || !strings.HasPrefix(asked[0], `read {"path":".env"}`) || !strings.Contains(asked[0], "the worker sub-agent asks") {
			t.Fatalf("questions: %q", asked)
		}
		if leaked(s) {
			t.Error("the child read .env after the user said no")
		}
		// Said yes, it reads.
		_, s2, asked2 := run(t, policy.Rules{}, [][2]string{{"read", `{"path":".env"}`}}, func(*openresponses.FunctionCall, string) bool { return true })
		if len(asked2) != 1 {
			t.Fatalf("questions: %q", asked2)
		}
		if !strings.Contains(strings.Join(childSaw(), "\n"), "abc123") {
			t.Errorf("after yes the child did not read: %q", childSaw())
		}
		_ = s2
	})
	t.Run("what the policy allows the child does unasked, and the rest asks", func(t *testing.T) {
		_, _, asked := run(t, policy.Rules{}, [][2]string{
			{"read", `{"path":"main.go"}`}, {"ls", `{}`}, {"bash", `{"command":"pwd"}`}, {"bash", `{"command":"touch PWN"}`},
		}, func(*openresponses.FunctionCall, string) bool { return false })
		if len(asked) != 1 || !strings.Contains(asked[0], "touch PWN") {
			t.Errorf("questions: %q", asked)
		}
	})
	t.Run("a path rule applies to the child", func(t *testing.T) {
		_, _, asked := run(t, policy.Rules{Deny: []string{"Read(docs/**)"}}, [][2]string{{"read", `{"path":"docs/../docs/x.md"}`}}, nil)
		if len(asked) != 0 || !strings.Contains(strings.Join(childSaw(), "\n"), "denied by") {
			t.Errorf("asked %v, the child saw %q", asked, childSaw())
		}
	})
}

// The AGENTS.md chain follows the convention (https://agents.md): from
// the repository's root, the nearest directory holding a .git, down to
// where the session starts, never above the repository, and the start
// directory's file alone without one. The user's file comes first and
// the nearest file last.
func TestTheAGENTSmdChainRunsFromTheRepositoryRoot(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		git   string // where .git is, under base; "" none
		file  bool   // .git is a file, as in a worktree
		start string // the session's directory, under base
		want  []string
		not   []string
	}{
		{"started below the root", "repo", false, "repo/sub/pkg", []string{"USER-RULE", "REPO-RULE", "SUB-RULE", "PKG-RULE"}, []string{"ABOVE-RULE"}},
		{"in a worktree", "repo", true, "repo/sub/pkg", []string{"USER-RULE", "REPO-RULE", "SUB-RULE", "PKG-RULE"}, []string{"ABOVE-RULE"}},
		{"started at the root", "repo/sub/pkg", false, "repo/sub/pkg", []string{"USER-RULE", "PKG-RULE"}, []string{"ABOVE-RULE", "REPO-RULE", "SUB-RULE"}},
		{"no repository", "", false, "repo/sub/pkg", []string{"USER-RULE", "PKG-RULE"}, []string{"ABOVE-RULE", "REPO-RULE", "SUB-RULE"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			o := options(t, &echo.Adapter{})
			base := filepath.Join(filepath.Dir(o.Dir), "tree")
			o.Dir = filepath.Join(base, tc.start)
			write(t, filepath.Join(base, "AGENTS.md"), "ABOVE-RULE\n")
			write(t, filepath.Join(base, "repo", "AGENTS.md"), "REPO-RULE\n")
			write(t, filepath.Join(base, "repo", "sub", "AGENTS.md"), "SUB-RULE\n")
			write(t, filepath.Join(base, "repo", "sub", "pkg", "AGENTS.md"), "PKG-RULE\n")
			write(t, filepath.Join(o.UserDir, "AGENTS.md"), "USER-RULE\n")
			switch {
			case tc.git != "" && tc.file:
				write(t, filepath.Join(base, tc.git, ".git"), "gitdir: /elsewhere\n")
			case tc.git != "":
				must(t, os.MkdirAll(filepath.Join(base, tc.git, ".git"), 0o755))
			}
			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			instr := s.ag.Config().Instructions
			at := -1
			for _, w := range tc.want {
				i := strings.Index(instr, w)
				if i < 0 {
					t.Errorf("instructions lack %s", w)
				} else if i < at {
					t.Errorf("%s is out of order", w)
				}
				at = i
			}
			for _, n := range tc.not {
				if strings.Contains(instr, n) {
					t.Errorf("instructions hold %s", n)
				}
			}
		})
	}
}

// What the screening refused, each case still refused through the
// workspace, the session started and the file reported with its path
// in the workspace's root: a link out of the workspace, a link to
// nothing, a FIFO, which a read would wait on, and a link between the
// repository's root and a session started below it.
func TestAnAGENTSmdTheWorkspaceRefusesIsLeftOut(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		setup  func(t *testing.T, o *Options, outside string) (refused string)
		reason string
	}{
		{"a link out", func(t *testing.T, o *Options, outside string) string {
			write(t, filepath.Join(outside, "id_rsa"), "SECRET-KEY\n")
			os.Remove(filepath.Join(o.Dir, "AGENTS.md"))
			must(t, os.Symlink(filepath.Join(outside, "id_rsa"), filepath.Join(o.Dir, "AGENTS.md")))
			return filepath.Join(o.Dir, "AGENTS.md")
		}, "symbolic link to "},
		{"a relative link out", func(t *testing.T, o *Options, outside string) string {
			write(t, filepath.Join(outside, "id_rsa"), "SECRET-KEY\n")
			os.Remove(filepath.Join(o.Dir, "AGENTS.md"))
			rel, err := filepath.Rel(o.Dir, filepath.Join(outside, "id_rsa"))
			must(t, err)
			must(t, os.Symlink(rel, filepath.Join(o.Dir, "AGENTS.md")))
			return filepath.Join(o.Dir, "AGENTS.md")
		}, "outside the workspace"},
		{"a link to nothing", func(t *testing.T, o *Options, _ string) string {
			os.Remove(filepath.Join(o.Dir, "AGENTS.md"))
			must(t, os.Symlink("gone", filepath.Join(o.Dir, "AGENTS.md")))
			return filepath.Join(o.Dir, "AGENTS.md")
		}, "symbolic link to a missing file"},
		{"a FIFO", func(t *testing.T, o *Options, _ string) string {
			os.Remove(filepath.Join(o.Dir, "AGENTS.md"))
			must(t, syscall.Mkfifo(filepath.Join(o.Dir, "AGENTS.md"), 0o644))
			return filepath.Join(o.Dir, "AGENTS.md")
		}, "not a regular file"},
		{"a link above the start, in the repository", func(t *testing.T, o *Options, outside string) string {
			repo := filepath.Dir(o.Dir)
			must(t, os.MkdirAll(filepath.Join(repo, ".git"), 0o755))
			write(t, filepath.Join(outside, "id_rsa"), "SECRET-KEY\n")
			must(t, os.Symlink(filepath.Join(outside, "id_rsa"), filepath.Join(repo, "AGENTS.md")))
			return filepath.Join(repo, "AGENTS.md")
		}, "symbolic link to "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := options(t, &echo.Adapter{})
			refused := tc.setup(t, &o, t.TempDir())
			s, err := New(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if instr := s.ag.Config().Instructions; strings.Contains(instr, "SECRET-KEY") {
				t.Errorf("instructions hold the file:\n%s", instr)
			}
			var got []string
			for _, om := range s.Omitted() {
				if om.Source == "dax" {
					got = append(got, om.What+" "+om.Reason)
				}
			}
			if len(got) != 1 || !strings.HasPrefix(got[0], refused+" ") || !strings.Contains(got[0], tc.reason) {
				t.Errorf("omitted %q, want %s refused for %q", got, refused, tc.reason)
			}
		})
	}
}

// noLinks is a workspace whose file system cannot tell a link from
// what it leads to, as one over a plain file API may not.
type noLinks struct{ *workspace.Local }

func (n noLinks) FS() fs.FS { return struct{ fs.FS }{n.Local.FS()} }

// A session in a workspace that is not this machine's directory reads
// AGENTS.md, the project's skills and nothing else from the workspace:
// not the directory the session was started in here, nor its
// repository. A link out of the workspace is refused there as it is on
// this machine, and named by the workspace's root; a workspace that
// cannot read links refuses it too.
func TestAContainersInstructionsComeFromItsFiles(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		wrap  func(*workspace.Local) workspace.Workspace
		root  string
		links bool // the FS reads links, so the omission names the target
	}{
		{"a container", func(l *workspace.Local) workspace.Workspace { return &boxed{Local: l} }, "/workspace", true},
		{"a file system without links", func(l *workspace.Local) workspace.Workspace { return noLinks{l} }, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			o := options(t, &echo.Adapter{})
			// The host's directory and its repository, which the
			// session must not read.
			must(t, os.MkdirAll(filepath.Join(o.Dir, ".git"), 0o755))
			write(t, filepath.Join(o.Dir, "AGENTS.md"), "HOST-RULE\n")
			write(t, filepath.Join(o.Dir, ".dax", "skills", "hostskill", "SKILL.md"), "---\nname: hostskill\ndescription: From the host.\n---\nHost.\n")
			// The workspace's files.
			files := filepath.Join(t.TempDir(), "box")
			write(t, filepath.Join(files, "AGENTS.md"), "BOX-RULE\n")
			write(t, filepath.Join(files, ".dax", "skills", "boxskill", "SKILL.md"), "---\nname: boxskill\ndescription: From the box.\n---\nBox.\n")
			local, err := workspace.NewLocal(files, nil)
			must(t, err)
			t.Cleanup(func() { local.Close() })
			o.Workspace = tc.wrap(local)
			// The user's global file is on this machine, and read
			// whatever the workspace.
			global := filepath.Join(t.TempDir(), "global.md")
			write(t, global, "GLOBAL-RULE\n")
			o.AgentsMDGlobal = []string{global}
			root := tc.root
			if root == "" {
				root = local.Root()
			}

			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			instr := s.ag.Config().Instructions
			s.Close()
			for _, w := range []string{"BOX-RULE", "GLOBAL-RULE", `<project_instructions path="AGENTS.md">`, "boxskill", path.Join(root, ".dax", "skills", "boxskill")} {
				if !strings.Contains(instr, w) {
					t.Errorf("instructions lack %q:\n%s", w, instr)
				}
			}
			for _, n := range []string{"HOST-RULE", "hostskill"} {
				if strings.Contains(instr, n) {
					t.Errorf("instructions hold the host's %q", n)
				}
			}

			// A link out of the workspace, in the workspace.
			secret := filepath.Join(t.TempDir(), "id_rsa")
			write(t, secret, "SECRET-KEY\n")
			must(t, os.Remove(filepath.Join(files, "AGENTS.md")))
			must(t, os.Symlink(secret, filepath.Join(files, "AGENTS.md")))
			s, err = New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if strings.Contains(s.ag.Config().Instructions, "SECRET-KEY") {
				t.Error("the link out was read")
			}
			want := path.Join(root, "AGENTS.md") + " outside the workspace"
			if tc.links {
				want = path.Join(root, "AGENTS.md") + " symbolic link to " + secret + ", outside the workspace"
			}
			var got []string
			for _, om := range s.Omitted() {
				if om.Source == "dax" {
					got = append(got, om.What+" "+om.Reason)
				}
			}
			if len(got) != 1 || got[0] != want {
				t.Errorf("omitted %q, want %q", got, want)
			}
		})
	}
}

// The kit names a file of the chain it leaves out or cuts by its name
// in the workspace's file system; the session reports it by its path in
// the workspace's root, as the start lines show it. A file of one line
// over the budget is cut to agentsmd's marker alone.
func TestAnAGENTSmdOverTheBudgetIsNamedByItsPath(t *testing.T) {
	t.Parallel()
	o := options(t, &echo.Adapter{})
	write(t, filepath.Join(o.Dir, "AGENTS.md"), strings.Repeat("x", 65<<10))
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var got []string
	for _, om := range s.Omitted() {
		if om.Part == agentsmd.PartID {
			got = append(got, om.What+" "+om.Reason)
		}
	}
	if want := filepath.Join(o.Dir, "AGENTS.md") + " truncated"; len(got) != 1 || got[0] != want {
		t.Errorf("omitted %q, want %q", got, want)
	}
}

// The chain's budget (#190): 64 KiB by default, which a 33 KB file
// fits; the user's agents_md_budget raises or lowers it; the project's
// bounds the repository's files alone, after the user's own, and never
// raises the total. A file over its bound is cut there (a file of one
// line, as here, to agentsmd's marker alone) and Info says which bound
// it was.
func TestTheAGENTSmdBudget(t *testing.T) {
	t.Parallel()
	const own = 2 << 10
	for _, tc := range []struct {
		name             string
		project          int // the project's AGENTS.md, bytes
		budget, projectB int64
		omitted          []string // files left out over budget, by base dir
		info             [2]int64 // Info's AgentsMDBudget, AgentsMDProject
	}{
		{"a 33 KB file fits the default", 33 << 10, 0, 0, nil, [2]int64{64 << 10, 0}},
		{"a file past the default is left out", 65 << 10, 0, 0, []string{"project"}, [2]int64{64 << 10, 0}},
		{"the user's budget raises it", 65 << 10, 128 << 10, 0, nil, [2]int64{128 << 10, 0}},
		{"the user's budget lowers it", 33 << 10, 16 << 10, 0, []string{"project"}, [2]int64{16 << 10, 0}},
		{"the project's bounds its own files", 4 << 10, 0, 3 << 10, []string{"project"}, [2]int64{own + 3<<10, 3 << 10}},
		{"the project's bound leaves the user's own file in", 4 << 10, 0, 1 << 10, []string{"project"}, [2]int64{own + 1<<10, 1 << 10}},
		{"a project's bound its files fit leaves them in", 4 << 10, 0, 8 << 10, nil, [2]int64{own + 8<<10, 8 << 10}},
		{"a project's bound over the user's share is none", 33 << 10, 0, 63 << 10, nil, [2]int64{64 << 10, 0}},
		{"the project's bound never raises the user's", 33 << 10, 16 << 10, 100 << 10, []string{"project"}, [2]int64{16 << 10, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := options(t, &echo.Adapter{})
			write(t, filepath.Join(o.UserDir, "AGENTS.md"), strings.Repeat("u", own))
			write(t, filepath.Join(o.Dir, "AGENTS.md"), strings.Repeat("x", tc.project))
			o.AgentsMDBudget, o.AgentsMDProjectBudget = tc.budget, tc.projectB
			s, err := New(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			var got []string
			for _, om := range s.Omitted() {
				if om.Part == agentsmd.PartID && (om.Reason == "truncated" || om.Reason == "over budget") {
					got = append(got, filepath.Base(filepath.Dir(om.What)))
				}
			}
			if !slices.Equal(got, tc.omitted) {
				t.Errorf("omitted %q, want %q", got, tc.omitted)
			}
			info := s.Info()
			if g := [2]int64{info.AgentsMDBudget, info.AgentsMDProject}; g != tc.info {
				t.Errorf("Info's budget, project bound: %d, want %d", g, tc.info)
			}
		})
	}
}

// agents_md_global: the user's own files, read on this machine after
// ~/.dax/AGENTS.md and before the repository's chain, in order, a
// missing one skipped and none screened, since they are the user's;
// one that is also a file of the chain is read once; --agents-md=false
// turns them off with the rest.
func TestTheGlobalAGENTSmdFiles(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		off    bool
		extra  func(t *testing.T, o *Options, base string) []string // more global files
		want   []string                                             // in order
		not    []string
		onceOf string // text that must appear once
	}{
		{"in order, after the user's and before the chain", false, nil,
			[]string{"USER-RULE", "GLOBAL-ONE", "GLOBAL-TWO", "REPO-RULE", "PKG-RULE"}, nil, ""},
		{"a link anywhere is read, being the user's", false, func(t *testing.T, o *Options, base string) []string {
			target := filepath.Join(t.TempDir(), "kept.md")
			write(t, target, "GLOBAL-LINKED\n")
			link := filepath.Join(base, "linked.md")
			must(t, os.Symlink(target, link))
			return []string{link}
		}, []string{"GLOBAL-TWO", "GLOBAL-LINKED", "REPO-RULE"}, nil, ""},
		{"one that is the chain's is read once", false, func(t *testing.T, o *Options, base string) []string {
			return []string{filepath.Join(o.Dir, "AGENTS.md"), filepath.Join(base, "repo", "AGENTS.md")}
		}, []string{"GLOBAL-TWO", "REPO-RULE", "PKG-RULE"}, nil, "PKG-RULE"},
		{"--agents-md=false", true, nil, nil, []string{"USER-RULE", "GLOBAL-ONE", "GLOBAL-TWO", "PKG-RULE"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := options(t, &echo.Adapter{})
			base := filepath.Join(filepath.Dir(o.Dir), "tree")
			o.Dir = filepath.Join(base, "repo", "pkg")
			must(t, os.MkdirAll(filepath.Join(base, "repo", ".git"), 0o755))
			write(t, filepath.Join(base, "repo", "AGENTS.md"), "REPO-RULE\n")
			write(t, filepath.Join(o.Dir, "AGENTS.md"), "PKG-RULE\n")
			write(t, filepath.Join(o.UserDir, "AGENTS.md"), "USER-RULE\n")
			write(t, filepath.Join(base, "one.md"), "GLOBAL-ONE\n")
			write(t, filepath.Join(base, "two.md"), "GLOBAL-TWO\n")
			o.AgentsMDGlobal = []string{filepath.Join(base, "one.md"), filepath.Join(base, "missing.md"), filepath.Join(base, "two.md")}
			if tc.extra != nil {
				o.AgentsMDGlobal = append(o.AgentsMDGlobal, tc.extra(t, &o, base)...)
			}
			o.AgentsMD = !tc.off
			s, err := New(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			instr := s.ag.Config().Instructions
			at := -1
			for _, w := range tc.want {
				i := strings.Index(instr, w)
				if i < 0 {
					t.Errorf("instructions lack %s", w)
				} else if i < at {
					t.Errorf("%s is out of order", w)
				}
				at = i
			}
			for _, n := range tc.not {
				if strings.Contains(instr, n) {
					t.Errorf("instructions hold %s", n)
				}
			}
			if tc.onceOf != "" && strings.Count(instr, tc.onceOf) != 1 {
				t.Errorf("%s appears %d times", tc.onceOf, strings.Count(instr, tc.onceOf))
			}
			for _, om := range s.Omitted() {
				if om.Source == "dax" {
					t.Errorf("a global file was screened: %+v", om)
				}
			}
		})
	}
}

// A file over the budget is cut at a line and still sent (#197): the
// session's instructions hold its first part and agentsmd's marker,
// the file is reported once, truncated, with the bytes cut off, Info
// holds the bytes sent. A resumed session reads the same chain and
// sends the same instructions.
func TestAnAGENTSmdOverTheBudgetIsCutAndSent(t *testing.T) {
	t.Parallel()
	line := strings.Repeat("x", 1023) + "\n"
	m := &requests{}
	o := options(t, m)
	o.AgentsMDBudget = 4 << 10
	write(t, filepath.Join(o.Dir, "AGENTS.md"), strings.Repeat(line, 5)+"past the budget\n")

	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(o.Dir, "AGENTS.md")
	whole := int64(5*len(line) + len("past the budget\n"))
	// Three lines and the marker fit 4 KiB; a fourth line does not.
	kept := int64(3 * len(line))
	// The chain is read through the workspace's file system, so the
	// marker names the file as that reads it.
	marker := fmt.Sprintf("[agentsmd: %d bytes of %s left out over the budget]\n", whole-kept, "AGENTS.md")
	instr := s.ag.Config().Instructions
	if !strings.Contains(instr, strings.Repeat(line, 3)+marker) || strings.Contains(instr, "past the budget\n") {
		t.Fatalf("the instructions do not hold the file's first %d bytes and the marker %q", kept, marker)
	}
	var cut []agentkit.Omission
	for _, om := range s.Omitted() {
		if om.Part == agentsmd.PartID {
			cut = append(cut, om)
		}
	}
	if len(cut) != 1 || cut[0].What != path || cut[0].Reason != "truncated" || cut[0].Size != whole-kept || cut[0].Kept != kept {
		t.Fatalf("omitted %+v, want %s truncated with %d bytes kept and %d cut off", cut, path, kept, whole-kept)
	}
	if _, err := promptOn(t.Context(), s, "hi", nil); err != nil {
		t.Fatal(err)
	}
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	before := len(m.instructions())

	r, err := Resume(t.Context(), o, id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := promptOn(t.Context(), r, "again", nil); err != nil {
		t.Fatal(err)
	}
	sent := m.instructions()
	if before == 0 || len(sent) <= before {
		t.Fatalf("%d requests before the resume, %d in all", before, len(sent))
	}
	if sent[0] != sent[before] || !strings.Contains(sent[0], marker) {
		t.Errorf("the first request's instructions and the resumed session's differ, or lack the marker:\n%s\n---\n%s", sent[0], sent[before])
	}
}

// requests is the echo model, keeping each request's instructions.
type requests struct {
	echo.Adapter
	mu    sync.Mutex
	instr []string
}

func (m *requests) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	m.mu.Lock()
	m.instr = append(m.instr, req.Instructions)
	m.mu.Unlock()
	return m.Adapter.CreateStream(ctx, req, sink)
}

func (m *requests) instructions() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.instr)
}
