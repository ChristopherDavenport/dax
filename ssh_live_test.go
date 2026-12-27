//go:build ssh && linux

package dax

// --workspace ssh:// through the built binary against a real sshd. CI's
// "SSH workspace (sshd)" job runs one on the runner and names it in
// DAX_SSH_HOST, an alias of the runner's ssh configuration. The host is
// this machine, so the test reads the far side's files and processes
// itself.

import (
	"context"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// processesOf are the command lines of the processes that name path.
func processesOf(path string) []string {
	var out []string
	all, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, f := range all {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if line := strings.ReplaceAll(string(b), "\x00", " "); strings.Contains(line, path) {
			out = append(out, line)
		}
	}
	return out
}

func TestSSHLive(t *testing.T) {
	host := liveSetting(t, "DAX_SSH_HOST")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	// The far side's home is this user's: sshd says which, not $HOME, which is
	// the tests' own (ownHome).
	far, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(far.HomeDir, ".cache", "workspace-mcp")
	copies := func() []string {
		found, err := filepath.Glob(filepath.Join(cache, "dax-*"))
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	here, there, home := filepath.Join(root, "here"), filepath.Join(root, "there"), filepath.Join(root, "home")
	for _, d := range []string{here, there, home} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	bin := buildDax(ctx, t, root)
	before := copies()

	var running []string
	model := &oneCall{name: "write", args: `{"path":"made","content":"over ssh\n"}`}
	model.during = func() { running = processesOf(cache + "/dax-") }
	run := func() string {
		out := runBuilt(ctx, t, bin, here, home, model, "--sessions", filepath.Join(root, "sessions"), "--workspace", "ssh://"+host+there)
		if b, err := os.ReadFile(filepath.Join(there, "made")); err != nil || string(b) != "over ssh\n" {
			t.Fatalf("made on the far side = %q, %v; the call answered %q", b, err, model.got())
		}
		if err := os.Remove(filepath.Join(there, "made")); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(here, "made")); err == nil {
			t.Error("the file was written where dax started")
		}
		// The ssh and the shell name the copy too: the server is the one
		// that runs it.
		if !slices.ContainsFunc(running, func(line string) bool { return strings.HasPrefix(line, cache+"/dax-") }) {
			t.Errorf("no server from the copy was found while the session ran, so finding none after it says nothing: %q", running)
		}
		return out
	}

	first := run()
	if !strings.Contains(first, "copying ") {
		t.Errorf("the first run did not copy the program:\n%s", first)
	}
	made := copies()
	if len(made) != len(before)+1 {
		t.Fatalf("the cache holds %v after %v, want one copy more", made, before)
	}
	second := run()
	if strings.Contains(second, "copying ") || !strings.Contains(second, "the cached copy") {
		t.Errorf("the second run did not use the copy made before:\n%s", second)
	}
	if now := copies(); !slices.Equal(now, made) {
		t.Errorf("the cache holds %v, want %v", now, made)
	}

	// Closing the connection ends the server and its shell on the far side.
	var left []string
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		if left = processesOf(cache + "/dax-"); len(left) == 0 || time.Now().After(deadline) {
			break
		}
	}
	if len(left) > 0 {
		t.Errorf("processes of the copy are left after dax ended: %q", left)
	}
}
