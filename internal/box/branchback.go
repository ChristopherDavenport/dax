package box

// This file is branch-back and the host's fetch of what it brings back.
// Branch-back runs in a box's throwaway container, where each clone is at
// its repository's path: it commits the work the agent left uncommitted in
// the clone's worktrees and bundles each local branch that is new or moved.
// The host then fetches each bundle into the repository as dax/<box>/<name>
// branches, with git run on the host in the repository, never in the box.
// Fetching runs no code of the box's.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// BackRef is a ref branch-back brings back: a local branch that is new or
// moved, or HEAD when detached and moved.
type BackRef struct {
	Name    string `json:"name"`    // the branch's name, or "detached"
	Ref     string `json:"ref"`     // refs/heads/<name>, or HEAD
	OID     string `json:"oid"`     // the commit the ref names
	Commits int    `json:"commits"` // commits beyond every start ref
}

// BackResult is one repository's branch-back.
type BackResult struct {
	Path      string    `json:"path"`
	Committed []string  `json:"committed,omitempty"` // worktrees whose leftover work was committed
	Bundle    string    `json:"bundle,omitempty"`    // file name in the out directory
	Refs      []BackRef `json:"refs"`
}

// MaxBackBundle is the largest bundle branch-back writes, and the largest
// FetchBack takes in practice.
const MaxBackBundle = 256 << 20

// backArgsMax is the most start targets a git command takes in its
// arguments; past it the revisions are given on standard input.
const backArgsMax = 1000

// backID is a box's id, the part of its branch names that is dax/<id>/.
var backID = regexp.MustCompile(`^[0-9a-f]{8}$`)

// backOID is a commit's name as git writes it, with SHA-1 or SHA-256.
var backOID = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// BranchBack commits the work left uncommitted in each worktree of each
// clone in m, and writes into out a bundle of the branches that moved, as
// <i>.bundle for repository i, and result.json beside them. box names the
// box in the commit messages. It runs in the box's container, where each
// clone is at its repository's path. The repositories are worked on in
// parallel, on a pool of poolSize workers, and the results keep the order of
// m.Repos. A failure stops the start of any repository after it: the error
// returned is the lowest-indexed one, as a sequential run would give, and no
// result.json is written.
func BranchBack(ctx context.Context, box string, m Manifest, out string) ([]BackResult, error) {
	out, err := filepath.Abs(out)
	if err != nil {
		return nil, err
	}
	results := make([]BackResult, len(m.Repos))
	errs := forEach(len(m.Repos), poolSize(), true, func(i int) error {
		res, err := backRepo(ctx, box, m.Repos[i], i, out)
		results[i] = res
		return err
	})
	for i, err := range errs {
		if err != nil {
			return nil, fmt.Errorf("branch-back of %s: %w", m.Repos[i].Path, err)
		}
	}
	data, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := writeFileAtomic(filepath.Join(out, "result.json"), append(data, '\n')); err != nil {
		return nil, err
	}
	return results, nil
}

// backRepo is branch-back of one repository's clone: its leftover work
// committed, then its moved refs bundled as <i>.bundle in out.
func backRepo(ctx context.Context, box string, rc RepoClone, i int, out string) (BackResult, error) {
	res := BackResult{Path: rc.Path, Refs: []BackRef{}}
	committed, err := commitLeftovers(ctx, box, rc)
	if err != nil {
		return res, err
	}
	res.Committed = committed
	refs, err := movedRefs(ctx, rc)
	if err != nil {
		return res, err
	}
	if len(refs) == 0 {
		return res, nil
	}
	file := strconv.Itoa(i) + ".bundle"
	if err := writeBundle(ctx, rc, refs, filepath.Join(out, file)); err != nil {
		return res, err
	}
	res.Bundle = file
	res.Refs = refs
	return res, nil
}

