package box

// This file is box_fetch's snapshot: the manifests of a fetch copied out of
// the clone before the prompt, the stubs made in the copy, the refusals
// checked on it, and each manifest's difference from the repository's HEAD
// for the prompt. The box writes the clone, so the daemon reads it only
// through os.Root, follows no link, opens no file that is not regular and
// runs no git in it. Git runs only on the user's own repository and on
// copies the snapshot made, in a directory of its own.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Snap is what a fetch's snapshot copied out of a clone.
type Snap struct {
	Root             string            // the clone's repository root on the host
	Dir              string            // the fetch's directory, slash-separated, relative to Root ("" or "." is the root)
	Files            map[string]string // each copied manifest's path (slash-separated, relative to Root) -> sha256 hex of its content
	Absent           []string          // reserved for bring-back; leave nil here
	Stubs            []string          // the stub paths made, sorted
	SkippedManifests []string          // the directories the walk skipped for being untracked that hold a manifest directly, relative to Root, in the walk's order, at most maxSkippedManifests
	SkippedMore      int               // the directories with a manifest past those in SkippedManifests
}

const (
	maxSnapDepth        = 6
	maxSnapFile         = 64 << 20
	maxSnapWalk         = 200000 // directory entries the walk may visit before it refuses
	maxSnapManifests    = 1000   // manifests a snapshot copies before it refuses
	maxSkippedManifests = 20     // skipped directories with a manifest a snapshot names before it only counts them
)

// The limits a snapshot checks. They are variables so that a test can lower
// them; nothing else changes them.
var (
	snapFileLimit     int64 = maxSnapFile
	snapWalkLimit           = maxSnapWalk
	snapManifestLimit       = maxSnapManifests
)

// snapNeverDirs are the directory names the walk never enters, at any depth,
// even when HEAD tracks something under them: a node_modules holds every
// installed package's package.json, which is never the project's own.
var snapNeverDirs = []string{".git", "node_modules"}

// snapIgnoredDirs are the directory names the walk enters only when the user's
// HEAD tracks a file under them. Package managers and builds put other
// projects' manifests in them, but a project may keep its own in a directory
// with one of these names (packages/build, or a local path dependency under
// vendor/).
var snapIgnoredDirs = []string{
	"target", ".venv", "venv", "__pycache__", ".tox", ".pnpm-store", "vendor",
	"dist", "build", ".next", ".cache",
}

// Snapshot copies the manifests of a fetch out of the clone at root into
// scratch, makes the stubs, and checks the fetch's refusals on the copy. dir
// is the fetch's directory, relative to the root, and must be a real
// directory there. The walk always starts at the root, since manifests are
// named relative to it. skip holds slash-separated paths, relative to the
// root, which the walk does not enter: the box's overlay mount points and its
// ignored directories. tracked is the set of directories the user's HEAD
// tracks a file under (see trackedDirs), relative to the root; nil means none.
// It decides which directories named in snapIgnoredDirs the walk enters. scratch
// must exist and be empty. On any error the scratch is left as it is, and the
// caller removes it.
func Snapshot(root, dir string, f Fetch, scratch string, skip []string, tracked map[string]bool) (Snap, error) {
	clean, err := snapDir(dir)
	if err != nil {
		return Snap{}, err
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return Snap{}, fmt.Errorf("the clone: %w", err)
	}
	defer r.Close()
	fi, err := r.Lstat(clean)
	if err != nil {
		return Snap{}, fmt.Errorf("dir %q: %w", dir, err)
	}
	if !fi.IsDir() {
		return Snap{}, fmt.Errorf("dir %q: want a directory in the clone, not a file or a link", dir)
	}
	s, err := os.OpenRoot(scratch)
	if err != nil {
		return Snap{}, fmt.Errorf("the scratch directory: %w", err)
	}
	defer s.Close()
	left, err := fs.ReadDir(s.FS(), ".")
	if err != nil {
		return Snap{}, fmt.Errorf("the scratch directory: %w", err)
	}
	if len(left) > 0 {
		return Snap{}, fmt.Errorf("the scratch directory %s is not empty", scratch)
	}
	w := &snapWalk{
		fsys:    r.FS(),
		r:       r,
		s:       s,
		f:       f,
		skip:    make(map[string]bool, len(skip)),
		tracked: tracked,
		snap:    Snap{Root: root, Dir: clean, Files: map[string]string{}},
	}
	for _, p := range skip {
		w.skip[path.Clean(p)] = true
	}
	if err := w.walk(".", 1); err != nil {
		return Snap{}, err
	}
	if clean != "." {
		if err := s.MkdirAll(clean, 0o700); err != nil {
			return Snap{}, fmt.Errorf("dir %q in the scratch: %w", dir, err)
		}
	}
	if err := w.refuse(); err != nil {
		return Snap{}, err
	}
	slices.Sort(w.snap.Stubs)
	return w.snap, nil
}

