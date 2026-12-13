package box

// This file is box_fetch's host side, as plain functions over a box's state
// directory. PrepareFetch copies what a fetch needs into a directory of its
// own, checks the entry's refusals, diffs the manifests against HEAD and
// writes the question the person is asked. RunPreparedFetch runs that fetch
// once the person has said yes: the download, the bring-back, then the
// ingest. DropFetch and DropFetches remove what was prepared. Nothing here
// starts the box's daemon or mounts the clone into a container: the
// containers come from fetchcontainers.go, and the copy, the diff and the
// bring-back from snapshot.go and bringback_fetch.go.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// fetchIDPattern is a prepared fetch's id: 16 lowercase hex digits.
var fetchIDPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

// fetchLocks holds one *sync.Mutex per state directory. A fetch of a box
// that is already running is refused, not queued.
var fetchLocks sync.Map

// FetchRequest is what box_fetch asks for.
type FetchRequest struct {
	Ecosystem string   `json:"ecosystem"`
	Dir       string   `json:"dir"` // absolute path in the box
	Add       []string `json:"add,omitempty"`
}

// FetchPrepared is what the person is asked about.
type FetchPrepared struct {
	ID        string     `json:"id"`
	Ecosystem string     `json:"ecosystem"`
	Repo      string     `json:"repo"` // RepoClone.Path holding Dir
	Dir       string     `json:"dir"`  // Dir relative to Repo, slash separated, "." for the root
	Add       []string   `json:"add,omitempty"`
	Commands  [][]string `json:"commands"`
	Hosts     []string   `json:"hosts"`
	// Diffs is not sent: Text already shows each difference, and the answer
	// line to dax would carry them twice. Nothing on the dax side reads it.
	Diffs []ManifestDiff `json:"-"`
	// SkippedManifests and SkippedMore are the snapshot's skipped directories
	// that hold a manifest (see Snap). Only the question names them, so they
	// are not sent either.
	SkippedManifests []string `json:"-"`
	SkippedMore      int      `json:"-"`
	Text             string   `json:"text"` // the question, ready to show
}

// FetchOutcome is what a prepared fetch did: how its download ended, the
// download's last output, the files brought back and the ingest's counts.
type FetchOutcome struct {
	Run     FetchRunResult `json:"run"`
	Output  string         `json:"output"` // the download's last output, control bytes shown as escapes
	Brought []FetchedFile  `json:"brought,omitempty"`
	Ingest  IngestResult   `json:"ingest"`
}

// fetchJob is what PrepareFetch leaves in out/job.json, so that
// RunPreparedFetch needs nothing else.
type fetchJob struct {
	Request FetchRequest `json:"request"`
	Repo    string       `json:"repo"`  // RepoClone.Path
	Clone   string       `json:"clone"` // RepoClone.Clone
	Dir     string       `json:"dir"`   // the request's Dir relative to Repo, "." for the root
	Snap    Snap         `json:"snap"`
}

