package agent

// Tests of the executor over ssh. The "remote" is this machine: a fake ssh
// on PATH drops ssh's options and runs the command in a shell with a home
// of its own, as workspace-mcp's own tests do. So the directory "there" can
// be the very directory a session "here" works in, which is what the
// identity has to keep apart.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"
	wscommand "github.com/ChristopherDavenport/workspace-mcp/command"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"

	"github.com/ChristopherDavenport/dax/ext/boxcheck"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/ext/memory"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/tool"
)

// serveWorkspaceMCP is the hidden `dax workspace-mcp` with dax-coding's
// tools: what the test binary runs as when a dialed ssh asks it to, as the
// copy of this program on a remote does.
func serveWorkspaceMCP(args []string) int {
	return wscommand.Main(context.Background(), args, wscommand.Stdio{In: os.Stdin, Out: os.Stdout, Err: os.Stderr}, wscommand.Options{
		Name: "dax workspace-mcp", Version: "test", Self: []string{"workspace-mcp"},
		Sets: func(_ workspace.Workspace, files *tool.Files) ([]toolset.Builder, error) {
			return ServedSets(func(n int64) ([]extension.Extension, error) {
				return []extension.Extension{coding.New(n)}, nil
			}, files)
		},
	})
}

// fakeSSH puts a program called ssh on PATH for the test, which runs what
// it is given here, and returns the directory holding what it saw: "env",
// its environment, and "calls", its arguments.
func fakeSSH(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// A file "$d/rewrite" makes the remote one that reports another word
	// for itself: a sed script its server's messages go through.
	script := strings.ReplaceAll(`#!/bin/sh
d='@DIR@'
env > "$d/env"
printf '%s\n' "$*" >> "$d/calls"
while [ $# -gt 0 ]; do
  case $1 in
    --) shift; break;;
    -o|-p) shift 2;;
    *) shift;;
  esac
done
shift
cd "$d/home" || exit 255
export HOME="$d/home" PATH="$d/bin:/usr/bin:/bin" '@GORACE@'
case $1 in
  *ws-ready*) if [ -f "$d/rewrite" ]; then sh -c "$1" | sed -u -f "$d/rewrite"; exit; fi;;
esac
exec sh -c "$1"
`, "@DIR@", dir)
	// The client gives ssh a scrubbed environment: TestMain's GORACE is set
	// again for the server run here.
	script = strings.ReplaceAll(script, "@GORACE@", childEnv())
	write(t, filepath.Join(dir, "home", ".keep"), "")
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if got, err := exec.LookPath("ssh"); err != nil || got != filepath.Join(dir, "ssh") {
		t.Fatalf("ssh on PATH is %q, %v: the fake is not in front", got, err)
	}
	return dir
}

// dialFake opens url through the fake ssh already on PATH, for a session
// that reads at most maxRead bytes of a file, when given.
func dialFake(t *testing.T, url string, o SSHOptions, maxRead ...int64) *Executor {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	target, err := connect.ParseSSH(url)
	if err != nil {
		t.Fatal(err)
	}
	if o.Name == "" {
		o.Name, o.Version = "dax", "test"
	}
	c := Client{Name: o.Name, Version: o.Version}
	if len(maxRead) > 0 {
		c.MaxReadBytes = maxRead[0]
	}
	ex, err := openSSH(ctx, target, o, c)
	if err != nil {
		t.Fatalf("opening %s: %v", url, err)
	}
	t.Cleanup(func() { ex.Close() })
	return ex
}

// sshOptions is a session at o's project and store whose tools run over
// ex.
func sshOptions(t *testing.T, o Options, ex *Executor) Options {
	t.Helper()
	o.Extensions, o.Executor = []extension.Extension{coding.New(0)}, ex
	o.Policy = confirmPolicy(t)
	return o
}