// commitLeftovers commits, in each worktree of rc's clone that differs
// from its start, the work left uncommitted, and gives the paths it
// committed in. The main worktree is compared with the start tree; an
// added one with its own HEAD.
func commitLeftovers(ctx context.Context, box string, rc RepoClone) ([]string, error) {
	paths, err := worktreesOf(ctx, rc.Path)
	if err != nil {
		return nil, err
	}
	var committed []string
	for i, wt := range paths {
		var start string
		if i == 0 {
			wt, start = rc.Path, rc.StartTree
		} else if start, err = git(ctx, wt, "rev-parse", "HEAD^{tree}"); err != nil {
			return committed, err
		}
		// A worktree that git status finds clean has HEAD's tree and nothing
		// untracked, so nothing is left to commit: the tree below, with its own
		// add -A, is not needed for it.
		changed, err := hasChanges(ctx, wt)
		if err != nil {
			return committed, err
		}
		if !changed {
			continue
		}
		tree, err := TreeOf(ctx, wt)
		if err != nil {
			return committed, err
		}
		if tree == start {
			continue
		}
		done, err := commitAll(ctx, box, wt)
		if err != nil {
			return committed, err
		}
		if done {
			committed = append(committed, wt)
		}
	}
	return committed, nil
}

// worktreesOf is the paths of dir's worktrees, the main one first. A linked
// worktree whose directory is missing or marked prunable is left out.
func worktreesOf(ctx context.Context, dir string) ([]string, error) {
	listed, err := git(ctx, dir, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, block := range strings.Split(listed, "\n\n") {
		var path string
		prunable := false
		for _, line := range strings.Split(block, "\n") {
			switch {
			case strings.HasPrefix(line, "worktree "):
				path = strings.TrimPrefix(line, "worktree ")
			case strings.HasPrefix(line, "prunable"):
				prunable = true
			}
		}
		if path == "" {
			continue
		}
		if len(paths) == 0 {
			paths = append(paths, path)
			continue
		}
		if prunable {
			continue
		}
		if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	return paths, nil
}

// hasChanges says whether git status in dir prints anything: a change to a
// tracked path, staged or not, or an untracked file. It runs git with the
// same environment as every other command here.
func hasChanges(ctx context.Context, dir string) (bool, error) {
	out, err := gitRaw(ctx, dir, nil, "status", "--porcelain", "--untracked-files=all", "-z")
	if err != nil {
		return false, err
	}
	return len(out) > 0, nil
}

// commitAll stages everything in dir and commits it, unless nothing is
// then staged against HEAD (a carried change the agent undid). It says
// whether it committed. The identity falls back to dax's when the clone
// has none configured.
func commitAll(ctx context.Context, box, dir string) (bool, error) {
	if _, err := git(ctx, dir, "add", "-A"); err != nil {
		return false, err
	}
	if _, err := git(ctx, dir, "diff", "--cached", "--quiet"); err == nil {
		return false, nil
	} else if !gitMissing(err) {
		return false, err
	}
	var ident []string
	for _, kv := range [][2]string{{"user.name", "dax"}, {"user.email", "noreply@dax.invalid"}} {
		_, ok, err := configGet(ctx, dir, kv[0])
		if err != nil {
			return false, err
		}
		if !ok {
			ident = append(ident, "-c", kv[0]+"="+kv[1])
		}
	}
	args := append(ident, "commit", "--no-verify", "-q", "-m", "dax: work left uncommitted in box "+box)
	if _, err := git(ctx, dir, args...); err != nil {
		return false, err
	}
	return true, nil
}

// movedRefs is what rc's clone brings back: each local branch that is new
// or whose tip differs from its start ref, and HEAD when it is detached
// and moved (named detached). A ref with no commit beyond every start ref
// brings nothing back and is left out.
func movedRefs(ctx context.Context, rc RepoClone) ([]BackRef, error) {
	listed, err := git(ctx, rc.Path, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/")
	if err != nil {
		return nil, err
	}
	var cands []BackRef
	for _, line := range strings.Split(listed, "\n") {
		if line == "" {
			continue
		}
		name, oid, ok := strings.Cut(line, " ")
		if !ok {
			return nil, fmt.Errorf("for-each-ref: %q", line)
		}
		if start, ok := rc.StartRefs[name]; ok && start == oid {
			continue
		}
		cands = append(cands, BackRef{Name: strings.TrimPrefix(name, "refs/heads/"), Ref: name, OID: oid})
	}
	switch _, err := git(ctx, rc.Path, "symbolic-ref", "-q", "HEAD"); {
	case err == nil:
	case gitMissing(err):
		head, err := git(ctx, rc.Path, "rev-parse", "HEAD")
		if err != nil {
			return nil, err
		}
		if head != rc.HeadOID {
			cands = append(cands, BackRef{Name: "detached", Ref: "HEAD", OID: head})
		}
	default:
		return nil, err
	}
	targets := startTargets(rc.StartRefs)
	var refs []BackRef
	for _, c := range cands {
		n, err := countBeyond(ctx, rc.Path, []string{c.OID}, targets)
		if err != nil {
			return nil, err
		}
		if n == 0 {
			continue
		}
		c.Commits = n
		refs = append(refs, c)
	}
	return refs, nil
}

// countBeyond is how many commits positive names that no target reaches.
func countBeyond(ctx context.Context, dir string, positive, targets []string) (int, error) {
	args, stdin := revisions(positive, targets, backArgsMax)
	out, err := gitRawIn(ctx, dir, nil, stdin, append([]string{"rev-list", "--count"}, args...)...)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(out)))
}

// startTargets is the distinct commits the start refs name, sorted.
func startTargets(refs map[string]string) []string {
	seen := map[string]bool{}
	var targets []string
	for _, oid := range refs {
		if !seen[oid] {
			seen[oid] = true
			targets = append(targets, oid)
		}
	}
	sort.Strings(targets)
	return targets
}

// revisions is what a git command takes to name the commits positive that
// no target reaches: arguments with --not, or past limit targets, --stdin
// with the same list on standard input (a line for each, targets with a
// leading ^).
func revisions(positive, targets []string, limit int) ([]string, io.Reader) {
	if len(targets) <= limit {
		args := append(append([]string{}, positive...), "--not")
		return append(args, targets...), nil
	}
	var b strings.Builder
	for _, p := range positive {
		b.WriteString(p + "\n")
	}
	for _, t := range targets {
		b.WriteString("^" + t + "\n")
	}
	return []string{"--stdin"}, strings.NewReader(b.String())
}

// writeBundle writes to file the bundle of refs beyond rc's start refs. A
// bundle over MaxBackBundle is removed and refused.
func writeBundle(ctx context.Context, rc RepoClone, refs []BackRef, file string) error {
	positive := make([]string, len(refs))
	for i, r := range refs {
		positive[i] = r.Ref
	}
	args, stdin := revisions(positive, startTargets(rc.StartRefs), backArgsMax)
	if _, err := gitRawIn(ctx, rc.Path, nil, stdin, append([]string{"bundle", "create", "--quiet", file}, args...)...); err != nil {
		return err
	}
	fi, err := os.Stat(file)
	if err != nil {
		return err
	}
	if fi.Size() > MaxBackBundle {
		os.Remove(file)
		return fmt.Errorf("its bundle is %d bytes, more than the %d a branch-back takes", fi.Size(), MaxBackBundle)
	}
	return nil
}

// Brought is a branch FetchBack gave the host in a repository: Repo is the
// repository's path on the host, Branch the branch's full name (dax/<id>/<name>,
// or the -2 to -99 name it took), and Commits the commits it brings back.
type Brought struct {
	Repo    string `json:"repo"`
	Branch  string `json:"branch"`
	Commits int    `json:"commits"`
}

// line is b as the session is told it: "<branch> (<n> commits)", with
// "commit" for one.
func (b Brought) line() string {
	unit := "commits"
	if b.Commits == 1 {
		unit = "commit"
	}
	return fmt.Sprintf("%s (%d %s)", b.Branch, b.Commits, unit)
}

// boxBranch is the full name of a branch a box made, dax/<id>/<name>: a clone
// that starts from one keeps its name, so the box's work moves it.
var boxBranch = regexp.MustCompile(`^dax/[0-9a-f]{8}/.+`)

// FetchBack fetches the branch-back bundle at bundle, the box's id's, into
// repo on the host: each of refs is fetched into a temporary ref and
// checked against its commit, then given a branch dax/<id>/<name>, or the
// first of its -2 to -99 that is free or that the commit fast-forwards and
// no worktree has checked out. Nothing is made unless every ref fetches.
// It says each branch it gave, in the order of refs.
func FetchBack(ctx context.Context, repo, id, bundle string, refs []BackRef) (brought []Brought, err error) {
	if !backID.MatchString(id) {
		return nil, fmt.Errorf("branch-back: box id %q: want 8 lowercase hex digits", id)
	}
	for _, r := range refs {
		if (r.Ref != "HEAD" && !strings.HasPrefix(r.Ref, "refs/heads/")) || !backOID.MatchString(r.OID) {
			return nil, fmt.Errorf("branch-back: ref %q at %q: want HEAD or a branch, and a commit", r.Ref, r.OID)
		}
	}
	bundle, err = filepath.Abs(bundle)
	if err != nil {
		return nil, err
	}
	if _, err := git(ctx, repo, "bundle", "verify", "-q", bundle); err != nil {
		return nil, fmt.Errorf("branch-back: the bundle does not verify: %w", err)
	}
	incoming := "refs/dax-box/back/" + id + "/"
	if err := dropRefs(ctx, repo, incoming); err != nil {
		return nil, err
	}
	defer func() {
		if derr := dropRefs(context.WithoutCancel(ctx), repo, incoming); derr != nil {
			err = errors.Join(err, derr)
		}
	}()

	// Every ref is fetched and checked before any branch is made.
	temps := make([]string, len(refs))
	for i, r := range refs {
		temps[i] = incoming + strconv.Itoa(i+1)
		if _, err := git(ctx, repo, "-c", "fetch.fsckObjects=true", "fetch", "-q", "--no-tags",
			"--recurse-submodules=no", "--no-write-fetch-head", bundle, r.Ref+":"+temps[i]); err != nil {
			return nil, fmt.Errorf("branch-back: fetching %s: %w", r.Ref, err)
		}
		got, err := git(ctx, repo, "rev-parse", "--verify", "-q", temps[i])
		if err != nil {
			return nil, err
		}
		if got != r.OID {
			return nil, fmt.Errorf("branch-back: the bundle holds %s for %s, not %s", got, r.Ref, r.OID)
		}
	}
	for _, r := range refs {
		branch, err := placeBranch(ctx, repo, id, r.Name, r.OID)
		if err != nil {
			return nil, err
		}
		brought = append(brought, Brought{Repo: repo, Branch: branch, Commits: r.Commits})
	}
	return brought, nil
}

// placeBranch gives oid a branch: dax/<id>/<name>, or, when name is already a
// box's branch (the clone started from it), that name unchanged, so the work
// fast-forwards it. The first of the names with -2 to -99 that is free, or
// that no worktree has checked out and oid fast-forwards, takes it. It moves
// the branch there and gives its full name.
func placeBranch(ctx context.Context, repo, id, name, oid string) (string, error) {
	base := "dax/" + id + "/" + name
	if boxBranch.MatchString(name) {
		base = name
	}
	if _, err := git(ctx, repo, "check-ref-format", "refs/heads/"+base); err != nil {
		return "", fmt.Errorf("branch-back: branch %q: %w", base, err)
	}
	checked, err := checkedOutBranches(ctx, repo)
	if err != nil {
		return "", err
	}
	for n := 1; n <= 99; n++ {
		branch := base
		if n > 1 {
			branch = base + "-" + strconv.Itoa(n)
		}
		ref := "refs/heads/" + branch
		old, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", ref)
		switch {
		case gitMissing(err):
			// The zero commit name: the ref must not exist yet.
			if _, err := git(ctx, repo, "update-ref", ref, oid, strings.Repeat("0", len(oid))); err != nil {
				return "", err
			}
			return branch, nil
		case err != nil:
			return "", err
		}
		if checked[ref] {
			continue
		}
		if _, err := git(ctx, repo, "merge-base", "--is-ancestor", old, oid); gitMissing(err) {
			continue
		} else if err != nil {
			return "", err
		}
		if _, err := git(ctx, repo, "update-ref", ref, oid, old); err != nil {
			return "", err
		}
		return branch, nil
	}
	return "", fmt.Errorf("branch-back: no free branch for %s: -2 to -99 are all taken", base)
}

// checkedOutBranches is the set of branches (refs/heads/...) checked out in
// any worktree of repo.
func checkedOutBranches(ctx context.Context, repo string) (map[string]bool, error) {
	listed, err := git(ctx, repo, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	checked := map[string]bool{}
	for _, line := range strings.Split(listed, "\n") {
		if ref, ok := strings.CutPrefix(line, "branch "); ok {
			checked[ref] = true
		}
	}
	return checked, nil
}

// dropRefs deletes every ref in repo under prefix.
func dropRefs(ctx context.Context, repo, prefix string) error {
	listed, err := git(ctx, repo, "for-each-ref", "--format=%(refname)", prefix)
	if err != nil {
		return err
	}
	for _, ref := range strings.Fields(listed) {
		if _, err := git(ctx, repo, "update-ref", "-d", ref); err != nil {
			return err
		}
	}
	return nil
}