// snapDir checks a fetch's directory: relative to the root, with no .. element.
// It returns the directory cleaned to slash form, "." for the root.
func snapDir(dir string) (string, error) {
	if strings.HasPrefix(dir, "/") {
		return "", fmt.Errorf("dir %q: want a path relative to the repository's root", dir)
	}
	if slices.Contains(strings.Split(dir, "/"), "..") {
		return "", fmt.Errorf("dir %q: want no .. in a directory", dir)
	}
	return path.Clean(dir), nil
}

// snapWalk is one snapshot's walk: the clone through its root and the
// scratch through its root, the fetch, the paths to skip, and what the walk
// has found so far.
type snapWalk struct {
	fsys    fs.FS
	r, s    *os.Root
	f       Fetch
	skip    map[string]bool
	tracked map[string]bool // the directories HEAD tracks a file under, relative to the root
	visited int
	seen    []string // the path of every regular file the walk met, copied or not
	snap    Snap
}

// snapSkipsDir reports whether the walk does not enter the directory name at
// rel, which is slash-separated and relative to the root. The names in
// snapNeverDirs are never entered; those in snapIgnoredDirs are entered only
// when tracked holds rel.
func snapSkipsDir(name, rel string, tracked map[string]bool) bool {
	if slices.Contains(snapNeverDirs, name) {
		return true
	}
	return slices.Contains(snapIgnoredDirs, name) && !tracked[rel]
}

// snapSkipped is the first directory on the way from the root to rel, rel
// itself included, that the walk does not enter, or "" when it enters all of
// them. A fetch whose directory is at or under one could not copy anything
// the user's HEAD tracks there, so PrepareFetch refuses it.
func snapSkipped(rel string, tracked map[string]bool) string {
	if rel == "." {
		return ""
	}
	parts := strings.Split(rel, "/")
	for i, name := range parts {
		d := strings.Join(parts[:i+1], "/")
		if snapSkipsDir(name, d, tracked) {
			return d
		}
	}
	return ""
}

// walk visits the entries of the directory dir, slash-separated and relative
// to the root, whose entries are at depth. A directory is entered only while
// its own entries stay within maxSnapDepth, and never when snapSkipsDir
// names it. A directory other than the root that holds a .git entry is a
// nested repository, which is not entered.
func (w *snapWalk) walk(dir string, depth int) error {
	ents, err := fs.ReadDir(w.fsys, dir)
	if err != nil {
		return fmt.Errorf("the clone's %s: %w", dir, err)
	}
	if dir != "." && slices.ContainsFunc(ents, func(e fs.DirEntry) bool { return e.Name() == ".git" }) {
		return nil
	}
	for _, e := range ents {
		w.visited++
		if w.visited > snapWalkLimit {
			return fmt.Errorf("the clone holds more than %d entries, which a snapshot will not walk", snapWalkLimit)
		}
		rel := path.Join(dir, e.Name())
		if e.Name() == ".git" || w.skip[rel] {
			continue
		}
		switch t := e.Type(); {
		case t&fs.ModeSymlink != 0:
			// A link is never followed: it is neither a manifest nor a directory.
		case e.IsDir():
			if depth < maxSnapDepth && !snapSkipsDir(e.Name(), rel, w.tracked) {
				if err := w.walk(rel, depth+1); err != nil {
					return err
				}
			} else if depth < maxSnapDepth && !slices.Contains(snapNeverDirs, e.Name()) {
				// An ignored directory HEAD tracks nothing under: not entered, but
				// named when a manifest lies in it or one level below.
				w.untracked(rel)
			}
		case t.IsRegular():
			if err := w.file(rel); err != nil {
				return err
			}
		}
		// Any other entry, such as a FIFO or a device, is skipped unopened.
	}
	return nil
}