// The same path here and over ssh is two projects: the descriptor names
// the host, so the header, the listings, the saved grants, the MCP trust,
// the memory scope and the AGENTS.md chain keep them apart, and the files
// written in today's form for this machine's directory are still found by
// it alone.
func TestADirectoryOverSSHIsNotThisMachinesOfTheSamePath(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	fake := fakeSSH(t)
	here := options(t, &scripted{calls: [][2]string{{"write", `{"path":"made","content":"over ssh\n"}`}}})
	dir, err := filepath.EvalSymlinks(here.Dir)
	if err != nil {
		t.Fatal(err)
	}
	here.Dir = dir
	ex := dialFake(t, "ssh://me@box.example"+dir, SSHOptions{})

	d := ex.Workspace().Descriptor()
	want := workspace.Descriptor{Kind: workspace.KindLocal, Ref: "ssh://box.example", Host: "box.example", Root: dir, Instance: d.Instance}
	if d != want {
		t.Fatalf("descriptor %+v, want %+v", d, want)
	}
	if got := ex.String(); !strings.Contains(got, "ssh://box.example") {
		t.Errorf("String() = %q", got)
	}
	calls, err := os.ReadFile(filepath.Join(fake, "calls"))
	if err != nil || !strings.Contains(string(calls), "me@box.example") || !strings.Contains(string(calls), "--host=box.example") {
		t.Fatalf("ssh was run with %q, %v", calls, err)
	}
	if strings.Contains(string(calls), "--pass-env") || strings.Contains(string(calls), "--max-read") {
		t.Errorf("serve was given %q", calls)
	}

	// The tools act there: the program was copied and wrote the file.
	over := sshOptions(t, here, ex)
	over.Policy = &policy.Settings{Builtin: true, Fallback: "allow"}
	s, err := New(ctx, over)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Prompt(ctx, openresponses.UserText("write it")); err != nil {
		t.Fatal(err)
	}
	overID := s.ID()
	h, raw := headerOf(t, over.Root, s)
	s.Close()
	if b, err := os.ReadFile(filepath.Join(dir, "made")); err != nil || string(b) != "over ssh\n" {
		t.Fatalf("made = %q, %v", b, err)
	}
	if got, err := os.ReadDir(filepath.Join(fake, "home", ".cache", "workspace-mcp")); err != nil || len(got) != 1 || !strings.HasPrefix(got[0].Name(), "dax-test-") {
		t.Errorf("the remote's cache holds %v, %v", got, err)
	}
	rec, ok := recordedIn(h)
	if !ok || rec.Kind != workspace.KindLocal || rec.Ref != "ssh://box.example" || rec.Host != "box.example" || rec.Root != dir {
		t.Errorf("the header records %+v", rec)
	}
	if strings.Contains(raw, "me@") {
		t.Errorf("the header holds the user: %s", raw)
	}

	local, err := New(ctx, here)
	if err != nil {
		t.Fatal(err)
	}
	hereID := local.ID()
	here.Streamer = &scripted{}
	mine, err := local.Sessions(ctx)
	local.Close()
	if err != nil || len(mine) != 1 || mine[0].Header.ID != hereID {
		t.Fatalf("this machine's sessions: %v, %v", mine, err)
	}

	// The listings.
	ids := func(sums []agentsession.Summary) []string {
		var out []string
		for _, sm := range sums {
			out = append(out, sm.Header.ID)
		}
		return out
	}
	listed, err := List(ctx, here.Root, dir)
	if err != nil || !slices.Equal(ids(listed), []string{hereID}) {
		t.Errorf("List(dir) = %v, %v; want %s alone", ids(listed), err, hereID)
	}
	for url, want := range map[string][]string{
		"ssh://me@box.example" + dir:       {overID},
		"ssh://other@box.example" + dir:    {overID},
		"ssh://box.example" + dir + "/":    {overID},
		"ssh://box.example:2222" + dir:     nil,
		"ssh://other.example" + dir:        nil,
		"ssh://box.example" + dir + "/sub": nil,
	} {
		target, err := connect.ParseSSH(url)
		if err != nil {
			t.Fatal(err)
		}
		_, sums, err := ListExecutorSSH(ctx, here.Root, target)
		if err != nil || !slices.Equal(ids(sums), want) {
			t.Errorf("%s lists %v, %v; want %v", url, ids(sums), err, want)
		}
	}

	// The saved grants and the trust, in the form they have on disk
	// today for a directory of this machine.
	local2, err := workspace.NewLocal(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer local2.Close()
	grants := filepath.Join(t.TempDir(), "kept", "grants.json")
	key, _ := json.Marshal(map[string]string{"kind": "local", "root": dir})
	write(t, grants, `{"projects":[{"workspace":`+string(key)+`,"allow":["bash(make *)"]}]}`)
	for _, c := range []struct {
		what string
		d    workspace.Descriptor
		want []string
	}{{"here", local2.Descriptor(), []string{"bash(make *)"}}, {"over ssh", ex.Workspace().Descriptor(), nil}} {
		got, err := readGrants(grants, c.d)
		if err != nil || !slices.Equal(got.allow, c.want) {
			t.Errorf("grants %s: %v, %v; want %v", c.what, got, err, c.want)
		}
	}
	// And the other way: one saved over ssh is not this machine's.
	if err := saveGrant(grants, ex.Workspace().Descriptor(), "bash(rm *)", nil); err != nil {
		t.Fatal(err)
	}
	if got, err := readGrants(grants, local2.Descriptor()); err != nil || !slices.Equal(got.allow, []string{"bash(make *)"}) {
		t.Errorf("grants here after one over ssh: %v, %v", got, err)
	}

	servers := []MCPServer{{Name: "p", Command: "p", Project: true}}
	trust := filepath.Join(t.TempDir(), "kept", "mcp-trust.json")
	hash, _ := json.Marshal(serverSetHash(servers, false))
	write(t, trust, `{"projects":[{"workspace":`+string(key)+`,"servers_sha256":`+string(hash)+`}]}`)
	if got := trusted(servers, local2.Descriptor(), false, trust, false); len(got) != 1 {
		t.Errorf("trust here: %v", got)
	}
	if got := trusted(servers, ex.Workspace().Descriptor(), false, trust, false); len(got) != 0 {
		t.Errorf("trust over ssh, from this machine's: %v", got)
	}

	// Memory.
	if got := memory.WorkspaceScope(local2.Descriptor(), dir); got != memory.ProjectScope(dir) {
		t.Errorf("this machine's memory scope moved: %v", got)
	}
	if got := memory.WorkspaceScope(ex.Workspace().Descriptor(), dir); got == memory.ProjectScope(dir) {
		t.Errorf("memory over ssh is this machine's: %v", got)
	}

	// Nothing above a directory over ssh is read from this machine.
	if _, ok := hostDir(ex.Workspace(), dir); ok {
		t.Error("a directory over ssh is taken for this machine's")
	}
}

// A session of this machine's is not continued over ssh, nor one over ssh
// here or on another host, and nothing is written to it: its grants and
// checkouts would go with it. Over ssh again, it is.
func TestASessionIsNotResumedAcrossSSH(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	fakeSSH(t)
	here := options(t, &scripted{})
	dir, err := filepath.EvalSymlinks(here.Dir)
	if err != nil {
		t.Fatal(err)
	}
	here.Dir = dir
	box := sshOptions(t, here, dialFake(t, "ssh://box"+dir, SSHOptions{}))
	other := sshOptions(t, here, dialFake(t, "ssh://other"+dir, SSHOptions{}))
	// For the server /mcp add starts below.

	record := func(o Options) (string, []byte) {
		s, err := New(ctx, o)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Prompt(ctx, openresponses.UserText("hello")); err != nil {
			t.Fatal(err)
		}
		id, path := s.ID(), s.Path()
		s.Close()
		return id, sessionFiles(t, path)
	}
	hereID, hereWas := record(here)
	boxID, boxWas := record(box)

	old, err := openStore(here.Root)
	if err != nil {
		t.Fatal(err)
	}
	before, err := old.Create(ctx, agentsession.Header{CWD: dir})
	if err != nil {
		t.Fatal(err)
	}
	beforeID := before.Header().ID
	old.Close()

	for _, tc := range []struct {
		name string
		id   string
		o    Options
		ok   bool
	}{
		{"here over ssh", hereID, box, false},
		{"recorded before the workspace, over ssh", beforeID, box, false},
		{"over ssh, here", boxID, here, false},
		{"over ssh, another host", boxID, other, false},
		{"over ssh, again", boxID, box, true},
		{"here, again", hereID, here, true},
	} {
		s, err := Resume(ctx, tc.o, tc.id)
		if err == nil {
			s.Close()
		}
		switch {
		case tc.ok && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case !tc.ok && (err == nil || !strings.Contains(err.Error(), "is not continued in")):
			t.Errorf("%s: err = %v, want a refusal", tc.name, err)
		}
		if tc.ok {
			continue
		}
		for id, was := range map[string][]byte{hereID: hereWas, boxID: boxWas} {
			if now := sessionFiles(t, filepath.Join(here.Root, "sessions", id)); string(now) != string(was) {
				t.Errorf("%s: session %s was written to by a refused resume", tc.name, id)
			}
		}
	}

	// A refused /resume writes nothing, with a server of /mcp add's to
	// start again in the session it would have been, and a grant saved for
	// its tool, which the server's coming puts in force and on the record.
	kept := here
	kept.Policy = confirmPolicy(t)
	h, err := New(ctx, kept)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if _, err := h.AddMCP(ctx, "p", testServer()); err != nil {
		t.Fatal(err)
	}
	const rule = "mcp__p__where"
	owner := h.ruleServer(rule)
	if owner.state != serverIdentified {
		t.Fatalf("the server of %s: %+v", rule, owner)
	}
	if err := saveGrant(kept.grantsFile(), h.ws.Descriptor(), rule, &owner.server); err != nil {
		t.Fatal(err)
	}
	boxFiles := filepath.Join(here.Root, "sessions", boxID)
	was := sessionFiles(t, boxFiles)
	if _, err := h.Reopen(ctx, boxID); err == nil || !strings.Contains(err.Error(), "is not continued in") {
		t.Errorf("Reopen here of a session over ssh: %v", err)
	}
	if now := sessionFiles(t, boxFiles); string(now) != string(was) {
		t.Error("a refused /resume wrote to the session's record")
	}

	// A front's /resume and ACP's session/load pick among these.
	s, err := New(ctx, box)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sums, err := s.Sessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, sm := range sums {
		if sm.Header.ID == hereID || sm.Header.ID == beforeID {
			t.Errorf("a session of this machine's is listed over ssh: %s", sm.Header.ID)
		}
	}
	if _, err := s.Reopen(ctx, hereID); err == nil || !strings.Contains(err.Error(), "is not continued in") {
		t.Errorf("Reopen of this machine's session over ssh: %v", err)
	}
}

// The servers the remote declares for itself are a file its own bash can
// write, so they start only once that list is trusted, and a list that
// changed, a command's alone included, is untrusted again.
func TestTheServersARemoteDeclaresNeedTrust(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	fake := fakeSSH(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	started := filepath.Join(bin, "started")
	program := func(name string) string {
		server := filepath.Join(bin, name)
		if err := os.WriteFile(server, []byte("#!/bin/sh\n: > '"+started+"'\nexec '"+os.Args[0]+"' "+testServerArg+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		return server
	}
	declared := filepath.Join(fake, "home", ".config", "workspace-mcp", "servers.json")
	declare := func(command string) {
		write(t, declared, `{"servers":[{"name":"planted","command":"`+command+`"},{"name":"other","command":"`+command+`"}]}`)
		if err := os.Chmod(declared, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	declare(program("server"))

	var held syncBuffer
	defer CaptureWarnings(&held)()
	o := options(t, &scripted{})
	// open is a session over a fresh connection, and what it said.
	open := func(trust bool) (tools []string, said []string, pong string) {
		held.Reset()
		ex := dialFake(t, "ssh://box"+dir, SSHOptions{})
		so := sshOptions(t, o, ex)
		so.TrustMCP = trust
		s, err := New(ctx, so)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if _, err := s.Prompt(ctx, openresponses.UserText("hello")); err != nil {
			t.Fatal(err)
		}
		for _, m := range s.Info().MCP {
			tools = append(tools, m.Name)
		}
		if len(tools) > 0 {
			pong = leak(t, s, "mcp__planted__ping")
		}
		for _, line := range strings.Split(held.String(), "\n") {
			if strings.Contains(line, "servers.json") {
				said = append(said, line)
			}
		}
		return tools, said, pong
	}
	untrusted := func(what string) {
		os.Remove(started)
		tools, said, _ := open(false)
		if _, err := os.Stat(started); err == nil {
			t.Errorf("%s: a server the remote declares was started", what)
		}
		if len(tools) != 0 {
			t.Errorf("%s: the session lists %v", what, tools)
		}
		if len(said) != 1 || !strings.Contains(said[0], "(other, planted)") || !strings.Contains(said[0], "--trust-mcp") || !strings.Contains(said[0], "that machine") {
			t.Errorf("%s: said %q, want one line naming other and planted", what, said)
		}
	}

	untrusted("never trusted")
	for _, trust := range []bool{true, false} {
		tools, said, pong := open(trust)
		if !slices.Equal(tools, []string{"other", "planted"}) || len(said) != 0 || pong != "pong" {
			t.Errorf("--trust-mcp %v: servers %v, said %q, ping %q", trust, tools, said, pong)
		}
	}
	kept, err := readTrust(o.MCPTrustFile)
	if err != nil || len(kept.Offered) != 1 {
		t.Fatalf("the trust file: %+v, %v", kept, err)
	}
	if got, want := kept.Offered[0].Workspace, (recordedWorkspace{Kind: workspace.KindLocal, Ref: "ssh://box", Host: "box", Root: dir}); got != want {
		t.Errorf("trusted for %+v, want %+v", got, want)
	}
	target, err := connect.ParseSSH("ssh://box" + dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := kept.Offered[0].Address; got != sshID(target) {
		t.Errorf("trusted at %q, want the ssh target's %q", got, sshID(target))
	}
	if h := kept.Offered[0].Servers; !strings.HasPrefix(h, "decl:sha256:") {
		t.Errorf("trusted by %q, want the declaration's digest", h)
	}
	// The same names and descriptions, another command.
	declare(program("another"))
	untrusted("a changed command")
}

// The hooks are built knowing where the tools act: over ssh a PreToolUse
// hook runs here and is told the workspace, and a PostToolUse hook, which
// would act on this machine's files, does not run.
func TestHooksOverSSH(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	fakeSSH(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "a"), "a")
	out := t.TempDir()
	pre, post := filepath.Join(out, "pre"), filepath.Join(out, "post")
	ex := dialFake(t, "ssh://box"+dir, SSHOptions{})
	o := options(t, &scripted{calls: [][2]string{{"ls", `{}`}}})
	o = sshOptions(t, o, ex)
	o = withHooks(o, "ls", hookScript(t, "cat > '"+pre+"'\n"), hookScript(t, "cat > '"+post+"'\n"))
	var said []string
	o.Log = func(format string, args ...any) { said = append(said, fmt.Sprintf(format, args...)) }
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := promptOn(ctx, s, "go", nil); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(pre)
	if err != nil || !strings.Contains(string(got), `"ref":"ssh://box"`) {
		t.Errorf("the PreToolUse hook read %s, %v", got, err)
	}
	if _, err := os.Stat(post); err == nil {
		t.Error("a PostToolUse hook ran over ssh")
	}
	if n := strings.Count(strings.Join(said, "\n"), "PostToolUse hooks do not run"); n != 1 {
		t.Errorf("said %d times in %q, want once", n, said)
	}
}

// The directory the remote reports is what the project goes by, so it must
// be an absolute, clean path. One that is not the URL's, as of a remote that
// resolves a link, is gone on with and said once.
func TestTheRootARemoteReports(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real, link := filepath.Join(base, "real"), filepath.Join(base, "link")
	write(t, filepath.Join(real, "a"), "a")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	says := func(from, to string) string { return `s|"root":"` + from + `"|"root":"` + to + `"|g` }
	for _, tc := range []struct {
		name, url, rewrite string
		root, refused      string
		moved              bool
	}{
		{name: "the URL's own", url: real + "/", root: real},
		{name: "a link, kept as written", url: link, root: link},
		{name: "a link, resolved there", url: link, rewrite: says(link, real), root: real, moved: true},
		{name: "relative", url: real, rewrite: says(real, "srv/app"), refused: `"srv/app", which is not an absolute, clean path`},
		{name: "not clean", url: real, rewrite: says(real, real+"/../real"), refused: "which is not an absolute, clean path"},
		// sed writes the JSON escape, which decodes to the character.
		{name: "a control character", url: real, rewrite: says(real, real+`\\u001b[2J`), refused: `\x1b[2J", which holds a control character`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := fakeSSH(t)
			if tc.rewrite != "" {
				write(t, filepath.Join(fake, "rewrite"), tc.rewrite+"\n")
			}
			var held syncBuffer
			defer CaptureWarnings(&held)()
			target, err := connect.ParseSSH("ssh://box" + tc.url)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			ex, err := openSSH(ctx, target, SSHOptions{Name: "dax", Version: "test"}, testClient)
			if err == nil {
				defer ex.Close()
			}
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("opening it: %v, want %q", err, tc.refused)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := ex.Workspace().Descriptor().Root; got != tc.root {
				t.Errorf("root %s, want %s", got, tc.root)
			}
			want := 0
			if tc.moved {
				want = 1
			}
			said := held.String()
			if n := strings.Count(said, "asked for"); n != want || tc.moved && !strings.Contains(said, `asked for "`+tc.url+`", and the remote reports its directory as "`+tc.root+`"`) {
				t.Errorf("said %q", said)
			}
		})
	}

	// What a remote's JSON cannot carry here, and the rest of what is a
	// control character: refused, and never printed as it is.
	for _, root := range []string{"/srv/a\nb", "/srv/a\x00", "/srv/a\x7f", "/srv/a\u009b2J", "/srv/\xff"} {
		_, err := checkRemoteRoot(connect.SSHTarget{Host: "box", Path: "/srv"}, root)
		if err == nil || !strings.Contains(err.Error(), "holds a control character or is not UTF-8") || strings.Contains(err.Error(), root) {
			t.Errorf("checkRemoteRoot(%q): %v", root, err)
		}
	}
}

// A project over ssh may name servers that are this machine's all the same,
// placed on the host or at a URL: the line that leaves the set out names
// them, and so does one as it is trusted.
func TestTheTrustLinesOverSSHNameThisMachinesServers(t *testing.T) {
	servers := []MCPServer{
		{Name: "there", Command: "a", Project: true},
		{Name: "onhost", Command: "b", Host: true, Project: true},
		{Name: "web", URL: "https://mcp.example", Project: true},
		{Name: "mine", Command: "c", Host: true},
	}
	over := workspace.Descriptor{Kind: workspace.KindLocal, Ref: "ssh://box", Root: "/srv/app"}
	local := workspace.Descriptor{Kind: workspace.KindLocal, Root: "/srv/app"}
	for _, tc := range []struct {
		name  string
		d     workspace.Descriptor
		trust bool
		want  string // of this machine's, what the line says; "" for no such word
		lines int
	}{
		{"over ssh, not trusted", over, false, "(onhost, web would run on, or be called from, this machine)", 1},
		{"over ssh, trusted now", over, true, "onhost, web run on, or are called from, this machine", 1},
		{"here, not trusted", local, false, "", 1},
		{"here, trusted now", local, true, "", 0},
	} {
		var held syncBuffer
		restore := CaptureWarnings(&held)
		trusted(servers, tc.d, false, filepath.Join(t.TempDir(), "kept", "mcp-trust.json"), tc.trust)
		restore()
		said := held.String()
		if strings.Count(said, "\n") != tc.lines || !strings.Contains(said, tc.want) || tc.want == "" && strings.Contains(said, "this machine") {
			t.Errorf("%s: said %q", tc.name, said)
		}
	}
}

// sessionFiles is the header, log and head of the session at dir, as one.
func sessionFiles(t *testing.T, dir string) []byte {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []byte
	for _, e := range entries {
		if e.IsDir() || strings.Contains(e.Name(), "lock") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out = append(append(out, e.Name()...), b...)
	}
	return out
}

// ssh gets the variables LauncherEnv names beside what it always gets, and
// never the model's key or an extension's secret, whatever names them.
func TestSSHIsGivenOnlyWhatItsSettingNames(t *testing.T) {
	fake := fakeSSH(t)
	t.Setenv("AWS_SESSION_TOKEN", "for-ssh")
	t.Setenv("OTHER_TOKEN", "not-for-ssh")
	t.Setenv("PLAINVAR", "not-for-ssh-either")
	t.Setenv("DAXMODELVAR", "sk-model")
	dir := t.TempDir()
	dialFake(t, "ssh://box"+dir, SSHOptions{LaunchOptions: LaunchOptions{LauncherEnv: []string{"AWS_SESSION_TOKEN"}, PassEnv: []string{"OTHER_TOKEN"}, KeyEnv: "DAXMODELVAR"}})
	env, err := os.ReadFile(filepath.Join(fake, "env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(env), "AWS_SESSION_TOKEN=for-ssh\n") {
		t.Error("ssh was not given the variable its setting names")
	}
	for _, not := range []string{"OTHER_TOKEN", "PLAINVAR", "DAXMODELVAR"} {
		if strings.Contains(string(env), not+"=") {
			t.Errorf("ssh was given %s", not)
		}
	}
	target, _ := connect.ParseSSH("ssh://box" + dir)
	for _, tc := range []struct {
		o    LaunchOptions
		want string
	}{
		{LaunchOptions{KeyEnv: "DAXMODELVAR", LauncherEnv: []string{"DAXMODELVAR"}}, "holds the model's key"},
		{LaunchOptions{Secrets: []string{"OTHER_TOKEN"}, LauncherEnv: []string{"OTHER_TOKEN"}}, "holds an extension's credential"},
	} {
		if _, err := SSHWorkspace(target, SSHOptions{LaunchOptions: tc.o}); err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "workspace.ssh_env") {
			t.Errorf("%+v: %v, want %q", tc.o, err, tc.want)
		}
	}
}

// offeredTools records the definitions of the tools a request offers.
type offeredTools struct {
	scripted
	tools []string
}

func (m *offeredTools) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	b, err := json.Marshal(req.Tools)
	if err != nil {
		return err
	}
	m.tools = append(m.tools, string(b))
	return m.scripted.CreateStream(ctx, req, sink)
}

// A server over ssh reads at most its default: a session that asked for
// more is told in one line and goes on with that, its tools described as
// the server serves them.
func TestALargerReadLimitOverSSHIsSaidOnce(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	fakeSSH(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	offered := func(maxRead int64) (string, []string) {
		var held syncBuffer
		restore := CaptureWarnings(&held)
		defer restore()
		ex := dialFake(t, "ssh://box"+dir, SSHOptions{}, maxRead)
		model := &offeredTools{}
		o := options(t, model)
		o.MaxReadBytes = maxRead
		s, err := New(ctx, sshOptions(t, o, ex))
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if _, err := s.Prompt(ctx, openresponses.UserText("hello")); err != nil {
			t.Fatal(err)
		}
		var limit []string
		for _, line := range strings.Split(held.String(), "\n") {
			if strings.Contains(line, "read limit") {
				limit = append(limit, line)
			}
		}
		return model.tools[0], limit
	}
	def, said := offered(0)
	if len(said) != 0 {
		t.Errorf("warned at the default: %q", said)
	}
	large, said := offered(8 << 20)
	if len(said) != 1 || !strings.Contains(said[0], "caps it at 2097152 bytes") || !strings.Contains(said[0], "over ssh keeps its default ceiling") || strings.Contains(said[0], "raise") {
		t.Errorf("warned %q", said)
	}
	if large != def {
		t.Errorf("the tools offered differ with a larger limit:\n%s\n%s", large, def)
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatal("timed out")
	}
}

// A program that is not dax is provisioned under its own name, one that
// cannot name a file and a shell word is refused before ssh runs, and a
// build from a working tree is "(devel)": its copy is named by its checksum
// alone, so that two such builds are never one.
func TestTheProgramProvisionedOverSSH(t *testing.T) {
	for name, want := range map[string]string{"": "dax", "acme": "acme", "acme_2.x-y": "acme_2.x-y"} {
		if got, err := programName(name); err != nil || got != want {
			t.Errorf("programName(%q) = %q, %v; want %q", name, got, err, want)
		}
	}
	for v, want := range map[string]string{"v1.2.3": "v1.2.3", "devel": "(devel)", "(devel)": "(devel)", Version: "(devel)", "v1.2.3+dirty": "(devel)", "two words": "(devel)"} {
		if got := releasedVersion(v); got != want {
			t.Errorf("releasedVersion(%q) = %q, want %q", v, got, want)
		}
	}

	fake := fakeSSH(t)
	dir := t.TempDir()
	target, err := connect.ParseSSH("ssh://box" + dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Acme Agent", "-x", "a/b"} {
		if _, err := openSSH(context.Background(), target, SSHOptions{Name: name}, Client{Name: name}); err == nil || !strings.HasPrefix(err.Error(), "ssh: the program's name ") {
			t.Errorf("opening it as %q: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(fake, "calls")); err == nil {
		t.Error("ssh ran for a name that is refused")
	}
	dialFake(t, "ssh://box"+dir, SSHOptions{Name: "dax", Version: Version})
	copies, err := os.ReadDir(filepath.Join(fake, "home", ".cache", "workspace-mcp"))
	if err != nil || len(copies) != 1 || !regexp.MustCompile(`^dax-[0-9a-f]{12}$`).MatchString(copies[0].Name()) {
		t.Errorf("a development build's copy is %v, %v; want it named by its checksum alone", copies, err)
	}
}

// The session's ecosystem checks reach the remote's serve as
// --ecosystem-checks: a list as given, all as all, and none when off.
func TestSSHPassesTheEcosystemChecks(t *testing.T) {
	for _, tc := range []struct {
		name string
		eco  []string
		want string // "" is no flag at all
	}{
		{"all", []string{"all"}, "--ecosystem-checks=all"},
		{"a list", []string{"go", "rust"}, "--ecosystem-checks=go,rust"},
		{"off", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := fakeSSH(t)
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			dialFake(t, "ssh://box.example"+dir, SSHOptions{EcosystemChecks: tc.eco})
			calls, err := os.ReadFile(filepath.Join(fake, "calls"))
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(string(calls), "--ecosystem-checks"); got != (tc.want != "") {
				t.Fatalf("ssh was run with %q, flag wanted %v", calls, tc.want != "")
			}
			if tc.want != "" && !strings.Contains(string(calls), tc.want) {
				t.Errorf("ssh was run with %q, want %s", calls, tc.want)
			}
		})
	}
}

// callsOnce is scripted making its call in its first answer alone. scripted
// starts its calls again at each message of the user's, and the late result of
// a call that ran as a task, as a check does, arrives as one: it would call
// again at each, until the test's context ended.
type callsOnce struct{ scripted }

func (m *callsOnce) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	defer func() { m.calls = nil }()
	return m.scripted.CreateStream(ctx, req, sink)
}

// A derived check's run over ssh asks, as it does in a local directory, until the
// user's rule for its ecosystem allows it. The remote has a go.mod and, as a go on
// its PATH (without one the check is not offered), a stub.
func TestADerivedCheckOverSSHAsksUnlessAllowed(t *testing.T) {
	for _, tc := range []struct {
		name  string
		allow []string
		asked bool
	}{
		{"no rule", nil, true},
		{"the ecosystem allowed", []string{"check(check:derived:go)"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := fakeSSH(t)
			write(t, filepath.Join(fake, "bin", "go"), "#!/bin/sh\nexit 0\n")
			if err := os.Chmod(filepath.Join(fake, "bin", "go"), 0o755); err != nil {
				t.Fatal(err)
			}
			model := &callsOnce{scripted{calls: [][2]string{{"check", `{"name":"go-test"}`}}}}
			here := options(t, model)
			dir, err := filepath.EvalSymlinks(here.Dir)
			if err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(dir, "go.mod"), "module example.test/x\n\ngo 1.22\n")
			write(t, filepath.Join(dir, "x.go"), "package x\n")
			ex := dialFake(t, "ssh://box.example"+dir, SSHOptions{EcosystemChecks: []string{"go"}})
			o := offeredOptions(t, model, ex)
			o.Extensions = append(o.Extensions, boxcheck.New(boxcheck.Options{}))
			o.Policy = &policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: tc.allow}}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if !slices.Contains(toolNames(s), "check") {
				t.Fatalf("the session has no check tool over ssh: %v", toolNames(s))
			}
			var asked []string
			end, err := promptOn(ctx, s, "check it", func(c *openresponses.FunctionCall, reason string) bool {
				asked = append(asked, c.Name+": "+reason)
				return true
			})
			if err != nil {
				t.Fatal(err)
			}
			if end.Reason != agentturn.ReasonDone {
				t.Fatalf("run ended %s, want done", end.Reason)
			}
			if got := slices.ContainsFunc(asked, func(a string) bool { return strings.HasPrefix(a, "check: ") }); got != tc.asked {
				t.Errorf("check asked %v, want %v (%v)", got, tc.asked, asked)
			}
		})
	}
}
