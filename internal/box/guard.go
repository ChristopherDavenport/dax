package box

// This file is a workspace box's git guard (on by default, box.guard;
// docs/sandbox.md "The git guard"): the project's repository, its .git
// whole, and what git on this machine trusts in each checkout, mounted
// read-only over the read-write project. A confined call is judged by its
// line, not by the program it runs; a `make`, a test or an archive could
// otherwise write a hook, a config or a commondir that the user's git
// would trust outside the box, or remove the history. The guard's own git
// calls run with the repository's fsmonitor and untracked cache off, and
// read submodules from the index: git's submodule status may refresh a
// submodule and run what its config says.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
)

// The guard's states, as the workspace's envelope reports them.
const (
	// GuardOn is a guarded box: its repository's .git is read-only in
	// it, so nothing a program there runs can change what git on the
	// user's machine trusts (hooks, config, commondir) or its history.
	GuardOn = "on: .git read-only"
	// GuardNotRepo is a box asked for a guard over a project that is no
	// git repository: nothing to mount, and a `git init` in the box would
	// make a repository the user's git trusts, so nothing is claimed.
	GuardNotRepo = "none: not a git repository"
)

// GuardMounts are the paths of dir's repository a guarded box mounts
// read-only, sorted, with the guard's state. Read-only, git on the box
// host's machine trusts nothing the box wrote, whatever program a
// confined call runs:
//
//   - the project's .git: a directory, mounted whole, so its hooks,
//     config and commondir cannot change and it cannot be removed (it is
//     a mount point); or a .git file, mounted itself, with its git dir
//     when that is in the project (one outside the project the box
//     cannot reach);
//   - for the project and every checked-out submodule, nested ones too,
//     as the index lists them when the box is made: the effective
//     core.hooksPath when it is in the project, .husky, and each
//     include.path or includeIf.*.path whose file is in the project,
//     which git reads as its own config;
//   - each submodule directory the index lists that is there with no
//     .git in it, whole: a program in the box could make it a repository,
//     which a `git status` in the superproject would then read.
//
// A guard path is a mount point, which a parent cannot be renamed or
// removed around, so the directories strictly between the project and
// each guard path are mounted read-write over the project too, before
// the read-only mounts (guardArgs; guardDirs). Nothing is made or changed
// in the repository. A guard path that is a symbolic link, or resolves
// out of the project, refuses the guard, since the link itself would stay
// writable; so do a core.hooksPath, an include or a submodule directory
// in the project that is not there yet (a submodule the index lists with
// no directory at all names the `git submodule update --init` to run),
// and a core.hooksPath that is the checkout's own root.
func GuardMounts(ctx context.Context, dir string) ([]string, string, error) {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, "", fmt.Errorf("guard: %w", err)
	}
	g := guard{root: root, seen: map[string]bool{}, visited: map[string]bool{}}
	dotgit := filepath.Join(root, ".git")
	if _, err := os.Lstat(dotgit); errors.Is(err, fs.ErrNotExist) {
		return nil, GuardNotRepo, nil
	} else if err != nil {
		return nil, "", fmt.Errorf("guard: %w", err)
	}
	if err := g.dotGit(dotgit); err != nil {
		return nil, "", err
	}
	if err := g.repo(ctx, root); err != nil {
		return nil, "", err
	}
	return g.result(), GuardOn, nil
}

// guardArgs are a guarded spec's mounts, the same for the box and for a
// read-write unit of it: the directories strictly between the project and
// each guard path, read-write, so no parent of a guard path can be moved
// aside (a mount point cannot be renamed or removed), then each guard path
// read-only over the project, after it. Nothing when the spec is not
// guarded.
func guardArgs(spec Spec) []string {
	if !spec.Guard {
		return nil
	}
	// Folded first, so a path under another is one mount, and no directory
	// between the project and a guard path is also a guard path (docker
	// refuses two mounts at one destination).
	mounts := foldMounts(spec.GuardMounts)
	var args []string
	for _, d := range guardDirs(spec.Dir, mounts) {
		args = append(args, "-v", d+":"+d)
	}
	for _, m := range mounts {
		args = append(args, "-v", m+":"+m+":ro")
	}
	return args
}

