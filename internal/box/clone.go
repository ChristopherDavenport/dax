package box

// This file is a process box's clone of each repository it works in. The
// daemon makes it on the box host before the box starts, from the
// repository, borrowing the repository's objects through alternates. It
// records the clone's start state, pins what the clone borrows in the
// repository, and leaves the clone's alternates at paths only the box sees.
// The manifest records each clone; the box cannot write it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// ObjectsMount is where a box's borrowed object directories are mounted
// read-only in the box, one per directory: ObjectsMount/0, /1, ...
const ObjectsMount = "/dax/objects"

// ObjectSlots numbers the host object directories a box's clones borrow: each
// directory is mounted once, at ObjectsMount/<its slot>. Worktrees of one
// repository share its object directory, and repositories may borrow the same
// alternate, so a directory taken again keeps its slot. The zero value is
// ready to use, and its methods are safe for concurrent use.
type ObjectSlots struct {
	mu    sync.Mutex // guards dirs and index
	dirs  []string
	index map[string]int
}

// Slot is the slot of the host object directory dir: the one it already has,
// or the next free one.
func (s *ObjectSlots) Slot(dir string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i, ok := s.index[dir]; ok {
		return i
	}
	if s.index == nil {
		s.index = map[string]int{}
	}
	i := len(s.dirs)
	s.dirs = append(s.dirs, dir)
	s.index[dir] = i
	return i
}

// Dirs is the host object directories in slot order: Dirs()[i] is mounted at
// ObjectsMount/i.
func (s *ObjectSlots) Dirs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.dirs)
}

// RepoClone is one repository's clone, as the manifest records it.
type RepoClone struct {
	Path      string            `json:"path"`            // the repository's working tree on the host, and in the box
	Clone     string            `json:"clone"`           // the clone's directory on the host
	Objects   []string          `json:"objects"`         // host object directories the clone borrows; each is mounted at the ObjectsMount slot its alternates name
	Head      string            `json:"head"`            // the branch HEAD names (refs/heads/x), "" when detached
	HeadOID   string            `json:"head_oid"`        // the commit HEAD names
	Stash     string            `json:"stash,omitempty"` // git stash create's commit, "" on a clean tree
	StartTree string            `json:"start_tree"`      // the clone's working tree as a tree, before the box
	StartRefs map[string]string `json:"start_refs"`      // every ref in the clone after it was made, and its target
}

// Manifest is a process box's record of what it was made from, in its state
// directory; the box cannot write it. Runtime, Memory, UID, GID, Binary and
// Mounts are what the box was run with, so a finish can run branch-back in a
// container made the same way; PrepareClone leaves them empty and the
// caller fills them in with UpdateManifest.
type Manifest struct {
	Box     string      `json:"box"`
	Image   string      `json:"image,omitempty"`
	Repos   []RepoClone `json:"repos"` // every clone, in clone order
	Volumes []string    `json:"volumes,omitempty"`
	// Project is the directory the box was made for, on the host: the outside
	// overlay's lower directory, and the directory finish lists what the box
	// wrote outside every repository against.
	Project string `json:"project,omitempty"`
	// Outside is the outside overlay's volume, "" when the project is a
	// repository itself; OutsideUpper is that overlay's upper directory on the
	// host, where what the box wrote outside every repository is kept until
	// finish discards it. ReadOnly is the read-only binds, by path.
	Outside      string   `json:"outside,omitempty"`
	OutsideUpper string   `json:"outside_upper,omitempty"`
	ReadOnly     []string `json:"read_only,omitempty"`
	Runtime      string   `json:"runtime,omitempty"` // the OCI runtime the box runs with
	Memory       string   `json:"memory,omitempty"`  // the box's memory limit as docker takes it, "4g"
	UID          int      `json:"uid"`               // the user the box's processes run as
	GID          int      `json:"gid"`
	Binary       string   `json:"binary,omitempty"` // the host path of the dax binary the box mounts
	Mounts       []Mount  `json:"mounts,omitempty"` // the box's mounts, in order
	// Caches are the ecosystem caches the box was given, in the order they
	// were mounted; a fetch's ingest finds each cache's volume here.
	Caches []BoxCache `json:"caches,omitempty"`
}

// WriteManifest writes m to dir/manifest.json, atomically, with mode 0600.
func WriteManifest(dir string, m Manifest) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, "manifest.json"), append(data, '\n'))
}

