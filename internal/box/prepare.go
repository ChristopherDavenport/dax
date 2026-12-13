package box

// This file prepares a clone-mode process box's project on the box host: a
// clone of each repository the project holds, the outside overlay of a project
// that is not itself a repository, each clone's ignored directories as
// overlays, its small ignored files copied in, the repositories that cannot be
// cloned bind-mounted read-only, and the manifest that records them. The box
// is started with the mounts it returns, in order.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Prepared is what PrepareClone made for a clone-mode process box.
type Prepared struct {
	Manifest Manifest
	Mounts   []Mount
	Workdir  string   // where the session starts: the directory walked
	Notes    []string // what the session should be told (overlays left out, files not copied)
	Tree     Tree     // the walked tree the box was made from
	// NextOverlay is the first overlay number PrepareClone left unused, so
	// the caches that follow number their overlays after it.
	NextOverlay int
}

// The limits of a clone's ignored entries: at most maxOverlays directories
// are overlays for the whole tree, and a file is copied up to maxCopyFile
// bytes each and maxCopyTotal bytes together.
const (
	maxOverlays  = 64
	maxCopyFile  = 1 << 20
	maxCopyTotal = 64 << 20
)

// repoWork is what one repository's clone leaves for PrepareClone's sequential
// steps.
type repoWork struct {
	dir     string        // the clone's directory: stateDir/clones/<n>, n counting the clonable repositories in walk order
	ok      bool          // whether the clone was made, so a failure later cleans it up
	clone   RepoClone     // the clone, once made
	note    string        // what the session is told of where the clone starts, "" for nothing
	entries []string      // the ignored entries in path order; a directory ends in "/"
	infos   []fs.FileInfo // each entry's Lstat, parallel to entries
}

