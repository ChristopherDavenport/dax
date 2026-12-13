package box

// This file finishes a clone box. The worktrees the box holds in its own
// memory are committed in the live box; the box is removed; branch-back runs
// in a throwaway container with no network, the box's image, runtime and
// mounts; and each bundle it made is fetched into its repository on the
// host. What the box wrote outside every repository is listed, as discarded.
// Only when every fetch worked are the overlays, the pins, the clones and the
// manifest removed. Any other failure keeps all of it, so a later sweep runs
// the same path again: that is the recovery.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// maxGitdir is the most a gitdir file is read for: a worktree's gitdir holds
// one path and a newline.
const maxGitdir = 4 << 10

// MaxDiscarded is the most discarded paths a finish lists. A finish that
// discards more says how many in DiscardedTotal.
const MaxDiscarded = 200

// memoryPrefixes are the paths a box keeps in its memory: its /tmp and its
// home. A worktree there ends with the box unless it is committed first.
var memoryPrefixes = []string{"/tmp/", Home + "/"}

// backTimeout bounds the throwaway container that runs branch-back.
const backTimeout = 10 * time.Minute

// afterRemoveError is a failure after the box itself was removed: the box
// is gone, and what is left of its work is kept for a retry. Its Unwrap is
// the failure.
type afterRemoveError struct{ err error }

func (e afterRemoveError) Error() string { return e.err.Error() }
func (e afterRemoveError) Unwrap() error { return e.err }

// afterRemove marks err as a failure after the box was removed; nil stays nil.
func afterRemove(err error) error {
	if err == nil {
		return nil
	}
	return afterRemoveError{err}
}

// Finished is what FinishClones did for a clone box. Brought holds each
// branch each fetched bundle gave, and Branches holds those and the lines
// that go with them, each as "<repo> → <line>": a brought branch, a "lost: "
// entry for a worktree that was in the box's memory and is lost, and a
// "discarded: could not list: " entry when the outside paths could not be
// listed. Discarded is the paths the box wrote outside every repository,
// which the finish discarded, the first MaxDiscarded of them, and
// DiscardedTotal counts all of them.
type Finished struct {
	Brought        []Brought
	Branches       []string
	Discarded      []string
	DiscardedTotal int
}