// UpdateManifest reads dir's manifest, applies f to it and writes it back.
func UpdateManifest(dir string, f func(*Manifest)) error {
	m, err := ReadManifest(dir)
	if err != nil {
		return err
	}
	f(&m)
	return WriteManifest(dir, m)
}

// ReadManifest reads dir/manifest.json.
func ReadManifest(dir string) (Manifest, error) {
	return ReadManifestFile(filepath.Join(dir, "manifest.json"))
}

// ReadManifestFile reads the manifest at file.
func ReadManifestFile(file string) (Manifest, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return Manifest{}, fmt.Errorf("manifest in %s: %w", file, err)
	}
	return m, nil
}

// MakeClone makes the clone of the repository at repo in cloneDir (which
// must not exist yet) for box, borrowing objects from the host by
// alternates, and records its start state. Each of the repository's object
// directories takes the ObjectsMount slot slots gives it, so repositories that
// share a directory mount it once.
//
// from is a branch to start from. When the repository has refs/heads/<from>,
// the clone's HEAD is that branch and its working tree is the branch's tip:
// nothing the repository's working tree holds (no tracked change, deletion or
// untracked file) is carried, and there is no stash. Otherwise, including
// from "", the clone starts from the repository's HEAD as it is, with what its
// working tree holds. On any error cloneDir is removed and the repository
// unpinned.
func MakeClone(ctx context.Context, box, repo, cloneDir string, slots *ObjectSlots, from string) (rc RepoClone, err error) {
	defer func() {
		if err != nil {
			rc = RepoClone{}
			err = fmt.Errorf("clone of %s: %w", repo, err)
		}
	}()
	cloneDir, err = filepath.Abs(cloneDir)
	if err != nil {
		return rc, err
	}
	if _, err := os.Lstat(cloneDir); err == nil {
		return rc, fmt.Errorf("%s already exists", cloneDir)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return rc, err
	}

	// Step 0: what a clone cannot be made from.
	top, err := repoTop(ctx, repo)
	if err != nil {
		return rc, err
	}
	if _, err := git(ctx, top, "rev-parse", "-q", "--verify", "HEAD"); err != nil {
		return rc, errors.New("no commit yet: make the first commit")
	}
	tip, err := branchTip(ctx, top, from)
	if err != nil {
		return rc, err
	}
	if tip == "" {
		// Only a clone of the working tree carries its unmerged paths; one
		// that starts from a branch carries nothing from the working tree.
		unmerged, err := git(ctx, top, "ls-files", "-u")
		if err != nil {
			return rc, err
		}
		if unmerged != "" {
			return rc, errors.New("unmerged paths: finish the merge")
		}
	}
	common, err := git(ctx, top, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return rc, err
	}
	dirs, err := objectDirs(common)
	if err != nil {
		return rc, err
	}

	// Step 1: the clone, its alternates in host paths for now.
	if err := os.MkdirAll(filepath.Dir(cloneDir), 0o700); err != nil {
		return rc, err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(cloneDir)
			// Only this clone's pins: another worktree's clone of the same
			// repository may be made at the same time.
			for _, p := range pinRefs(box, cloneDir) {
				if _, uerr := git(context.WithoutCancel(ctx), top, "update-ref", "-d", p); uerr != nil {
					err = errors.Join(err, uerr)
				}
			}
		}
	}()
	if _, err := git(ctx, filepath.Dir(cloneDir), "init", "-q", cloneDir); err != nil {
		return rc, err
	}
	alt := filepath.Join(cloneDir, ".git", "objects", "info", "alternates")
	if err := os.WriteFile(alt, []byte(strings.Join(dirs, "\n")+"\n"), 0o600); err != nil {
		return rc, err
	}

	// Step 2: the refs, no objects transferred; each remote's URL and fetch
	// refspecs copied.
	if _, err := git(ctx, cloneDir, "fetch", "-q", "--no-tags", "--update-head-ok", top,
		"+refs/heads/*:refs/heads/*", "+refs/remotes/*:refs/remotes/*", "+refs/tags/*:refs/tags/*"); err != nil {
		return rc, err
	}
	remotes, err := git(ctx, top, "config", "--get-regexp", `^remote\..*\.(url|fetch)$`)
	if err != nil && !gitMissing(err) {
		return rc, err
	}
	for _, line := range strings.Split(remotes, "\n") {
		key, value, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		if _, err := git(ctx, cloneDir, "config", "--add", key, value); err != nil {
			return rc, err
		}
	}

	// Step 3: HEAD as the repository's, or the branch to start from, then the
	// index from it.
	var branch, oid string
	if tip == "" {
		if branch, oid, err = headOf(ctx, top); err != nil {
			return rc, err
		}
	}
	switch {
	case tip != "":
		_, err = git(ctx, cloneDir, "symbolic-ref", "HEAD", "refs/heads/"+from)
	case branch != "":
		_, err = git(ctx, cloneDir, "symbolic-ref", "HEAD", branch)
	default:
		_, err = git(ctx, cloneDir, "update-ref", "--no-deref", "HEAD", oid)
	}
	if err != nil {
		return rc, err
	}
	if _, err := git(ctx, cloneDir, "reset", "-q"); err != nil {
		return rc, err
	}

	// Step 4: the working tree. From a branch, its tip alone. Otherwise the
	// tracked changes from the stash (which keeps deletions), and the untracked
	// files that are not ignored.
	var stash string
	if tip != "" {
		if _, err := git(ctx, cloneDir, "restore", "--source="+tip, "--worktree", "--", ":/"); err != nil {
			return rc, err
		}
	} else {
		if stash, err = git(ctx, top, "stash", "create"); err != nil {
			return rc, err
		}
		source := stash
		if source == "" {
			source = oid
		}
		if _, err := git(ctx, cloneDir, "restore", "--source="+source, "--worktree", "--", ":/"); err != nil {
			return rc, err
		}
		listed, err := gitRaw(ctx, top, nil, "ls-files", "-z", "--others", "--exclude-standard")
		if err != nil {
			return rc, err
		}
		for _, p := range strings.Split(string(listed), "\x00") {
			if p == "" {
				continue
			}
			if err := copyUntracked(top, cloneDir, p); err != nil {
				return rc, err
			}
		}
	}

	// Step 4a: the stat checks. The clone is checked out here, so its index
	// records this host's inode, device and ctime. Inside the box those differ
	// (under gVisor, or Kata's shared file system), so git would rehash every
	// file on the box's first status or add. With minimal checks git compares
	// only the whole-second mtime and size, which the bind mount keeps. The
	// refresh gives the index fresh stat data while the host's git can run.
	// Exit status 1 means some files differ, which is no failure.
	for _, kv := range [][2]string{{"core.checkStat", "minimal"}, {"core.trustctime", "false"}} {
		if _, err := git(ctx, cloneDir, "config", kv[0], kv[1]); err != nil {
			return rc, err
		}
	}
	if _, err := git(ctx, cloneDir, "update-index", "--refresh", "-q"); err != nil && !gitMissing(err) {
		return rc, err
	}

	// Step 5: the identity, hooks off, and the excludes the repository and
	// the user's global file name.
	for _, key := range []string{"user.name", "user.email"} {
		v, ok, err := configGet(ctx, top, key)
		if err != nil {
			return rc, err
		}
		if ok {
			if _, err := git(ctx, cloneDir, "config", key, v); err != nil {
				return rc, err
			}
		}
	}
	if _, err := git(ctx, cloneDir, "config", "core.hooksPath", "/dev/null"); err != nil {
		return rc, err
	}
	excludes := []string{filepath.Join(common, "info", "exclude")}
	global, ok, err := configGet(ctx, top, "core.excludesFile", "--type=path")
	if err != nil {
		return rc, err
	}
	if ok {
		excludes = append(excludes, global)
	}
	if err := appendExcludes(filepath.Join(cloneDir, ".git", "info", "exclude"), excludes...); err != nil {
		return rc, err
	}

	// Step 6: the start state, from the clone as it now is.
	rc = RepoClone{Path: top, Clone: cloneDir, Objects: dirs, Stash: stash}
	if rc.Head, rc.HeadOID, err = headOf(ctx, cloneDir); err != nil {
		return rc, err
	}
	if rc.StartTree, err = TreeOf(ctx, cloneDir); err != nil {
		return rc, err
	}
	refs, err := git(ctx, cloneDir, "for-each-ref", "--format=%(refname) %(objectname)")
	if err != nil {
		return rc, err
	}
	rc.StartRefs = map[string]string{}
	for _, line := range strings.Split(refs, "\n") {
		if name, target, ok := strings.Cut(line, " "); ok {
			rc.StartRefs[name] = target
		}
	}

	// Step 7: the pins in the repository, so no gc prunes what the clone
	// borrows. Worktrees of one repository share its refs, so each clone's
	// pins are under its own directory's name.
	for _, p := range pinRefs(box, cloneDir) {
		target := rc.HeadOID
		if strings.HasSuffix(p, "/stash") {
			if stash == "" {
				continue
			}
			target = stash
		}
		if _, err := git(ctx, top, "update-ref", p, target); err != nil {
			return rc, err
		}
	}

	// Step 8: the alternates at the box's paths. Host git does not run in
	// the clone after this.
	boxDirs := make([]string, len(dirs))
	for i, dir := range dirs {
		boxDirs[i] = ObjectsMount + "/" + strconv.Itoa(slots.Slot(dir))
	}
	if err := os.WriteFile(alt, []byte(strings.Join(boxDirs, "\n")+"\n"), 0o600); err != nil {
		return rc, err
	}
	return rc, nil
}