// PrepareClone makes what a clone-mode process box of the project at dir
// starts with, in stateDir. The repositories are the ones WalkTree finds for
// dir: each that can be cloned gets a clone at stateDir/clones/<i>, in walk
// order, with its ignored directories as overlays of the host's (at
// stateDir/overlays, up to maxOverlays for the whole tree) and its small
// ignored files copied into the clone. A repository that cannot be cloned is
// bind-mounted read-only from the host. A project that is not itself a
// repository gets an overlay of its own directory, the outside overlay, mounted
// first. Each clone excludes the repositories inside it and has their mount
// points made in it, so docker makes none as root. Each object directory is
// mounted read-only once, however many repositories borrow it. image is the
// box's image, which empties the overlays' directories when they are removed.
// resume names the branches a session brought back: the clone of a repository
// it names starts from its branch, when the repository still has it (see
// resumeFrom). The returned mounts are the box's, in order. On any error what
// was made is removed and each repository cloned so far unpinned.
//
// The clones are made in parallel, on a pool of poolSize workers. The object
// slots, the overlays and their cap, the copies and the mounts are numbered and
// made in repository order, one at a time, as they always were.
func (c *Client) PrepareClone(ctx context.Context, box, dir, stateDir, image string, resume []ResumeBranch) (p Prepared, err error) {
	if err := c.CheckOverlayHost(ctx); err != nil {
		return Prepared{}, err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Prepared{}, err
	}
	dir, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return Prepared{}, fmt.Errorf("box: project %s: %w", abs, err)
	}
	if err := CheckOverlayPath(dir); err != nil {
		return Prepared{}, err
	}
	if err := CheckOverlayPath(stateDir); err != nil {
		return Prepared{}, err
	}
	start := time.Now()
	tree, err := WalkTree(ctx, dir)
	if errors.Is(err, errNoRepository) {
		return Prepared{}, fmt.Errorf("%s is not in a git repository: git init it, or ask files rw (box.files)", dir)
	}
	if err != nil {
		return Prepared{}, err
	}
	c.phase("prepare-walk", start)
	if err := CheckOverlayPath(tree.Project); err != nil {
		return Prepared{}, err
	}
	repos := map[string]bool{}
	for _, r := range tree.Repos {
		if err := CheckOverlayPath(r.Path); err != nil {
			return Prepared{}, err
		}
		repos[r.Path] = true
	}
	hasOutside := !slices.ContainsFunc(tree.Repos, func(r TreeRepo) bool { return r.Depth == 0 })

	var (
		clones   []RepoClone // the clones, in clone order
		cloned   []string    // the path of each clone's repository, in clone order
		volumes  []string    // the overlay volumes, the outside one first
		outside  string      // the outside overlay's volume, "" when there is none
		upper    string      // the outside overlay's upper directory on the host, "" when there is none
		first    []Mount     // the outside overlay, mounted before everything else
		binds    []Mount     // the clone, read-only and overlay mounts, sorted below
		readOnly []string    // the repositories bind-mounted read-only, by path
		notes    []string
		made     int   // the overlays made, numbering their volumes and directories
		ignored  int   // the ignored directories overlaid, against maxOverlays
		copied   int64 // the bytes copied into clones, against maxCopyTotal
	)
	slots := &ObjectSlots{}
	overlaysDir := filepath.Join(stateDir, "overlays")
	defer func() {
		if err != nil {
			if uerr := c.unmake(context.WithoutCancel(ctx), box, image, cloned, stateDir); uerr != nil {
				err = errors.Join(err, uerr)
			}
			p = Prepared{}
		}
	}()

	// The object slots: each clonable repository's directories take their
	// numbers in repository order, before any clone is made, so the mounts
	// number them as a sequential run does. Finding the directories is git work
	// per repository, so it runs on the pool.
	start = time.Now()
	borrowed := make([][]string, len(tree.Repos))
	if err := firstError(forEach(len(tree.Repos), poolSize(), true, func(i int) error {
		r := tree.Repos[i]
		if r.Unclonable != "" {
			return nil
		}
		dirs, err := borrowedDirs(ctx, r.Path)
		if err != nil {
			return fmt.Errorf("clone of %s: %w", r.Path, err)
		}
		borrowed[i] = dirs
		return nil
	})); err != nil {
		return Prepared{}, err
	}
	for _, dirs := range borrowed {
		for _, d := range dirs {
			slots.Slot(d)
		}
	}

	// The clones, on the pool. Each repository's clone touches its own
	// repository and clone only, so they are made side by side; the results are
	// kept by index.
	work := make([]repoWork, len(tree.Repos))
	next := 0
	for i, r := range tree.Repos {
		if r.Unclonable == "" {
			work[i].dir = filepath.Join(stateDir, "clones", strconv.Itoa(next))
			next++
		}
	}
	errs := forEach(len(tree.Repos), poolSize(), true, func(i int) error {
		if tree.Repos[i].Unclonable != "" {
			return nil
		}
		return cloneRepo(ctx, box, tree.Repos, i, slots, resume, &work[i])
	})
	// Every clone that was made is kept for the cleanup, whichever worker made
	// it and whether or not a later step failed.
	for i, w := range work {
		if w.ok {
			clones = append(clones, w.clone)
			cloned = append(cloned, tree.Repos[i].Path)
		}
	}
	if err := firstError(errs); err != nil {
		return Prepared{}, err
	}

	// The repositories in walk order: one that cannot be cloned is bind-mounted
	// read-only from the host, and each clone is mounted over its repository.
	for i, r := range tree.Repos {
		if r.Unclonable != "" {
			readOnly = append(readOnly, r.Path)
			binds = append(binds, Mount{Source: r.Path, Target: r.Path, ReadOnly: true})
			notes = append(notes, fmt.Sprintf("%s: %s; read-only from your machine, its .git included", relTo(tree.Project, r.Path), r.Unclonable))
			continue
		}
		if work[i].note != "" {
			notes = append(notes, work[i].note)
		}
		binds = append(binds, Mount{Source: work[i].clone.Clone, Target: r.Path})
	}
	c.phase("prepare-clones", start)

	// The outside overlay, then each clone's ignored entries, in path order:
	// the overlays are numbered and capped across the tree, and the copies are
	// counted against their total, so this runs one repository at a time.
	start = time.Now()
	if hasOutside {
		o, err := c.MakeOverlay(ctx, box, tree.Project, overlaysDir, made)
		if err != nil {
			return Prepared{}, err
		}
		made++
		outside = o.Volume
		upper = o.Upper
		volumes = append(volumes, o.Volume)
		first = []Mount{{Volume: true, Source: o.Volume, Target: tree.Project}}
	}
	for i, r := range tree.Repos {
		if r.Unclonable != "" {
			continue
		}
		top := r.Path
		w := &work[i]
		for j, e := range w.entries {
			rel := strings.TrimSuffix(e, "/")
			src := filepath.Join(top, rel)
			fi := w.infos[j]
			switch {
			case strings.HasSuffix(e, "/") && fi.IsDir():
				// A repository is mounted at its own path, not overlaid. One
				// deeper inside is a clone mounted over this overlay.
				if repos[src] {
					continue
				}
				if ignored == maxOverlays {
					notes = append(notes, fmt.Sprintf("%s is not in the box: a project has at most %d overlays", relTo(tree.Project, src), maxOverlays))
					continue
				}
				// The mount point is made in the clone, so docker makes none as root.
				if err := realDirs(w.clone.Clone, rel, true); err != nil {
					return Prepared{}, err
				}
				o, err := c.MakeOverlay(ctx, box, src, overlaysDir, made)
				if err != nil {
					return Prepared{}, err
				}
				made++
				ignored++
				volumes = append(volumes, o.Volume)
				binds = append(binds, Mount{Volume: true, Source: o.Volume, Target: src})
			case fi.Mode().IsRegular() && !strings.HasSuffix(e, "/"):
				size := fi.Size()
				if size > maxCopyFile || copied+size > maxCopyTotal {
					notes = append(notes, fmt.Sprintf("%s is not copied: a file is copied up to 1 MiB, and 64 MiB in all", relTo(tree.Project, src)))
					continue
				}
				if err := realDirs(top, filepath.Dir(rel), false); err != nil {
					return Prepared{}, err
				}
				if err := realDirs(w.clone.Clone, filepath.Dir(rel), true); err != nil {
					return Prepared{}, err
				}
				if err := copyFile(src, filepath.Join(w.clone.Clone, rel), fi.Mode().Perm()); err != nil {
					return Prepared{}, err
				}
				copied += size
			default:
				notes = append(notes, fmt.Sprintf("%s is not copied: it is a link or another kind of file", relTo(tree.Project, src)))
			}
		}
	}
	c.phase("prepare-ignored", start)

	// The mounts, in order: the outside overlay, then each clone, read-only
	// repository and overlay sorted by depth then path, so a parent is mounted
	// before what lies inside it; then each object directory read-only.
	start = time.Now()
	slices.SortStableFunc(binds, func(a, b Mount) int {
		if n := cmp.Compare(strings.Count(a.Target, "/"), strings.Count(b.Target, "/")); n != 0 {
			return n
		}
		return strings.Compare(a.Target, b.Target)
	})
	mounts := append(first, binds...)
	for i, dir := range slots.Dirs() {
		mounts = append(mounts, Mount{Source: dir, Target: ObjectsMount + "/" + strconv.Itoa(i), ReadOnly: true})
	}

	// The outside overlay is seen through only where it exists: below a
	// project that is not a repository, the directories the walk did not read
	// are readable through it and nowhere else.
	if hasOutside {
		var parts []string
		if tree.Deep > 0 {
			parts = append(parts, fmt.Sprintf("%d directories past depth %d", tree.Deep, maxTreeDepth))
		}
		if tree.Bare > 0 {
			parts = append(parts, fmt.Sprintf("%d bare repositories", tree.Bare))
		}
		if tree.Unreadable > 0 {
			parts = append(parts, fmt.Sprintf("%d unreadable directories", tree.Unreadable))
		}
		if len(parts) > 0 {
			notes = append(notes, andList(parts)+" are seen through the outside overlay only")
		}
	}

	m := Manifest{Box: box, Image: image, Repos: clones, Volumes: volumes, Project: tree.Project, Outside: outside, OutsideUpper: upper, ReadOnly: readOnly}
	if err := WriteManifest(stateDir, m); err != nil {
		return Prepared{}, err
	}
	c.phase("prepare-mounts", start)
	return Prepared{Manifest: m, Mounts: mounts, Workdir: tree.Workdir, Notes: notes, Tree: tree, NextOverlay: made}, nil
}

