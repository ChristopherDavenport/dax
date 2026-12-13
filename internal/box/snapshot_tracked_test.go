package box

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// trackedRepo is a repository of the files, committed on main, with the
// directories HEAD tracks a file under.
func trackedRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	gitEnv(t)
	repo := t.TempDir()
	writeFiles(t, repo, files)
	gitRun(t, repo, "init", "-q", "-b", "main")
	gitRun(t, repo, "add", "-A")
	gitRun(t, repo, "commit", "-q", "-m", "base")
	return repo
}

// TestTrackedDirs: the set of directories HEAD tracks a file under, every
// directory on the way to a tracked file, and none for an unborn HEAD.
func TestTrackedDirs(t *testing.T) {
	ctx := context.Background()
	repo := trackedRepo(t, map[string]string{
		"go.mod":                      "module a\n",
		"packages/build/package.json": "{}\n",
		"a b/c d/e.txt":               "x\n",
	})
	got, err := trackedDirs(ctx, repo)
	want := map[string]bool{"packages": true, "packages/build": true, "a b": true, "a b/c d": true}
	if err != nil || !maps.Equal(got, want) {
		t.Errorf("trackedDirs = %v, %v; want %v", got, err, want)
	}

	unborn := filepath.Join(t.TempDir(), "unborn")
	newUnborn(t, unborn)
	got, err = trackedDirs(ctx, unborn)
	if err != nil || len(got) != 0 {
		t.Errorf("trackedDirs of an unborn HEAD = %v, %v; want an empty set and no error", got, err)
	}
}

// TestSnapshotIgnoredDirectoriesWhenTracked: a directory named in
// snapIgnoredDirs is entered only when HEAD tracks a file under it, and
// node_modules is never entered, even when HEAD tracks a file under it.
func TestSnapshotIgnoredDirectoriesWhenTracked(t *testing.T) {
	repo := trackedRepo(t, map[string]string{
		"packages/build/package.json": "project package\n",
		"vendor/lib/package.json":     "a local path dependency\n",
		"node_modules/x/package.json": "tracked by mistake\n",
	})
	tracked, err := trackedDirs(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	clone := writeTree(t, map[string]string{
		"packages/build/package.json": "project package\n",
		"vendor/lib/package.json":     "a local path dependency\n",
		"node_modules/x/package.json": "tracked by mistake\n",
		"build/package.json":          "untracked build output\n",
	})
	snap, err := Snapshot(clone, ".", Fetch{Manifests: []string{"**/package.json"}}, t.TempDir(), nil, tracked)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"packages/build/package.json", "vendor/lib/package.json"}
	if got := slices.Sorted(maps.Keys(snap.Files)); !slices.Equal(got, want) {
		t.Errorf("copied %v, want %v", got, want)
	}
}

// TestSnapSkipped: the first directory on the way to a fetch's directory that
// the walk does not enter.
func TestSnapSkipped(t *testing.T) {
	tracked := map[string]bool{"packages": true, "packages/build": true, "node_modules/x": true, "a/vendor": false}
	for _, tc := range []struct {
		name, rel, want string
	}{
		{"the root", ".", ""},
		{"an ordinary directory", "app/src", ""},
		{"an untracked ignored directory", "build", "build"},
		{"inside an untracked ignored directory", "build/x/y", "build"},
		{"a tracked ignored directory", "packages/build", ""},
		{"inside a tracked ignored directory", "packages/build/sub", ""},
		{"a nested untracked ignored directory", "app/vendor/b", "app/vendor"},
		{"node_modules even when tracked", "node_modules/x", "node_modules"},
		{"a directory named .git", "sub/.git/objects", "sub/.git"},
	} {
		if got := snapSkipped(tc.rel, tracked); got != tc.want {
			t.Errorf("%s: snapSkipped(%q) = %q, want %q", tc.name, tc.rel, got, tc.want)
		}
	}
}