// untracked checks a directory the walk does not enter because it is an
// ignored name HEAD tracks nothing under, and names it in the snapshot's
// SkippedManifests (or counts it in SkippedMore past maxSkippedManifests)
// when a regular file that a manifest pattern names lies in it or in one of
// its direct subdirectories (vendor/newpkg/package.json, say). Nothing is
// copied, no link is followed and nothing deeper is entered. It only makes a
// notice, so what it cannot read (a directory a build is writing) is passed
// over rather than failing the snapshot.
func (w *snapWalk) untracked(rel string) {
	if w.holdsManifest(rel, 1) {
		if len(w.snap.SkippedManifests) < maxSkippedManifests {
			w.snap.SkippedManifests = append(w.snap.SkippedManifests, rel)
		} else {
			w.snap.SkippedMore++
		}
	}
}

// untrackedSubdirs bounds how many subdirectories of a skipped directory
// untracked looks in, so a build directory of thousands costs little.
const untrackedSubdirs = 256

// holdsManifest reports whether a regular file a manifest pattern names lies
// in dir, or, with depth 1, in one of dir's direct subdirectories (at most
// untrackedSubdirs of them). Entries that cannot be read are passed over.
func (w *snapWalk) holdsManifest(dir string, depth int) bool {
	ents, err := fs.ReadDir(w.fsys, dir)
	if err != nil {
		return false
	}
	var subdirs []string
	for _, e := range ents {
		child := path.Join(dir, e.Name())
		switch {
		case e.IsDir() && depth > 0 && len(subdirs) < untrackedSubdirs:
			subdirs = append(subdirs, child)
		case e.Type().IsRegular():
			if w.skip[child] || !slices.ContainsFunc(w.f.Manifests, func(p string) bool { return MatchManifest(p, child) }) {
				continue
			}
			if fi, err := w.r.Lstat(child); err == nil && fi.Mode().IsRegular() {
				return true
			}
		}
	}
	for _, d := range subdirs {
		if w.holdsManifest(d, depth-1) {
			return true
		}
	}
	return false
}

// file takes one regular file the walk met. A manifest is copied into the
// scratch, and a file a stub names is made empty there. Every such path is
// kept for the refusals.
func (w *snapWalk) file(rel string) error {
	w.seen = append(w.seen, rel)
	if slices.ContainsFunc(w.f.Manifests, func(p string) bool { return MatchManifest(p, rel) }) {
		if len(w.snap.Files) >= snapManifestLimit {
			return fmt.Errorf("more than %d manifests under %s; a snapshot copies no more than that", snapManifestLimit, w.snap.Dir)
		}
		sum, err := w.copyManifest(rel)
		if err != nil {
			return err
		}
		w.snap.Files[rel] = sum
		return nil
	}
	if slices.ContainsFunc(w.f.Stubs, func(p string) bool { return MatchStub(p, rel) }) {
		f, err := createScratch(w.s, rel)
		if err != nil {
			return err
		}
		if err := f.Close(); err != nil {
			return fmt.Errorf("the stub %s: %w", rel, err)
		}
		w.snap.Stubs = append(w.snap.Stubs, rel)
	}
	return nil
}

