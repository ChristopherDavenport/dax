package box

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// An older client's request sends no guard, and the box is guarded: nil is
// on. A request that says so is what it says.
func TestRequestGuard(t *testing.T) {
	for _, tc := range []struct {
		name string
		req  string
		want bool
	}{
		{name: "an older client's request, with no guard: on", req: `{}`, want: true},
		{name: "guard on", req: `{"guard":true}`, want: true},
		{name: "guard off", req: `{"guard":false}`, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r Request
			if err := json.Unmarshal([]byte(tc.req), &r); err != nil {
				t.Fatal(err)
			}
			got, err := (HostConfig{}).Resolve(r)
			if err != nil {
				t.Fatal(err)
			}
			if got.Guard != tc.want {
				t.Errorf("Resolved.Guard = %v, want %v", got.Guard, tc.want)
			}
		})
	}
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@e.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@e.invalid",
		"GIT_ALLOW_PROTOCOL=file")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func mustMkdir(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
}

// repoWithCommit makes a repository in dir with one commit.
func repoWithCommit(t *testing.T, dir string) {
	t.Helper()
	mustMkdir(t, dir)
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "c")
}

// The guard holds the project's .git read-only, whole, with every
// checked-out submodule's .git, an in-project core.hooksPath and
// .husky; it writes nothing in the repository, and refuses a guard path
// that is a link or leads out of the project.
func TestGuardMounts(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	// No global or system config reaches git: core.hooksPath is the
	// repository's own.
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	submodule := func(t *testing.T, dir, path string) {
		t.Helper()
		lib := filepath.Join(t.TempDir(), "lib")
		repoWithCommit(t, lib)
		gitIn(t, dir, "submodule", "add", "-q", lib, path)
		gitIn(t, dir, "commit", "-q", "-m", "sub")
	}
	for _, tc := range []struct {
		name string
		// setup makes the project in dir (resolved) and returns the
		// paths, relative to dir, the guard should hold.
		setup func(t *testing.T, dir string) []string
		state string
		err   string
		// absent are paths, relative to dir, the guard must not make.
		absent []string
	}{
		{
			name: "a repository: its .git, whole",
			setup: func(t *testing.T, dir string) []string {
				gitIn(t, dir, "init", "-q")
				return []string{".git"}
			},
			state: GuardOn,
		},
		{
			name: "no hooks: none made",
			setup: func(t *testing.T, dir string) []string {
				gitIn(t, dir, "init", "-q")
				if err := os.RemoveAll(filepath.Join(dir, ".git", "hooks")); err != nil {
					t.Fatal(err)
				}
				return []string{".git"}
			},
			state:  GuardOn,
			absent: []string{".git/hooks"},
		},
		{
			name: "a submodule: its .git file, its git dir under .git",
			setup: func(t *testing.T, dir string) []string {
				repoWithCommit(t, dir)
				submodule(t, dir, "sub")
				return []string{".git", "sub/.git"}
			},
			state: GuardOn,
		},
		{
			name: "a submodule nested in a submodule",
			setup: func(t *testing.T, dir string) []string {
				repoWithCommit(t, dir)
				lib := filepath.Join(t.TempDir(), "lib")
				repoWithCommit(t, lib)
				submodule(t, lib, "deep")
				gitIn(t, dir, "submodule", "add", "-q", lib, "sub")
				gitIn(t, dir, "submodule", "update", "-q", "--init", "--recursive")
				gitIn(t, dir, "commit", "-q", "-m", "sub")
				return []string{".git", "sub/.git", "sub/deep/.git"}
			},
			state: GuardOn,
		},
		{
			// deinit empties the directory and leaves it: a program could
			// make a repository there, so the directory itself is held.
			name: "a submodule not checked out: its empty directory held whole",
			setup: func(t *testing.T, dir string) []string {
				repoWithCommit(t, dir)
				submodule(t, dir, "sub")
				gitIn(t, dir, "submodule", "deinit", "-q", "-f", "sub")
				return []string{".git", "sub"}
			},
			state: GuardOn,
		},
		{
			name: "a submodule whose .git is gone, its directory there: the directory held whole",
			setup: func(t *testing.T, dir string) []string {
				repoWithCommit(t, dir)
				submodule(t, dir, "sub")
				if err := os.Remove(filepath.Join(dir, "sub", ".git")); err != nil {
					t.Fatal(err)
				}
				return []string{".git", "sub"}
			},
			state: GuardOn,
		},
		{
			name: "a submodule whose directory is missing: refused, not made",
			setup: func(t *testing.T, dir string) []string {
				repoWithCommit(t, dir)
				submodule(t, dir, "sub")
				if err := os.RemoveAll(filepath.Join(dir, "sub")); err != nil {
					t.Fatal(err)
				}
				return nil
			},
			err:    "git submodule update --init sub",
			absent: []string{"sub"},
		},
		{
			name: "a submodule's core.hooksPath in its own project: held",
			setup: func(t *testing.T, dir string) []string {
				repoWithCommit(t, dir)
				submodule(t, dir, "sub")
				sub := filepath.Join(dir, "sub")
				mustMkdir(t, filepath.Join(sub, "tools", "hooks"))
				gitIn(t, sub, "config", "core.hooksPath", "tools/hooks")
				return []string{".git", "sub/.git", "sub/tools/hooks"}
			},
			state: GuardOn,
		},
		{
			name: "a submodule's core.hooksPath not there yet: refused, not made",
			setup: func(t *testing.T, dir string) []string {
				repoWithCommit(t, dir)
				submodule(t, dir, "sub")
				gitIn(t, filepath.Join(dir, "sub"), "config", "core.hooksPath", "tools/hooks")
				return nil
			},
			err:    "not there yet",
			absent: []string{"sub/tools"},
		},
		{
			name: "a submodule's .husky: held",
			setup: func(t *testing.T, dir string) []string {
				repoWithCommit(t, dir)
				submodule(t, dir, "sub")
				mustMkdir(t, filepath.Join(dir, "sub", ".husky"))
				return []string{".git", "sub/.git", "sub/.husky"}
			},
			state: GuardOn,
		},
		{
			name: "include.path into the project: its file held",
			setup: func(t *testing.T, dir string) []string {
				gitIn(t, dir, "init", "-q")
				mustMkdir(t, filepath.Join(dir, "tools"))
				if err := os.WriteFile(filepath.Join(dir, "tools", "gitconfig"), []byte("[user]\n\tname = t\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				gitIn(t, dir, "config", "include.path", "../tools/gitconfig")
				return []string{".git", "tools/gitconfig"}
			},
			state: GuardOn,
		},
		{
			name: "includeIf.*.path into the project: its file held",
			setup: func(t *testing.T, dir string) []string {
				gitIn(t, dir, "init", "-q")
				mustMkdir(t, filepath.Join(dir, "tools"))
				if err := os.WriteFile(filepath.Join(dir, "tools", "gitconfig"), []byte("[user]\n\tname = t\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				gitIn(t, dir, "config", "includeIf.onbranch:main.path", "../tools/gitconfig")
				return []string{".git", "tools/gitconfig"}
			},
			state: GuardOn,
		},
		{
			name: "include.path into the project from the home directory: its file held",
			setup: func(t *testing.T, dir string) []string {
				gitIn(t, dir, "init", "-q")
				t.Setenv("HOME", dir)
				mustMkdir(t, filepath.Join(dir, "tools"))
				if err := os.WriteFile(filepath.Join(dir, "tools", "gitconfig"), []byte("[user]\n\tname = t\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				gitIn(t, dir, "config", "include.path", "~/tools/gitconfig")
				return []string{".git", "tools/gitconfig"}
			},
			state: GuardOn,
		},
		{
			name: "include.path into the project, not there yet: refused, not made",
			setup: func(t *testing.T, dir string) []string {
				gitIn(t, dir, "init", "-q")
				gitIn(t, dir, "config", "include.path", "../tools/gitconfig")
				return nil
			},
			err:    "not there yet",
			absent: []string{"tools"},
		},
		{
			name: "include.path outside the project: the box cannot reach it, none held",
			setup: func(t *testing.T, dir string) []string {
				gitIn(t, dir, "init", "-q")
				out := filepath.Join(t.TempDir(), "gitconfig")
				if err := os.WriteFile(out, []byte("[user]\n\tname = t\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				gitIn(t, dir, "config", "include.path", out)
				return []string{".git"}
			},
			state: GuardOn,
		},
		{
			name: "include.path a link in the project: refused",
			setup: func(t *testing.T, dir string) []string {
				gitIn(t, dir, "init", "-q")
				target := filepath.Join(t.TempDir(), "gitconfig")
				if err := os.WriteFile(target, []byte("[user]\n\tname = t\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				mustMkdir(t, filepath.Join(dir, "tools"))
				if err := os.Symlink(target, filepath.Join(dir, "tools", "gitconfig")); err != nil {
					t.Fatal(err)
				}
				gitIn(t, dir, "config", "include.path", "../tools/gitconfig")
				return nil
			},
			err: "symbolic link",
		},
		{
			name: "a worktree whose git dir is outside the project: its .git file",
			setup: func(t *testing.T, dir string) []string {
				main := t.TempDir()
				repoWithCommit(t, main)
				if err := os.Remove(dir); err != nil {
					t.Fatal(err)
				}
				gitIn(t, main, "worktree", "add", "-q", dir)
				return []string{".git"}
			},
			state: GuardOn,
		},
		{
			name: "a .git file whose git dir is in the project: both",
			setup: func(t *testing.T, dir string) []string {
				mustMkdir(t, filepath.Join(dir, "meta"))
				gitIn(t, dir, "init", "-q", "--separate-git-dir", filepath.Join(dir, "meta", "repo.git"))
				return []string{".git", "meta/repo.git"}
			},
			state: GuardOn,
		},
		{
			name: "core.hooksPath in the project",
			setup: func(t *testing.T, dir string) []string {
				gitIn(t, dir, "init", "-q")
				mustMkdir(t, filepath.Join(dir, "tools", "hooks"))
				gitIn(t, dir, "config", "core.hooksPath", "tools/hooks")
				return []string{".git", "tools/hooks"}
			},
			state: GuardOn,
		},
		{
			name: "core.hooksPath in the project, not there yet: refused, not made",
			setup: func(t *testing.T, dir string) []string {
				gitIn(t, dir, "init", "-q")
				gitIn(t, dir, "config", "core.hooksPath", "tools/hooks")
				return nil
			},
			err:    "not there yet",
			absent: []string{"tools"},
		},
		{
			name: "core.hooksPath outside the project: the box cannot reach it",
			setup: func(t *testing.T, dir string) []string {
				gitIn(t, dir, "init", "-q")
				gitIn(t, dir, "config", "core.hooksPath", t.TempDir())
				return []string{".git"}
			},
			state: GuardOn,
		},
		{
			name: "core.hooksPath the project's root: refused",
			setup: func(t *testing.T, dir string) []string {
				gitIn(t, dir, "init", "-q")
				gitIn(t, dir, "config", "core.hooksPath", ".")
				return nil
			},
			err: "project's root",
		},
		{
			name: "core.hooksPath through a link in the project: refused",
			setup: func(t *testing.T, dir string) []string {
				gitIn(t, dir, "init", "-q")
				mustMkdir(t, filepath.Join(dir, "real", "hooks"))
				if err := os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "tools")); err != nil {
					t.Fatal(err)
				}
				gitIn(t, dir, "config", "core.hooksPath", "tools/hooks")
				return nil
			},
			err: "symbolic link",
		},
		{
			name: ".husky",
			setup: func(t *testing.T, dir string) []string {
				gitIn(t, dir, "init", "-q")
				mustMkdir(t, filepath.Join(dir, ".husky"))
				return []string{".git", ".husky"}
			},
			state: GuardOn,
		},
		{
			name: ".husky a link: refused, the link would stay writable",
			setup: func(t *testing.T, dir string) []string {
				gitIn(t, dir, "init", "-q")
				mustMkdir(t, filepath.Join(dir, "husky"))
				if err := os.Symlink(filepath.Join(dir, "husky"), filepath.Join(dir, ".husky")); err != nil {
					t.Fatal(err)
				}
				return nil
			},
			err: "symbolic link",
		},
		{
			name: ".git a link: refused",
			setup: func(t *testing.T, dir string) []string {
				real := filepath.Join(dir, "repo")
				mustMkdir(t, real)
				gitIn(t, real, "init", "-q")
				if err := os.Symlink(filepath.Join(real, ".git"), filepath.Join(dir, ".git")); err != nil {
					t.Fatal(err)
				}
				return nil
			},
			err: "symbolic link",
		},
		{
			name: "hooks a link out of the project: held with the read-only .git",
			setup: func(t *testing.T, dir string) []string {
				gitIn(t, dir, "init", "-q")
				hooks := filepath.Join(dir, ".git", "hooks")
				if err := os.RemoveAll(hooks); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(t.TempDir(), hooks); err != nil {
					t.Fatal(err)
				}
				return []string{".git"}
			},
			state: GuardOn,
		},
		{
			// git's -z records keep a key with a space whole, and a value
			// with one too: the file is held.
			name: "include.path with a space in its file: its file held",
			setup: func(t *testing.T, dir string) []string {
				gitIn(t, dir, "init", "-q")
				mustMkdir(t, filepath.Join(dir, "tools"))
				if err := os.WriteFile(filepath.Join(dir, "tools", "my config"), []byte("[user]\n\tname = t\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				gitIn(t, dir, "config", "include.path", "../tools/my config")
				return []string{".git", "tools/my config"}
			},
			state: GuardOn,
		},
		{
			// A key whose subsection has a space: split at the space, the
			// value would not be the file git reads.
			name: "includeIf with a space in its condition: its file held",
			setup: func(t *testing.T, dir string) []string {
				gitIn(t, dir, "init", "-q")
				mustMkdir(t, filepath.Join(dir, "tools"))
				if err := os.WriteFile(filepath.Join(dir, "tools", "gitconfig"), []byte("[user]\n\tname = t\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				gitIn(t, dir, "config", "includeIf.gitdir:/no such dir/.path", "../tools/gitconfig")
				return []string{".git", "tools/gitconfig"}
			},
			state: GuardOn,
		},
		{
			name: "not a repository",
			setup: func(t *testing.T, dir string) []string {
				return nil
			},
			state: GuardNotRepo,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			dir = filepath.Join(dir, "project")
			mustMkdir(t, dir)
			rel := tc.setup(t, dir)
			mounts, state, err := GuardMounts(context.Background(), dir)
			for _, a := range tc.absent {
				if _, serr := os.Lstat(filepath.Join(dir, a)); serr == nil {
					t.Errorf("%s was made in the repository", a)
				}
			}
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("GuardMounts = %v, %q, %v; want an error naming %q", mounts, state, err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if state != tc.state {
				t.Errorf("state %q, want %q", state, tc.state)
			}
			var want []string
			for _, r := range rel {
				want = append(want, filepath.Join(dir, r))
			}
			slices.Sort(want)
			if !slices.Equal(mounts, want) {
				t.Errorf("mounts\n got %q\nwant %q", mounts, want)
			}
		})
	}
}

// A guarded box mounts each guard path read-only after the project's
// read-write mount; its spec label and guard label differ from the same
// box without one, and from one whose guard holds other paths.
func TestRunArgsGuard(t *testing.T) {
	spec := testSpec(t)
	plain := RunArgs(spec, "bin", "172.30.0.2", "")
	guarded := spec
	guarded.Guard, guarded.GuardState = true, GuardOn
	guarded.GuardMounts = []string{spec.Dir + "/.git", spec.Dir + "/.husky"}
	args := RunArgs(guarded, "bin", "172.30.0.2", "")
	joined := strings.Join(args, " ")
	project := strings.Index(joined, "-v "+spec.Dir+":"+spec.Dir+" ")
	dotgit := strings.Index(joined, "-v "+spec.Dir+"/.git:"+spec.Dir+"/.git:ro")
	husky := strings.Index(joined, "-v "+spec.Dir+"/.husky:"+spec.Dir+"/.husky:ro")
	if project < 0 || dotgit < 0 || husky < 0 || !(project < dotgit && dotgit < husky) {
		t.Errorf("guard mounts missing or before the project's:\n%s", joined)
	}
	if strings.Contains(strings.Join(plain, " "), ":ro -v") && strings.Contains(strings.Join(plain, " "), ".git") {
		t.Errorf("an unguarded box mounts git paths: %q", plain)
	}
	if specLabel(spec) == specLabel(guarded) {
		t.Error("the guard is not in the spec label")
	}
	other := guarded
	other.GuardMounts = append(append([]string(nil), guarded.GuardMounts...), spec.Dir+"/sub/.git")
	if specLabel(other) == specLabel(guarded) || guardTag(other) == guardTag(guarded) {
		t.Error("other guard paths read as the same guard")
	}
	if guardTag(spec) != "none" {
		t.Errorf("guardTag of an unguarded box = %q", guardTag(spec))
	}
	if !strings.Contains(joined, labelGuard+"="+guardTag(guarded)) {
		t.Errorf("no guard label: %s", joined)
	}
}

// The directories strictly between the project and a guard path, parents
// first, once each, sorted by depth and then path.
func TestGuardDirs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mounts []string
		want   []string
	}{
		{name: "the project's .git: no directory between", mounts: []string{"/p/.git"}},
		{name: "one directory", mounts: []string{"/p/sub/.git"}, want: []string{"/p/sub"}},
		{name: "nested and shared, parents first, each once",
			mounts: []string{"/p/sub/deep/.git", "/p/sub/.git", "/p/tools/hooks"},
			want:   []string{"/p/sub", "/p/tools", "/p/sub/deep"}},
		{name: "outside the project: none", mounts: []string{"/elsewhere/x/.git"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := guardDirs("/p", tc.mounts); !slices.Equal(got, tc.want) {
				t.Errorf("guardDirs = %q, want %q", got, tc.want)
			}
		})
	}
}

// A guarded box mounts the directories between the project and each guard
// path read-write, parents first, then the guard paths read-only, all over
// the project's read-write mount: no parent of a guard path can be moved
// aside, and a mount point cannot be renamed.
func TestRunArgsGuardsParentsFirst(t *testing.T) {
	spec := testSpec(t)
	spec.Guard, spec.GuardState = true, GuardOn
	spec.GuardMounts = []string{spec.Dir + "/sub/.git", spec.Dir + "/tools/hooks"}
	joined := " " + strings.Join(RunArgs(spec, "bin", "172.30.0.2", ""), " ") + " "
	want := []string{
		" -v " + spec.Dir + ":" + spec.Dir + " ",
		" -v " + spec.Dir + "/sub:" + spec.Dir + "/sub ",
		" -v " + spec.Dir + "/tools:" + spec.Dir + "/tools ",
		" -v " + spec.Dir + "/sub/.git:" + spec.Dir + "/sub/.git:ro ",
		" -v " + spec.Dir + "/tools/hooks:" + spec.Dir + "/tools/hooks:ro ",
	}
	last := -1
	for _, w := range want {
		i := strings.Index(joined, w)
		if i < 0 || i < last {
			t.Fatalf("RunArgs lack %q in this order:\n%s", w, joined)
		}
		last = i
	}
}

// A read-write unit is held as the box is: the same guard paths read-only
// and the directories between read-write, over its project, after it. A
// read-only unit gets none of them. The guard is held apart from the
// unit's declaration (unitSpecLabel), in its own tag, so a guard that
// changes makes the unit again rather than refusing it.
func TestUnitRunArgsGuardsAReadWriteUnit(t *testing.T) {
	spec := testUnitSpec(t)
	spec.Files = Files{Project: FilesRW}
	guarded := spec
	guarded.Guard, guarded.GuardState = true, GuardOn
	guarded.GuardMounts = []string{spec.Dir + "/.git", spec.Dir + "/sub/.git"}
	args := " " + strings.Join(UnitRunArgs(guarded, "172.31.0.2", ""), " ") + " "
	last := -1
	for _, w := range []string{
		" -v " + spec.Dir + ":" + spec.Dir + " ",
		" -v " + spec.Dir + "/sub:" + spec.Dir + "/sub ",
		" -v " + spec.Dir + "/.git:" + spec.Dir + "/.git:ro ",
		" -v " + spec.Dir + "/sub/.git:" + spec.Dir + "/sub/.git:ro ",
	} {
		i := strings.Index(args, w)
		if i < 0 || i < last {
			t.Fatalf("unit args lack %q in this order:\n%s", w, args)
		}
		last = i
	}
	if plain := " " + strings.Join(UnitRunArgs(spec, "172.31.0.2", ""), " ") + " "; strings.Contains(plain, "/.git") {
		t.Errorf("an unguarded unit mounts git paths: %s", plain)
	}
	ro := guarded
	ro.Files = Files{Project: FilesRO}
	if j := " " + strings.Join(UnitRunArgs(ro, "172.31.0.2", ""), " ") + " "; strings.Contains(j, "/.git") {
		t.Errorf("a read-only unit mounts guard paths: %s", j)
	}
	if unitSpecLabel(guarded) != unitSpecLabel(spec) {
		t.Error("the guard is in the unit's declaration label, so a guard change would refuse the unit")
	}
	if guardTag(guarded) == guardTag(spec) {
		t.Error("the guard is not in the unit's guard tag")
	}
	other := guarded
	other.GuardMounts = []string{spec.Dir + "/.git"}
	if guardTag(other) == guardTag(guarded) {
		t.Error("other guard paths read as the same unit's guard")
	}
}

// The guard's git calls keep no variable that points git at another
// repository, index or config, and keep the prompts off.
func TestGuardEnvDropsRepositoryPointers(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   []string
		want []string
	}{
		{name: "the repository pointers go",
			in: []string{"HOME=/h", "GIT_DIR=/x", "GIT_WORK_TREE=/x", "GIT_COMMON_DIR=/x", "GIT_INDEX_FILE=/x",
				"GIT_OBJECT_DIRECTORY=/x", "GIT_ALTERNATE_OBJECT_DIRECTORIES=/x", "GIT_CONFIG=/x",
				"GIT_CONFIG_PARAMETERS=/x", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.fsmonitor", "GIT_CONFIG_VALUE_0=x"},
			want: []string{"HOME=/h", "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=", "GIT_OPTIONAL_LOCKS=0"}},
		{name: "other variables stay",
			in:   []string{"GIT_CONFIG_GLOBAL=/dev/null", "GIT_SSH_COMMAND=ssh", "PATH=/bin"},
			want: []string{"GIT_CONFIG_GLOBAL=/dev/null", "GIT_SSH_COMMAND=ssh", "PATH=/bin", "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=", "GIT_OPTIONAL_LOCKS=0"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := guardEnv(tc.in); !slices.Equal(got, tc.want) {
				t.Errorf("guardEnv = %q, want %q", got, tc.want)
			}
		})
	}
}

// A box made without the guard, or with another, is refused by a
// session that asks for one, and the refusal names the guard.
func TestEnsureRefusesAnotherGuard(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "init", "-q")
	spec := testSpec(t)
	spec.Dir = dir
	bin, err := binaryLabel(spec.Binary)
	if err != nil {
		t.Fatal(err)
	}
	made := spec
	made.Guard = true
	made.GuardMounts, made.GuardState, err = GuardMounts(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	guarded := spec
	guarded.Guard = true
	for _, tc := range []struct {
		name string
		// ps is what docker says the box is: its spec label, dax, and the
		// guard's tag when it has one (none, as before the guard, when not).
		ps   string
		ask  Spec
		said []string
	}{
		// A box made before the guard, asked for it (on by default).
		{name: "made without the guard, asked for it", ps: "running\t" + specLabel(spec) + "\t" + bin + "\n", ask: guarded,
			said: []string{"was made without the git guard, which is now on by default", "run `dax box down` in the project", "box.guard false in your config"}},
		// A box made with the guard, asked without it.
		{name: "made with the guard, asked without it", ps: "running\t" + specLabel(made) + "\t" + bin + "\t" + guardTag(made) + "\n", ask: spec,
			said: []string{"was made with the git guard, which these settings turn off", "run `dax box down` in the project"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{answers: map[string][]answer{"ps": {{out: tc.ps}}}}
			_, err := (&Client{Runner: f}).Ensure(context.Background(), tc.ask)
			for _, want := range tc.said {
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("Ensure = %v, want %q", err, want)
				}
			}
			for _, c := range f.calls {
				if c[0] == "run" || c[0] == "rm" {
					t.Errorf("docker %q: the box was touched", c)
				}
			}
		})
	}
}

// A box made with another repository state for the guard (its paths
// changed) is refused with the generic reason, naming dax box down run in
// the project.
func TestGuardRefusalOfChangedPaths(t *testing.T) {
	spec := testSpec(t)
	spec.Guard = true
	spec.GuardState = GuardOn
	spec.GuardMounts = []string{spec.Dir + "/.git"}
	other := spec
	other.GuardMounts = []string{spec.Dir + "/.git", spec.Dir + "/sub/.git"}
	err := guardRefusal(spec, guardTag(other))
	if err == nil || !strings.Contains(err.Error(), "another git guard") || !strings.Contains(err.Error(), "run `dax box down` in the project") {
		t.Fatalf("guardRefusal = %v, want the generic refusal naming dax box down run in the project", err)
	}
	if strings.Contains(err.Error(), "dax box down "+spec.Name) {
		t.Errorf("guardRefusal names the box in the command: %v", err)
	}
}

// A box says what its git guard holds each time it starts: the
// repository's .git read-only, a project that is no repository, or the
// guard off, which says the .git is writable.
func TestEnsureGuardNotice(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	for _, tc := range []struct {
		name string
		// repo, when the project is a repository.
		repo bool
		// guard is the box's guard setting (Spec.Guard).
		guard bool
		// state is the guard's state the box reports; "" when off.
		state string
		// said is what the box's notice must contain.
		said string
	}{
		{name: "guarded repository", repo: true, guard: true, state: GuardOn,
			said: "the repository's .git is read-only in this box, so commit outside it; box.guard false in your config gives the box full access, as before"},
		{name: "guarded project that is no repository", guard: true, state: GuardNotRepo,
			said: "the project is not a git repository, so nothing in it is held read-only, and the box can make the project itself a repository"},
		{name: "guard off", repo: true,
			said: "the repository's .git is writable in this box (box.guard false), so git you run on this machine may run what the box wrote there"},
		{name: "guard off in a project that is no repository",
			said: "the repository's .git is writable in this box (box.guard false)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if tc.repo {
				gitIn(t, dir, "init", "-q")
			}
			spec := testSpec(t)
			spec.Dir = dir
			spec.Rules = Rules{Internet: InternetOff}
			bin, err := binaryLabel(spec.Binary)
			if err != nil {
				t.Fatal(err)
			}
			made := spec
			if tc.guard {
				made.Guard = true
				made.GuardMounts, made.GuardState, err = GuardMounts(context.Background(), dir)
				if err != nil {
					t.Fatal(err)
				}
				if made.GuardFiles, err = guardFiles(made); err != nil {
					t.Fatal(err)
				}
			}
			f := &fake{answers: map[string][]answer{
				"ps":       {{out: "running\t" + specLabel(made) + "\t" + bin + "\t" + guardTag(made) + "\t" + made.GuardFiles + "\n"}},
				"ps proxy": {{out: "running\t" + bin + "\n"}},
			}}
			var notices []string
			c := &Client{Runner: f, StateDir: t.TempDir(), Notice: func(m string) { notices = append(notices, m) }}
			ask := spec
			ask.Guard = tc.guard
			b, err := c.Ensure(context.Background(), ask)
			if err != nil {
				t.Fatal(err)
			}
			if b.Guard != tc.state {
				t.Errorf("guard %q, want %q", b.Guard, tc.state)
			}
			said := slices.ContainsFunc(notices, func(n string) bool { return strings.Contains(n, tc.said) })
			if !said {
				t.Errorf("no notice %q in %q", tc.said, notices)
			}
		})
	}
}

// Guard paths fold into their parents whatever order they come in, and
// each destination is mounted once: "tools-x" is a sibling of "tools" that
// sorts between "tools" and "tools/y", and "tools" is a guard path itself
// as well as a directory between the project and "tools/y/.git".
func TestFoldMounts(t *testing.T) {
	const p = "/p"
	for _, tc := range []struct {
		name string
		in   []string
		want []string
	}{
		{name: "tools, tools-x, tools/y in order", in: []string{p + "/tools", p + "/tools-x", p + "/tools/y"}, want: []string{p + "/tools", p + "/tools-x"}},
		{name: "the child first", in: []string{p + "/tools/y", p + "/tools-x", p + "/tools"}, want: []string{p + "/tools", p + "/tools-x"}},
		{name: "a repeat once", in: []string{p + "/tools", p + "/tools-x", p + "/tools", p + "/tools-x"}, want: []string{p + "/tools", p + "/tools-x"}},
		{name: "a guard path under a directory that is a guard path: one mount", in: []string{p + "/tools/y/.git", p + "/tools"}, want: []string{p + "/tools"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := foldMounts(tc.in); !slices.Equal(got, tc.want) {
				t.Errorf("foldMounts = %q, want %q", got, tc.want)
			}
			// Docker is given one mount per destination.
			seen := map[string]bool{}
			args := guardArgs(Spec{Guard: true, Dir: p, GuardMounts: tc.in})
			for i := 0; i+1 < len(args); i += 2 {
				dst := strings.Split(args[i+1], ":")[1]
				if seen[dst] {
					t.Errorf("destination %s mounted twice in %q", dst, args)
				}
				seen[dst] = true
			}
		})
	}
}

// A guarded spec under a Kata runtime is refused when a guard path is a
// regular file, which Kata empties on this machine; a directory, a
// runtime that is not Kata, and an unguarded spec are not.
func TestCheckKataFiles(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, ".husky")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "tools")
	mustMkdir(t, sub)
	for _, tc := range []struct {
		name    string
		runtime string
		guard   bool
		mounts  []string
		refused bool
	}{
		{name: "kata, a file: refused", runtime: "io.containerd.kata.v2", guard: true, mounts: []string{file}, refused: true},
		{name: "kata-qemu, a file among directories: refused", runtime: "kata-qemu", guard: true, mounts: []string{sub, file}, refused: true},
		{name: "kata, directories only: not refused", runtime: "io.containerd.kata.v2", guard: true, mounts: []string{sub}},
		{name: "runsc, a file: not refused", runtime: "runsc", guard: true, mounts: []string{file}},
		{name: "kata, no guard: not refused", runtime: "io.containerd.kata.v2", mounts: []string{file}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := Spec{Name: "dax-app-12345678", Dir: dir, Runtime: tc.runtime, Guard: tc.guard, GuardMounts: tc.mounts}
			err := checkKataFiles(spec)
			if !tc.refused {
				if err != nil {
					t.Errorf("checkKataFiles = %v, want none", err)
				}
				return
			}
			want := "box dax-app-12345678: under Kata a single file cannot be mounted safely (it is emptied on this machine), and the guard would mount " + file + "; use the runsc runtime for this project, or set box.guard false in your config"
			if err == nil || err.Error() != want {
				t.Errorf("checkKataFiles = %v, want %q", err, want)
			}
		})
	}
}

// A box whose guard would mount a file under Kata is refused before
// anything is made, its box named; under runsc, or with a directory, it is
// not refused for that.
func TestEnsureKataRefusesAFileMount(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	for _, tc := range []struct {
		name    string
		runtime string
		husky   string // .husky, as "file" or "dir"
		refused bool
	}{
		{name: "kata, .husky a file: refused", runtime: "io.containerd.kata.v2", husky: "file", refused: true},
		{name: "kata, .husky a directory: not refused", runtime: "io.containerd.kata.v2", husky: "dir"},
		{name: "runsc, .husky a file: not refused", runtime: "runsc", husky: "file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			gitIn(t, dir, "init", "-q")
			husky := filepath.Join(dir, ".husky")
			if tc.husky == "file" {
				if err := os.WriteFile(husky, nil, 0o644); err != nil {
					t.Fatal(err)
				}
			} else {
				mustMkdir(t, husky)
			}
			spec := testSpec(t)
			spec.Dir, spec.Runtime, spec.Guard = dir, tc.runtime, true
			f := &fake{}
			_, err = (&Client{Runner: f, StateDir: t.TempDir()}).Ensure(context.Background(), spec)
			if !tc.refused {
				if err != nil && strings.Contains(err.Error(), "under Kata") {
					t.Errorf("Ensure = %v, want no Kata refusal", err)
				}
				return
			}
			want := "box dax-app-12345678: under Kata a single file cannot be mounted safely (it is emptied on this machine), and the guard would mount " + husky + "; use the runsc runtime for this project, or set box.guard false in your config"
			if err == nil || err.Error() != want {
				t.Errorf("Ensure = %v, want %q", err, want)
			}
			if len(f.calls) != 0 {
				t.Errorf("docker was called: %q", f.calls)
			}
		})
	}
}

// A unit's own runtime is checked the same way: a read-write unit under
// Kata whose guard would mount a file is refused, naming its box, before
// docker is called.
func TestEnsureUnitKataRefusesAFileMount(t *testing.T) {
	for _, tc := range []struct {
		name    string
		runtime string
		file    bool
		refused bool
	}{
		{name: "kata, a file: refused", runtime: "io.containerd.kata.v2", file: true, refused: true},
		{name: "kata, a directory: not refused", runtime: "io.containerd.kata.v2"},
		{name: "runsc, a file: not refused", runtime: "runsc", file: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mount := filepath.Join(dir, ".git")
			if tc.file {
				if err := os.WriteFile(mount, nil, 0o644); err != nil {
					t.Fatal(err)
				}
			} else {
				mustMkdir(t, mount)
			}
			spec := testUnitSpec(t)
			spec.Secrets = nil
			spec.Dir, spec.Runtime = dir, tc.runtime
			spec.Files = Files{Project: FilesRW}
			spec.Guard, spec.GuardState, spec.GuardMounts = true, GuardOn, []string{mount}
			f := &fake{}
			_, err := (&Client{Runner: f, StateDir: t.TempDir()}).EnsureUnit(context.Background(), spec)
			if !tc.refused {
				if err != nil && strings.Contains(err.Error(), "under Kata") {
					t.Errorf("EnsureUnit = %v, want no Kata refusal", err)
				}
				return
			}
			want := "box dax-app-12345678: under Kata a single file cannot be mounted safely (it is emptied on this machine), and the guard would mount " + mount + "; use the runsc runtime for this project, or set box.guard false in your config"
			if err == nil || err.Error() != want {
				t.Errorf("EnsureUnit = %v, want %q", err, want)
			}
			if len(f.calls) != 0 {
				t.Errorf("docker was called: %q", f.calls)
			}
		})
	}
}

// A guarded container gets GIT_DISCOVERY_ACROSS_FILESYSTEM, since its
// parent directories are mounts of their own; an unguarded one, and a
// read-only unit, do not.
func TestGuardedContainersCrossFilesystemsForGit(t *testing.T) {
	const env = "-e GIT_DISCOVERY_ACROSS_FILESYSTEM=1"
	box := testSpec(t)
	guarded := box
	guarded.Guard, guarded.GuardState, guarded.GuardMounts = true, GuardOn, []string{box.Dir + "/.git"}
	unit := testUnitSpec(t)
	unit.Files = Files{Project: FilesRW}
	guardedUnit := unit
	guardedUnit.Guard, guardedUnit.GuardState, guardedUnit.GuardMounts = true, GuardOn, []string{unit.Dir + "/.git"}
	readOnly := guardedUnit
	readOnly.Files = Files{Project: FilesRO}
	for _, tc := range []struct {
		name string
		args []string
		want bool
	}{
		{name: "a guarded box", args: RunArgs(guarded, "bin", "172.30.0.2", ""), want: true},
		{name: "an unguarded box", args: RunArgs(box, "bin", "172.30.0.2", "")},
		{name: "a guarded read-write unit", args: UnitRunArgs(guardedUnit, "172.31.0.2", ""), want: true},
		{name: "an unguarded read-write unit", args: UnitRunArgs(unit, "172.31.0.2", "")},
		{name: "a read-only unit", args: UnitRunArgs(readOnly, "172.31.0.2", "")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := strings.Contains(strings.Join(tc.args, " "), env); got != tc.want {
				t.Errorf("%q in the args = %v, want %v:\n%s", env, got, tc.want, strings.Join(tc.args, " "))
			}
		})
	}
}

// A guarded box made over a path that was replaced on this machine (an
// editor's save by rename) would mount the old file writable; it is made
// again, with a notice. A box whose paths are the same is used as it is.
func TestEnsureRemakesABoxWhoseGuardedPathChanged(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	for _, tc := range []struct {
		name    string
		replace bool
		remade  bool
	}{
		{name: "the same paths: used as they are"},
		{name: "a guarded path replaced by rename: made again", replace: true, remade: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			gitIn(t, dir, "init", "-q")
			spec := testSpec(t)
			spec.Dir, spec.Guard = dir, true
			bin, err := binaryLabel(spec.Binary)
			if err != nil {
				t.Fatal(err)
			}
			// What the box was made with.
			made := spec
			made.GuardMounts, made.GuardState, err = GuardMounts(context.Background(), dir)
			if err != nil {
				t.Fatal(err)
			}
			if made.GuardFiles, err = guardFiles(made); err != nil {
				t.Fatal(err)
			}
			if tc.replace {
				// An editor's save: the new file takes the old one's name.
				if err := os.Rename(filepath.Join(dir, ".git"), filepath.Join(dir, ".git-old")); err != nil {
					t.Fatal(err)
				}
				gitIn(t, dir, "init", "-q")
			}
			ask := spec
			ask.GuardMounts, ask.GuardState, err = GuardMounts(context.Background(), dir)
			if err != nil {
				t.Fatal(err)
			}
			if ask.GuardFiles, err = guardFiles(ask); err != nil {
				t.Fatal(err)
			}
			row := func(s Spec) answer {
				return answer{out: "running\t" + specLabel(s) + "\t" + bin + "\t" + guardTag(s) + "\t" + s.GuardFiles + "\n"}
			}
			f := &fake{answers: map[string][]answer{
				"ps":              {row(made), row(ask)},
				"ps proxy":        {{out: "running\t" + bin + "\n"}},
				"network inspect": {{out: "172.30.0.0/16 \n"}},
			}}
			var notices []string
			c := &Client{Runner: f, StateDir: t.TempDir(), Notice: func(m string) { notices = append(notices, m) }}
			if _, err := c.Ensure(context.Background(), ask); err != nil && !tc.remade {
				t.Fatal(err)
			}
			const said = "box dax-app-12345678: a guarded path changed on this machine, so the box is made again, which ends any other session's tools in it"
			if got := slices.Contains(notices, said); got != tc.remade {
				t.Errorf("the notice %v = %v, want %v: %q", said, got, tc.remade, notices)
			}
			if got := slices.Contains(f.verbs(), "rm"); got != tc.remade {
				t.Errorf("the box removed = %v, want %v: %q", got, tc.remade, f.verbs())
			}
			if got := slices.Contains(f.verbs(), "run"); got != tc.remade {
				t.Errorf("the box made = %v, want %v: %q", got, tc.remade, f.verbs())
			}
		})
	}
}