// guardedEnvArgs are the docker arguments a guarded spec's container
// gets beyond its mounts: GIT_DISCOVERY_ACROSS_FILESYSTEM, since the
// parent directories are mounts of their own, and git stops at a file
// system boundary ("Stopping at filesystem boundary") under runsc and
// Kata otherwise. Nothing when the spec is not guarded.
func guardedEnvArgs(spec Spec) []string {
	if !spec.Guard {
		return nil
	}
	return []string{"-e", "GIT_DISCOVERY_ACROSS_FILESYSTEM=1"}
}

// guardDirs are the directories strictly between root and each of mounts,
// without repeats, sorted by depth and then by path, so parents come
// before children.
func guardDirs(root string, mounts []string) []string {
	seen := map[string]bool{}
	var dirs []string
	for _, m := range mounts {
		rel, err := filepath.Rel(root, m)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		parts := strings.Split(rel, string(filepath.Separator))
		for i := 1; i < len(parts); i++ {
			d := filepath.Join(append([]string{root}, parts[:i]...)...)
			if !seen[d] {
				seen[d] = true
				dirs = append(dirs, d)
			}
		}
	}
	sort.Slice(dirs, func(i, j int) bool {
		di, dj := strings.Count(dirs[i], string(filepath.Separator)), strings.Count(dirs[j], string(filepath.Separator))
		if di != dj {
			return di < dj
		}
		return dirs[i] < dirs[j]
	})
	return dirs
}

type guard struct {
	root    string
	mounts  []string
	seen    map[string]bool
	visited map[string]bool // the checkouts repo has guarded
}

// guardGit runs git in root for the guard, with the repository's fsmonitor
// hook and untracked cache off (either may run what the repository names),
// no prompts, no optional index or ref locks, and none of the environment
// that points git at another repository or config (guardEnv). A failure
// carries git's exit status (errors.As finds it) and its stderr.
func guardGit(ctx context.Context, root string, args ...string) ([]byte, error) {
	full := append([]string{"-C", root, "-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = guardEnv(os.Environ())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("guard: git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// guardEnv is environ for the guard's git calls: without the variables
// that name another repository, index, object store or config for git to
// read (GIT_DIR, GIT_CONFIG_*, ...), which would have it read what the
// guard does not look at, and with the prompts off.
func guardEnv(environ []string) []string {
	out := make([]string, 0, len(environ)+4)
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if guardEnvDropped(name) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=", "GIT_OPTIONAL_LOCKS=0")
}

// guardEnvDropped reports whether git reads name to find a repository's
// parts or its config somewhere else.
func guardEnvDropped(name string) bool {
	switch name {
	case "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
		"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT":
		return true
	}
	return strings.HasPrefix(name, "GIT_CONFIG_KEY_") || strings.HasPrefix(name, "GIT_CONFIG_VALUE_")
}

// dotGit guards one .git: a directory whole; a file itself, and its
// git dir when that is in the project.
func (g *guard) dotGit(dotgit string) error {
	fi, err := os.Lstat(dotgit)
	if err != nil {
		return fmt.Errorf("guard: %w", err)
	}
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		return fmt.Errorf("guard: %s is a symbolic link, which would stay writable in the box; it cannot be held read-only", dotgit)
	case fi.IsDir():
		return g.add(dotgit)
	case !fi.Mode().IsRegular():
		return fmt.Errorf("guard: %s is neither a directory nor a gitdir file", dotgit)
	}
	// A worktree's or a submodule's checkout: "gitdir: <path>".
	if err := g.add(dotgit); err != nil {
		return err
	}
	b, err := os.ReadFile(dotgit)
	if err != nil {
		return fmt.Errorf("guard: %w", err)
	}
	line, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
	if !ok {
		return fmt.Errorf("guard: %s: not a gitdir file", dotgit)
	}
	target := strings.TrimSpace(line)
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(dotgit), target)
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		return fmt.Errorf("guard: the git dir %s: %w", target, err)
	}
	if !g.inside(resolved) {
		// The box mounts the project alone, so it cannot reach it.
		return nil
	}
	return g.add(resolved)
}

