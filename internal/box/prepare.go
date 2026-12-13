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
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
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
	tree, err := WalkTree(ctx, dir)
	if errors.Is(err, errNoRepository) {
		return Prepared{}, fmt.Errorf("%s is not in a git repository: git init it, or ask files rw (box.files)", dir)
	}
	if err != nil {
		return Prepared{}, err
	}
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
		cloned   []string    // the path of each clone's repository, parallel to clones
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

	// The repositories in walk order: each that can be cloned is cloned, and
	// one that cannot is bind-mounted read-only from the host.
	for _, r := range tree.Repos {
		if r.Unclonable != "" {
			readOnly = append(readOnly, r.Path)
			binds = append(binds, Mount{Source: r.Path, Target: r.Path, ReadOnly: true})
			notes = append(notes, fmt.Sprintf("%s: %s; read-only from your machine, its .git included", relTo(tree.Project, r.Path), r.Unclonable))
			continue
		}
		from, resumeNote, err := resumeFrom(ctx, r.Path, resume)
		if err != nil {
			return Prepared{}, err
		}
		if resumeNote != "" {
			notes = append(notes, resumeNote)
		}
		clone := filepath.Join(stateDir, "clones", strconv.Itoa(len(clones)))
		rc, err := MakeClone(ctx, box, r.Path, clone, slots, from)
		if err != nil {
			return Prepared{}, err
		}
		clones = append(clones, rc)
		cloned = append(cloned, r.Path)
		binds = append(binds, Mount{Source: rc.Clone, Target: r.Path})
	}

	// Each clone: the repositories inside it are excluded from its git status,
	// and their mount points made in it; then its ignored entries, in path
	// order.
	for i, rc := range clones {
		top := cloned[i]
		for _, r := range tree.Repos {
			if !within(top, r.Path) {
				continue
			}
			rel, err := filepath.Rel(top, r.Path)
			if err != nil {
				return Prepared{}, err
			}
			if err := appendLines(filepath.Join(rc.Clone, ".git", "info", "exclude"), "/"+filepath.ToSlash(rel)+"/"); err != nil {
				return Prepared{}, err
			}
			if err := os.MkdirAll(filepath.Join(rc.Clone, rel), 0o755); err != nil {
				return Prepared{}, err
			}
		}

		listed, err := gitRaw(ctx, top, nil, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory")
		if err != nil {
			return Prepared{}, err
		}
		var entries []string
		for _, e := range strings.Split(string(listed), "\x00") {
			if e != "" {
				entries = append(entries, e)
			}
		}
		slices.SortFunc(entries, func(a, b string) int {
			return strings.Compare(strings.TrimSuffix(a, "/"), strings.TrimSuffix(b, "/"))
		})
		for _, e := range entries {
			rel := strings.TrimSuffix(e, "/")
			src := filepath.Join(top, rel)
			fi, err := os.Lstat(src)
			if err != nil {
				return Prepared{}, err
			}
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
				if err := realDirs(rc.Clone, rel, true); err != nil {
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
				if err := realDirs(rc.Clone, filepath.Dir(rel), true); err != nil {
					return Prepared{}, err
				}
				if err := copyFile(src, filepath.Join(rc.Clone, rel), fi.Mode().Perm()); err != nil {
					return Prepared{}, err
				}
				copied += size
			default:
				notes = append(notes, fmt.Sprintf("%s is not copied: it is a link or another kind of file", relTo(tree.Project, src)))
			}
		}
	}

	// The mounts, in order: the outside overlay, then each clone, read-only
	// repository and overlay sorted by depth then path, so a parent is mounted
	// before what lies inside it; then each object directory read-only.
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
	return Prepared{Manifest: m, Mounts: mounts, Workdir: tree.Workdir, Notes: notes, Tree: tree, NextOverlay: made}, nil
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