// copyManifest copies the clone's file rel into the scratch at the same path
// and returns the sha256 of its content. The file is checked again when it is
// opened, since the box may have swapped it since the walk, and it is opened
// non-blocking, so that no FIFO can hold the open.
func (w *snapWalk) copyManifest(rel string) (string, error) {
	before, err := w.r.Lstat(rel)
	if err != nil {
		return "", fmt.Errorf("%s: %w", rel, err)
	}
	if !before.Mode().IsRegular() {
		return "", fmt.Errorf("%s: want a regular file, not a link, a FIFO or a device", rel)
	}
	if before.Size() > snapFileLimit {
		return "", fmt.Errorf("%s is larger than %d bytes", rel, snapFileLimit)
	}
	in, err := w.r.OpenFile(rel, os.O_RDONLY|openNonblock, 0)
	if err != nil {
		return "", fmt.Errorf("%s: %w", rel, err)
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return "", fmt.Errorf("%s: %w", rel, err)
	}
	if !fi.Mode().IsRegular() || !os.SameFile(fi, before) {
		return "", fmt.Errorf("%s: want the regular file the walk saw, not a link, a FIFO or a file that changed", rel)
	}
	if fi.Size() > snapFileLimit {
		return "", fmt.Errorf("%s is larger than %d bytes", rel, snapFileLimit)
	}
	out, err := createScratch(w.s, rel)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(in, snapFileLimit+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", fmt.Errorf("the scratch copy of %s: %w", rel, err)
	}
	if n > snapFileLimit {
		return "", fmt.Errorf("%s is larger than %d bytes", rel, snapFileLimit)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// createScratch makes the file rel in the scratch, with its parent
// directories, as a new file that only the snapshot writes.
func createScratch(s *os.Root, rel string) (*os.File, error) {
	if dir := path.Dir(rel); dir != "." {
		if err := s.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("the scratch copy of %s: %w", rel, err)
		}
	}
	f, err := s.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("the scratch copy of %s: %w", rel, err)
	}
	return f, nil
}

// refuse checks the fetch's refusals: a file whose presence refuses, and a
// copied manifest whose content holds a refusing string. Its errors name the
// file and the rule.
func (w *snapWalk) refuse() error {
	for _, p := range w.f.Refuse.Exists {
		for _, rel := range w.seen {
			if MatchManifest(p, rel) {
				return fmt.Errorf("%s is present, which this ecosystem refuses", rel)
			}
		}
	}
	for _, p := range sortedNames(w.f.Refuse.Contains) {
		for _, rel := range sortedNames(w.snap.Files) {
			if !MatchManifest(p, rel) {
				continue
			}
			b, err := w.s.ReadFile(rel)
			if err != nil {
				return fmt.Errorf("the scratch copy of %s: %w", rel, err)
			}
			for _, str := range w.f.Refuse.Contains[p] {
				if bytes.Contains(b, []byte(str)) {
					return fmt.Errorf("%s contains %q", rel, str)
				}
			}
		}
	}
	return nil
}

// ManifestDiff is one copied manifest's difference from its version at HEAD.
type ManifestDiff struct {
	Path      string // relative to the repository root
	Text      string // the difference, control bytes shown as escapes, at most 100 lines and 8 KiB; empty when unchanged or when the fetch's inline budget is spent
	Lines     int    // the whole difference's line count
	Bytes     int    // the whole difference's size
	Truncated bool
	Full      string // when Truncated, the file the whole difference was written to
}

// diffInlineBudget is the most Text, in bytes, that the differences of one
// fetch carry in all. The question shows each Text, and the answer line to dax
// carries the question, so a fetch with a few hundred changed manifests would
// otherwise send several megabytes past the answer line's limit. A difference
// past the budget is written whole to its Full file, as a cut one is, and its
// question line says where.
const diffInlineBudget = 256 << 10

const (
	maxDiffLines = 100
	maxDiffBytes = 8 << 10
	// The two sides of a difference, as git is given them: files of these
	// names in the directory git runs in.
	diffHead = "head"
	diffNew  = "new"
)