// repoTop is the top level of the working tree repo is in, which must be
// repo itself.
func repoTop(ctx context.Context, repo string) (string, error) {
	top, err := git(ctx, repo, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(repo)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	if resolved != top {
		return "", fmt.Errorf("not the top level of its working tree (that is %s): clone the top level", top)
	}
	return top, nil
}

// objectDirs is the object directories a repository with the common git
// directory common borrows: its own, then each directory its alternates
// name, followed the same way, each once, in order. An alternate that is
// missing is an error.
func objectDirs(common string) ([]string, error) {
	var dirs []string
	seen := map[string]bool{}
	var walk func(dir string) error
	walk = func(dir string) error {
		dir = filepath.Clean(dir)
		if seen[dir] {
			return nil
		}
		seen[dir] = true
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			return fmt.Errorf("it borrows objects from %s, which is not a directory", dir)
		}
		dirs = append(dirs, dir)
		alts, err := os.ReadFile(filepath.Join(dir, "info", "alternates"))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, line := range strings.Split(string(alts), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if !filepath.IsAbs(line) {
				line = filepath.Join(dir, line)
			}
			if err := walk(line); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(filepath.Join(common, "objects")); err != nil {
		return nil, err
	}
	return dirs, nil
}

// headOf is dir's HEAD: the branch it names, "" when detached, and the
// commit it names.
func headOf(ctx context.Context, dir string) (branch, oid string, err error) {
	ref, err := git(ctx, dir, "rev-parse", "--symbolic-full-name", "HEAD")
	if err != nil {
		return "", "", err
	}
	oid, err = git(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		return "", "", err
	}
	if strings.HasPrefix(ref, "refs/heads/") {
		branch = ref
	}
	return branch, oid, nil
}

// branchTip is the commit refs/heads/branch names in repo. It is "" when
// branch is "" or the repository has no such branch.
func branchTip(ctx context.Context, repo, branch string) (string, error) {
	if branch == "" {
		return "", nil
	}
	oid, err := git(ctx, repo, "rev-parse", "-q", "--verify", "refs/heads/"+branch)
	if gitMissing(err) {
		return "", nil
	}
	return oid, err
}

// configGet is dir's git config value of key, read with opts (such as
// --type=path); ok is false when the key is unset.
func configGet(ctx context.Context, dir, key string, opts ...string) (value string, ok bool, err error) {
	value, err = git(ctx, dir, append(append([]string{"config"}, opts...), "--get", key)...)
	if gitMissing(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return value, true, nil
}

// borrowedDirs is the object directories the repository at top borrows, in
// the order objectDirs lists them, as MakeClone records them.
func borrowedDirs(ctx context.Context, top string) ([]string, error) {
	common, err := git(ctx, top, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	return objectDirs(common)
}

// appendExcludes appends the patterns of each of srcs to the exclude file
// at to. A source that is absent or cannot be read is skipped.
func appendExcludes(to string, srcs ...string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(to, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	for _, src := range srcs {
		data, rerr := os.ReadFile(src)
		if rerr != nil {
			continue
		}
		if len(data) > 0 && data[len(data)-1] != '\n' {
			data = append(data, '\n')
		}
		if _, err = f.Write(data); err != nil {
			break
		}
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// copyUntracked copies the untracked file rel from the working tree at
// from to the clone at to. A regular file keeps its mode, and a symbolic
// link is made again as a link. A directory (a nested repository) and any
// other kind of file are not copied. A parent that is a symbolic link is
// an error: it is never followed.
func copyUntracked(from, to, rel string) error {
	if err := realDirs(from, filepath.Dir(rel), false); err != nil {
		return err
	}
	src := filepath.Join(from, rel)
	fi, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() && fi.Mode()&fs.ModeSymlink == 0 {
		return nil
	}
	if err := realDirs(to, filepath.Dir(rel), true); err != nil {
		return err
	}
	dst := filepath.Join(to, rel)
	if fi.Mode()&fs.ModeSymlink != 0 {
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(target, dst)
	}
	return copyFile(src, dst, fi.Mode().Perm())
}

// realDirs checks that each directory of rel under root is a real
// directory, not a symbolic link, creating the missing ones when create is
// set. It never follows a link.
func realDirs(root, rel string, create bool) error {
	cur := root
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) && create {
			if err := os.Mkdir(cur, 0o755); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			return fmt.Errorf("%s is not a real directory; it is not followed", cur)
		}
	}
	return nil
}

// copyFile copies the regular file src to dst, which must not exist, and
// gives it perm whatever the umask.
func copyFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Chmod(dst, perm)
}

// TreeOf writes the tree of dir's working tree as a commit would record
// it, through a temporary index (GIT_INDEX_FILE): add -A, write-tree. It
// leaves dir's own index untouched. The temporary index starts as a copy of
// dir's own, whose stat data lets add -A skip the files that did not change;
// one read from HEAD has none, and add -A would hash every file in the tree.
// Where the copy cannot serve (no index yet, or a split index whose shared
// part lives beside the original), it starts from HEAD.
func TreeOf(ctx context.Context, dir string) (string, error) {
	tmp, err := os.MkdirTemp("", "dax-index-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	index := filepath.Join(tmp, "index")
	env := []string{"GIT_INDEX_FILE=" + index}
	if own, err := git(ctx, dir, "rev-parse", "--path-format=absolute", "--git-path", "index"); err == nil {
		if copyFile(own, index, 0o600) == nil {
			if !flagged(ctx, dir, env) {
				if _, err := gitWith(ctx, dir, env, "add", "-A"); err == nil {
					return gitWith(ctx, dir, env, "write-tree")
				}
			}
			os.Remove(index)
		}
	}
	if _, err := gitWith(ctx, dir, env, "read-tree", "HEAD"); err != nil {
		return "", err
	}
	if _, err := gitWith(ctx, dir, env, "add", "-A"); err != nil {
		return "", err
	}
	return gitWith(ctx, dir, env, "write-tree")
}

// flagged reports whether the index env names marks an entry
// assume-unchanged or skip-worktree, which add -A would honour and so leave
// that file's changes out of the tree; an index it cannot list counts as
// flagged.
func flagged(ctx context.Context, dir string, env []string) bool {
	listed, err := gitWith(ctx, dir, env, "ls-files", "-v")
	if err != nil {
		return true
	}
	for _, line := range strings.Split(listed, "\n") {
		if line == "" {
			continue
		}
		if tag := line[0]; tag == 'S' || (tag >= 'a' && tag <= 'z') {
			return true
		}
	}
	return false
}

// pinRefs are the start and stash pins of the clone in cloneDir:
// refs/dax/<box>/<clone directory's name>/, unique within the box.
func pinRefs(box, cloneDir string) [2]string {
	prefix := "refs/dax/" + box + "/" + filepath.Base(cloneDir) + "/"
	return [2]string{prefix + "start", prefix + "stash"}
}

// Unpin deletes the refs/dax/<box>/ pins in repo, which keep what a box's
// clones borrow from being pruned. Worktrees of one repository share these
// refs, so it must not run for two of them at once.
func Unpin(ctx context.Context, repo, box string) error {
	refs, err := git(ctx, repo, "for-each-ref", "--format=%(refname)", "refs/dax/"+box+"/")
	if err != nil {
		return err
	}
	for _, ref := range strings.Fields(refs) {
		if _, err := git(ctx, repo, "update-ref", "-d", ref); err != nil {
			return err
		}
	}
	return nil
}