// PrepareFetch prepares box_fetch's request req for the box whose state
// directory is stateDir, and returns what the person is asked about. The
// manifests are copied into a new directory under stateDir/fetch, the
// entry's refusals are checked on the copy, and each copied manifest is
// diffed against its HEAD in the user's repository. The fetch then waits
// for RunPreparedFetch under the returned ID. On any error the directory of
// the ID is removed.
func (c *Client) PrepareFetch(ctx context.Context, stateDir string, ecos map[string]Ecosystem, req FetchRequest) (p FetchPrepared, err error) {
	m, err := ReadManifest(stateDir)
	if err != nil {
		return FetchPrepared{}, err
	}
	e, err := fetchEcosystem(m.Box, ecos, req.Ecosystem)
	if err != nil {
		return FetchPrepared{}, err
	}
	if !path.IsAbs(req.Dir) || path.Clean(req.Dir) != req.Dir {
		return FetchPrepared{}, fmt.Errorf("box %s: dir %q: want an absolute, clean path in the box", m.Box, req.Dir)
	}
	rc, rel, err := repoOf(m, req.Dir)
	if err != nil {
		return FetchPrepared{}, fmt.Errorf("box %s: %w", m.Box, err)
	}
	tracked, err := trackedDirs(ctx, rc.Path)
	if err != nil {
		return FetchPrepared{}, fmt.Errorf("box %s: %w", m.Box, err)
	}
	if s := snapSkipped(rel, tracked); s != "" {
		if s == rel {
			return FetchPrepared{}, fmt.Errorf("box %s: dir %s is skipped by the snapshot (no file there is tracked); fetch from the project's own directory", m.Box, rel)
		}
		return FetchPrepared{}, fmt.Errorf("box %s: dir %s is inside %s, which the snapshot skips (no file there is tracked); fetch from the project's own directory", m.Box, rel, s)
	}
	// The add entries are shown and run as they are escaped here, so the
	// question and the download agree.
	var add []string
	for _, a := range req.Add {
		add = append(add, string(showControl([]byte(a))))
	}

	id, err := newFetchID()
	if err != nil {
		return FetchPrepared{}, err
	}
	if err := os.MkdirAll(filepath.Join(stateDir, "fetch"), 0o700); err != nil {
		return FetchPrepared{}, fmt.Errorf("box %s: fetch: %w", m.Box, err)
	}
	dir := fetchDir(stateDir, id)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return FetchPrepared{}, fmt.Errorf("box %s: fetch: %w", m.Box, err)
	}
	defer func() {
		if err != nil {
			if rerr := os.RemoveAll(dir); rerr != nil {
				err = errors.Join(err, rerr)
			}
		}
	}()
	scratch := filepath.Join(dir, "scratch")
	staging := filepath.Join(dir, "staging")
	out := filepath.Join(dir, "out")
	for _, d := range []string{scratch, staging, out} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return FetchPrepared{}, fmt.Errorf("box %s: fetch: %w", m.Box, err)
		}
	}

	snap, err := Snapshot(rc.Clone, rel, *e.Fetch, scratch, fetchSkips(m, rc), tracked)
	if err != nil {
		return FetchPrepared{}, fmt.Errorf("box %s: %w", m.Box, err)
	}
	commands := e.Fetch.Commands(add)
	if len(commands) == 0 {
		return FetchPrepared{}, fmt.Errorf("box %s: no command of %s runs with add %q", m.Box, req.Ecosystem, add)
	}
	diffs, err := ManifestDiffs(ctx, rc.Path, snap, scratch, out)
	if err != nil {
		return FetchPrepared{}, fmt.Errorf("box %s: %w", m.Box, err)
	}
	for _, cache := range e.Caches {
		if err := os.Mkdir(filepath.Join(staging, cache.Name), 0o700); err != nil {
			return FetchPrepared{}, fmt.Errorf("box %s: fetch: %w", m.Box, err)
		}
	}

	data, err := json.MarshalIndent(fetchJob{
		Request: FetchRequest{Ecosystem: req.Ecosystem, Dir: req.Dir, Add: add},
		Repo:    rc.Path,
		Clone:   rc.Clone,
		Dir:     rel,
		Snap:    snap,
	}, "", "  ")
	if err != nil {
		return FetchPrepared{}, fmt.Errorf("box %s: fetch job: %w", m.Box, err)
	}
	if err := writeFileAtomic(filepath.Join(out, "job.json"), append(data, '\n')); err != nil {
		return FetchPrepared{}, fmt.Errorf("box %s: fetch job: %w", m.Box, err)
	}

	p = FetchPrepared{
		ID:        id,
		Ecosystem: req.Ecosystem,
		Repo:      rc.Path,
		Dir:       rel,
		Add:       add,
		Commands:  commands,
		Hosts:     slices.Clone(e.Fetch.Hosts),
		Diffs:     diffs,

		SkippedManifests: snap.SkippedManifests,
		SkippedMore:      snap.SkippedMore,
	}
	p.Text = fetchQuestion(p)
	return p, nil
}