// repo guards one checkout of the repository, dir: the project's own, or
// a submodule's (nested ones too). What git on this machine reads there
// and runs is held read-only: the effective core.hooksPath and .husky,
// the files its config includes that are in the project, then each
// checked-out submodule, as the index lists them when the box is made.
// The index is read, not `git submodule status`, which may refresh a
// submodule and run what its config names.
func (g *guard) repo(ctx context.Context, dir string) error {
	if g.visited[dir] {
		return nil
	}
	g.visited[dir] = true
	hooksPath, err := g.hooksPath(ctx, dir)
	if err != nil {
		return err
	}
	if hooksPath != "" {
		if _, err := os.Lstat(hooksPath); errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("guard: core.hooksPath %s is in the project but not there yet, and a program in the box could make it; create it (or unset core.hooksPath) before boxing", hooksPath)
		}
		if err := g.add(hooksPath); err != nil {
			return err
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, ".husky")); err == nil {
		if err := g.add(filepath.Join(dir, ".husky")); err != nil {
			return err
		}
	}
	if err := g.includes(ctx, dir); err != nil {
		return err
	}
	return g.submodules(ctx, dir)
}

// includes guards each include.path and includeIf.*.path that the config
// of the checkout at dir names, whichever file names it: git reads the
// file it names as its own config, so one in the project is held
// read-only (include). A relative path is relative to the file that
// names it, and a file git names outside the project is left out: the
// box cannot reach it.
func (g *guard) includes(ctx context.Context, dir string) error {
	out, err := guardGit(ctx, dir, "config", "-z", "--includes", "--show-origin", "--get-regexp", `^include(if)?\.`)
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 {
			return nil // none
		}
		return err
	}
	// The records are "origin NUL key LF value NUL": the origin is
	// "file:<path>" for a file, and a key can hold a space (includeIf's
	// "gitdir:/no such dir/"), so the key is not split at one. A command
	// line or standard input names no file.
	fields := strings.Split(string(out), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		file, isFile := strings.CutPrefix(fields[i], "file:")
		if !isFile {
			continue
		}
		_, value, ok := strings.Cut(fields[i+1], "\n")
		if !ok {
			continue // no value
		}
		if !filepath.IsAbs(file) {
			file = filepath.Join(dir, file) // git names it from the checkout
		}
		if err := g.include(filepath.Dir(file), value); err != nil {
			return err
		}
	}
	return nil
}

// include guards one include path, value, named by a config file in from:
// read-only when it is in the project; refused when it is in the project
// but not there yet, or when a link outside the project leads into it;
// left out when it lies outside the project.
func (g *guard) include(from, value string) error {
	p := value
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return fmt.Errorf("guard: %w", err)
		}
		p = filepath.Join(home, p[1:])
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(from, p)
	}
	p = filepath.Clean(p)
	if g.inside(p) {
		if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
			return g.notThere(p)
		}
		return g.add(p)
	}
	if g.insideLexical(p) {
		if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
			return g.notThere(p)
		}
		return fmt.Errorf("guard: %s is included by your git config, and a link on the way leads into the project; it cannot be held read-only in the box", p)
	}
	return nil
}

// notThere refuses an include that names a file in the project which is
// not there: a program in the box could make it.
func (g *guard) notThere(p string) error {
	return fmt.Errorf("guard: %s is included by your git config and is in the project, but not there yet, and a program in the box could make it; create it (or remove the include) before boxing", p)
}

