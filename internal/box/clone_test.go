package box

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

const testRemote = "https://example.invalid/me/app.git"

// writeFile writes text to dir/name, making its directories.
func writeFile(t *testing.T, dir, name, text string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// hostAlternates points a clone's alternates back at the host's object
// directories, so git in the clone can read them: MakeClone leaves the
// box's paths in that file.
func hostAlternates(t *testing.T, rc RepoClone) {
	t.Helper()
	alt := filepath.Join(rc.Clone, ".git", "objects", "info", "alternates")
	if err := os.WriteFile(alt, []byte(strings.Join(rc.Objects, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// statusLines is git status in dir, one trimmed line per path, with each
// untracked file listed on its own.
func statusLines(t *testing.T, dir string) []string {
	t.Helper()
	out := gitRun(t, dir, "status", "--porcelain", "--untracked-files=all")
	if out == "" {
		return nil
	}
	lines := strings.Split(out, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	return lines
}

// writeAlternates writes lines to objDir/info/alternates.
func writeAlternates(t *testing.T, objDir string, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(objDir, "info"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(objDir, "info", "alternates"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// relPath is to as a path relative to from.
func relPath(t *testing.T, from, to string) string {
	t.Helper()
	rel, err := filepath.Rel(from, to)
	if err != nil {
		t.Fatal(err)
	}
	return rel
}

// slotsAt is object slots whose first n slots are other directories, so the
// next directory taken is slot n.
func slotsAt(n int) *ObjectSlots {
	s := &ObjectSlots{}
	for i := range n {
		s.Slot(filepath.Join("/elsewhere", strconv.Itoa(i)))
	}
	return s
}

func TestMakeCloneOfADirtyRepo(t *testing.T) {
	gitEnv(t)
	ctx := context.Background()
	root := t.TempDir()
	repo := filepath.Join(root, "app")
	gitRun(t, root, "init", "--quiet", "-b", "main", repo)
	gitRun(t, repo, "config", "user.name", "Box Test")
	gitRun(t, repo, "config", "user.email", "box@example.invalid")
	writeFile(t, repo, "a.txt", "one")
	writeFile(t, repo, "gone.txt", "bye")
	writeFile(t, repo, ".gitignore", "ignored.log\n")
	gitRun(t, repo, "add", "-A")
	gitRun(t, repo, "commit", "--quiet", "-m", "first")
	head := commit(t, repo, "a.txt", "two")
	gitRun(t, repo, "branch", "feature")
	gitRun(t, repo, "tag", "v1")
	gitRun(t, repo, "remote", "add", "origin", testRemote)
	gitRun(t, repo, "update-ref", "refs/remotes/origin/main", head)

	// The dirty state: a modified file, a deleted file, untracked files (one
	// in a subdirectory, a link, an executable), and files that are ignored
	// by the repository, by its info/exclude and by the global excludes.
	writeFile(t, repo, "a.txt", "three")
	if err := os.Remove(filepath.Join(repo, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, repo, "sub/new.txt", "untracked")
	if err := os.Symlink("a.txt", filepath.Join(repo, "link")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, repo, "run.sh", "#!/bin/sh\n")
	if err := os.Chmod(filepath.Join(repo, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, repo, "ignored.log", "log")
	writeFile(t, repo, "x.global", "global")
	writeFile(t, repo, "local.only", "local")
	if err := os.WriteFile(filepath.Join(repo, ".git", "info", "exclude"), []byte("local.only\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(t.TempDir(), "global-ignore")
	if err := os.WriteFile(global, []byte("*.global\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "config", "--global", "core.excludesFile", global)

	beforeStatus := statusLines(t, repo)
	beforeHead := gitRun(t, repo, "rev-parse", "HEAD")
	beforeIndex := gitRun(t, repo, "ls-files", "-s")

	cloneDir := filepath.Join(root, "clones", "box-a", "app")
	rc, err := MakeClone(ctx, "box-a", repo, cloneDir, slotsAt(2), "")
	if err != nil {
		t.Fatal(err)
	}

	if want := gitRun(t, repo, "rev-parse", "--show-toplevel"); rc.Path != want {
		t.Errorf("Path = %q, want %q", rc.Path, want)
	}
	if rc.Clone != cloneDir {
		t.Errorf("Clone = %q, want %q", rc.Clone, cloneDir)
	}
	if want := []string{filepath.Join(repo, ".git", "objects")}; !reflect.DeepEqual(rc.Objects, want) {
		t.Errorf("Objects = %q, want %q", rc.Objects, want)
	}
	if rc.Head != "refs/heads/main" || rc.HeadOID != head || rc.Stash == "" {
		t.Errorf("Head %q, HeadOID %q, Stash %q; want refs/heads/main, %s, and a stash", rc.Head, rc.HeadOID, rc.Stash, head)
	}

	// The alternates hold the box's mount for the one object directory.
	alt, err := os.ReadFile(filepath.Join(cloneDir, ".git", "objects", "info", "alternates"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(alt)); got != ObjectsMount+"/2" {
		t.Errorf("alternates = %q, want %q", got, ObjectsMount+"/2")
	}

	hostAlternates(t, rc)
	wantStatus := []string{"M a.txt", "D gone.txt", "?? link", "?? run.sh", "?? sub/new.txt"}
	if got := statusLines(t, cloneDir); !reflect.DeepEqual(got, wantStatus) {
		t.Errorf("clone status = %q, want %q", got, wantStatus)
	}
	if got, err := os.ReadFile(filepath.Join(cloneDir, "a.txt")); err != nil || string(got) != "three" {
		t.Errorf("a.txt = %q, %v; want the modified text", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(cloneDir, "sub", "new.txt")); err != nil || string(got) != "untracked" {
		t.Errorf("sub/new.txt = %q, %v; want the untracked text", got, err)
	}
	if target, err := os.Readlink(filepath.Join(cloneDir, "link")); err != nil || target != "a.txt" {
		t.Errorf("link = %q, %v; want a link to a.txt", target, err)
	}
	if fi, err := os.Stat(filepath.Join(cloneDir, "run.sh")); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("run.sh mode = %v, %v; want 0755", fi, err)
	}
	// The deleted file stays deleted, and the ignored files are not copied.
	for _, name := range []string{"gone.txt", "ignored.log", "x.global", "local.only"} {
		if _, err := os.Lstat(filepath.Join(cloneDir, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s is in the clone", name)
		}
	}

	if got := gitRun(t, cloneDir, "rev-parse", "--symbolic-full-name", "HEAD"); got != "refs/heads/main" {
		t.Errorf("clone HEAD = %q, want refs/heads/main", got)
	}
	wantRefs := map[string]string{
		"refs/heads/main":          head,
		"refs/heads/feature":       head,
		"refs/tags/v1":             head,
		"refs/remotes/origin/main": head,
	}
	if !reflect.DeepEqual(rc.StartRefs, wantRefs) {
		t.Errorf("StartRefs = %q, want %q", rc.StartRefs, wantRefs)
	}
	for key, want := range map[string]string{
		"remote.origin.url": testRemote,
		"core.hooksPath":    "/dev/null",
		"user.name":         "Box Test",
		"user.email":        "box@example.invalid",
	} {
		if got := gitRun(t, cloneDir, "config", "--get", key); got != want {
			t.Errorf("clone %s = %q, want %q", key, got, want)
		}
	}
	excl, err := os.ReadFile(filepath.Join(cloneDir, ".git", "info", "exclude"))
	if err != nil {
		t.Fatal(err)
	}
	for _, pattern := range []string{"local.only\n", "*.global\n"} {
		if !strings.Contains(string(excl), pattern) {
			t.Errorf("the clone's info/exclude lacks %q", pattern)
		}
	}
	if got, err := TreeOf(ctx, cloneDir); err != nil || got != rc.StartTree {
		t.Errorf("TreeOf(clone) = %q, %v; want the start tree %q", got, err, rc.StartTree)
	}

	pins := gitRun(t, repo, "for-each-ref", "--format=%(refname)", "refs/dax/box-a/")
	if want := "refs/dax/box-a/app/start\nrefs/dax/box-a/app/stash"; pins != want {
		t.Errorf("pins = %q, want %q", pins, want)
	}
	if err := Unpin(ctx, repo, "box-a"); err != nil {
		t.Fatal(err)
	}
	if pins := gitRun(t, repo, "for-each-ref", "--format=%(refname)", "refs/dax/box-a/"); pins != "" {
		t.Errorf("pins after Unpin = %q, want none", pins)
	}

	if got := statusLines(t, repo); !reflect.DeepEqual(got, beforeStatus) {
		t.Errorf("repository status changed: %q, was %q", got, beforeStatus)
	}
	if got := gitRun(t, repo, "rev-parse", "HEAD"); got != beforeHead {
		t.Errorf("repository HEAD changed: %s, was %s", got, beforeHead)
	}
	if got := gitRun(t, repo, "ls-files", "-s"); got != beforeIndex {
		t.Errorf("repository index changed")
	}
	if got, err := os.ReadFile(filepath.Join(repo, "a.txt")); err != nil || string(got) != "three" {
		t.Errorf("repository a.txt = %q, %v; want its own modified text", got, err)
	}
}

func TestMakeCloneOfADetachedHead(t *testing.T) {
	gitEnv(t)
	ctx := context.Background()
	root := t.TempDir()
	repo := filepath.Join(root, "app")
	gitRun(t, root, "init", "--quiet", "-b", "main", repo)
	first := commit(t, repo, "a.txt", "one")
	commit(t, repo, "a.txt", "two")
	gitRun(t, repo, "checkout", "--quiet", "--detach", first)

	cloneDir := filepath.Join(root, "clone")
	rc, err := MakeClone(ctx, "box-d", repo, cloneDir, &ObjectSlots{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if rc.Head != "" || rc.HeadOID != first || rc.Stash != "" {
		t.Errorf("Head %q, HeadOID %q, Stash %q; want detached at %s with no stash", rc.Head, rc.HeadOID, rc.Stash, first)
	}
	hostAlternates(t, rc)
	if got := gitRun(t, cloneDir, "rev-parse", "--symbolic-full-name", "HEAD"); got != "HEAD" {
		t.Errorf("clone HEAD names %q, want a detached HEAD", got)
	}
	if got := gitRun(t, cloneDir, "rev-parse", "HEAD"); got != first {
		t.Errorf("clone HEAD = %s, want %s", got, first)
	}
	// Untouched, the repository's own tree and the clone's start tree match.
	if got, err := TreeOf(ctx, repo); err != nil || got != rc.StartTree {
		t.Errorf("TreeOf(repository) = %q, %v; want the start tree %q", got, err, rc.StartTree)
	}
	if pins := gitRun(t, repo, "for-each-ref", "--format=%(refname)", "refs/dax/box-d/"); pins != "refs/dax/box-d/clone/start" {
		t.Errorf("pins = %q, want only the start pin", pins)
	}
}

// TestWorktreesOfOneRepositoryKeepTheirOwnPins clones a repository and its
// linked worktree, both dirty, into one box: each clone's start and stash
// stay pinned, since the two share the repository's refs.
func TestWorktreesOfOneRepositoryKeepTheirOwnPins(t *testing.T) {
	gitEnv(t)
	ctx := context.Background()
	root := t.TempDir()
	main := filepath.Join(root, "main")
	gitRun(t, root, "init", "--quiet", "-b", "main", main)
	commit(t, main, "a.txt", "one")
	wt := filepath.Join(root, "wt")
	gitRun(t, main, "worktree", "add", "--quiet", "-b", "feat", wt)
	writeFile(t, main, "a.txt", "dirty main")
	writeFile(t, wt, "a.txt", "dirty wt")

	slots := &ObjectSlots{}
	var stashes []string
	for i, repo := range []string{main, wt} {
		rc, err := MakeClone(ctx, "box-p", repo, filepath.Join(root, "clones", strconv.Itoa(i)), slots, "")
		if err != nil {
			t.Fatal(err)
		}
		stashes = append(stashes, rc.Stash)
	}
	got := gitRun(t, main, "for-each-ref", "--format=%(refname) %(objectname)", "refs/dax/box-p/")
	for i, stash := range stashes {
		if stash == "" {
			t.Fatalf("clone %d has no stash; the test needs both dirty", i)
		}
		if want := "refs/dax/box-p/" + strconv.Itoa(i) + "/stash " + stash; !strings.Contains(got, want) {
			t.Errorf("pins = %q, want a line %q", got, want)
		}
	}
	if err := Unpin(ctx, main, "box-p"); err != nil {
		t.Fatal(err)
	}
	if left := gitRun(t, wt, "for-each-ref", "refs/dax/box-p/"); left != "" {
		t.Errorf("pins after Unpin = %q, want none", left)
	}
}

func TestMakeCloneOfALinkedWorktree(t *testing.T) {
	gitEnv(t)
	ctx := context.Background()
	root := t.TempDir()
	main := filepath.Join(root, "main")
	gitRun(t, root, "init", "--quiet", "-b", "main", main)
	commit(t, main, "a.txt", "one")
	wt := filepath.Join(root, "wt")
	gitRun(t, main, "worktree", "add", "--quiet", "-b", "feat", wt)
	writeFile(t, wt, "a.txt", "dirty")

	cloneDir := filepath.Join(root, "clone")
	rc, err := MakeClone(ctx, "box-w", wt, cloneDir, &ObjectSlots{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := gitRun(t, wt, "rev-parse", "--show-toplevel"); rc.Path != want {
		t.Errorf("Path = %q, want the worktree's top level %q", rc.Path, want)
	}
	common := gitRun(t, wt, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if want := []string{filepath.Join(common, "objects")}; !reflect.DeepEqual(rc.Objects, want) {
		t.Errorf("Objects = %q, want the common directory's %q", rc.Objects, want)
	}
	if rc.Head != "refs/heads/feat" {
		t.Errorf("Head = %q, want refs/heads/feat", rc.Head)
	}
	hostAlternates(t, rc)
	if got := statusLines(t, cloneDir); !reflect.DeepEqual(got, []string{"M a.txt"}) {
		t.Errorf("clone status = %q, want the worktree's modified file", got)
	}
}

// TestMakeCloneFromABranch is the clone started from a branch: its HEAD is the
// branch and its working tree the branch's tip, with nothing the host's
// working tree holds carried, no stash made, and the start pin at the tip.
func TestMakeCloneFromABranch(t *testing.T) {
	gitEnv(t)
	ctx := context.Background()
	root := t.TempDir()
	repo := filepath.Join(root, "app")
	gitRun(t, root, "init", "--quiet", "-b", "main", repo)
	commit(t, repo, "a.txt", "one")
	gitRun(t, repo, "checkout", "--quiet", "-b", "feat")
	tip := commit(t, repo, "a.txt", "two")
	gitRun(t, repo, "checkout", "--quiet", "main")
	// The host's working tree, which a clone from a branch does not carry.
	writeFile(t, repo, "a.txt", "dirty")
	writeFile(t, repo, "untracked.txt", "new")
	beforeStatus := statusLines(t, repo)

	cloneDir := filepath.Join(root, "clone")
	rc, err := MakeClone(ctx, "box-b", repo, cloneDir, &ObjectSlots{}, "feat")
	if err != nil {
		t.Fatal(err)
	}
	if rc.Head != "refs/heads/feat" || rc.HeadOID != tip || rc.Stash != "" {
		t.Errorf("Head %q, HeadOID %q, Stash %q; want refs/heads/feat, %s, and no stash", rc.Head, rc.HeadOID, rc.Stash, tip)
	}
	hostAlternates(t, rc)
	if got := gitRun(t, cloneDir, "rev-parse", "--symbolic-full-name", "HEAD"); got != "refs/heads/feat" {
		t.Errorf("clone HEAD = %q, want refs/heads/feat", got)
	}
	if got, err := os.ReadFile(filepath.Join(cloneDir, "a.txt")); err != nil || string(got) != "two" {
		t.Errorf("a.txt = %q, %v; want the branch's text", got, err)
	}
	if _, err := os.Lstat(filepath.Join(cloneDir, "untracked.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the host's untracked file is in the clone: %v", err)
	}
	if got := statusLines(t, cloneDir); got != nil {
		t.Errorf("clone status = %q, want nothing carried", got)
	}
	if got, err := TreeOf(ctx, cloneDir); err != nil || got != rc.StartTree {
		t.Errorf("TreeOf(clone) = %q, %v; want the start tree %q", got, err, rc.StartTree)
	}
	if pins := gitRun(t, repo, "for-each-ref", "--format=%(refname) %(objectname)", "refs/dax/box-b/"); pins != "refs/dax/box-b/clone/start "+tip {
		t.Errorf("pins = %q, want only the start pin at the branch tip %s", pins, tip)
	}
	if got := statusLines(t, repo); !reflect.DeepEqual(got, beforeStatus) {
		t.Errorf("repository status changed: %q, was %q", got, beforeStatus)
	}
}

func TestMakeCloneRefuses(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, want string
		// repo makes the repository to refuse and returns the path to clone.
		repo func(t *testing.T, root string) string
	}{
		{
			name: "unborn HEAD",
			want: "make the first commit",
			repo: func(t *testing.T, root string) string {
				repo := filepath.Join(root, "unborn")
				gitRun(t, root, "init", "--quiet", "-b", "main", repo)
				return repo
			},
		},
		{
			name: "unmerged paths",
			want: "finish the merge",
			repo: func(t *testing.T, root string) string {
				repo := filepath.Join(root, "conflict")
				gitRun(t, root, "init", "--quiet", "-b", "main", repo)
				commit(t, repo, "a.txt", "base")
				gitRun(t, repo, "checkout", "--quiet", "-b", "other")
				commit(t, repo, "a.txt", "theirs")
				gitRun(t, repo, "checkout", "--quiet", "main")
				commit(t, repo, "a.txt", "ours")
				if _, err := git(ctx, repo, "merge", "--quiet", "other"); err == nil {
					t.Fatal("the merge did not conflict")
				}
				return repo
			},
		},
		{
			name: "not the top level",
			want: "top level",
			repo: func(t *testing.T, root string) string {
				repo := filepath.Join(root, "app")
				gitRun(t, root, "init", "--quiet", "-b", "main", repo)
				if err := os.MkdirAll(filepath.Join(repo, "sub"), 0o755); err != nil {
					t.Fatal(err)
				}
				commit(t, repo, "sub/x.txt", "x")
				return filepath.Join(repo, "sub")
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gitEnv(t)
			root := t.TempDir()
			repo := tc.repo(t, root)
			cloneDir := filepath.Join(root, "clones", "box-r", "app")
			_, err := MakeClone(ctx, "box-r", repo, cloneDir, &ObjectSlots{}, "")
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), repo) {
				t.Fatalf("MakeClone(%s) = %v; want an error naming %s and %q", repo, err, repo, tc.want)
			}
			if _, serr := os.Lstat(cloneDir); !errors.Is(serr, fs.ErrNotExist) {
				t.Errorf("a refused clone left %s", cloneDir)
			}
		})
	}
}

func TestMakeCloneRemovesItsCloneOnFailure(t *testing.T) {
	gitEnv(t)
	ctx := context.Background()
	root := t.TempDir()
	repo := filepath.Join(root, "app")
	gitRun(t, root, "init", "--quiet", "-b", "main", repo)
	commit(t, repo, "a.txt", "one")
	writeFile(t, repo, "a.txt", "dirty")
	// A branch whose commit is missing: the clone exists when the fetch
	// fails, after git init.
	broken := "0123456789012345678901234567890123456789"
	if err := os.WriteFile(filepath.Join(repo, ".git", "refs", "heads", "broken"), []byte(broken+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cloneDir := filepath.Join(root, "clones", "box-f")
	if _, err := MakeClone(ctx, "box-f", repo, cloneDir, &ObjectSlots{}, ""); err == nil {
		t.Fatal("MakeClone took a repository with a branch whose commit is missing")
	}
	if _, err := os.Lstat(cloneDir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the failed clone is still at %s", cloneDir)
	}
	if pins := gitRun(t, repo, "for-each-ref", "--format=%(refname)", "refs/dax/box-f/"); pins != "" {
		t.Errorf("pins after a failed clone = %q, want none", pins)
	}
}

func TestMakeCloneBorrowsEveryAlternate(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, o [3]string)
		// want indexes objs: the repository's, then the directories it
		// borrows, in order.
		want []int
	}{
		{
			name:  "absolute",
			setup: func(t *testing.T, o [3]string) { writeAlternates(t, o[0], o[1]) },
			want:  []int{0, 1},
		},
		{
			name: "relative",
			setup: func(t *testing.T, o [3]string) {
				writeAlternates(t, o[0], relPath(t, o[0], o[1]))
			},
			want: []int{0, 1},
		},
		{
			name: "followed",
			setup: func(t *testing.T, o [3]string) {
				writeAlternates(t, o[0], relPath(t, o[0], o[1]))
				writeAlternates(t, o[1], relPath(t, o[1], o[2]))
			},
			want: []int{0, 1, 2},
		},
		{
			name:  "its own directory listed twice",
			setup: func(t *testing.T, o [3]string) { writeAlternates(t, o[0], o[0], o[1], o[1]) },
			want:  []int{0, 1},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gitEnv(t)
			root := t.TempDir()
			var objs [3]string
			for i, name := range []string{"repo", "other", "third"} {
				dir := filepath.Join(root, name)
				gitRun(t, root, "init", "--quiet", dir)
				objs[i] = filepath.Join(dir, ".git", "objects")
			}
			repo := filepath.Join(root, "repo")
			commit(t, repo, "a.txt", "one")
			tc.setup(t, objs)
			var want []string
			var mounts []string
			for i, o := range tc.want {
				want = append(want, objs[o])
				mounts = append(mounts, ObjectsMount+"/"+strconv.Itoa(i))
			}

			cloneDir := filepath.Join(root, "clone")
			rc, err := MakeClone(ctx, "box-b", repo, cloneDir, &ObjectSlots{}, "")
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(rc.Objects, want) {
				t.Errorf("Objects = %q, want %q", rc.Objects, want)
			}
			alt, err := os.ReadFile(filepath.Join(cloneDir, ".git", "objects", "info", "alternates"))
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.TrimSpace(string(alt)); got != strings.Join(mounts, "\n") {
				t.Errorf("alternates = %q, want %q", got, strings.Join(mounts, "\n"))
			}
		})
	}
}

func TestManifestRoundTrip(t *testing.T) {
	dir := t.TempDir()
	want := Manifest{
		Box:     "box-m",
		Image:   "dax-image:1",
		Volumes: []string{"cache-go"},
		Repos: []RepoClone{{
			Path:      "/home/me/app",
			Clone:     "/state/clones/app",
			Objects:   []string{"/home/me/app/.git/objects"},
			Head:      "refs/heads/main",
			HeadOID:   "abc",
			Stash:     "def",
			StartTree: "fed",
			StartRefs: map[string]string{"refs/heads/main": "abc"},
		}},
	}
	if err := WriteManifest(dir, want); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("manifest mode = %v, want 0600", fi.Mode().Perm())
	}
	got, err := ReadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ReadManifest = %+v, want %+v", got, want)
	}
	if _, err := ReadManifest(filepath.Join(dir, "missing")); err == nil {
		t.Error("ReadManifest of a missing directory took it")
	}
}

// TestMakeCloneStatChecks is the clone's own config for the box: git compares
// only the whole-second mtime and size and does not trust ctime, so the box's
// first status does not rehash every file. The repository's config is left as
// it was.
func TestMakeCloneStatChecks(t *testing.T) {
	gitEnv(t)
	ctx := context.Background()
	root := t.TempDir()
	repo := filepath.Join(root, "app")
	newRepo(t, repo)
	cloneDir := filepath.Join(root, "clone")
	if _, err := MakeClone(ctx, "box-s", repo, cloneDir, &ObjectSlots{}, ""); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		key, want string
	}{
		{key: "core.checkStat", want: "minimal"},
		{key: "core.trustctime", want: "false"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			if got := gitRun(t, cloneDir, "config", "--get", tc.key); got != tc.want {
				t.Errorf("clone %s = %q, want %q", tc.key, got, tc.want)
			}
			if _, err := git(ctx, repo, "config", "--get", tc.key); err == nil {
				t.Errorf("the repository's own config has %s", tc.key)
			}
		})
	}
}

// TestTreeOf compares TreeOf with what git add -A and write-tree give on
// the repository's own index, for a worktree with a change, a deletion, an
// untracked file, and a file marked assume-unchanged or skip-worktree that
// changed all the same: the mark must not hide the change.
func TestTreeOf(t *testing.T) {
	gitEnv(t)
	ctx := context.Background()
	cases := []struct {
		name string
		mark string // update-index flag set on b.txt before it changes
	}{
		{name: "plain"},
		{name: "assume unchanged", mark: "--assume-unchanged"},
		{name: "skip worktree", mark: "--skip-worktree"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := filepath.Join(t.TempDir(), "r")
			gitRun(t, filepath.Dir(repo), "init", "--quiet", "-b", "main", repo)
			commit(t, repo, "a.txt", "one")
			commit(t, repo, "b.txt", "two")
			commit(t, repo, "c.txt", "three")
			if tc.mark != "" {
				gitRun(t, repo, "update-index", tc.mark, "b.txt")
			}
			writeFile(t, repo, "a.txt", "changed")
			writeFile(t, repo, "b.txt", "changed too")
			if err := os.Remove(filepath.Join(repo, "c.txt")); err != nil {
				t.Fatal(err)
			}
			writeFile(t, repo, "d.txt", "new")
			before := gitRun(t, repo, "ls-files", "-v", "-s")

			got, err := TreeOf(ctx, repo)
			if err != nil {
				t.Fatal(err)
			}
			if after := gitRun(t, repo, "ls-files", "-v", "-s"); after != before {
				t.Errorf("TreeOf changed the repository's own index:\n%s\nwant\n%s", after, before)
			}
			for file, want := range map[string]string{"a.txt": "changed", "b.txt": "changed too", "d.txt": "new"} {
				if blob := gitRun(t, repo, "cat-file", "-p", got+":"+file); blob != want {
					t.Errorf("%s in the tree = %q, want %q", file, blob, want)
				}
			}
			if names := gitRun(t, repo, "ls-tree", "--name-only", got); names != "a.txt\nb.txt\nd.txt" {
				t.Errorf("tree names = %q, want a.txt, b.txt and d.txt", names)
			}
		})
	}
}
