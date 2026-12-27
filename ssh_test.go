package dax

// --workspace ssh:// on the command line. The "remote" is this machine: a
// fake ssh on PATH runs what it is given here, with a home of its own, and
// the copy it makes of this test binary runs as dax does (TestMain).

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/openresponses/echo"

	"github.com/ChristopherDavenport/dax/internal/config"
)

// fakeSSH makes a program called ssh, which dax finds on the PATH overSSH gives
// it, and returns the directory holding it and what it saw: "calls", its arguments, and "env", its
// environment. A file "swap" there, of two directories, makes the remote a
// machine whose first one holds what the second does here: what it is asked
// to serve and what it reports are under the first name.
func fakeSSH(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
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
unset @RUN@
export HOME="$d/home" PATH=/usr/bin:/bin
case $1 in
  *ws-ready*) if [ -f "$d/swap" ]; then
      read -r at held < "$d/swap"
      sh -c "$(printf '%s\n' "$1" | sed "s|$at|$held|g")" | sed -u "s|\"root\":\"$held\"|\"root\":\"$at\"|g"
      exit
    fi;;
esac
# A file "nolang" makes the remote's program one with no language tools: the
# probe of its serve flags finds none.
if [ -f "$d/nolang" ]; then
  exec sh -c "$(printf '%s\n' "$1" | sed 's/\*language-servers\*/*nothing-of-the-kind*/')"