// cloneRepo makes the clone of all[i] in w.dir, and gathers what PrepareClone's
// sequential steps need of it: the note on where it starts, and its ignored
// entries in path order with their Lstat. It writes only to its own clone and
// to w, so the repositories are worked on side by side. The object slots must
// already be numbered, so MakeClone only reads them.
func cloneRepo(ctx context.Context, box string, all []TreeRepo, i int, slots *ObjectSlots, resume []ResumeBranch, w *repoWork) error {
	top := all[i].Path
	from, note, err := resumeFrom(ctx, top, resume)
	if err != nil {
		return err
	}
	w.note = note
	rc, err := MakeClone(ctx, box, top, w.dir, slots, from)
	if err != nil {
		return err
	}
	w.clone, w.ok = rc, true

	// The repositories inside this one are excluded from its git status, and
	// their mount points made in it.
	for _, r := range all {
		if !within(top, r.Path) {
			continue
		}
		rel, err := filepath.Rel(top, r.Path)
		if err != nil {
			return err
		}
		if err := appendLines(filepath.Join(rc.Clone, ".git", "info", "exclude"), "/"+filepath.ToSlash(rel)+"/"); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(rc.Clone, rel), 0o755); err != nil {
			return err
		}
	}

	listed, err := gitRaw(ctx, top, nil, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory")
	if err != nil {
		return err
	}
	for _, e := range strings.Split(string(listed), "\x00") {
		if e != "" {
			w.entries = append(w.entries, e)
		}
	}
	slices.SortFunc(w.entries, func(a, b string) int {
		return strings.Compare(strings.TrimSuffix(a, "/"), strings.TrimSuffix(b, "/"))
	})
	for _, e := range w.entries {
		fi, err := os.Lstat(filepath.Join(top, strings.TrimSuffix(e, "/")))
		if err != nil {
			return err
		}
		w.infos = append(w.infos, fi)
	}
	return nil
}