// RunPreparedFetch runs the prepared fetch id of the box whose state
// directory is stateDir, once: the download in its container, then, when
// every command ran, the bring-back into the clone and the ingest of the
// caches. A failed command is a result with no bring-back and no ingest. The
// bring-back is all or nothing; when the ingest fails the manifests have come
// back and the error says so. The fetch's directory is removed whatever
// happened. A second fetch of the same box while one runs is refused.
func (c *Client) RunPreparedFetch(ctx context.Context, stateDir string, ecos map[string]Ecosystem, id string) (out FetchOutcome, err error) {
	if !fetchIDPattern.MatchString(id) {
		return FetchOutcome{}, fmt.Errorf("box: fetch id %q: want 16 lowercase hex digits", id)
	}
	dir := fetchDir(stateDir, id)
	data, err := os.ReadFile(filepath.Join(dir, "out", "job.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return FetchOutcome{}, fmt.Errorf("box: no prepared fetch %s (it ran, was dropped, or the box was finished)", id)
	}
	if err != nil {
		return FetchOutcome{}, fmt.Errorf("box: fetch %s: %w", id, err)
	}
	var job fetchJob
	if err := json.Unmarshal(data, &job); err != nil {
		return FetchOutcome{}, fmt.Errorf("box: fetch %s: its job: %w", id, err)
	}
	m, err := ReadManifest(stateDir)
	if err != nil {
		return FetchOutcome{}, err
	}
	e, err := fetchEcosystem(m.Box, ecos, job.Request.Ecosystem)
	if err != nil {
		return FetchOutcome{}, err
	}
	if len(e.Fetch.Ingest) > 0 {
		return FetchOutcome{}, fmt.Errorf("box %s: fetch.ingest commands are not supported yet", m.Box)
	}

	mu := fetchLock(stateDir)
	if !mu.TryLock() {
		return FetchOutcome{}, fmt.Errorf("box %s: a fetch of this box is already running", m.Box)
	}
	defer mu.Unlock()
	// A call that read the job while another ran it finds it gone now.
	if _, err := os.Stat(filepath.Join(dir, "out", "job.json")); err != nil {
		return FetchOutcome{}, fmt.Errorf("box: no prepared fetch %s (it ran, was dropped, or the box was finished)", id)
	}
	// Registered after the unlock, so it runs before it: a second call cannot
	// find the job still there once the lock is free.
	defer func() {
		if derr := DropFetch(stateDir, id); derr != nil {
			err = errors.Join(err, derr)
		}
	}()

	scratch := filepath.Join(dir, "scratch")
	staging := filepath.Join(dir, "staging")
	outDir := filepath.Join(dir, "out")
	dl, err := c.RunDownload(ctx, Download{
		Manifest: m,
		Scratch:  scratch,
		Staging:  staging,
		Out:      outDir,
		Dir:      job.Dir,
		Fetch:    *e.Fetch,
		Add:      job.Request.Add,
	})
	out = FetchOutcome{Run: dl.Run, Output: string(showControl(dl.Output))}
	if err != nil {
		return out, err
	}
	if out.Run.Failed != "" {
		return out, nil
	}
	// A cancelled fetch writes nothing more: no bring-back and no ingest.
	if err := ctx.Err(); err != nil {
		return out, fmt.Errorf("fetch %s cancelled before the bring-back: %w", id, err)
	}

	brought, err := BringBack(job.Snap, *e.Fetch, scratch)
	out.Brought = brought
	if err != nil {
		return out, fmt.Errorf("bring back: %w", err)
	}

	replace := map[string][]string{}
	for _, cache := range e.Caches {
		replace[cache.Name] = cache.Replace
	}
	if err := ctx.Err(); err != nil {
		return out, fmt.Errorf("fetch %s cancelled before the ingest: %w", id, err)
	}
	ing, err := c.RunIngest(ctx, IngestRun{
		Manifest: m,
		Eco:      job.Request.Ecosystem,
		Staging:  staging,
		Out:      outDir,
		Replace:  replace,
	})
	out.Ingest = ing
	if err != nil {
		err = fmt.Errorf("ingest: the manifests came back, but the caches were not filled: %w", err)
	}
	// The ingest container carries the fetch's label, and a cancelled ingest
	// leaves it behind, so the clean-up runs whatever the ingest did.
	if _, derr := c.downFetch(context.WithoutCancel(ctx), m.Box); derr != nil {
		err = errors.Join(err, fmt.Errorf("box %s: fetch cleanup: %w", m.Box, derr))
	}
	return out, err
}

// DropFetch removes the prepared fetch id of the state directory stateDir. A
// fetch that is already gone is no error.
func DropFetch(stateDir, id string) error {
	if !fetchIDPattern.MatchString(id) {
		return fmt.Errorf("box: fetch id %q: want 16 lowercase hex digits", id)
	}
	if err := removeAllWritable(fetchDir(stateDir, id)); err != nil {
		return fmt.Errorf("box: fetch %s: %w", id, err)
	}
	return nil
}

// DropFetches removes every prepared fetch of the state directory stateDir.
func DropFetches(stateDir string) error {
	if err := removeAllWritable(filepath.Join(stateDir, "fetch")); err != nil {
		return fmt.Errorf("box: fetches: %w", err)
	}
	return nil
}

// removeAllWritable removes dir and everything under it, as os.RemoveAll
// does, after giving its owner full access to every directory under it. A
// package manager may leave read-only directories in a staging cache (Go's
// module cache is one), whose entries os.RemoveAll alone cannot remove. Links
// are not followed, and a directory that cannot be made writable is left for
// os.RemoveAll to report.
func removeAllWritable(dir string) error {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if fi, err := d.Info(); err == nil && fi.Mode().Perm()&0o700 != 0o700 {
			_ = os.Chmod(p, fi.Mode().Perm()|0o700)
		}
		return nil
	})
	return os.RemoveAll(dir)
}