fi
exec sh -c "$1"
`, "@DIR@", dir)
	script = strings.ReplaceAll(script, "@RUN@", runDaxEnv) // ssh carries no variables
	write(t, filepath.Join(dir, "home", ".keep"), "")
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// overSSH runs dax in dir as its own process, with fakeSSH's ssh first on its
// PATH, and returns an error holding what it wrote to standard error if it did
// not exit 0.
func overSSH(t *testing.T, fake, dir string, args ...string) error {
	t.Helper()
	path := "PATH=" + fake + string(os.PathListSeparator) + os.Getenv("PATH")
	_, stderr, err := startDax(t, dir, "", []string{path}, args...)
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr))
	}
	return nil
}

// writer asks once for the file "made" to be written, then answers, and
// keeps the first request's instructions.
type writer struct {
	echo.Adapter
	mu           sync.Mutex
	instructions string
}

func (w *writer) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	w.mu.Lock()
	if w.instructions == "" {
		w.instructions = req.Instructions
	}
	w.mu.Unlock()
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	for _, it := range req.Input {
		if _, ok := it.(*openresponses.FunctionCallOutput); ok {
			msg, err := em.Message(openresponses.PhaseFinalAnswer)
			if err != nil {
				return err
			}
			if err := msg.Text("done"); err != nil {
				return err
			}
			if err := msg.Close(); err != nil {
				return err
			}
			return em.Complete()
		}
	}
	call, err := em.FunctionCall("", "write")
	if err != nil {
		return err
	}
	if err := call.Arguments(`{"path":"made","content":"over ssh\n"}`); err != nil {
		return err
	}
	if err := call.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// A run with --workspace ssh:// acts in the directory there under its
// config and its AGENTS.md, needs no token, records the host, and is listed
// by that URL without ssh, and not by this directory, though its path there
// is this directory's.
func TestTheWorkspaceOverSSHOnTheCommandLine(t *testing.T) {
	t.Parallel()
	h := t.TempDir()
	here, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fake := fakeSSH(t)
	// The remote has a directory at here's path too, with other files:
	// those of there.
	there, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(fake, "swap"), here+" "+there+"\n")
	write(t, filepath.Join(there, "AGENTS.md"), "This is the remote's AGENTS.md.\n")
	write(t, filepath.Join(here, "AGENTS.md"), "This is the local AGENTS.md.\n")
	root := filepath.Join(t.TempDir(), "sessions")
	model := &writer{}
	server := httptest.NewServer(http.StripPrefix("/v1", openresponses.NewHandler(model)))
	defer server.Close()
	url := "ssh://me@box" + here
	args := []string{
		"--provider", "openresponses", "--base-url", server.URL + "/v1", "--model", "m",
		"--sessions", root, "--mode", "bypassPermissions", "--workspace", url, "-p", "write it",
	}
	if err := overSSH(t, fake, here, args...); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(there, "made")); err != nil || string(b) != "over ssh\n" {
		t.Fatalf("made there = %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(here, "made")); err == nil {
		t.Error("the file was written here")
	}
	if !strings.Contains(model.instructions, "remote's AGENTS.md") || strings.Contains(model.instructions, "local AGENTS.md") {
		t.Errorf("the instructions:\n%s", model.instructions)
	}

	calls, err := os.ReadFile(filepath.Join(fake, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	// Listing runs no ssh.
	list := func(cfg string, f config.Flags) string {
		t.Helper()
		var out bytes.Buffer
		if err := runList(context.Background(), &out, root, here, cfg, f); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out.String())
	}
	at := "  ssh://box:" + here
	if out := list("", config.Flags{Workspace: str(url)}); out == "" || strings.Contains(out, "\n") || !strings.HasSuffix(out, at) {
		t.Errorf("dax sessions list --workspace %s: %q, want one session ending %q", url, out, at)
	}
	cfg := filepath.Join(h, "ssh.json")
	write(t, cfg, `{"workspace":{"url":"`+url+`"}}`)
	if out := list(cfg, config.Flags{}); !strings.HasSuffix(out, at) {
		t.Errorf("dax sessions list with the config's ssh workspace: %q", out)
	}
	if out := list(cfg, config.Flags{Workspace: str("")}); out != "" {
		t.Errorf("this directory lists %q", out)
	}
	if after, err := os.ReadFile(filepath.Join(fake, "calls")); err != nil || !bytes.Equal(after, calls) {
		t.Errorf("listing ran ssh: %v\n%s", err, after[len(calls):])
	}

	// The same session is not resumed here, and box.host's ssh is gone.
	id := strings.Fields(list("", config.Flags{Workspace: str(url)}))[2]
	err = overSSH(t, fake, here, []string{
		"--provider", "openresponses", "--base-url", server.URL + "/v1", "--model", "m",
		"--sessions", root, "--resume", id, "-p", "hi",
	}...)
	if err == nil || !strings.Contains(err.Error(), "is not continued in") {
		t.Errorf("--resume here of a session over ssh: %v", err)
	}
	for _, args := range [][]string{
		{"--box", "--box-host", "ssh://me@build"},
		{"--workspace", "ssh://box/x", "--servers-workspace", "ssh://box/y"},
	} {
		err := overSSH(t, fake, here, append(args, "--sessions", "", "-p", "hi")...)
		want := "docker over ssh is gone: use --workspace ssh://me@build/path"
		if args[0] == "--workspace" {
			want = "--servers-workspace: an ssh URL is for the session's workspace"
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, want %q", args, err, want)
		}
	}
}

// An editor's files are on this machine, so --front acp is refused over
// ssh, whether the flag or your file names the workspace, before ssh runs.
func TestACPIsRefusedOverSSH(t *testing.T) {
	t.Parallel()
	h := t.TempDir()
	fake := fakeSSH(t)
	url := "ssh://box" + t.TempDir()
	cfg := filepath.Join(h, "ssh.json")
	write(t, cfg, `{"workspace":{"url":"`+url+`"}}`)
	for _, over := range [][]string{{"--workspace", url}, {"--config", cfg}} {
		args := append([]string{"--provider", "openresponses", "--base-url", "http://127.0.0.1:1/v1", "--model", "m", "--sessions", t.TempDir(), "--front", "acp"}, over...)
		err := overSSH(t, fake, t.TempDir(), args...)
		if err == nil || !strings.Contains(err.Error(), "--front acp does not go with a workspace over ssh") || strings.Contains(err.Error(), "\n") {
			t.Errorf("%v: %v", over, err)
		}
	}
	if _, err := os.Stat(filepath.Join(fake, "calls")); err == nil {
		t.Error("ssh ran for a front that is refused")
	}
}

// --all lists every session of the store, each with where its tools acted,
// one recorded over ssh among them, and goes with no flag that would pick a
// project.
func TestSessionsListAll(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "sessions")
	one, two := t.TempDir(), t.TempDir()
	server := httptest.NewServer(http.StripPrefix("/v1", openresponses.NewHandler(&writer{})))
	defer server.Close()
	fake := fakeSSH(t)
	there, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct {
		dir  string
		over []string
	}{{one, nil}, {two, nil}, {two, []string{"--workspace", "ssh://box" + there}}} {
		args := append([]string{"--provider", "openresponses", "--base-url", server.URL + "/v1", "--model", "m", "--sessions", root, "--mode", "bypassPermissions", "-p", "write it"}, r.over...)
		if err := overSSH(t, fake, r.dir, args...); err != nil {
			t.Fatal(err)
		}
	}

	all := func(args ...string) (string, error) {
		var out bytes.Buffer
		cmd := newSessionsCmd(program{name: "dax", version: "test"})
		cmd.SetArgs(append([]string{"list", "--all", "--sessions", root}, args...))
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		err := cmd.ExecuteContext(ctx)
		return strings.TrimSpace(out.String()), err
	}
	out, err := all()
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(out, "\n")
	if len(lines) != 3 {
		t.Fatalf("--all lists:\n%s\nwant three sessions", out)
	}
	for _, want := range []string{"  ssh://box:" + there, "  " + two, "  " + one} {
		if !slices.ContainsFunc(lines, func(l string) bool { return strings.HasSuffix(l, want) }) {
			t.Errorf("no line ends %q:\n%s", want, out)
		}
	}
	// Newest first, by the IDs' times: a clock set back between two runs makes the
	// later one the older.
	id := func(l string) string { return strings.Fields(l)[2] }
	if !slices.IsSortedFunc(lines, func(a, b string) int { return strings.Compare(id(b), id(a)) }) {
		t.Errorf("not newest first:\n%s", out)
	}
	for _, args := range [][]string{{"--workspace", "ssh://box/x"}, {"--workspace", ""}, {"--executor", "ssh host dax execute"}, {"--box"}, {"--config", "c.json"}} {
		if _, err := all(args...); err == nil || !strings.Contains(err.Error(), "goes with no "+args[0]) {
			t.Errorf("--all %v: %v", args, err)
		}
	}
}

// The banner of a run over ssh names the host, with its port, and the
// directory.
func TestTheSSHBanner(t *testing.T) {
	t.Parallel()
	ws, err := workspace.NewLocal(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	got := sshLine(described{ws, workspace.Descriptor{Kind: workspace.KindLocal, Ref: "ssh://box:2222", Root: "/srv/app"}})
	if want := "ssh box:2222 · /srv/app"; got != want || elsewhereBanner(frontInfo{Workspace: got}) != "workspace: "+want {
		t.Errorf("sshLine = %q, want %q", got, want)
	}
}

// described is a workspace under another descriptor.
type described struct {
	workspace.Workspace
	d workspace.Descriptor
}

func (w described) Descriptor() workspace.Descriptor { return w.d }

// The session's language_servers go to the remote's serve (--language-servers,
// with its cap), where the tools act, and a remote whose program does not
// serve language tools is said so in plain words, before the session starts.
func TestLanguageServersOverSSH(t *testing.T) {
	t.Parallel()
	here, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fake := fakeSSH(t)
	server := httptest.NewServer(http.StripPrefix("/v1", openresponses.NewHandler(&writer{})))
	defer server.Close()
	args := []string{
		"--provider", "openresponses", "--base-url", server.URL + "/v1", "--model", "m",
		"--sessions", filepath.Join(t.TempDir(), "sessions"), "--mode", "bypassPermissions",
		"--workspace", "ssh://me@box" + here, "--language-servers", "go", "--language-servers-max", "2", "-p", "write it",
	}
	if err := overSSH(t, fake, here, args...); err != nil {
		t.Fatal(err)
	}
	calls, err := os.ReadFile(filepath.Join(fake, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--language-servers=go", "--language-servers-max=2"} {
		if !strings.Contains(string(calls), want) {
			t.Errorf("ssh was not asked for %s:\n%s", want, calls)
		}
	}
	if b, err := os.ReadFile(filepath.Join(here, "made")); err != nil || string(b) != "over ssh\n" {
		t.Errorf("made there = %q, %v", b, err)
	}

	// The same session against a remote program that has no such flag.
	write(t, filepath.Join(fake, "nolang"), "")
	err = overSSH(t, fake, here, args...)
	if err == nil || !strings.Contains(err.Error(), "the remote program does not serve language tools") {
		t.Errorf("a remote with no language tools: %v", err)
	}
	// Without the setting the same remote is fine.
	if err := overSSH(t, fake, here, append(args[:len(args)-6:len(args)-6], "-p", "write it")...); err != nil {
		t.Errorf("a remote with no language tools, none asked: %v", err)
	}
}