// submodules guards, in the checkout at dir, each submodule the index
// lists: a checked-out one's .git and its checkout (repo); one with a
// directory but no .git is held whole, read-only, so nothing in the box
// makes it a repository. A submodule with no directory at all refuses the
// guard, since a program could make it one.
func (g *guard) submodules(ctx context.Context, dir string) error {
	out, err := guardGit(ctx, dir, "ls-files", "-z", "--stage")
	if err != nil {
		return err
	}
	for _, entry := range strings.Split(string(out), "\x00") {
		// "<mode> <object> <stage>\t<path>", NUL-terminated; a submodule's
		// entry is a gitlink, mode 160000.
		meta, path, ok := strings.Cut(entry, "\t")
		if !ok || !strings.HasPrefix(meta, "160000 ") {
			continue
		}
		sub := filepath.Join(dir, filepath.FromSlash(path))
		if !g.insideLexical(sub) {
			return fmt.Errorf("guard: the submodule %s leads out of the project", path)
		}
		if _, err := os.Lstat(sub); errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("guard: the submodule %s is in the index but its directory is missing, and a program in the box could make it a repository; run git submodule update --init %s (or restore the directory) before boxing", path, path)
		} else if err != nil {
			return fmt.Errorf("guard: %w", err)
		}
		dotgit := filepath.Join(sub, ".git")
		if _, err := os.Lstat(dotgit); errors.Is(err, fs.ErrNotExist) {
			if err := g.add(sub); err != nil {
				return err
			}
			continue
		} else if err != nil {
			return fmt.Errorf("guard: %w", err)
		}
		if err := g.dotGit(dotgit); err != nil {
			return err
		}
		if err := g.repo(ctx, sub); err != nil {
			return err
		}
	}
	return nil
}

// hooksPath is the effective core.hooksPath of the checkout at dir, the
// box host's own global config included, when it is in the project; ""
// when it is unset or outside it.
func (g *guard) hooksPath(ctx context.Context, dir string) (string, error) {
	out, err := guardGit(ctx, dir, "config", "--type=path", "--get", "core.hooksPath")
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 {
			return "", nil // unset
		}
		return "", err
	}
	p := strings.TrimSpace(string(out))
	if p == "" {
		return "", nil
	}
	if !filepath.IsAbs(p) {
		// Relative to the checkout's root, where hooks run.
		p = filepath.Join(dir, p)
	}
	p = filepath.Clean(p)
	if p == dir {
		where := "the project's root"
		if dir != g.root {
			where = "a submodule's root"
		}
		return "", fmt.Errorf("guard: core.hooksPath is %s (%s); its hooks cannot be held read-only apart from the checkout", where, p)
	}
	if !g.insideLexical(p) {
		return "", nil
	}
	return p, nil
}

// add guards p, which must be no link and resolve to itself inside the
// project: a link would stay writable in the box, and could be pointed
// elsewhere.
func (g *guard) add(p string) error {
	fi, err := os.Lstat(p)
	if err != nil {
		return fmt.Errorf("guard: %w", err)
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("guard: %s is a symbolic link, which would stay writable in the box; it cannot be held read-only", p)
	}
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		return fmt.Errorf("guard: %w", err)
	}
	if !g.inside(resolved) {
		return fmt.Errorf("guard: %s leads out of the project, to %s; it cannot be held read-only in the box", p, resolved)
	}
	if resolved != filepath.Clean(p) {
		return fmt.Errorf("guard: %s is reached through a symbolic link (it is %s), which would stay writable in the box", p, resolved)
	}
	if strings.Contains(resolved, ":") {
		return fmt.Errorf("guard: %s: a path with a colon cannot be mounted", resolved)
	}
	if !g.seen[resolved] {
		g.seen[resolved] = true
		g.mounts = append(g.mounts, resolved)
	}
	return nil
}

// result is the mounts sorted, less any under another: a git dir in
// the project's .git is read-only with it.
func (g *guard) result() []string {
	return foldMounts(g.mounts)
}

