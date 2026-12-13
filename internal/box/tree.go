package box

// This file is the walk the box host makes of a project at start: the
// repositories in it, their checked-out submodules and worktrees, and the
// repositories below their untracked and ignored directories. Git runs
// here, on the box host, and the walk never follows a symbolic link.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// TreeRepo is a repository the walk found in a project.
type TreeRepo struct {
	// Path is its working tree's top, absolute.
	Path string `json:"path"`
	// Depth is the number of path components of Path below the project;
	// the project itself is 0.
	Depth int `json:"depth"`
	// Ignored is whether it lies below an ignored directory of an
	// enclosing repository.
	Ignored bool `json:"ignored,omitempty"`
	// Unclonable is why it cannot be cloned, an unborn HEAD or unmerged
	// paths, and empty when it can. Below an ignored directory such a
	// repository is bind-mounted read-only instead; elsewhere it refuses
	// the box.
	Unclonable string `json:"unclonable,omitempty"`
}

// Tree is what a walk of a project found.
type Tree struct {
	// Project is the directory the box is made for: the directory walked,
	// or the top of the repository it lies in.
	Project string
	// Workdir is where the session starts: the directory walked.
	Workdir string
	// Repos are the repositories found, shallower before deeper, then by
	// path.
	Repos []TreeRepo
	// Deep counts the directories the walk did not descend for being past
	// maxTreeDepth, and Bare the bare repositories it found. Both are
	// readable through the outside overlay only. Unreadable counts the
	// directories the walk could not list (no permission), which it skips.
	Deep, Bare, Unreadable int
}

// errNoRepository is the refusal of a walk that finds no repository, which
// PrepareClone words for its own callers.
var errNoRepository = errors.New("holds no git repository")

// maxTreeDepth is how many path components below the project the walk
// reads on the file system; a directory deeper than that is not read.
const maxTreeDepth = 8

// WalkTree walks the project that dir is in for its repositories. dir is
// made absolute and has its symbolic links resolved. When it lies in a
// git repository, the project is that repository's top and the walk
// starts there as a repository; otherwise the project is dir itself, read
// as outside, which the walk descends without following links. WalkTree
// refuses a tree with no repository, and a repository that cannot be
// cloned unless it lies below an ignored directory.
func WalkTree(ctx context.Context, dir string) (Tree, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Tree{}, fmt.Errorf("box: tree: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return Tree{}, fmt.Errorf("box: tree: %w", err)
	}
	w := &treeWalk{ctx: ctx, seen: map[string]bool{}}
	var walkErr error
	if top, err := git(ctx, resolved, "rev-parse", "--show-toplevel"); err == nil && top != "" {
		if topReal, err := filepath.EvalSymlinks(top); err == nil {
			top = topReal
		}
		w.project = top
		walkErr = w.addRepo(top, false, false)
	} else {
		w.project = resolved
		walkErr = w.descend(resolved, false)
	}
	if walkErr != nil {
		return Tree{}, walkErr
	}
	if len(w.repos) == 0 {
		return Tree{}, fmt.Errorf("%s %w: git init it, or ask files rw (box.files)", resolved, errNoRepository)
	}
	// The first refused repository is the first by path.
	byPath := slices.Clone(w.repos)
	slices.SortFunc(byPath, func(a, b TreeRepo) int { return strings.Compare(a.Path, b.Path) })
	for _, r := range byPath {
		if r.Unclonable != "" && !r.Ignored {
			return Tree{}, fmt.Errorf("box: %s: %s", r.Path, r.Unclonable)
		}
	}
	slices.SortFunc(w.repos, func(a, b TreeRepo) int {
		if c := cmp.Compare(a.Depth, b.Depth); c != 0 {
			return c
		}
		return strings.Compare(a.Path, b.Path)
	})
	return Tree{Project: w.project, Workdir: resolved, Repos: w.repos, Deep: w.deep, Bare: w.bare, Unreadable: w.unreadable}, nil
}

// treeWalk is one walk: the project, what it has found, and the paths it
// has already recorded as repositories.
type treeWalk struct {
	ctx     context.Context
	project string
	seen    map[string]bool
	repos   []TreeRepo
	deep    int
	bare    int
	// unreadable counts the directories os.ReadDir was refused.
	unreadable int
}

// addRepo records the repository at p, unless the walk has recorded it
// already, and then walks inside it: its checked-out submodules, its
// worktrees within the project, and the repositories below its untracked
// and ignored directories. A repository inherits ignored from the one
// that holds it, and one found below an ignored directory is ignored. A
// repository that is itself a submodule (sub) is not asked for its own
// submodules, because `git submodule status --recursive` in the top
// repository already lists every nested one.
func (w *treeWalk) addRepo(p string, ignored, sub bool) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	if w.seen[p] {
		return nil
	}
	w.seen[p] = true
	reason, err := unclonable(w.ctx, p)
	if err != nil {
		return err
	}
	w.repos = append(w.repos, TreeRepo{Path: p, Depth: w.depth(p), Ignored: ignored, Unclonable: reason})
	if !sub {
		for _, s := range submodules(w.ctx, p) {
			if full := filepath.Join(p, s); hasGit(full) {
				if err := w.addRepo(full, ignored, true); err != nil {
					return err
				}
			}
		}
	}
	wts, err := worktrees(w.ctx, p)
	if err != nil {
		return err
	}
	for _, wt := range wts {
		resolved, err := filepath.EvalSymlinks(wt)
		if err != nil || resolved == p || !w.inProject(resolved) || !hasGit(resolved) {
			continue
		}
		if err := w.addRepo(resolved, ignored, false); err != nil {
			return err
		}
	}
	untracked, err := collapsedDirs(w.ctx, p)
	if err != nil {
		return err
	}
	for _, d := range untracked {
		if err := w.visit(filepath.Join(p, d), ignored); err != nil {
			return err
		}
	}
	ignoredDirs, err := collapsedDirs(w.ctx, p, "--ignored")
	if err != nil {
		return err
	}
	for _, d := range ignoredDirs {
		if err := w.visit(filepath.Join(p, d), true); err != nil {
			return err
		}
	}
	return nil
}

