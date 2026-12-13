package box

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// rootful is docker info of a root docker on a Linux machine.
const rootful = `{"SecurityOptions":["name=seccomp"],"OperatingSystem":"Ubuntu 24.04"}`

// cloneProject is a repository with what a clone must handle: a tracked
// file, a subdirectory, and ignored entries of each kind: a directory with a
// file in it, a small file, a file over 1 MiB, and a nested repository. It
// returns the project's top (resolved) and its subdirectory.
func cloneProject(t *testing.T) (top, sub string) {
	t.Helper()
	gitEnv(t)
	top = filepath.Join(t.TempDir(), "proj")
	gitRun(t, filepath.Dir(top), "init", "--quiet", "-b", "main", top)
	write := func(rel, text string) {
		t.Helper()
		p := filepath.Join(top, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".gitignore", "node_modules/\n.env\nbig.bin\nvendored/\n")
	write("main.go", "package main\n")
	write("sub/inner.go", "package sub\n")
	gitRun(t, top, "add", ".")
	gitRun(t, top, "commit", "--quiet", "-m", "start")
	write("node_modules/pkg/index.js", "module.exports = 1\n")
	write(".env", "TOKEN=x\n")
	if err := os.WriteFile(filepath.Join(top, "big.bin"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(filepath.Join(top, "big.bin"), 1<<20+1); err != nil {
		t.Fatal(err)
	}
	// An ignored repository with no commit: it is bind-mounted read-only.
	write("vendored/README", "a repository of its own\n")
	gitRun(t, filepath.Join(top, "vendored"), "init", "--quiet")
	top, err := filepath.EvalSymlinks(top)
	if err != nil {
		t.Fatal(err)
	}
	return top, filepath.Join(top, "sub")
}

// TestPrepareClone is the clone of a project started in a subdirectory: its
// mounts in order, the overlay of the ignored directory, the read-only
// repository below an ignored directory, the copied small file, the big file
// left out, and the manifest.
func TestPrepareClone(t *testing.T) {
	top, sub := cloneProject(t)
	const box = "dax-app-12345678"
	stateDir := filepath.Join(t.TempDir(), "state")
	f := &fake{answers: map[string][]answer{"info": {{out: rootful}}}}
	c := &Client{Runner: f}
	p, err := c.PrepareClone(context.Background(), box, sub, stateDir, "golang:1.26-bookworm", nil)
	if err != nil {
		t.Fatalf("PrepareClone: %v", err)
	}

	clone := filepath.Join(stateDir, "clones", "0")
	if p.Workdir != sub {
		t.Errorf("Workdir = %s, want %s", p.Workdir, sub)
	}
	if p.Tree.Project != top || p.NextOverlay != 1 {
		t.Errorf("Tree.Project = %s, NextOverlay = %d; want %s and 1, the node_modules overlay being the first", p.Tree.Project, p.NextOverlay, top)
	}
	want := []Mount{
		{Source: clone, Target: top},
		{Volume: true, Source: box + "-ov-0", Target: filepath.Join(top, "node_modules")},
		{Source: filepath.Join(top, "vendored"), Target: filepath.Join(top, "vendored"), ReadOnly: true},
		{Source: filepath.Join(top, ".git", "objects"), Target: ObjectsMount + "/0", ReadOnly: true},
	}
	if !reflect.DeepEqual(p.Mounts, want) {
		t.Errorf("Mounts = %+v, want %+v", p.Mounts, want)
	}
	if n := len(filterVerb(f.allCalls(), "volume create")); n != 1 {
		t.Errorf("volume create %d times, want once per ignored directory: 1", n)
	}
	if fi, err := os.Stat(filepath.Join(clone, "node_modules")); err != nil || !fi.IsDir() {
		t.Errorf("the mount point is not made in the clone: %v", err)
	}
	if _, err := os.Stat(filepath.Join(clone, "node_modules", "pkg", "index.js")); !os.IsNotExist(err) {
		t.Errorf("the overlaid directory's file is in the clone: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(clone, ".env")); err != nil || string(got) != "TOKEN=x\n" {
		t.Errorf("the small ignored file is not copied in: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(clone, "big.bin")); !os.IsNotExist(err) {
		t.Errorf("big.bin is in the clone: %v", err)
	}
	mountPointIn(t, clone, "vendored")
	notes := strings.Join(p.Notes, "\n")
	for _, w := range []string{"vendored: unborn HEAD: make the first commit; read-only from your machine, its .git included", "big.bin is not copied"} {
		if !strings.Contains(notes, w) {
			t.Errorf("notes lack %q:\n%s", w, notes)
		}
	}

	m, err := ReadManifest(stateDir)
	if err != nil {
		t.Fatalf("the manifest: %v", err)
	}
	if m.Box != box || m.Image != "golang:1.26-bookworm" || !reflect.DeepEqual(m.Volumes, []string{box + "-ov-0"}) {
		t.Errorf("manifest = %+v", m)
	}
	if len(m.Repos) != 1 || m.Repos[0].Path != top || m.Repos[0].Clone != clone {
		t.Errorf("manifest repos = %+v, want the clone of %s at %s", m.Repos, top, clone)
	}
	if want := []string{filepath.Join(top, "vendored")}; !reflect.DeepEqual(m.ReadOnly, want) || m.Outside != "" {
		t.Errorf("manifest read-only %q, outside %q; want %q and none", m.ReadOnly, m.Outside, want)
	}
	if !reflect.DeepEqual(p.Manifest, m) {
		t.Errorf("Prepared.Manifest = %+v, want the one written %+v", p.Manifest, m)
	}
	if refs := gitRun(t, top, "for-each-ref", "refs/dax/"+box+"/"); refs == "" {
		t.Error("the repository is not pinned for the box")
	}
}

// TestPrepareCloneCapsOverlays is the overlays' limit: the first 64
// ignored directories in path order are overlays, and the rest are noted.
func TestPrepareCloneCapsOverlays(t *testing.T) {
	gitEnv(t)
	top := filepath.Join(t.TempDir(), "proj")
	gitRun(t, filepath.Dir(top), "init", "--quiet", "-b", "main", top)
	if err := os.WriteFile(filepath.Join(top, ".gitignore"), []byte("d*/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, top, "add", ".gitignore")
	gitRun(t, top, "commit", "--quiet", "-m", "start")
	for i := range 65 {
		dir := filepath.Join(top, fmt.Sprintf("d%02d", i))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	top, err := filepath.EvalSymlinks(top)
	if err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(t.TempDir(), "state")
	f := &fake{answers: map[string][]answer{"info": {{out: rootful}}}}
	p, err := (&Client{Runner: f}).PrepareClone(context.Background(), "dax-app-12345678", top, stateDir, "img", nil)
	if err != nil {
		t.Fatalf("PrepareClone: %v", err)
	}
	if n := len(filterVerb(f.allCalls(), "volume create")); n != maxOverlays {
		t.Errorf("%d overlays, want %d", n, maxOverlays)
	}
	if len(p.Mounts) != 2+maxOverlays {
		t.Errorf("%d mounts, want the clone, the object directory and %d overlays", len(p.Mounts), maxOverlays)
	}
	// The object directory is mounted after the overlays.
	if last := p.Mounts[len(p.Mounts)-2]; last.Target != filepath.Join(top, "d63") {
		t.Errorf("the last overlay is %s, want d63 in path order", last.Target)
	}
	if notes := strings.Join(p.Notes, "\n"); !strings.Contains(notes, "d64 is not in the box") {
		t.Errorf("notes lack the overlay left out:\n%s", notes)
	}
}

// TestPrepareCloneCapsAcrossRepos is the overlays' limit over a whole tree:
// 64 ignored directories in all, counted across two repositories in walk
// order, with the rest noted. The outside overlay is not counted.
func TestPrepareCloneCapsAcrossRepos(t *testing.T) {
	gitEnv(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b"} {
		repo := filepath.Join(root, name)
		newRepo(t, repo)
		commit(t, repo, ".gitignore", "d*/\n")
		for i := range 40 {
			writeFile(t, repo, fmt.Sprintf("d%02d/f", i), "x")
		}
	}
	stateDir := filepath.Join(t.TempDir(), "state")
	f := &fake{answers: map[string][]answer{"info": {{out: rootful}}}}
	p, err := (&Client{Runner: f}).PrepareClone(context.Background(), "dax-app-12345678", root, stateDir, "img", nil)
	if err != nil {
		t.Fatalf("PrepareClone: %v", err)
	}
	// The outside overlay, then the 64 ignored directories: a's 40 and b's
	// first 24.
	var volumes []string
	for _, m := range p.Mounts {
		if m.Volume {
			volumes = append(volumes, m.Target)
		}
	}
	if len(volumes) != maxOverlays+1 {
		t.Fatalf("%d overlay mounts, want the outside one and %d", len(volumes), maxOverlays)
	}
	if volumes[0] != root {
		t.Errorf("the first overlay is %s, want the outside overlay of %s", volumes[0], root)
	}
	if last := volumes[len(volumes)-1]; last != filepath.Join(root, "b", "d23") {
		t.Errorf("the last overlay is %s, want b/d23 after a's 40", last)
	}
	notes := strings.Join(p.Notes, "\n")
	if !strings.Contains(notes, "b/d24 is not in the box: a project has at most 64 overlays") {
		t.Errorf("notes lack the overlay left out of b:\n%s", notes)
	}
	if strings.Contains(notes, "a/d") {
		t.Errorf("a's overlays are noted as left out:\n%s", notes)
	}
}

// TestPrepareCloneTree is the box of a project holding several repositories:
// the mounts in order, the notes, the manifest and what each clone holds, for
// each layout.
func TestPrepareCloneTree(t *testing.T) {
	const box = "dax-app-12345678"
	for _, tc := range []struct {
		name  string
		build func(t *testing.T, root string)
		// want is the mounts in order, given the project's root and the state
		// directory.
		want func(root, state string) []Mount
		// notes are substrings the notes must hold.
		notes []string
		// check is an extra check of the clones, when the layout needs one.
		check func(t *testing.T, root, state string)
	}{
		{
			name: "a parent folder of repositories",
			build: func(t *testing.T, root string) {
				newRepo(t, filepath.Join(root, "a"))
				newRepo(t, filepath.Join(root, "b"))
				writeFile(t, root, "notes.txt", "x")
			},
			want: func(root, state string) []Mount {
				return []Mount{
					{Volume: true, Source: box + "-ov-0", Target: root},
					{Source: cloneIn(state, 0), Target: filepath.Join(root, "a")},
					{Source: cloneIn(state, 1), Target: filepath.Join(root, "b")},
					{Source: filepath.Join(root, "a", ".git", "objects"), Target: ObjectsMount + "/0", ReadOnly: true},
					{Source: filepath.Join(root, "b", ".git", "objects"), Target: ObjectsMount + "/1", ReadOnly: true},
				}
			},
			// The outside overlay's upper directory and the project are in the
			// manifest, for finish to list what the box wrote outside.
			check: func(t *testing.T, root, state string) {
				m, err := ReadManifest(state)
				if err != nil {
					t.Fatal(err)
				}
				if want := filepath.Join(state, "overlays", "0", "upper"); m.OutsideUpper != want || m.Project != root {
					t.Errorf("manifest outside upper %q, project %q; want %q and %q", m.OutsideUpper, m.Project, want, root)
				}
			},
		},
		{
			name: "a linked worktree inside the project shares its object directory",
			build: func(t *testing.T, root string) {
				newRepo(t, root)
				commit(t, root, ".gitignore", ".worktrees/\n")
				gitRun(t, root, "worktree", "add", "--quiet", "-b", "wt", filepath.Join(root, ".worktrees", "x"))
			},
			want: func(root, state string) []Mount {
				return []Mount{
					{Source: cloneIn(state, 0), Target: root},
					{Volume: true, Source: box + "-ov-0", Target: filepath.Join(root, ".worktrees")},
					{Source: cloneIn(state, 1), Target: filepath.Join(root, ".worktrees", "x")},
					{Source: filepath.Join(root, ".git", "objects"), Target: ObjectsMount + "/0", ReadOnly: true},
				}
			},
		},
		{
			name: "an untracked repository inside the project is excluded from its parent clone",
			build: func(t *testing.T, root string) {
				newRepo(t, root)
				newRepo(t, filepath.Join(root, "vendor", "x"))
			},
			want: func(root, state string) []Mount {
				return []Mount{
					{Source: cloneIn(state, 0), Target: root},
					{Source: cloneIn(state, 1), Target: filepath.Join(root, "vendor", "x")},
					{Source: filepath.Join(root, ".git", "objects"), Target: ObjectsMount + "/0", ReadOnly: true},
					{Source: filepath.Join(root, "vendor", "x", ".git", "objects"), Target: ObjectsMount + "/1", ReadOnly: true},
				}
			},
			check: func(t *testing.T, root, state string) {
				excl, err := os.ReadFile(filepath.Join(cloneIn(state, 0), ".git", "info", "exclude"))
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(excl), "\n/vendor/x/\n") {
					t.Errorf("the parent clone's info/exclude lacks /vendor/x/:\n%s", excl)
				}
				mountPointIn(t, cloneIn(state, 0), filepath.Join("vendor", "x"))
			},
		},
		{
			name: "an ignored directory holding a cloneable repository is overlaid, and the repository mounted over it",
			build: func(t *testing.T, root string) {
				newRepo(t, root)
				commit(t, root, ".gitignore", "node_modules/\n")
				newRepo(t, filepath.Join(root, "node_modules", "dep"))
			},
			want: func(root, state string) []Mount {
				return []Mount{
					{Source: cloneIn(state, 0), Target: root},
					{Volume: true, Source: box + "-ov-0", Target: filepath.Join(root, "node_modules")},
					{Source: cloneIn(state, 1), Target: filepath.Join(root, "node_modules", "dep")},
					{Source: filepath.Join(root, ".git", "objects"), Target: ObjectsMount + "/0", ReadOnly: true},
					{Source: filepath.Join(root, "node_modules", "dep", ".git", "objects"), Target: ObjectsMount + "/1", ReadOnly: true},
				}
			},
			check: func(t *testing.T, root, state string) {
				mountPointIn(t, cloneIn(state, 0), filepath.Join("node_modules", "dep"))
			},
		},
		{
			name: "an ignored unborn repository is bind-mounted read-only, and noted",
			build: func(t *testing.T, root string) {
				newRepo(t, root)
				commit(t, root, ".gitignore", "node_modules/\n")
				newUnborn(t, filepath.Join(root, "node_modules", "dep"))
			},
			want: func(root, state string) []Mount {
				dep := filepath.Join(root, "node_modules", "dep")
				return []Mount{
					{Source: cloneIn(state, 0), Target: root},
					{Volume: true, Source: box + "-ov-0", Target: filepath.Join(root, "node_modules")},
					{Source: dep, Target: dep, ReadOnly: true},
					{Source: filepath.Join(root, ".git", "objects"), Target: ObjectsMount + "/0", ReadOnly: true},
				}
			},
			notes: []string{"node_modules/dep: unborn HEAD: make the first commit; read-only from your machine, its .git included"},
			check: func(t *testing.T, root, state string) {
				mountPointIn(t, cloneIn(state, 0), filepath.Join("node_modules", "dep"))
			},
		},
		{
			// aa is at depth 1 and a/b/r at depth 3, though a/b/r sorts first by
			// path: the mounts sort by depth, so the parent of each is first.
			name: "mounts sorted by depth then path",
			build: func(t *testing.T, root string) {
				newRepo(t, root)
				commit(t, root, ".gitignore", "aa/\n")
				writeFile(t, root, "aa/f", "x")
				newRepo(t, filepath.Join(root, "a", "b", "r"))
			},
			want: func(root, state string) []Mount {
				return []Mount{
					{Source: cloneIn(state, 0), Target: root},
					{Volume: true, Source: box + "-ov-0", Target: filepath.Join(root, "aa")},
					{Source: cloneIn(state, 1), Target: filepath.Join(root, "a", "b", "r")},
					{Source: filepath.Join(root, ".git", "objects"), Target: ObjectsMount + "/0", ReadOnly: true},
					{Source: filepath.Join(root, "a", "b", "r", ".git", "objects"), Target: ObjectsMount + "/1", ReadOnly: true},
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gitEnv(t)
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			tc.build(t, root)
			state := filepath.Join(t.TempDir(), "state")
			f := &fake{answers: map[string][]answer{"info": {{out: rootful}}}}
			p, err := (&Client{Runner: f}).PrepareClone(context.Background(), box, root, state, "img", nil)
			if err != nil {
				t.Fatalf("PrepareClone: %v", err)
			}
			if want := tc.want(root, state); !reflect.DeepEqual(p.Mounts, want) {
				t.Errorf("Mounts = %+v\nwant %+v", p.Mounts, want)
			}
			if p.Workdir != root {
				t.Errorf("Workdir = %s, want %s", p.Workdir, root)
			}
			notes := strings.Join(p.Notes, "\n")
			for _, w := range tc.notes {
				if !strings.Contains(notes, w) {
					t.Errorf("notes lack %q:\n%s", w, notes)
				}
			}
			m, err := ReadManifest(state)
			if err != nil || !reflect.DeepEqual(m, p.Manifest) {
				t.Errorf("the manifest is %+v (%v), want %+v", m, err, p.Manifest)
			}
			if tc.check != nil {
				tc.check(t, root, state)
			}
		})
	}
}

// TestPrepareCloneRefuses is what PrepareClone refuses before it makes
// anything: no repository, a rootless docker, Docker Desktop.
func TestPrepareCloneRefuses(t *testing.T) {
	_, sub := cloneProject(t)
	for _, tc := range []struct {
		name string
		dir  string
		info string
		err  string
	}{
		{name: "not a repository", dir: t.TempDir(), info: rootful, err: "is not in a git repository: git init it, or ask files rw (box.files)"},
		{name: "rootless docker", dir: sub, info: `{"SecurityOptions":["name=rootless"],"OperatingSystem":"Ubuntu 24.04"}`, err: "rootless"},
		{name: "Docker Desktop", dir: sub, info: `{"SecurityOptions":[],"OperatingSystem":"Docker Desktop"}`, err: "Docker Desktop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stateDir := filepath.Join(t.TempDir(), "state")
			f := &fake{answers: map[string][]answer{"info": {{out: tc.info}}}}
			_, err := (&Client{Runner: f}).PrepareClone(context.Background(), "dax-app-12345678", tc.dir, stateDir, "img", nil)
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("PrepareClone error = %v, want one naming %q", err, tc.err)
			}
			if _, err := os.Stat(filepath.Join(stateDir, "clones")); !os.IsNotExist(err) {
				t.Errorf("a clone directory is left behind: %v", err)
			}
		})
	}
}

// TestPrepareCloneCleansUp is a failure after the clone is made: the
// overlay volume's creation fails, and the clones, the overlay directories
// and the repository's pins are all removed.
func TestPrepareCloneCleansUp(t *testing.T) {
	top, sub := cloneProject(t)
	stateDir := filepath.Join(t.TempDir(), "state")
	f := &fake{answers: map[string][]answer{
		"info":          {{out: rootful}},
		"volume create": {{err: errors.New("no volume for you")}},
	}}
	_, err := (&Client{Runner: f}).PrepareClone(context.Background(), "dax-app-12345678", sub, stateDir, "img", nil)
	if err == nil || !strings.Contains(err.Error(), "no volume for you") {
		t.Fatalf("PrepareClone error = %v, want the overlay's", err)
	}
	for _, rel := range []string{"clones", "overlays"} {
		if _, err := os.Stat(filepath.Join(stateDir, rel)); !os.IsNotExist(err) {
			t.Errorf("%s is left behind: %v", rel, err)
		}
	}
	if refs := gitRun(t, top, "for-each-ref", "refs/dax/dax-app-12345678/"); refs != "" {
		t.Errorf("the pins are left behind: %s", refs)
	}
}

// TestResumeFrom is the branch a clone of top starts from: the last of the
// resumed branches that names top, when the repository still has it.
func TestResumeFrom(t *testing.T) {
	gitEnv(t)
	ctx := context.Background()
	root := t.TempDir()
	top := filepath.Join(root, "app")
	gitRun(t, root, "init", "--quiet", "-b", "main", top)
	commit(t, top, "a.txt", "one")
	gitRun(t, top, "branch", "dax/aaaaaaaa/main")
	gitRun(t, top, "branch", "dax/bbbbbbbb/feat")
	const gone = "dax/cccccccc/main"
	goneNote := top + ": " + gone + " is gone (deleted or merged); started from HEAD"
	other := filepath.Join(root, "other")
	for _, tc := range []struct {
		name   string
		resume []ResumeBranch
		from   string // the branch the clone starts from, "" for HEAD
		note   string
	}{
		{name: "nothing to resume"},
		{
			name:   "a branch the repository has",
			resume: []ResumeBranch{{Repo: top, Branch: "dax/aaaaaaaa/main"}},
			from:   "dax/aaaaaaaa/main",
			note:   top + ": starts from dax/aaaaaaaa/main",
		},
		{
			name:   "the last entry for the repository wins",
			resume: []ResumeBranch{{Repo: top, Branch: "dax/aaaaaaaa/main"}, {Repo: top, Branch: "dax/bbbbbbbb/feat"}},
			from:   "dax/bbbbbbbb/feat",
			note:   top + ": starts from dax/bbbbbbbb/feat",
		},
		{
			name:   "another repository's entry is ignored",
			resume: []ResumeBranch{{Repo: other, Branch: "dax/aaaaaaaa/main"}},
		},
		{
			name:   "a branch the repository lost starts from HEAD",
			resume: []ResumeBranch{{Repo: top, Branch: gone}},
			note:   goneNote,
		},
		{
			name:   "the last entry decides, even when an earlier one exists",
			resume: []ResumeBranch{{Repo: top, Branch: "dax/aaaaaaaa/main"}, {Repo: top, Branch: gone}},
			note:   goneNote,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			from, note, err := resumeFrom(ctx, top, tc.resume)
			if err != nil {
				t.Fatal(err)
			}
			if from != tc.from || note != tc.note {
				t.Errorf("resumeFrom = %q, %q; want %q, %q", from, note, tc.from, tc.note)
			}
		})
	}
}

// TestPrepareCloneStartsFromAResumedBranch is the clone a resumed session
// gets: its HEAD is the branch the session brought back, and the session is
// told where the clone starts.
func TestPrepareCloneStartsFromAResumedBranch(t *testing.T) {
	top, sub := cloneProject(t)
	gitRun(t, top, "branch", "dax/aaaaaaaa/main")
	const box = "dax-app-12345678"
	stateDir := filepath.Join(t.TempDir(), "state")
	f := &fake{answers: map[string][]answer{"info": {{out: rootful}}}}
	resume := []ResumeBranch{{Repo: top, Branch: "dax/aaaaaaaa/main"}}
	p, err := (&Client{Runner: f}).PrepareClone(context.Background(), box, sub, stateDir, "golang:1.26-bookworm", resume)
	if err != nil {
		t.Fatalf("PrepareClone: %v", err)
	}
	clone := filepath.Join(stateDir, "clones", "0")
	// The clone's objects are at box paths, so read its HEAD as a file.
	head, err := os.ReadFile(filepath.Join(clone, ".git", "HEAD"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(head)); got != "ref: refs/heads/dax/aaaaaaaa/main" {
		t.Errorf("clone HEAD = %q, want the resumed branch", got)
	}
	if notes := strings.Join(p.Notes, "\n"); !strings.Contains(notes, top+": starts from dax/aaaaaaaa/main") {
		t.Errorf("notes lack the start:\n%s", notes)
	}
}

// TestObjectSlots is the numbering of object directories: a directory taken
// again keeps its slot, and Dirs lists them in slot order.
func TestObjectSlots(t *testing.T) {
	s := &ObjectSlots{}
	for _, tc := range []struct {
		dir  string
		want int
	}{
		{"/home/me/a/.git/objects", 0},
		{"/home/me/b/.git/objects", 1},
		{"/home/me/a/.git/objects", 0},
		{"/home/me/alt", 2},
		{"/home/me/b/.git/objects", 1},
	} {
		if got := s.Slot(tc.dir); got != tc.want {
			t.Errorf("Slot(%s) = %d, want %d", tc.dir, got, tc.want)
		}
	}
	want := []string{"/home/me/a/.git/objects", "/home/me/b/.git/objects", "/home/me/alt"}
	if got := s.Dirs(); !reflect.DeepEqual(got, want) {
		t.Errorf("Dirs = %q, want %q", got, want)
	}
}

// cloneIn is the clone of the repository numbered i under the state directory.
func cloneIn(state string, i int) string {
	return filepath.Join(state, "clones", strconv.Itoa(i))
}

// mountPointIn checks that rel is an empty directory in the clone at clone:
// the mount point docker needs, with nothing of the clone's in it.
func mountPointIn(t *testing.T, clone, rel string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(clone, rel))
	if err != nil || len(entries) != 0 {
		t.Errorf("%s is not an empty mount point in the clone: %v, %d entries", rel, err, len(entries))
	}
}

// allCalls is every call the fake received, in order.
func (f *fake) allCalls() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]string(nil), f.calls...)
}

// TestPrepareCloneManyRepos is a project of five repositories, c borrowing
// a's objects: the mounts, the clones in order and the object slots are those
// a sequential run gives. The clones are made on the pool, so the project is
// prepared five times, to catch an ordering bug under -race.
func TestPrepareCloneManyRepos(t *testing.T) {
	const box = "dax-app-12345678"
	names := []string{"a", "b", "c", "d", "e"}
	for run := range 5 {
		t.Run(strconv.Itoa(run+1), func(t *testing.T) {
			gitEnv(t)
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range names {
				newRepo(t, filepath.Join(root, name))
			}
			// c's own directory is the third to take a slot, and a's is already
			// the first, so c's alternates name slots 2 and 0.
			writeAlternates(t, filepath.Join(root, "c", ".git", "objects"), filepath.Join(root, "a", ".git", "objects"))
			state := filepath.Join(t.TempDir(), "state")
			f := &fake{answers: map[string][]answer{"info": {{out: rootful}}}}
			p, err := (&Client{Runner: f}).PrepareClone(context.Background(), box, root, state, "img", nil)
			if err != nil {
				t.Fatalf("PrepareClone: %v", err)
			}

			want := []Mount{{Volume: true, Source: box + "-ov-0", Target: root}}
			for i, name := range names {
				want = append(want, Mount{Source: cloneIn(state, i), Target: filepath.Join(root, name)})
			}
			for i, name := range names {
				want = append(want, Mount{Source: filepath.Join(root, name, ".git", "objects"), Target: ObjectsMount + "/" + strconv.Itoa(i), ReadOnly: true})
			}
			if !reflect.DeepEqual(p.Mounts, want) {
				t.Errorf("Mounts = %+v\nwant %+v", p.Mounts, want)
			}

			if len(p.Manifest.Repos) != len(names) {
				t.Fatalf("%d clones in the manifest, want %d", len(p.Manifest.Repos), len(names))
			}
			for i, name := range names {
				rc := p.Manifest.Repos[i]
				if rc.Path != filepath.Join(root, name) || rc.Clone != cloneIn(state, i) {
					t.Errorf("clone %d is %s at %s, want %s at %s", i, rc.Path, rc.Clone, filepath.Join(root, name), cloneIn(state, i))
				}
			}
			wantObjects := []string{filepath.Join(root, "c", ".git", "objects"), filepath.Join(root, "a", ".git", "objects")}
			if got := p.Manifest.Repos[2].Objects; !reflect.DeepEqual(got, wantObjects) {
				t.Errorf("c's objects = %q, want %q", got, wantObjects)
			}
			alt, err := os.ReadFile(filepath.Join(cloneIn(state, 2), ".git", "objects", "info", "alternates"))
			if err != nil {
				t.Fatal(err)
			}
			if got, want := string(alt), ObjectsMount+"/2\n"+ObjectsMount+"/0\n"; got != want {
				t.Errorf("c's alternates = %q, want %q", got, want)
			}
			if m, err := ReadManifest(state); err != nil || !reflect.DeepEqual(m, p.Manifest) {
				t.Errorf("the manifest is %+v (%v), want %+v", m, err, p.Manifest)
			}
		})
	}
}

// TestPrepareCloneCleansUpMadeClones is a failure in one repository's clone,
// after others were made, some of them by other workers: every clone made is
// removed, and each repository is unpinned. The failing clone copies an
// untracked file that cannot be read, so MakeClone fails after its clone
// directory exists. Root reads a file whatever its mode, so it is skipped as
// root.
func TestPrepareCloneCleansUpMadeClones(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file whatever its mode")
	}
	const box = "dax-app-12345678"
	names := []string{"a", "b", "c", "d", "e"}
	for _, tc := range []struct {
		name string
		bad  int // the index in names of the repository whose clone fails
	}{
		{name: "the last repository fails", bad: 4},
		{name: "a middle repository fails", bad: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gitEnv(t)
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			var repos []string
			for _, name := range names {
				repo := filepath.Join(root, name)
				newRepo(t, repo)
				repos = append(repos, repo)
			}
			unreadable := filepath.Join(repos[tc.bad], "untracked.txt")
			writeFile(t, repos[tc.bad], "untracked.txt", "x")
			if err := os.Chmod(unreadable, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(unreadable, 0o644) })

			state := filepath.Join(t.TempDir(), "state")
			f := &fake{answers: map[string][]answer{"info": {{out: rootful}}}}
			_, err = (&Client{Runner: f}).PrepareClone(context.Background(), box, root, state, "img", nil)
			if err == nil || !strings.Contains(err.Error(), "clone of "+repos[tc.bad]+":") {
				t.Fatalf("PrepareClone error = %v, want the clone of %s", err, repos[tc.bad])
			}
			if _, err := os.Stat(filepath.Join(state, "clones")); !os.IsNotExist(err) {
				t.Errorf("the clones are left behind: %v", err)
			}
			for _, repo := range repos {
				if refs := gitRun(t, repo, "for-each-ref", "refs/dax/"+box+"/"); refs != "" {
					t.Errorf("%s is left pinned: %s", repo, refs)
				}
			}
		})
	}
}