// resumeFrom is the branch the clone of the repository top starts from: the
// branch of the last of resume that names top, when the repository still has
// it. from is "" when there is none to start from, and note says what the
// session is told: where the clone starts, or that the branch is gone (and so
// the clone starts from HEAD). It is "" when resume names no branch of top.
func resumeFrom(ctx context.Context, top string, resume []ResumeBranch) (from, note string, err error) {
	branch := ""
	for _, r := range resume {
		if r.Repo == top {
			branch = r.Branch
		}
	}
	if branch == "" {
		return "", "", nil
	}
	tip, err := branchTip(ctx, top, branch)
	if err != nil {
		return "", "", err
	}
	if tip == "" {
		return "", fmt.Sprintf("%s: %s is gone (deleted or merged); started from HEAD", top, branch), nil
	}
	return branch, fmt.Sprintf("%s: starts from %s", top, branch), nil
}

// unmake removes what PrepareClone made in stateDir and unpins each of repos,
// the repositories cloned so far, for box: the overlay volumes and their
// directories, and the clones. Each step's error is collected, so a later call
// can retry what is left.
func (c *Client) unmake(ctx context.Context, box, image string, repos []string, stateDir string) error {
	errs := []error{c.RemoveOverlays(ctx, box, image, filepath.Join(stateDir, "overlays"))}
	if err := os.RemoveAll(filepath.Join(stateDir, "clones")); err != nil {
		errs = append(errs, err)
	}
	for _, repo := range repos {
		errs = append(errs, Unpin(ctx, repo, box))
	}
	return errors.Join(errs...)
}

// within reports whether child lies strictly inside parent.
func within(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// relTo is p relative to project, for the notes; p itself when it has no such
// path.
func relTo(project, p string) string {
	rel, err := filepath.Rel(project, p)
	if err != nil {
		return p
	}
	return rel
}

// appendLines appends each of lines, and a newline after each, to the file at
// name, which is made when it does not exist.
func appendLines(name string, lines ...string) error {
	f, err := os.OpenFile(name, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(strings.Join(lines, "\n") + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// andList joins parts as an English list: "a", "a and b", "a, b and c".
func andList(parts []string) string {
	if len(parts) < 2 {
		return strings.Join(parts, "")
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}