// FinishClones finishes the clone box name, whose state directory is stateDir,
// as the package comment describes. With no manifest there it is no clone box,
// and this is Remove. live says the box is running, so its memory worktrees
// are committed; when it is not, they are lost, and Branches says so with a
// "lost: " entry. The box's removal failing is returned as it is; a failure
// after the removal is an afterRemoveError, so the caller knows the box is
// gone. A listing of the discarded paths that fails is not a failure: it is a
// line in Branches.
func (c *Client) FinishClones(ctx context.Context, name, stateDir string, live bool) (fin Finished, err error) {
	m, err := ReadManifest(stateDir)
	if errors.Is(err, fs.ErrNotExist) {
		return Finished{}, c.Remove(ctx, name, false)
	}
	if err != nil {
		return Finished{}, err
	}
	id := name[strings.LastIndex(name, "-")+1:]
	if !processID.MatchString(id) {
		return Finished{}, fmt.Errorf("box %s: its id is not eight hex digits", name)
	}
	if m.Runtime == "" || m.Binary == "" || m.Image == "" {
		return Finished{}, fmt.Errorf("box %s: its manifest does not say how the box ran", name)
	}

	// The worktrees in the box's memory, committed while it runs.
	start := time.Now()
	var branches []string
	for _, rc := range m.Repos {
		wts, err := memoryWorktrees(rc.Clone)
		if err != nil {
			return Finished{}, fmt.Errorf("box %s: %w", name, err)
		}
		for _, wt := range wts {
			if !inMemory(wt) {
				continue
			}
			if !live {
				branches = append(branches, "lost: worktree "+wt+" was in the box's memory and is lost")
				continue
			}
			if err := c.commitMemory(ctx, name, m.UID, m.GID, wt); err != nil {
				return Finished{}, err
			}
		}
	}
	c.phase("commit-memory", start)

	start = time.Now()
	if err := c.Remove(ctx, name, false); err != nil && !errors.Is(err, ErrNoBox) {
		return Finished{Branches: branches}, err
	}
	c.phase("remove", start)

	// Branch-back in a throwaway container, with the manifest it reads copied
	// beside the bundles it writes.
	start = time.Now()
	out := filepath.Join(stateDir, "back")
	if err := os.RemoveAll(out); err != nil {
		return Finished{Branches: branches}, afterRemove(err)
	}
	if err := os.MkdirAll(out, 0o700); err != nil {
		return Finished{Branches: branches}, afterRemove(err)
	}
	if err := copyFile(filepath.Join(stateDir, "manifest.json"), filepath.Join(out, "manifest.json"), 0o600); err != nil {
		return Finished{Branches: branches}, afterRemove(err)
	}
	runCtx, cancel := context.WithTimeout(ctx, backTimeout)
	err = c.backContainer(runCtx, backArgv(name, m, out))
	cancel()
	if err != nil {
		return Finished{Branches: branches}, afterRemove(fmt.Errorf("box %s: branch-back: %w", name, err))
	}
	results, err := readBackResults(out)
	if err != nil {
		return Finished{Branches: branches}, afterRemove(fmt.Errorf("box %s: branch-back: %w", name, err))
	}
	if len(results) != len(m.Repos) {
		return Finished{Branches: branches}, afterRemove(fmt.Errorf("box %s: branch-back gave %d results for %d repositories", name, len(results), len(m.Repos)))
	}
	c.phase("branch-back", start)

	// Each bundle is fetched into its repository, the repositories in parallel,
	// and every fetch is tried. A failure keeps everything, and the fetches
	// that worked are branches already. The branches and the errors are
	// gathered in the order of the repositories.
	start = time.Now()
	fetched := make([][]Brought, len(results))
	failures := forEach(len(results), poolSize(), false, func(i int) error {
		res := results[i]
		if res.Bundle == "" {
			return nil
		}
		repo := m.Repos[i].Path
		if res.Path != repo || res.Bundle != filepath.Base(res.Bundle) {
			return fmt.Errorf("box %s: branch-back's result for %s names %q", name, repo, res.Bundle)
		}
		got, err := FetchBack(ctx, repo, id, filepath.Join(out, res.Bundle), res.Refs)
		if err != nil {
			return fmt.Errorf("box %s: %s: %w", name, repo, err)
		}
		fetched[i] = got
		return nil
	})
	var (
		brought []Brought
		errs    []error
	)
	for i, got := range fetched {
		for _, b := range got {
			brought = append(brought, b)
			branches = append(branches, m.Repos[i].Path+" → "+b.line())
		}
	}
	for _, err := range failures {
		if err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return Finished{Brought: brought, Branches: branches}, afterRemove(errors.Join(errs...))
	}
	c.phase("fetch-back", start)
	fin = Finished{Brought: brought, Branches: branches}

	// What the box wrote outside every repository is in the outside overlay's
	// upper directory, and goes with the overlay: it is listed before that
	// goes. A listing that fails is said in the branches, and not listed.
	if m.OutsideUpper != "" {
		paths, total, err := Discarded(m.OutsideUpper, m.Project, MaxDiscarded)
		if err != nil {
			fin.Branches = append(fin.Branches, "discarded: could not list: "+err.Error())
		} else {
			fin.Discarded, fin.DiscardedTotal = paths, total
		}
	}

	// Everything fetched: the overlays and pins go first, then the manifest,
	// so a failure before it leaves the sweep its retry, and the clones after.
	start = time.Now()
	if err := c.RemoveOverlays(ctx, name, m.Image, filepath.Join(stateDir, "overlays")); err != nil {
		return fin, afterRemove(err)
	}
	c.phase("remove-overlays", start)

	// The pins are dropped one repository at a time: worktrees of one
	// repository share its refs, and two deletions of the same ref at once
	// collide on its lock. It takes milliseconds.
	start = time.Now()
	for _, rc := range m.Repos {
		if err := Unpin(ctx, rc.Path, name); err != nil {
			return fin, afterRemove(err)
		}
	}
	c.phase("unpin", start)

	start = time.Now()
	if err := os.Remove(filepath.Join(stateDir, "manifest.json")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fin, afterRemove(err)
	}
	var left []error
	if err := os.RemoveAll(out); err != nil {
		left = append(left, err)
	}
	for _, rc := range m.Repos {
		if err := os.RemoveAll(rc.Clone); err != nil {
			left = append(left, err)
		}
	}
	if err := os.RemoveAll(filepath.Join(stateDir, "clones")); err != nil {
		left = append(left, err)
	}
	if err := DropFetches(stateDir); err != nil {
		left = append(left, err)
	}
	if len(left) == 0 {
		c.phase("remove-clones", start)
	}
	return fin, afterRemove(errors.Join(left...))
}

// phase tells c.Timing, when it is set, that the phase named name took the
// time since start. FinishClones calls it after each phase that finished
// without an error.
func (c *Client) phase(name string, start time.Time) {
	if c.Timing != nil {
		c.Timing(name, time.Since(start))
	}
}

