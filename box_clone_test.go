package dax

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/dax/internal/box"
)

// cloneGit isolates git from the machine's config and gives commits a name,
// as internal/box's gitEnv does for its own tests.
func cloneGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	empty := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", empty)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "test")
	t.Setenv("GIT_COMMITTER_NAME", "test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.invalid")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.invalid")
}

// makeRepo makes dir a git repository with one commit, of main.go.
func makeRepo(t *testing.T, dir string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "main.go"}, {"commit", "-q", "-m", "init"}} {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
		}
	}
}

// A process box of a repository starts on a clone: ensureBox prepares the
// clone in the box's state directory, and docker runs the box with the clone
// mounted over the project's path and not the project itself, the manifest
// recording the clone. A clone is refused with no process id, since a kept box
// edits in place, and for a project that is no repository. No docker run is
// made for a refusal.
func TestAProcessBoxStartsOnAClone(t *testing.T) {
	home(t)
	cloneGit(t)
	for _, tc := range []struct {
		name     string
		repo     bool   // the project is a git repository
		lifetime string // the workspace box's lifetime
		id       string // the process box's id, "" for none
		err      string // a part of the refusal, when there is one
	}{
		{name: "a process box of a repository", repo: true, lifetime: box.LifetimeProcess, id: "1a2b3c4d"},
		{name: "a clone with no process id", repo: true, lifetime: box.LifetimeKept, err: "box: clones need a process box"},
		{name: "a clone of a project that is no repository", lifetime: box.LifetimeProcess, id: "1a2b3c4d", err: "is not in a git repository"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.repo {
				makeRepo(t, dir)
			}
			// docker info answers rootful, which a clone needs.
			d := &boxDocker{answers: map[string][]string{
				"info":      {`{"SecurityOptions":["name=seccomp"],"OperatingSystem":"Ubuntu 24.04"}`},
				"ps":        {"", "running\n"},
				"container": {testImage + " " + testInstance + "\n"},
			}}
			c := &box.Client{Runner: d, StateDir: t.TempDir(), StateRoot: t.TempDir()}
			r := box.Resolved{Workspace: box.Settings{
				Profile: box.DefaultProfile, Unit: box.DefaultUnit, Kind: box.KindWorkspace,
				Image: box.DefaultImage, Runtime: box.DefaultRuntime, Memory: box.DefaultMemory, CPUs: box.DefaultCPUs, Pids: box.DefaultPids,
				Files: box.Files{Project: box.FilesClone}, Lifetime: tc.lifetime, Rules: box.Rules{Internet: box.InternetOff},
			}}
			b, _, err := ensureBox(context.Background(), c, dir, r, nil, tc.id, func(string) {})
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("ensureBox = %v, want an error with %q", err, tc.err)
				}
				if slices.ContainsFunc(d.calls, func(call []string) bool { return call[0] == "run" }) {
					t.Errorf("docker ran a box after the refusal: %q", d.calls)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			top, err := filepath.EvalSymlinks(dir)
			if err != nil {
				t.Fatal(err)
			}
			stateDir, err := c.BoxDir(b.Name)
			if err != nil {
				t.Fatal(err)
			}
			clone := filepath.Join(stateDir, "clones", "0")
			var run []string
			for _, call := range d.calls {
				if call[0] == "run" && slices.Contains(call, box.Label+"=1") {
					run = call
				}
			}
			if run == nil {
				t.Fatalf("the box was not run: %q", d.calls)
			}
			if !containsRun(run, []string{"-v", clone + ":" + top}) {
				t.Errorf("the box does not mount its clone %s over %s: %q", clone, top, run)
			}
			if containsRun(run, []string{"-v", top + ":" + top}) {
				t.Errorf("the box mounts the project itself: %q", run)
			}
			m, err := box.ReadManifest(stateDir)
			if err != nil || len(m.Repos) != 1 || m.Repos[0].Path != top || m.Repos[0].Clone != clone {
				t.Errorf("the manifest is %+v (%v), want the clone of %s at %s", m, err, top, clone)
			}
			self, err := box.Self()
			if err != nil {
				t.Fatal(err)
			}
			if m.Runtime != box.DefaultRuntime || m.UID != os.Getuid() || m.GID != os.Getgid() || m.Binary != self {
				t.Errorf("the manifest runs the box with runtime %q as %d:%d from %q, want %q as %d:%d from %q",
					m.Runtime, m.UID, m.GID, m.Binary, box.DefaultRuntime, os.Getuid(), os.Getgid(), self)
			}
			// The manifest's mounts are the ones docker was given, the clone first.
			if len(m.Mounts) == 0 || m.Mounts[0] != (box.Mount{Source: clone, Target: top}) {
				t.Errorf("the manifest's mounts are %+v, want the clone over %s first", m.Mounts, top)
			}
			for _, mt := range m.Mounts {
				if mt.Volume {
					want := "type=volume,src=" + mt.Source + ",dst=" + mt.Target
					if mt.ReadOnly {
						want += ",readonly"
					}
					if !containsRun(run, []string{"--mount", want}) {
						t.Errorf("the box is not given the mount %s: %q", want, run)
					}
					continue
				}
				want := mt.Source + ":" + mt.Target
				if mt.ReadOnly {
					want += ":ro"
				}
				if !containsRun(run, []string{"-v", want}) {
					t.Errorf("the box is not given the mount %s: %q", want, run)
				}
			}
		})
	}
}