// foldMounts is paths sorted, each once, less any under another in the
// list. A parent's name sorts before its children's, but a sibling such as
// "tools-x" sorts between "tools" and "tools/y", so each path is checked
// against every one kept, not only the last.
func foldMounts(paths []string) []string {
	sorted := append([]string(nil), paths...)
	sort.Strings(sorted)
	var out []string
	for _, m := range sorted {
		covered := slices.ContainsFunc(out, func(o string) bool {
			return m == o || strings.HasPrefix(m, o+string(filepath.Separator))
		})
		if !covered {
			out = append(out, m)
		}
	}
	return out
}

// checkKataFiles refuses a guarded spec under a Kata runtime when one of
// its guard paths is a regular file: Kata empties a file bind-mounted
// alone, so the file on this machine is left at 0 bytes (verified). A
// directory mount is not affected.
// fileMountsSafe reports whether runtime is one a single-file bind mount
// is known to leave alone on this machine: runc (docker's default, "")
// and gVisor's runsc in its variants. Kata, under any name it is
// registered with, empties such a file.
func fileMountsSafe(runtime string) bool {
	return runtime == "" || runtime == "runc" || strings.HasPrefix(runtime, "runsc")
}

func checkKataFiles(spec Spec) error {
	if !spec.Guard || fileMountsSafe(spec.Runtime) {
		return nil
	}
	name := spec.Name
	if spec.Of != "" {
		name = spec.Of // a unit's refusal names its box
	}
	for _, m := range spec.GuardMounts {
		if fi, err := os.Lstat(m); err == nil && fi.Mode().IsRegular() {
			return fmt.Errorf("box %s: under Kata a single file cannot be mounted safely (it is emptied on this machine), and the guard would mount %s; use the runsc runtime for this project, or set box.guard false in your config", name, m)
		}
	}
	return nil
}

// guardFiles identifies what the guard's paths are on this machine: the
// device and inode of each guard path and of each directory between the
// project and it, hashed. A path replaced on this machine (an editor's
// save by rename, a git pull) changes it, and the box that mounted the old
// one is made again. "" when the spec is not guarded.
func guardFiles(spec Spec) (string, error) {
	if !spec.Guard {
		return "", nil
	}
	var lines []string
	paths := append(guardDirs(spec.Dir, spec.GuardMounts), spec.GuardMounts...)
	for _, p := range paths {
		fi, err := os.Lstat(p)
		if err != nil {
			return "", fmt.Errorf("box: the guard's %s: %w", p, err)
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			return "", fmt.Errorf("box: the guard's %s: no device or inode on this machine", p)
		}
		line := fmt.Sprintf("%s %d %d", p, st.Dev, st.Ino)
		if fi.Mode().IsRegular() {
			// A file rewritten in place, or replaced by one that took the
			// freed inode, keeps its device and inode; its time and size
			// tell. A directory's time moves with every entry (.git's on
			// each commit), so a directory is known by its inode alone.
			line += fmt.Sprintf(" %d %d", fi.ModTime().UnixNano(), fi.Size())
		}
		lines = append(lines, line)
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:8]), nil
}

func (g *guard) inside(p string) bool {
	rel, err := filepath.Rel(g.root, p)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// insideLexical is inside for a path that may not exist yet: its
// nearest existing parent resolved, then the rest.
func (g *guard) insideLexical(p string) bool {
	parent, rest := p, ""
	for {
		if _, err := os.Lstat(parent); err == nil {
			break
		}
		next := filepath.Dir(parent)
		if next == parent {
			return false
		}
		rest = filepath.Join(filepath.Base(parent), rest)
		parent = next
	}
	resolved, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return false
	}
	return g.inside(filepath.Join(resolved, rest))
}

// guardLabel is what a box's guard was made with, for its spec label:
// "" for none, else the state and the mounts.
func guardLabel(s Spec) string {
	if !s.Guard {
		return ""
	}
	return s.GuardState + "\x00" + strings.Join(s.GuardMounts, "\x00")
}

// guardTag is a box's labelGuard value: "none" without a guard, else a
// short hash of guardLabel.
func guardTag(s Spec) string {
	g := guardLabel(s)
	if g == "" {
		return "none"
	}
	sum := sha256.Sum256([]byte(g))
	return hex.EncodeToString(sum[:8])
}