// backContainer runs argv as the throwaway container: through the test's
// runBack when it is set, else through docker.
func (c *Client) backContainer(ctx context.Context, argv []string) error {
	if c.runBack != nil {
		return c.runBack(ctx, argv)
	}
	_, err := c.Runner.Docker(ctx, argv...)
	return err
}

// backArgv is docker's arguments for the throwaway container that runs
// branch-back of box name's manifest m: no network, no capabilities, a
// read-only root with memory for /tmp and the home, the mounts the box had,
// out at /dax/out and dax read-only at Binary.
func backArgv(name string, m Manifest, out string) []string {
	argv := []string{
		"run", "--rm", "--network", "none", "--runtime", m.Runtime,
		"--user", strconv.Itoa(m.UID) + ":" + strconv.Itoa(m.GID),
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--read-only",
		"--tmpfs", "/tmp:exec", "--tmpfs", Home + ":exec,mode=1777",
		"-e", "HOME=" + Home,
		"--label", labelOwner + "=" + name,
	}
	if isKata(m.Runtime) {
		// Under Kata the throwaway gets every CPU, as the box does. Under any
		// other runtime its args stay as they were: no --cpus is passed.
		argv = append(argv, cpuArgs(m.Runtime, 0)...)
	}
	argv = append(argv, mountArgs(m.Mounts)...)
	return append(argv,
		"-v", out+":/dax/out",
		"-v", m.Binary+":"+Binary+":ro",
		m.Image,
		"dax", "box", "branch-back", "--manifest", "/dax/out/manifest.json", "--out", "/dax/out", "--box", name,
	)
}

// readBackResults reads the result.json branch-back wrote into out.
func readBackResults(out string) ([]BackResult, error) {
	data, err := os.ReadFile(filepath.Join(out, "result.json"))
	if err != nil {
		return nil, err
	}
	var results []BackResult
	if err := json.Unmarshal(data, &results); err != nil {
		return nil, fmt.Errorf("its result: %w", err)
	}
	return results, nil
}

// commitMemory commits the work left uncommitted in worktree wt of the live
// box name, as uid:gid: git add -A, then a commit. A commit that fails
// because nothing is staged is no error.
func (c *Client) commitMemory(ctx context.Context, name string, uid, gid int, wt string) error {
	user := strconv.Itoa(uid) + ":" + strconv.Itoa(gid)
	if _, err := c.Runner.Docker(ctx, "exec", "-u", user, name, "git", "-C", wt, "add", "-A"); err != nil {
		return fmt.Errorf("box %s: worktree %s: add: %w", name, wt, err)
	}
	_, _ = c.Runner.Docker(ctx, "exec", "-u", user, name, "git", "-C", wt,
		"-c", "user.name=dax", "-c", "user.email=noreply@dax.invalid",
		"commit", "--no-verify", "-q", "-m", "dax: work left uncommitted in box "+name)
	return nil
}

// inMemory reports whether the path wt is in one of the box's memory prefixes.
func inMemory(wt string) bool {
	for _, p := range memoryPrefixes {
		if strings.HasPrefix(wt, p) {
			return true
		}
	}
	return false
}

// memoryWorktrees is the path of each linked worktree of the clone at clone,
// as its .git/worktrees/*/gitdir names it, minus the trailing "/.git". Git
// is not run in the clone: the box can write there, so each directory on the
// way is checked to be a real one and each gitdir file is opened without
// following a link.
func memoryWorktrees(clone string) ([]string, error) {
	const rel = ".git/worktrees"
	if err := realDirs(clone, rel, false); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(clone, rel))
	if err != nil {
		return nil, err
	}
	var wts []string
	for _, e := range entries {
		sub := filepath.Join(rel, e.Name())
		if err := realDirs(clone, sub, false); err != nil {
			return nil, err
		}
		wt, ok, err := readGitdir(filepath.Join(clone, sub, "gitdir"))
		if err != nil {
			return nil, err
		}
		if ok {
			wts = append(wts, wt)
		}
	}
	return wts, nil
}

// readGitdir reads the worktree's gitdir file at path, and says the worktree
// it names. The file is opened without following a link, and read only when
// it is a regular file of at most maxGitdir bytes. A file that is missing, a
// link, or not a gitdir is no worktree here (ok is false).
func readGitdir(path string) (wt string, ok bool, err error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ELOOP) {
			return "", false, nil
		}
		return "", false, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", false, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > maxGitdir {
		return "", false, nil
	}
	data, err := io.ReadAll(io.LimitReader(f, maxGitdir))
	if err != nil {
		return "", false, err
	}
	p, found := strings.CutSuffix(strings.TrimSpace(string(data)), "/.git")
	if !found {
		return "", false, nil
	}
	return filepath.Clean(p), true, nil
}