// ManifestDiffs returns each copied manifest's difference from its version at
// HEAD in hostRepo, the user's own repository on the host, in sorted path
// order. A manifest HEAD does not hold is compared with an empty file. The
// difference is of the scratch copy, which is what would run. A difference
// longer than 100 lines or 8 KiB is cut to that and written whole to outDir,
// as NN-<path>.diff, where NN is the difference's index in the result and the
// path has / replaced by _. The index keeps two paths that differ only in
// their separators apart. The Text of all the differences together is kept
// within diffInlineBudget: a difference whose Text would take the total past
// it has no Text, is Truncated, and is written whole the same way. The
// differences before it keep theirs.
func ManifestDiffs(ctx context.Context, hostRepo string, snap Snap, scratch, outDir string) ([]ManifestDiff, error) {
	s, err := os.OpenRoot(scratch)
	if err != nil {
		return nil, fmt.Errorf("the scratch directory: %w", err)
	}
	defer s.Close()
	work, err := os.MkdirTemp("", "box-diff-")
	if err != nil {
		return nil, fmt.Errorf("a directory for the differences: %w", err)
	}
	defer os.RemoveAll(work)
	var out []ManifestDiff
	inline := 0 // the Text bytes of the differences so far
	for _, p := range sortedNames(snap.Files) {
		head, err := manifestAtHead(ctx, hostRepo, p)
		if err != nil {
			return nil, err
		}
		cur, err := s.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("the scratch copy of %s: %w", p, err)
		}
		if bytes.Equal(head, cur) {
			out = append(out, ManifestDiff{Path: p})
			continue
		}
		raw, err := noIndexDiff(ctx, work, head, cur)
		if err != nil {
			return nil, fmt.Errorf("the difference of %s: %w", p, err)
		}
		// The path is shown as a word, so that a newline in a directory's name
		// cannot start a line of its own in the header.
		all := showControl([]byte(relabel(raw, showWord(p))))
		d := ManifestDiff{Path: p, Lines: countLines(all), Bytes: len(all)}
		text, cut := clipDiff(all)
		if inline+len(text) > diffInlineBudget {
			text, cut = "", true
		}
		d.Text = text
		inline += len(text)
		if cut {
			if outDir == "" {
				return nil, fmt.Errorf("the difference of %s is too long to show, and no directory was given for the whole of it", p)
			}
			d.Truncated = true
			d.Full = filepath.Join(outDir, fmt.Sprintf("%02d-%s.diff", len(out), strings.ReplaceAll(p, "/", "_")))
			if err := writeNewFile(d.Full, all); err != nil {
				return nil, fmt.Errorf("the whole difference of %s: %w", p, err)
			}
		}
		out = append(out, d)
	}
	return out, nil
}

// manifestAtHead returns the content of p at HEAD in hostRepo, or nil when
// HEAD holds no such file. The commands run in the user's repository, the
// trusted side, and --no-textconv keeps the content the file's own bytes.
func manifestAtHead(ctx context.Context, hostRepo, p string) ([]byte, error) {
	out, err := gitRaw(ctx, hostRepo, nil, "show", "--no-textconv", "HEAD:"+p)
	if err == nil {
		return out, nil
	}
	if _, cerr := gitRaw(ctx, hostRepo, nil, "cat-file", "-e", "HEAD:"+p); cerr != nil {
		return nil, nil
	}
	return nil, err
}

// trackedDirs is the set of directories the user's HEAD in repo tracks a file
// under: each directory on the way to a tracked file, slash-separated and
// relative to the root. An unborn HEAD tracks no file, so the set is empty and
// the answer is not an error. git runs as the difference does: in the
// repository, with no configuration of the user's read and a home directory
// of its own.
func trackedDirs(ctx context.Context, repo string) (map[string]bool, error) {
	home, err := os.MkdirTemp("", "box-git-home-")
	if err != nil {
		return nil, fmt.Errorf("a directory for git's home: %w", err)
	}
	defer os.RemoveAll(home)
	out, err := gitIsolated(ctx, repo, home, "ls-tree", "-r", "-z", "--full-tree", "--name-only", "HEAD")
	if err != nil {
		if _, herr := gitIsolated(ctx, repo, home, "rev-parse", "--verify", "--quiet", "HEAD"); herr != nil {
			return map[string]bool{}, nil
		}
		return nil, fmt.Errorf("the files HEAD tracks in %s: %w", repo, err)
	}
	tracked := map[string]bool{}
	for _, p := range strings.Split(string(out), "\x00") {
		for d := path.Dir(p); d != "." && d != "/"; d = path.Dir(d) {
			tracked[d] = true
		}
	}
	return tracked, nil
}

// gitIsolated runs git in dir with gitIsolatedEnv and home as its HOME, and
// returns its standard output. A failure names git's own message.
func gitIsolated(ctx context.Context, dir, home string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(gitIsolatedEnv(home), "HOME="+home)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git %s: %s", args[0], msg)
	}
	return out, nil
}

