package box

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// finishBoxName is a clone box's name; its last segment is the id branch-back
// names its branches by.
const finishBoxName = "dax-app-12345678-1a2b3c4d"

// cloneBox is a clone box of cloneProject's project, made as ensureBox makes
// it: PrepareClone, then the manifest's runtime, user, binary and mounts. Its
// fake docker lists one overlay volume.
type cloneBox struct {
	f        *fake
	c        *Client
	top      string
	stateDir string
	m        Manifest
}

// newCloneBox makes a cloneBox, its clone's alternates at the box's paths.
func newCloneBox(t *testing.T) cloneBox {
	t.Helper()
	top, sub := cloneProject(t)
	return prepareCloneBox(t, top, sub)
}

// prepareCloneBox makes the clone box of the project started at dir, whose
// repository top is top: PrepareClone, then the manifest's runtime and the
// rest, as newCloneBox describes.
func prepareCloneBox(t *testing.T, top, dir string) cloneBox {
	t.Helper()
	stateDir := filepath.Join(t.TempDir(), "state")
	f := &fake{answers: map[string][]answer{
		"info":      {{out: rootful}},
		"volume ls": {{out: finishBoxName + "-ov-0\n"}},
	}}
	c := &Client{Runner: f}
	p, err := c.PrepareClone(context.Background(), finishBoxName, dir, stateDir, "golang:1.26-bookworm", nil)
	if err != nil {
		t.Fatalf("PrepareClone: %v", err)
	}
	if err := UpdateManifest(stateDir, func(m *Manifest) {
		m.Runtime, m.UID, m.GID, m.Binary, m.Mounts = "runsc", 1000, 1000, "/usr/local/bin/dax-host", p.Mounts
	}); err != nil {
		t.Fatal(err)
	}
	m, err := ReadManifest(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	boxAlternates(t, m.Repos[0])
	return cloneBox{f: f, c: c, top: top, stateDir: stateDir, m: m}
}

// boxAlternates writes rc's alternates at the box's object mounts, as
// MakeClone leaves them.
func boxAlternates(t *testing.T, rc RepoClone) {
	t.Helper()
	var lines []string
	for i := range rc.Objects {
		lines = append(lines, ObjectsMount+"/"+strconv.Itoa(i))
	}
	alt := filepath.Join(rc.Clone, ".git", "objects", "info", "alternates")
	if err := os.WriteFile(alt, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// agentWork is the work the agent left in the clone: a commit, and a change
// not yet committed. The clone's alternates are the host's while it is made,
// and the box's again after.
func agentWork(t *testing.T, rc RepoClone) {
	t.Helper()
	hostAlternates(t, rc)
	writeFile(t, rc.Clone, "main.go", "package main // second\n")
	gitRun(t, rc.Clone, "commit", "--quiet", "-am", "second")
	writeFile(t, rc.Clone, "sub/inner.go", "package sub // left\n")
	boxAlternates(t, rc)
}

// backInProcess is a runBack that checks the argv a throwaway container would
// get, then runs branch-back in this process on the box's manifest, each clone
// at the repository's path, and writes the results with the repository's path.
// corrupt replaces the bundle after it is written.
func (b cloneBox) backInProcess(t *testing.T, name string, corrupt bool) func(context.Context, []string) error {
	return func(ctx context.Context, argv []string) error {
		out := filepath.Join(b.stateDir, "back")
		line := strings.Join(argv, " ")
		for _, want := range []string{
			"run --rm --network none --runtime runsc --user 1000:1000",
			"--label dax.box.owner=" + name,
			"-v " + b.m.Repos[0].Clone + ":" + b.top,
			"--mount type=volume,src=" + name + "-ov-0,dst=" + filepath.Join(b.top, "node_modules"),
			"-v " + out + ":/dax/out",
			"-v /usr/local/bin/dax-host:/usr/local/bin/dax:ro",
			"golang:1.26-bookworm dax box branch-back --manifest /dax/out/manifest.json --out /dax/out --box " + name,
		} {
			if !strings.Contains(line, want) {
				t.Errorf("the throwaway container's argv lacks %q:\n%s", want, line)
				return errors.New("bad argv")
			}
		}
		m, err := ReadManifest(out)
		if err != nil {
			return err
		}
		paths := make([]string, len(m.Repos))
		for i := range m.Repos {
			paths[i] = m.Repos[i].Path
			m.Repos[i].Path = m.Repos[i].Clone
			hostAlternates(t, m.Repos[i])
		}
		res, err := BranchBack(ctx, name, m, out)
		if err != nil {
			return err
		}
		for i := range res {
			res[i].Path = paths[i]
		}
		data, err := json.MarshalIndent(res, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(out, "result.json"), data, 0o600); err != nil {
			return err
		}
		if corrupt {
			return os.WriteFile(filepath.Join(out, "0.bundle"), []byte("junk"), 0o600)
		}
		return nil
	}
}

// nothingBack is a runBack that says the clone has nothing to bring back.
func nothingBack(t *testing.T, top, out string) func(context.Context, []string) error {
	return func(context.Context, []string) error {
		data, err := json.Marshal([]BackResult{{Path: top, Refs: []BackRef{}}})
		if err != nil {
			t.Fatal(err)
		}
		return os.WriteFile(filepath.Join(out, "result.json"), data, 0o600)
	}
}

// TestFinishClonesWithoutAManifest is a box with no clones to finish: it is
// removed as Remove removes it, with the same docker calls and the same error.
func TestFinishClonesWithoutAManifest(t *testing.T) {
	const name = "dax-app-12345678-1a2b3c4d"
	for _, tc := range []struct {
		name    string
		answers func() map[string][]answer
	}{
		{name: "no box", answers: func() map[string][]answer { return nil }},
		{name: "docker fails", answers: func() map[string][]answer {
			return map[string][]answer{"ps": {{err: errors.New("boom")}}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			want := &fake{answers: tc.answers()}
			wantErr := (&Client{Runner: want}).Remove(ctx, name, false)
			f := &fake{answers: tc.answers()}
			fin, err := (&Client{Runner: f}).FinishClones(ctx, name, t.TempDir(), true)
			if (err == nil) != (wantErr == nil) || (err != nil && err.Error() != wantErr.Error()) {
				t.Errorf("FinishClones error = %v, want Remove's %v", err, wantErr)
			}
			if !slices.Equal(f.verbs(), want.verbs()) {
				t.Errorf("docker calls = %q, want Remove's %q", f.verbs(), want.verbs())
			}
			if fin.Branches != nil || fin.Brought != nil || fin.Discarded != nil || fin.DiscardedTotal != 0 {
				t.Errorf("finished %+v, want nothing", fin)
			}
		})
	}
}

// TestFinishClonesBringsTheWorkBack is a clone box finished: its branch comes
// back to the repository, and the clones, overlays, pins and manifest are gone.
func TestFinishClonesBringsTheWorkBack(t *testing.T) {
	b := newCloneBox(t)
	agentWork(t, b.m.Repos[0])
	b.c.runBack = b.backInProcess(t, finishBoxName, false)
	if err := os.MkdirAll(filepath.Join(b.stateDir, "fetch", "0123456789abcdef", "out"), 0o700); err != nil {
		t.Fatal(err)
	}
	fin, err := b.c.FinishClones(context.Background(), finishBoxName, b.stateDir, true)
	if err != nil {
		t.Fatalf("FinishClones: %v", err)
	}
	want := []string{b.top + " → dax/1a2b3c4d/main (2 commits)"}
	if !slices.Equal(fin.Branches, want) {
		t.Errorf("branches = %q, want %q", fin.Branches, want)
	}
	wantBrought := []Brought{{Repo: b.top, Branch: "dax/1a2b3c4d/main", Commits: 2}}
	if !slices.Equal(fin.Brought, wantBrought) {
		t.Errorf("brought = %+v, want %+v", fin.Brought, wantBrought)
	}
	if _, ok := backBranches(t, b.top)["dax/1a2b3c4d/main"]; !ok {
		t.Errorf("the repository has no dax/1a2b3c4d/main: %v", backBranches(t, b.top))
	}
	for _, p := range []string{
		filepath.Join(b.stateDir, "clones"),
		filepath.Join(b.stateDir, "manifest.json"),
		filepath.Join(b.stateDir, "overlays"),
		filepath.Join(b.stateDir, "back"),
		filepath.Join(b.stateDir, "fetch"),
	} {
		if _, err := os.Stat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s is left behind: %v", p, err)
		}
	}
	if refs := gitRun(t, b.top, "for-each-ref", "refs/dax/"+finishBoxName+"/"); refs != "" {
		t.Errorf("the pins are left behind: %s", refs)
	}
	for _, v := range []string{"volume ls", "volume rm", "run wipe"} {
		if !slices.Contains(b.f.verbs(), v) {
			t.Errorf("docker was not asked to %q: %q", v, b.f.verbs())
		}
	}
	if call := b.f.call("volume rm"); call == nil || call[len(call)-1] != finishBoxName+"-ov-0" {
		t.Errorf("volume rm = %q, want the box's overlay", call)
	}
}

// TestFinishClonesKeepsEverythingOnAFailure is a finish whose branch-back or
// fetch fails: the box is removed, but the clones, the manifest, the pins and
// the overlays are kept for the next sweep, and the error says the box is gone.
func TestFinishClonesKeepsEverythingOnAFailure(t *testing.T) {
	for _, tc := range []struct {
		name    string
		corrupt bool  // the bundle written does not verify
		fail    error // what the throwaway container fails with
	}{
		{name: "a bundle that does not verify", corrupt: true},
		{name: "a throwaway container that fails", fail: errors.New("the container died")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newCloneBox(t)
			agentWork(t, b.m.Repos[0])
			b.c.runBack = func(ctx context.Context, argv []string) error {
				if tc.fail != nil {
					return tc.fail
				}
				return b.backInProcess(t, finishBoxName, tc.corrupt)(ctx, argv)
			}
			fin, err := b.c.FinishClones(context.Background(), finishBoxName, b.stateDir, true)
			if err == nil {
				t.Fatal("FinishClones: no error")
			}
			var after afterRemoveError
			if !errors.As(err, &after) {
				t.Errorf("the error %v does not say the box was removed", err)
			}
			if len(fin.Branches) != 0 {
				t.Errorf("branches = %q, want none", fin.Branches)
			}
			for _, p := range []string{filepath.Join(b.stateDir, "clones", "0"), filepath.Join(b.stateDir, "manifest.json"), filepath.Join(b.stateDir, "overlays")} {
				if _, err := os.Stat(p); err != nil {
					t.Errorf("%s is not kept: %v", p, err)
				}
			}
			if refs := gitRun(t, b.top, "for-each-ref", "refs/dax/"+finishBoxName+"/"); refs == "" {
				t.Error("the pins are not kept")
			}
			if slices.Contains(b.f.verbs(), "volume rm") {
				t.Errorf("the overlays were removed: %q", b.f.verbs())
			}
		})
	}
}

// TestFinishClonesTimesEachPhase is a finish with Timing set: each phase is
// told once, in the order the finish runs them, whether the box had work to
// bring back or not, and the finish is the same.
func TestFinishClonesTimesEachPhase(t *testing.T) {
	want := []string{"commit-memory", "remove", "branch-back", "fetch-back", "remove-overlays", "unpin", "remove-clones"}
	for _, tc := range []struct {
		name string
		work bool // the agent left work in the clone for branch-back to bring back
	}{
		{name: "a box with work to bring back", work: true},
		{name: "a box with nothing to bring back"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newCloneBox(t)
			if tc.work {
				agentWork(t, b.m.Repos[0])
				b.c.runBack = b.backInProcess(t, finishBoxName, false)
			} else {
				b.c.runBack = nothingBack(t, b.top, filepath.Join(b.stateDir, "back"))
			}
			var phases []string
			b.c.Timing = func(phase string, d time.Duration) {
				if d < 0 {
					t.Errorf("phase %s took %v, want no negative time", phase, d)
				}
				phases = append(phases, phase)
			}
			fin, err := b.c.FinishClones(context.Background(), finishBoxName, b.stateDir, true)
			if err != nil {
				t.Fatalf("FinishClones: %v", err)
			}
			if !slices.Equal(phases, want) {
				t.Errorf("phases = %q, want %q", phases, want)
			}
			if got := len(fin.Brought) > 0; got != tc.work {
				t.Errorf("brought = %+v, want work brought back %t", fin.Brought, tc.work)
			}
		})
	}
}

// TestFinishClonesMemoryWorktrees is the worktrees a box holds in its memory:
// committed in the live box, lost (and said so) when the box is not live, and
// never found through a link or outside the memory.
func TestFinishClonesMemoryWorktrees(t *testing.T) {
	for _, tc := range []struct {
		name   string
		live   bool
		gitdir string   // the worktree's gitdir file, unless link
		link   bool     // the gitdir is a symbolic link
		execs  []string // the worktrees committed in the live box, in order
		want   []string // the branches
	}{
		{name: "a worktree in /tmp is committed in the live box", live: true, gitdir: "/tmp/wt/.git\n", execs: []string{"/tmp/wt"}},
		{name: "a worktree in the home is committed in the live box", live: true, gitdir: Home + "/wt/.git\n", execs: []string{Home + "/wt"}},
		{name: "a gitdir link is not followed", live: true, link: true},
		{name: "a worktree outside the box's memory is left alone", live: true, gitdir: "/home/me/src/wt/.git\n"},
		{name: "a worktree in memory is lost when the box is not live", live: false, gitdir: "/tmp/wt/.git\n",
			want: []string{"lost: worktree /tmp/wt was in the box's memory and is lost"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newCloneBox(t)
			wt := filepath.Join(b.m.Repos[0].Clone, ".git", "worktrees", "wt1")
			if err := os.MkdirAll(wt, 0o700); err != nil {
				t.Fatal(err)
			}
			gitdir := filepath.Join(wt, "gitdir")
			if tc.link {
				target := filepath.Join(t.TempDir(), "target")
				if err := os.WriteFile(target, []byte("/tmp/linked/.git\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, gitdir); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(gitdir, []byte(tc.gitdir), 0o600); err != nil {
				t.Fatal(err)
			}
			b.c.runBack = nothingBack(t, b.top, filepath.Join(b.stateDir, "back"))
			fin, err := b.c.FinishClones(context.Background(), finishBoxName, b.stateDir, tc.live)
			if err != nil {
				t.Fatalf("FinishClones: %v", err)
			}
			if !slices.Equal(fin.Branches, tc.want) {
				t.Errorf("branches = %q, want %q", fin.Branches, tc.want)
			}
			// Each committed worktree gets an add and a commit, in that order.
			var got []string
			for _, c := range b.f.allCalls() {
				if len(c) == 0 || c[0] != "exec" {
					continue
				}
				if c[1] != "-u" || c[2] != "1000:1000" || c[3] != finishBoxName || c[4] != "git" || c[5] != "-C" {
					t.Errorf("exec call %q, want as uid 1000:1000 in the box", c)
				}
				got = append(got, c[6])
			}
			var want2 []string
			for _, p := range tc.execs {
				want2 = append(want2, p, p)
			}
			if !slices.Equal(got, want2) {
				t.Errorf("worktrees git ran in = %q, want %q", got, want2)
			}
			if adds := b.f.call("exec"); len(tc.execs) > 0 && (adds == nil || adds[len(adds)-2] != "add") {
				t.Errorf("the first exec call is %q, want git add", adds)
			}
		})
	}
}

// TestFinishClonesListsWhatTheBoxWroteOutside is what a box wrote outside
// every repository. A folder that is not a repository has an outside overlay,
// whose upper directory finish lists before it goes; a repository has none.
// An upper directory that cannot be listed is a line in the branches, not a
// failure.
func TestFinishClonesListsWhatTheBoxWroteOutside(t *testing.T) {
	for _, tc := range []struct {
		name   string
		folder bool                             // the project is a folder over a repository
		write  func(t *testing.T, upper string) // what the box wrote outside, nil for none
		want   []string                         // the discarded paths
		total  int
		line   string // a prefix of a line the branches hold, when there is one
	}{
		{
			name:   "a folder: a new file and a new directory are listed",
			folder: true,
			write: func(t *testing.T, upper string) {
				writeFile(t, upper, "scratch.txt", "x")
				writeFile(t, upper, "newdir/x.txt", "x")
				writeFile(t, upper, "newdir/y.txt", "x")
			},
			want:  []string{"newdir/", "scratch.txt"},
			total: 2,
		},
		{
			name:   "a folder whose upper cannot be listed says so, and is not a failure",
			folder: true,
			write: func(t *testing.T, upper string) {
				if err := os.RemoveAll(upper); err != nil {
					t.Fatal(err)
				}
				writeFile(t, filepath.Dir(upper), filepath.Base(upper), "not a directory")
			},
			line: "discarded: could not list: ",
		},
		{name: "a repository has no outside overlay, so nothing is listed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b cloneBox
			if tc.folder {
				gitEnv(t)
				root, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				newRepo(t, filepath.Join(root, "a"))
				writeFile(t, root, "notes.txt", "x")
				b = prepareCloneBox(t, root, root)
			} else {
				b = newCloneBox(t)
			}
			if tc.write != nil {
				tc.write(t, b.m.OutsideUpper)
			}
			b.c.runBack = nothingBack(t, b.top, filepath.Join(b.stateDir, "back"))
			fin, err := b.c.FinishClones(context.Background(), finishBoxName, b.stateDir, true)
			if err != nil {
				t.Fatalf("FinishClones: %v", err)
			}
			if !slices.Equal(fin.Discarded, tc.want) || fin.DiscardedTotal != tc.total {
				t.Errorf("Discarded = %q, %d; want %q, %d", fin.Discarded, fin.DiscardedTotal, tc.want, tc.total)
			}
			if tc.line != "" && !slices.ContainsFunc(fin.Branches, func(s string) bool { return strings.HasPrefix(s, tc.line) }) {
				t.Errorf("branches = %q, want a line starting %q", fin.Branches, tc.line)
			}
			if tc.line == "" && len(fin.Branches) != 0 {
				t.Errorf("branches = %q, want none", fin.Branches)
			}
		})
	}
}

// TestBackArgvCPUs: under Kata the branch-back container gets the CPUs as the
// VM's vCPUs, by annotation and no --cpus; under runsc its args are as they
// were, with neither.
func TestBackArgvCPUs(t *testing.T) {
	const vcpus = "io.katacontainers.config.hypervisor.default_vcpus="
	host := strconv.Itoa(runtime.NumCPU())
	for _, tc := range []struct {
		name, runtime string
		want          []string
	}{
		{"kata", "kata", []string{"--annotation", vcpus + host}},
		{"containerd's kata name", "io.containerd.kata.v2", []string{"--annotation", vcpus + host}},
	} {
		m := Manifest{Runtime: tc.runtime, UID: 1000, GID: 1000, Image: "golang:1.26-bookworm", Binary: "/home/me/dax"}
		argv := backArgv(finishBoxName, m, "/state/out")
		joined := " " + strings.Join(argv, " ") + " "
		if want := " " + strings.Join(tc.want, " ") + " "; !strings.Contains(joined, want) {
			t.Errorf("%s: branch-back args lack %q:\n%s", tc.name, strings.TrimSpace(want), joined)
		}
		if slices.Contains(argv, "--cpus") {
			t.Errorf("%s: branch-back args pass --cpus:\n%s", tc.name, joined)
		}
	}
	m := Manifest{Runtime: "runsc", UID: 1000, GID: 1000, Image: "golang:1.26-bookworm", Binary: "/home/me/dax"}
	want := "run --rm --network none --runtime runsc --user 1000:1000 --cap-drop ALL --security-opt no-new-privileges --read-only " +
		"--tmpfs /tmp:exec --tmpfs /home/dax:exec,mode=1777 -e HOME=/home/dax --label dax.box.owner=" + finishBoxName + " " +
		"-v /state/out:/dax/out -v /home/me/dax:/usr/local/bin/dax:ro golang:1.26-bookworm dax box branch-back " +
		"--manifest /dax/out/manifest.json --out /dax/out --box " + finishBoxName
	if got := strings.Join(backArgv(finishBoxName, m, "/state/out"), " "); got != want {
		t.Errorf("runsc branch-back args changed:\n got %s\nwant %s", got, want)
	}
}

// TestReadGitdir is what readGitdir takes: a regular file's worktree path, and
// nothing for a file that is no gitdir, is too big, or is missing.
func TestReadGitdir(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name, text string
		ok         bool
		wt         string
	}{
		{name: "a worktree", text: "/tmp/wt/.git\n", ok: true, wt: "/tmp/wt"},
		{name: "not a gitdir", text: "/tmp/wt\n"},
		{name: "too big", text: strings.Repeat("a", maxGitdir+1) + "/.git\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "-"))
			if err := os.WriteFile(p, []byte(tc.text), 0o600); err != nil {
				t.Fatal(err)
			}
			wt, ok, err := readGitdir(p)
			if err != nil || ok != tc.ok || wt != tc.wt {
				t.Errorf("readGitdir = %q, %t, %v; want %q, %t", wt, ok, err, tc.wt, tc.ok)
			}
		})
	}
	if _, ok, err := readGitdir(filepath.Join(dir, "missing")); ok || err != nil {
		t.Errorf("a missing gitdir = %t, %v; want no worktree and no error", ok, err)
	}
}