// fetchDir is the directory of the prepared fetch id in stateDir.
func fetchDir(stateDir, id string) string {
	return filepath.Join(stateDir, "fetch", id)
}

// fetchLock is the lock that keeps one box's fetches apart, by its state
// directory.
func fetchLock(stateDir string) *sync.Mutex {
	mu, _ := fetchLocks.LoadOrStore(filepath.Clean(stateDir), &sync.Mutex{})
	return mu.(*sync.Mutex)
}

// newFetchID is a new prepared fetch's id: 16 lowercase hex digits.
func newFetchID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// fetchEcosystem is the ecosystem name's entry, when it exists and has a fetch
// section. Otherwise the error names the ecosystems that can fetch.
func fetchEcosystem(box string, ecos map[string]Ecosystem, name string) (Ecosystem, error) {
	if e, ok := ecos[name]; ok && e.Fetch != nil {
		return e, nil
	}
	var can []string
	for _, n := range sortedNames(ecos) {
		if ecos[n].Fetch != nil {
			can = append(can, n)
		}
	}
	list := "none"
	if len(can) > 0 {
		list = strings.Join(can, ", ")
	}
	return Ecosystem{}, fmt.Errorf("box %s: no ecosystem %q can fetch; the ecosystems that can: %s", box, name, list)
}

// repoOf is the repository clone of the manifest m that holds dir, an
// absolute clean path in the box: the one whose path is the longest prefix of
// dir on a path boundary. rel is dir relative to that path, "." for the root.
func repoOf(m Manifest, dir string) (RepoClone, string, error) {
	best := -1
	for i, rc := range m.Repos {
		if withinPath(dir, rc.Path) && (best < 0 || len(rc.Path) > len(m.Repos[best].Path)) {
			best = i
		}
	}
	if best < 0 {
		return RepoClone{}, "", fmt.Errorf("dir %s is in no repository the box cloned", dir)
	}
	rc := m.Repos[best]
	if dir == rc.Path {
		return rc, ".", nil
	}
	return rc, relUnder(dir, rc.Path), nil
}

// fetchSkips is what a fetch's walk of rc's clone does not enter: each mount
// target strictly under rc's path, and each other repository's path strictly
// under it, relative to rc's path, sorted and without repeats.
func fetchSkips(m Manifest, rc RepoClone) []string {
	var skip []string
	for _, mt := range m.Mounts {
		if strictlyWithin(mt.Target, rc.Path) {
			skip = append(skip, relUnder(mt.Target, rc.Path))
		}
	}
	for _, other := range m.Repos {
		if strictlyWithin(other.Path, rc.Path) {
			skip = append(skip, relUnder(other.Path, rc.Path))
		}
	}
	slices.Sort(skip)
	return slices.Compact(skip)
}

// withinPath reports whether p is under, or is, the path under, on a path
// boundary: /a/b is within /a, and /a/bc is not.
func withinPath(p, under string) bool {
	return p == under || strings.HasPrefix(p, strings.TrimSuffix(under, "/")+"/")
}