// TestPrepareFetchTrackedDirectories: a manifest under a tracked directory
// named in snapIgnoredDirs is prepared, and one under an untracked one or
// under node_modules is not.
func TestPrepareFetchTrackedDirectories(t *testing.T) {
	ctx := context.Background()
	p := newFJProject(t)
	writeFiles(t, p.repo, map[string]string{
		"packages/build/package.json": "{}\n",
		"node_modules/x/package.json": "{}\n",
	})
	gitRun(t, p.repo, "add", "-A")
	gitRun(t, p.repo, "commit", "-q", "-m", "manifests")
	writeFiles(t, p.clone, map[string]string{
		"packages/build/package.json": "{}\n",
		"node_modules/x/package.json": "{}\n",
		"build/package.json":          "{}\n",
	})
	f := fjFetch()
	f.Manifests = []string{"go.mod", "go.sum", "**/package.json"}
	c := &Client{Runner: &fake{}}
	got, err := c.PrepareFetch(ctx, p.state, fjEcos(f), FetchRequest{Ecosystem: "go", Dir: p.repo})
	if err != nil {
		t.Fatalf("PrepareFetch: %v", err)
	}
	var paths []string
	for _, d := range got.Diffs {
		paths = append(paths, d.Path)
	}
	if want := []string{"go.mod", "packages/build/package.json"}; !slices.Equal(paths, want) {
		t.Errorf("the prepared manifests are %v, want %v", paths, want)
	}
}

// TestPrepareFetchRefusesADirTheSnapshotSkips: a fetch from inside a directory
// the snapshot skips is refused before anything is prepared.
func TestPrepareFetchRefusesADirTheSnapshotSkips(t *testing.T) {
	ctx := context.Background()
	p := newFJProject(t)
	mkdir(t, filepath.Join(p.repo, "build", "x"))
	mkdir(t, filepath.Join(p.repo, "node_modules", "x"))
	c := &Client{Runner: &fake{}}
	for _, tc := range []struct{ dir, want string }{
		{filepath.Join(p.repo, "build", "x"), "dir build/x is inside build, which the snapshot skips (no file there is tracked)"},
		{filepath.Join(p.repo, "build"), "dir build is skipped by the snapshot"},
		{filepath.Join(p.repo, "node_modules", "x"), "dir node_modules/x is inside node_modules, which the snapshot skips"},
	} {
		_, err := c.PrepareFetch(ctx, p.state, fjEcos(fjFetch()), FetchRequest{Ecosystem: "go", Dir: tc.dir})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("PrepareFetch(%s) = %v, want an error containing %q", tc.dir, err, tc.want)
		}
	}
	if ents, _ := os.ReadDir(filepath.Join(p.state, "fetch")); len(ents) != 0 {
		t.Errorf("the refused fetches left %d directories", len(ents))
	}
}

// TestPrepareFetchUnbornHead: a repository with no commit yet prepares its
// fetch, every manifest a whole-file difference from nothing.
func TestPrepareFetchUnbornHead(t *testing.T) {
	ctx := context.Background()
	p := newFJProject(t)
	repo := filepath.Join(t.TempDir(), "repo")
	newUnborn(t, repo)
	writeFiles(t, p.clone, map[string]string{"build/package.json": "{}\n"})
	m := p.m
	m.Repos = []RepoClone{{Path: repo, Clone: p.clone}}
	if err := WriteManifest(p.state, m); err != nil {
		t.Fatal(err)
	}
	c := &Client{Runner: &fake{}}
	got, err := c.PrepareFetch(ctx, p.state, fjEcos(fjFetch()), FetchRequest{Ecosystem: "go", Dir: repo})
	if err != nil {
		t.Fatalf("PrepareFetch of an unborn HEAD: %v", err)
	}
	if len(got.Diffs) != 1 || got.Diffs[0].Path != "go.mod" || got.Diffs[0].Lines == 0 {
		t.Errorf("Diffs = %+v, want one whole-file difference of go.mod", got.Diffs)
	}
}
