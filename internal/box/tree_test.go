package box

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// newRepo makes dir a repository with one commit on main.
func newRepo(t *testing.T, dir string) {
	t.Helper()
	mkdir(t, dir)
	gitRun(t, dir, "init", "--quiet", "-b", "main")
	commit(t, dir, "README", "x")
}

// newUnborn makes dir a repository with no commit.
func newUnborn(t *testing.T, dir string) {
	t.Helper()
	mkdir(t, dir)
	gitRun(t, dir, "init", "--quiet", "-b", "main")
}

func mkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// deepChain is root/c1/.../cn, the directory a repository n components
// below the root lies in.
func deepChain(root string, n int) string {
	dir := root
	for i := 1; i <= n; i++ {
		dir = filepath.Join(dir, fmt.Sprintf("c%d", i))
	}
	return dir
}

func TestWalkTree(t *testing.T) {
	gitEnv(t)
	allow := []string{"-c", "protocol.file.allow=always"}
	for _, tc := range []struct {
		name    string
		build   func(t *testing.T, root string)
		start   string     // the directory walked, relative to the root
		project string     // the expected Project, relative to the root
		repos   []TreeRepo // Path relative to Project
		deep    int
		bare    int
		err     string // a substring of the error, when the walk must fail
	}{
		{
			name:    "a repository started at its top",
			build:   func(t *testing.T, root string) { newRepo(t, root) },
			start:   ".",
			project: ".",
			repos:   []TreeRepo{{Path: ".", Depth: 0}},
		},
		{
			name: "started in a subdirectory: the project is the top",
			build: func(t *testing.T, root string) {
				newRepo(t, root)
				mkdir(t, filepath.Join(root, "docs"))
			},
			start:   "docs",
			project: ".",
			repos:   []TreeRepo{{Path: ".", Depth: 0}},
		},
		{
			name: "a parent folder with repositories, a plain directory and a nested one",
			build: func(t *testing.T, root string) {
				newRepo(t, filepath.Join(root, "a"))
				newRepo(t, filepath.Join(root, "b"))
				mkdir(t, filepath.Join(root, "docs"))
				newRepo(t, filepath.Join(root, "group", "c"))
			},
			start:   ".",
			project: ".",
			repos: []TreeRepo{
				{Path: "a", Depth: 1},
				{Path: "b", Depth: 1},
				{Path: "group/c", Depth: 2},
			},
		},
		{
			name: "a linked worktree inside the project, ignored by its repository: found once, not ignored",
			build: func(t *testing.T, root string) {
				newRepo(t, root)
				commit(t, root, ".gitignore", ".worktrees/\n")
				gitRun(t, root, "worktree", "add", "--quiet", "-b", "wt", filepath.Join(root, ".worktrees", "x"))
			},
			start:   ".",
			project: ".",
			repos: []TreeRepo{
				{Path: ".", Depth: 0},
				{Path: ".worktrees/x", Depth: 2},
			},
		},
		{
			name: "a checked-out submodule and a submodule inside it",
			build: func(t *testing.T, root string) {
				inner, _ := upstream(t)
				sub, _ := upstream(t)
				gitRun(t, sub, append(allow, "submodule", "add", "--quiet", inner, "inner")...)
				gitRun(t, sub, "commit", "--quiet", "-m", "inner")
				newRepo(t, root)
				gitRun(t, root, append(allow, "submodule", "add", "--quiet", sub, "sub")...)
				gitRun(t, root, "commit", "--quiet", "-m", "sub")
				gitRun(t, root, append(allow, "submodule", "update", "--quiet", "--init", "--recursive")...)
			},
			start:   ".",
			project: ".",
			repos: []TreeRepo{
				{Path: ".", Depth: 0},
				{Path: "sub", Depth: 1},
				{Path: "sub/inner", Depth: 2},
			},
		},
		{
			name: "an untracked directory holding a repository",
			build: func(t *testing.T, root string) {
				newRepo(t, root)
				newRepo(t, filepath.Join(root, "vendor", "x"))
			},
			start:   ".",
			project: ".",
			repos: []TreeRepo{
				{Path: ".", Depth: 0},
				{Path: "vendor/x", Depth: 2},
			},
		},
		{
			name: "an ignored directory holding an unborn repository: found, ignored, unclonable, no error",
			build: func(t *testing.T, root string) {
				newRepo(t, root)
				commit(t, root, ".gitignore", "node_modules/\n")
				newUnborn(t, filepath.Join(root, "node_modules", "dep"))
			},
			start:   ".",
			project: ".",
			repos: []TreeRepo{
				{Path: ".", Depth: 0},
				{Path: "node_modules/dep", Depth: 2, Ignored: true, Unclonable: "unborn HEAD: make the first commit"},
			},
		},
		{
			name: "an unborn repository not below an ignored directory: refused by name",
			build: func(t *testing.T, root string) {
				newUnborn(t, filepath.Join(root, "a"))
			},
			start:   ".",
			project: ".",
			err:     "a: unborn HEAD: make the first commit",
		},
		{
			name: "a repository with unmerged paths, not ignored: refused",
			build: func(t *testing.T, root string) {
				newRepo(t, root)
				commit(t, root, "f", "one")
				gitRun(t, root, "checkout", "--quiet", "-b", "other")
				commit(t, root, "f", "two")
				gitRun(t, root, "checkout", "--quiet", "main")
				commit(t, root, "f", "three")
				if _, err := git(context.Background(), root, "merge", "--quiet", "other"); err == nil {
					t.Fatal("the merge did not conflict")
				}
			},
			start:   ".",
			project: ".",
			err:     "unmerged paths: finish the merge",
		},
		{
			name: "a symbolic link to a repository is not followed, a loop does not hang",
			build: func(t *testing.T, root string) {
				newRepo(t, filepath.Join(root, "real"))
				symlink(t, "real", filepath.Join(root, "link"))
				symlink(t, ".", filepath.Join(root, "loop"))
			},
			start:   ".",
			project: ".",
			repos:   []TreeRepo{{Path: "real", Depth: 1}},
		},
		{
			name: "a bare repository in a parent folder is counted, not a repository",
			build: func(t *testing.T, root string) {
				newRepo(t, filepath.Join(root, "r"))
				gitRun(t, root, "init", "--quiet", "--bare", "x.git")
			},
			start:   ".",
			project: ".",
			repos:   []TreeRepo{{Path: "r", Depth: 1}},
			bare:    1,
		},
		{
			name: "a repository at depth 8 is found",
			build: func(t *testing.T, root string) {
				newRepo(t, filepath.Join(root, "ok"))
				newRepo(t, deepChain(root, 8))
			},
			start:   ".",
			project: ".",
			repos: []TreeRepo{
				{Path: "ok", Depth: 1},
				{Path: "c1/c2/c3/c4/c5/c6/c7/c8", Depth: 8},
			},
		},
		{
			name: "a repository at depth 9 is not found and its directory is counted deep",
			build: func(t *testing.T, root string) {
				newRepo(t, filepath.Join(root, "ok"))
				newRepo(t, deepChain(root, 9))
			},
			start:   ".",
			project: ".",
			repos:   []TreeRepo{{Path: "ok", Depth: 1}},
			deep:    1,
		},
		{
			name: "a parent folder with no repository",
			build: func(t *testing.T, root string) {
				mkdir(t, filepath.Join(root, "docs"))
				if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			start:   ".",
			project: ".",
			err:     "holds no git repository: git init it, or ask files rw (box.files)",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			tc.build(t, root)
			start := filepath.Join(root, tc.start)
			tree, err := WalkTree(context.Background(), start)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("WalkTree = %+v, %v; want an error naming %q", tree, err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if want := filepath.Join(root, tc.project); tree.Project != want {
				t.Errorf("Project = %q, want %q", tree.Project, want)
			}
			if tree.Workdir != start {
				t.Errorf("Workdir = %q, want %q", tree.Workdir, start)
			}
			var got []TreeRepo
			for _, r := range tree.Repos {
				rel, err := filepath.Rel(tree.Project, r.Path)
				if err != nil {
					t.Fatal(err)
				}
				r.Path = rel
				got = append(got, r)
			}
			if !slices.Equal(got, tc.repos) {
				t.Errorf("repos = %+v, want %+v", got, tc.repos)
			}
			if tree.Deep != tc.deep || tree.Bare != tc.bare {
				t.Errorf("deep %d, bare %d; want %d, %d", tree.Deep, tree.Bare, tc.deep, tc.bare)
			}
		})
	}
}

// TestWalkTreeInsideARepository checks the project of a walk started in a
// subdirectory: the repository's top, with the start as the workdir.
func TestWalkTreeInsideARepository(t *testing.T) {
	gitEnv(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	newRepo(t, root)
	docs := filepath.Join(root, "docs", "deep")
	mkdir(t, docs)
	tree, err := WalkTree(context.Background(), docs)
	if err != nil {
		t.Fatal(err)
	}
	if tree.Project != root || tree.Workdir != docs {
		t.Errorf("Project %q, Workdir %q; want %q, %q", tree.Project, tree.Workdir, root, docs)
	}
	if len(tree.Repos) != 1 || tree.Repos[0] != (TreeRepo{Path: root, Depth: 0}) {
		t.Errorf("repos = %+v, want the top alone", tree.Repos)
	}
}

// A directory this user cannot list is skipped and counted, so a
// root-owned leftover in a parent folder does not refuse the box.
func TestWalkTreeSkipsAnUnreadableDirectory(t *testing.T) {
	gitEnv(t)
	if os.Getuid() == 0 {
		t.Skip("root lists every directory")
	}
	dir := t.TempDir()
	newRepo(t, filepath.Join(dir, "a"))
	locked := filepath.Join(dir, "locked")
	if err := os.MkdirAll(filepath.Join(locked, "inside"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	tr, err := WalkTree(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.Repos) != 1 || tr.Unreadable != 1 {
		t.Errorf("found %d repositories and %d unreadable directories, want 1 and 1", len(tr.Repos), tr.Unreadable)
	}
}