// strictlyWithin is withinPath for a p other than under itself.
func strictlyWithin(p, under string) bool {
	return p != under && withinPath(p, under)
}

// relUnder is p relative to under, for p under it; the caller checks that.
func relUnder(p, under string) string {
	return strings.TrimPrefix(p, strings.TrimSuffix(under, "/")+"/")
}

// fetchQuestion is the question a prepared fetch asks the person: what runs,
// with which network and manifests, the difference from HEAD of each manifest
// it sends, and that whatever the box wrote into them leaves this machine. A
// difference cut to its first lines says where the whole of it is written.
// Every word the question shows is written by showWord, so that none of them
// can pass for a line of the question.
func fetchQuestion(p FetchPrepared) string {
	var b strings.Builder
	where := p.Repo
	if p.Dir != "." {
		where += "/" + p.Dir
	}
	fmt.Fprintf(&b, "Fetch %s packages for %s?\n", p.Ecosystem, showWord(where))
	fmt.Fprintf(&b, "It runs, with network to %s, holding only these manifests:\n", strings.Join(p.Hosts, ", "))
	for _, cmd := range p.Commands {
		words := make([]string, len(cmd))
		for i, w := range cmd {
			words[i] = showWord(w)
		}
		fmt.Fprintf(&b, "  $ %s\n", strings.Join(words, " "))
	}
	if n := len(p.SkippedManifests) + p.SkippedMore; n > 0 {
		noun := "directories"
		if n == 1 {
			noun = "directory"
		}
		fmt.Fprintf(&b, "Left out: %d %s with a manifest that your HEAD does not track (the snapshot skips build, vendor and the like unless tracked); commit them to fetch for them:\n", n, noun)
		for _, d := range p.SkippedManifests {
			fmt.Fprintf(&b, "  %s\n", showWord(d))
		}
		if p.SkippedMore > 0 {
			fmt.Fprintf(&b, "  and %d more\n", p.SkippedMore)
		}
	}
	if !slices.ContainsFunc(p.Diffs, func(d ManifestDiff) bool { return d.Lines > 0 }) {
		b.WriteString("No manifest differs from HEAD.\n")
	} else {
		b.WriteString("Changes from HEAD the fetch sends:\n")
		// A difference past the fetch's inline budget, or cut to its own size, is
		// Truncated: the line counts those among the differences, and a manifest
		// that is unchanged is no difference.
		var changed, cut int
		for _, d := range p.Diffs {
			if d.Lines > 0 {
				changed++
			}
			if d.Truncated {
				cut++
			}
		}
		if cut > 0 {
			fmt.Fprintf(&b, "%d of %d differences are cut or not shown inline; their whole differences are in the files named below.\n", cut, changed)
		}
		for _, d := range p.Diffs {
			switch {
			case d.Lines == 0:
				fmt.Fprintf(&b, "--- %s (same as HEAD)\n", showWord(d.Path))
			case d.Truncated:
				fmt.Fprintf(&b, "--- %s (cut; whole difference in %s)\n", showWord(d.Path), showWord(d.Full))
				// A difference past the fetch's inline budget has no Text, and
				// then its header line is all it shows.
				if d.Text != "" {
					b.WriteString(strings.TrimSuffix(d.Text, "\n") + "\n")
				}
			default:
				fmt.Fprintf(&b, "--- %s (%d lines)\n", showWord(d.Path), d.Lines)
				b.WriteString(strings.TrimSuffix(d.Text, "\n") + "\n")
			}
		}
	}
	b.WriteString("Anything the box wrote into these manifests leaves this machine.\n")
	return b.String()
}

// showWord is a word as the question shows it: as it is, unless it is empty
// or holds a space, a quote, a backslash or a character that is not printable
// (a control, or a format character that can hide or reorder text), or is not
// valid UTF-8. Such a word is quoted, so that it reads as one word on one line.
func showWord(s string) string {
	if s == "" || !utf8.ValidString(s) || strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || r == '"' || r == '\\' || !unicode.IsPrint(r)
	}) {
		return strconv.Quote(s)
	}
	return s
}