// visit looks at dir, a directory the walk reaches outside any repository
// it has taken as a whole: a repository is recorded, a bare repository is
// counted and not descended, and any other directory is descended. A
// directory deeper than maxTreeDepth is counted in deep and not read.
func (w *treeWalk) visit(dir string, ignored bool) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	if w.depth(dir) > maxTreeDepth {
		w.deep++
		return nil
	}
	if hasGit(dir) {
		return w.addRepo(dir, ignored, false)
	}
	if isBare(dir) {
		w.bare++
		return nil
	}
	return w.descend(dir, ignored)
}

// descend visits each subdirectory of dir. A symbolic link is not a
// directory to the entry's type, so links are skipped and never followed,
// and a loop of them cannot hang the walk.
func (w *treeWalk) descend(dir string, ignored bool) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrPermission) {
		// A directory this user cannot list (a root-owned leftover) holds
		// nothing the walk could clone: skipped and counted.
		w.unreadable++
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() || e.Name() == ".git" {
			continue
		}
		if err := w.visit(filepath.Join(dir, e.Name()), ignored); err != nil {
			return err
		}
	}
	return nil
}

// depth is the number of path components of p below the project; the
// project itself is 0.
func (w *treeWalk) depth(p string) int {
	rel, err := filepath.Rel(w.project, p)
	if err != nil || rel == "." {
		return 0
	}
	return strings.Count(rel, string(filepath.Separator)) + 1
}

// inProject reports whether p is the project or lies below it.
func (w *treeWalk) inProject(p string) bool {
	rel, err := filepath.Rel(w.project, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// unclonable is why the repository at p cannot be cloned, "" when it can.
// Only a failure to read the index is an error.
func unclonable(ctx context.Context, p string) (string, error) {
	if _, err := git(ctx, p, "rev-parse", "-q", "--verify", "HEAD"); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "unborn HEAD: make the first commit", nil
	}
	out, err := gitRaw(ctx, p, nil, "ls-files", "-u")
	if err != nil {
		return "", err
	}
	if len(out) > 0 {
		return "unmerged paths: finish the merge", nil
	}
	return "", nil
}

// submodules are the paths, relative to the repository at p, of its
// checked-out submodules. The status line's first character is the state:
// a space, '+' and 'U' are checked out, '-' is not. A failing command (no
// .gitmodules) gives none. The output is read raw, since the leading space
// of a checked-out submodule's line is its state.
func submodules(ctx context.Context, p string) []string {
	out, err := gitRaw(ctx, p, nil, "submodule", "status", "--recursive")
	if err != nil {
		return nil
	}
	var paths []string
	for _, line := range strings.Split(string(out), "\n") {
		if line == "" {
			continue
		}
		switch line[0] {
		case ' ', '+', 'U':
		default:
			continue
		}
		if f := strings.Fields(line[1:]); len(f) >= 2 {
			paths = append(paths, f[1])
		}
	}
	return paths
}

// worktrees are the paths of the worktrees git lists for the repository
// at p, the repository itself among them.
func worktrees(ctx context.Context, p string) ([]string, error) {
	out, err := git(ctx, p, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, line := range strings.Split(out, "\n") {
		if path, ok := strings.CutPrefix(line, "worktree "); ok {
			paths = append(paths, path)
		}
	}
	return paths, nil
}

// collapsedDirs are the directories git collapses in the untracked files
// of the repository at p: the untracked ones, or with ignored the ignored
// ones, each as the top it stops at, with its trailing "/" dropped.
func collapsedDirs(ctx context.Context, p string, ignored ...string) ([]string, error) {
	args := append([]string{"ls-files", "-z", "--others", "--exclude-standard", "--directory"}, ignored...)
	out, err := gitRaw(ctx, p, nil, args...)
	if err != nil {
		return nil, err
	}
	var dirs []string
	for _, e := range strings.Split(string(out), "\x00") {
		if d, ok := strings.CutSuffix(e, "/"); ok && d != "" {
			dirs = append(dirs, d)
		}
	}
	return dirs, nil
}

// hasGit reports whether dir holds a .git that is a directory (a
// repository) or a regular file (a worktree or a submodule). A symbolic
// link named .git is not one.
func hasGit(dir string) bool {
	fi, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil && (fi.IsDir() || fi.Mode().IsRegular())
}

// isBare reports whether dir is a bare repository: a HEAD file, and
// objects and refs directories. It is checked only where hasGit is false.
func isBare(dir string) bool {
	head, err := os.Lstat(filepath.Join(dir, "HEAD"))
	if err != nil || !head.Mode().IsRegular() {
		return false
	}
	for _, d := range []string{"objects", "refs"} {
		fi, err := os.Lstat(filepath.Join(dir, d))
		if err != nil || !fi.IsDir() {
			return false
		}
	}
	return true
}