// TestPrepareCloneTimesEachPhase is a prepare with Timing set: each phase is
// told once, in the order the prepare runs them, for a project that is a
// repository and for a folder of them.
func TestPrepareCloneTimesEachPhase(t *testing.T) {
	want := []string{"prepare-walk", "prepare-clones", "prepare-ignored", "prepare-mounts"}
	for _, tc := range []struct {
		name  string
		build func(t *testing.T) string // makes the project and returns its directory
	}{
		{
			name: "a project that is a repository",
			build: func(t *testing.T) string {
				top, _ := cloneProject(t)
				return top
			},
		},
		{
			name: "a parent folder of repositories",
			build: func(t *testing.T) string {
				gitEnv(t)
				root, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				newRepo(t, filepath.Join(root, "a"))
				newRepo(t, filepath.Join(root, "b"))
				return root
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := tc.build(t)
			f := &fake{answers: map[string][]answer{"info": {{out: rootful}}}}
			c := &Client{Runner: f}
			var phases []string
			c.Timing = func(phase string, d time.Duration) {
				if d < 0 {
					t.Errorf("phase %s took %v, want no negative time", phase, d)
				}
				phases = append(phases, phase)
			}
			state := filepath.Join(t.TempDir(), "state")
			if _, err := c.PrepareClone(context.Background(), "dax-app-12345678", dir, state, "img", nil); err != nil {
				t.Fatalf("PrepareClone: %v", err)
			}
			if !slices.Equal(phases, want) {
				t.Errorf("phases = %q, want %q", phases, want)
			}
		})
	}
}