// A unit whose guard changed on this machine is made again, as the box is:
// its container and sidecar removed, then made. A unit whose guard is the
// same is used as it is. A declaration that changed is still refused.
func TestEnsureUnitRemakesAUnitWhoseGuardChanged(t *testing.T) {
	bin := func(s Spec) string {
		b, err := binaryLabel(s.Binary)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for _, tc := range []struct {
		name string
		// guard and files are the guard tag and files the container was
		// made with, against the spec's.
		guard, files string
		remade       bool
	}{
		{name: "the same guard: used as it is"},
		{name: "a guarded path replaced: made again", files: "old", remade: true},
		{name: "a guard the unit was made without: made again", guard: "none", remade: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := testUnitSpec(t)
			spec.Secrets = nil
			spec.Files = Files{Project: FilesRW}
			spec.Guard, spec.GuardState, spec.GuardMounts = true, GuardOn, []string{spec.Dir + "/.git"}
			spec.GuardFiles = "new"
			guard, files := guardTag(spec), spec.GuardFiles
			if tc.guard != "" {
				guard = tc.guard
			}
			if tc.files != "" {
				files = tc.files
			}
			row := func(guard, files string) answer {
				return answer{out: "running\t" + unitSpecLabel(spec) + "\t" + guard + "\t" + files + "\n"}
			}
			f := &fake{answers: map[string][]answer{
				"ps unit":         {row(guard, files), row(guardTag(spec), spec.GuardFiles)},
				"ps proxy":        {{out: "running\t" + bin(spec) + "\n"}},
				"network inspect": {{out: "172.31.0.0/16 \n"}},
			}}
			var notices []string
			c := &Client{Runner: f, StateDir: t.TempDir(), Notice: func(m string) { notices = append(notices, m) }}
			if err := c.ensureUnit(context.Background(), spec, bin(spec), true); err != nil {
				t.Fatal(err)
			}
			const said = "unit gh of box dax-app-12345678: its git guard changed on this machine, so the unit is made again"
			if got := slices.Contains(notices, said); got != tc.remade {
				t.Errorf("the notice = %v, want %v: %q", got, tc.remade, notices)
			}
			if got := slices.Contains(f.verbs(), "rm"); got != tc.remade {
				t.Errorf("the unit removed = %v, want %v: %q", got, tc.remade, f.verbs())
			}
			if got := slices.Contains(f.verbs(), "run unit"); got != tc.remade {
				t.Errorf("the unit made = %v, want %v: %q", got, tc.remade, f.verbs())
			}
		})
	}
}

// A guarded file rewritten in place keeps its device and inode, as a file
// that takes a freed inode does; its time and size still change what the
// guard's paths are.
func TestGuardFilesSeesAFileRewrittenInPlace(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "cfg")
	if err := os.WriteFile(file, []byte("[a]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := Spec{Dir: dir, Guard: true, GuardMounts: []string{file}}
	before, err := guardFiles(spec)
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	if err := os.WriteFile(file, []byte("[a]\n\tx = y\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, past, past); err != nil {
		t.Fatal(err)
	}
	after, err := guardFiles(spec)
	if err != nil {
		t.Fatal(err)
	}
	if before == after {
		t.Errorf("a file rewritten in place left the guard's files the same: %s", after)
	}
}

func TestFileMountsSafe(t *testing.T) {
	for _, tc := range []struct {
		runtime string
		safe    bool
	}{
		{"", true}, {"runc", true}, {"runsc", true}, {"runsc-ptrace", true},
		{"io.containerd.kata.v2", false}, {"kata-qemu", false}, {"vm-runtime", false},
	} {
		if got := fileMountsSafe(tc.runtime); got != tc.safe {
			t.Errorf("fileMountsSafe(%q) = %v, want %v", tc.runtime, got, tc.safe)
		}
	}
}