// noIndexDiff returns git's difference of the two contents. They are written to
// files in work, the directory git runs in: a temporary directory that is no
// repository, with no configuration of the user's read. Exit status 1 means
// the contents differ, which is the answer and not an error.
func noIndexDiff(ctx context.Context, work string, head, cur []byte) (string, error) {
	if err := os.WriteFile(filepath.Join(work, diffHead), head, 0o600); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(work, diffNew), cur, 0o600); err != nil {
		return "", err
	}
	// --text diffs a file with a NUL as text: without it git prints only
	// "Binary files ... differ" and the manifest's changes would not be shown.
	cmd := exec.CommandContext(ctx, "git", "diff", "--no-index", "--no-color", "--text", "--", diffHead, diffNew)
	cmd.Dir = work
	cmd.Env = gitIsolatedEnv(work)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	var exit *exec.ExitError
	if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1) {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git diff: %s", msg)
	}
	return string(out), nil
}

// gitIsolatedEnv is the environment for git in work: no variable that points
// git at a repository, no user or system configuration, and no repository
// above work for git to find.
func gitIsolatedEnv(work string) []string {
	env := []string{
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_CEILING_DIRECTORIES=" + filepath.Dir(work),
		"GIT_TERMINAL_PROMPT=0",
	}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	return env
}

// relabel gives the header lines of git's difference the manifest's own path:
// the two temporary names become a/<p> and b/<p>. Only the lines before the
// first hunk are headers, so no content line is rewritten.
func relabel(diff, p string) string {
	lines := strings.SplitAfter(diff, "\n")
	for i, l := range lines {
		text := strings.TrimSuffix(l, "\n")
		if strings.HasPrefix(text, "@@") {
			break
		}
		nl := l[len(text):]
		switch text {
		case "diff --git a/" + diffHead + " b/" + diffNew:
			text = "diff --git a/" + p + " b/" + p
		case "--- a/" + diffHead:
			text = "--- a/" + p
		case "+++ b/" + diffNew:
			text = "+++ b/" + p
		case "Binary files a/" + diffHead + " and b/" + diffNew + " differ":
			text = "Binary files a/" + p + " and b/" + p + " differ"
		}
		lines[i] = text + nl
	}
	return strings.Join(lines, "")
}

// showControl returns b with its control bytes shown as escapes rather than
// removed, so that the question shows what the box wrote. A newline and a tab
// stay. Every other control byte, DEL, the C1 controls, the format and
// line-separator characters (which can hide or reorder text on a screen) and
// each byte of invalid UTF-8 become \xNN, or \u{NNNN} above 0xFF. An escape
// sequence therefore shows its ESC as \x1b, with the rest as text.
func showControl(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); {
		c := b[i]
		if c < utf8.RuneSelf {
			if c == '\n' || c == '\t' || (c >= 0x20 && c != 0x7f) {
				out = append(out, c)
			} else {
				out = appendEscape(out, rune(c))
			}
			i++
			continue
		}
		r, size := utf8.DecodeRune(b[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			out = appendEscape(out, rune(c))
		case unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp):
			out = appendEscape(out, r)
		default:
			out = append(out, b[i:i+size]...)
		}
		i += size
	}
	return out
}

// appendEscape appends r as \xNN when it is at most 0xFF, and as \u{NNNN}
// otherwise.
func appendEscape(out []byte, r rune) []byte {
	if r <= 0xFF {
		return fmt.Appendf(out, `\x%02x`, r)
	}
	return fmt.Appendf(out, `\u{%04x}`, r)
}

// writeNewFile writes b to the new file name, mode 0600. It fails when name
// exists, so that one difference never overwrites another.
func writeNewFile(name string, b []byte) error {
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

// clipDiff returns the first 100 lines of b, and at most 8 KiB of them, cut
// at a line end when one falls within the limit. It reports whether b was cut.
func clipDiff(b []byte) (string, bool) {
	end := 0
	for n := 0; n < maxDiffLines && end < len(b); n++ {
		i := bytes.IndexByte(b[end:], '\n')
		if i < 0 {
			end = len(b)
		} else {
			end += i + 1
		}
	}
	if end > maxDiffBytes {
		end = maxDiffBytes
		if i := bytes.LastIndexByte(b[:end], '\n'); i >= 0 {
			end = i + 1
		}
	}
	return string(b[:end]), end < len(b)
}

// countLines is the number of lines in b, a last line with no newline included.
func countLines(b []byte) int {
	n := bytes.Count(b, []byte("\n"))
	if len(b) > 0 && b[len(b)-1] != '\n' {
		n++
	}
	return n
}
