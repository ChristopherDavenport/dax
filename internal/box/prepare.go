package box

// This file prepares a clone-mode process box's project on the box host: the
// clone of the repository the project is in, its ignored directories as
// overlays, its small ignored files copied in, and the manifest that records
// them. The box is started with the mounts it returns, in order.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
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
	Workdir  string   // where the session starts: dir
	Notes    []string // what the session should be told (overlays left out, files not copied)
}

// The limits of a clone's ignored entries: at most maxOverlays directories
// are overlays, and a file is copied up to maxCopyFile bytes each and
// maxCopyTotal bytes together.
const (
	maxOverlays  = 64
	maxCopyFile  = 1 << 20
	maxCopyTotal = 64 << 20
)

// PrepareClone makes what a clone-mode process box of the project at dir
// starts with, in stateDir: the clone of the repository dir is in, at
// stateDir/clones/0; each ignored directory of it, in path order and up to
// maxOverlays, as an overlay of the host's directory at stateDir/overlays,
// with its mount point made in the clone; each small ignored file copied into
// the clone; and the manifest. image is the box's image, which empties the
// overlays' directories when they are removed. resume names the branches a
// session brought back: the clone of a repository it names starts from its
// branch, when the repository still has it (see resumeFrom). The returned
// mounts are the box's, in order. On any error what was made is removed and
// the repository unpinned.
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
	top, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return Prepared{}, fmt.Errorf("%s is not in a git repository: git init it, or ask files rw (box.files)", dir)
	}
	if err := CheckOverlayPath(top); err != nil {
		return Prepared{}, err
	}

	clone := filepath.Join(stateDir, "clones", "0")
	overlaysDir := filepath.Join(stateDir, "overlays")
	from, resumeNote, err := resumeFrom(ctx, top, resume)
	if err != nil {
		return Prepared{}, err
	}
	rc, err := MakeClone(ctx, box, top, clone, 0, from)
	if err != nil {
		return Prepared{}, err
	}
	defer func() {
		if err != nil {
			if uerr := c.unmake(context.WithoutCancel(ctx), box, image, top, stateDir); uerr != nil {
				err = errors.Join(err, uerr)
			}
			p = Prepared{}
		}
	}()

	// The ignored entries, in path order: a directory's name ends in "/".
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

	var (
		notes    []string
		overlays []Overlay
		ovMounts []Mount
		copied   int64
	)
	if resumeNote != "" {
		notes = append(notes, resumeNote)
	}
	for _, e := range entries {
		rel := strings.TrimSuffix(e, "/")
		src := filepath.Join(top, rel)
		fi, err := os.Lstat(src)
		if err != nil {
			return Prepared{}, err
		}
		switch {
		case strings.HasSuffix(e, "/") && fi.IsDir():
			// A nested repository is a clone of its own, handled in a later
			// part; it is not overlaid here.
			if _, err := os.Lstat(filepath.Join(src, ".git")); err == nil {
				notes = append(notes, fmt.Sprintf("%s is a repository of its own, which is not in the box", rel))
				continue
			} else if !errors.Is(err, fs.ErrNotExist) {
				return Prepared{}, err
			}
			if len(overlays) == maxOverlays {
				notes = append(notes, fmt.Sprintf("%s is not in the box: a project has at most %d overlays", rel, maxOverlays))
				continue
			}
			// The mount point is made in the clone, so docker makes none as root.
			if err := realDirs(clone, rel, true); err != nil {
				return Prepared{}, err
			}
			o, err := c.MakeOverlay(ctx, box, src, overlaysDir, len(overlays))
			if err != nil {
				return Prepared{}, err
			}
			overlays = append(overlays, o)
			ovMounts = append(ovMounts, Mount{Volume: true, Source: o.Volume, Target: src})
		case fi.Mode().IsRegular() && !strings.HasSuffix(e, "/"):
			size := fi.Size()
			if size > maxCopyFile || copied+size > maxCopyTotal {
				notes = append(notes, fmt.Sprintf("%s is not copied: a file is copied up to 1 MiB, and 64 MiB in all", rel))
				continue
			}
			if err := realDirs(top, filepath.Dir(rel), false); err != nil {
				return Prepared{}, err
			}
			if err := realDirs(clone, filepath.Dir(rel), true); err != nil {
				return Prepared{}, err
			}
			if err := copyFile(src, filepath.Join(clone, rel), fi.Mode().Perm()); err != nil {
				return Prepared{}, err
			}
			copied += size
		default:
			notes = append(notes, fmt.Sprintf("%s is not copied: it is a link or another kind of file", rel))
		}
	}

	// The mounts, in order: the clone over the repository, each object
	// directory read-only, then the overlays over their directories.
	mounts := []Mount{{Source: rc.Clone, Target: top}}
	for i, o := range rc.Objects {
		mounts = append(mounts, Mount{Source: o, Target: ObjectsMount + "/" + strconv.Itoa(i), ReadOnly: true})
	}
	mounts = append(mounts, ovMounts...)

	m := Manifest{Box: box, Image: image, Repos: []RepoClone{rc}}
	for _, o := range overlays {
		m.Volumes = append(m.Volumes, o.Volume)
	}
	if err := WriteManifest(stateDir, m); err != nil {
		return Prepared{}, err
	}
	return Prepared{Manifest: m, Mounts: mounts, Workdir: dir, Notes: notes}, nil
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

// unmake removes what PrepareClone made in stateDir and unpins top's
// pins for box: the overlay volumes and their directories, and the clones.
// Each step's error is collected, so a later call can retry what is left.
func (c *Client) unmake(ctx context.Context, box, image, top, stateDir string) error {
	errs := []error{c.RemoveOverlays(ctx, box, image, filepath.Join(stateDir, "overlays"))}
	if err := os.RemoveAll(filepath.Join(stateDir, "clones")); err != nil {
		errs = append(errs, err)
	}
	errs = append(errs, Unpin(ctx, top, box))
	return errors.Join(errs...)
}
