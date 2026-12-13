package box

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// writeTree makes a new clone directory holding files.
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	writeFiles(t, root, files)
	return root
}

// snapOf takes a snapshot of a new clone of files, into a new empty scratch.
func snapOf(t *testing.T, files map[string]string, dir string, f Fetch, skip ...string) (Snap, string, error) {
	t.Helper()
	root := writeTree(t, files)
	scratch := t.TempDir()
	snap, err := Snapshot(root, dir, f, scratch, skip)
	return snap, scratch, err
}

// scratchFiles returns each regular file under dir, by its slash-separated
// path, with its content.
func scratchFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	got := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		got[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// sum is the sha256 hex of s, as a snapshot records a copied file.
func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// wantSums is the Files a snapshot should record for files whose contents are want.
func wantSums(want map[string]string) map[string]string {
	out := map[string]string{}
	for p, body := range want {
		out[p] = sum(body)
	}
	return out
}

func TestSnapshotCopiesManifests(t *testing.T) {
	files := map[string]string{
		"go.mod":          "module a\n",
		"go.sum":          "lock\n",
		"sub/go.mod":      "module b\n",
		"sub/main.go":     "package b\n",
		"sub/deep/go.mod": "module c\n",
	}
	for _, tc := range []struct {
		name      string
		manifests []string
		want      map[string]string
	}{
		{"a root file only", []string{"go.mod"}, map[string]string{"go.mod": "module a\n"}},
		{"any depth", []string{"**/go.mod"}, map[string]string{
			"go.mod":          "module a\n",
			"sub/go.mod":      "module b\n",
			"sub/deep/go.mod": "module c\n",
		}},
		{"two names", []string{"go.mod", "go.sum"}, map[string]string{
			"go.mod": "module a\n",
			"go.sum": "lock\n",
		}},
		{"no manifest present", []string{"Cargo.toml"}, map[string]string{}},
	} {
		snap, scratch, err := snapOf(t, files, ".", Fetch{Manifests: tc.manifests})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if !maps.Equal(snap.Files, wantSums(tc.want)) {
			t.Errorf("%s: Files = %v, want %v", tc.name, snap.Files, wantSums(tc.want))
		}
		if got := scratchFiles(t, scratch); !maps.Equal(got, tc.want) {
			t.Errorf("%s: scratch holds %v, want %v", tc.name, got, tc.want)
		}
		if snap.Dir != "." {
			t.Errorf("%s: Dir = %q, want \".\"", tc.name, snap.Dir)
		}
	}
}

func TestSnapshotDepth(t *testing.T) {
	for _, tc := range []struct {
		rel    string
		copied bool
	}{
		{"go.mod", true},
		{"d1/d2/d3/d4/d5/go.mod", true},
		{"d1/d2/d3/d4/d5/d6/go.mod", false},
	} {
		snap, _, err := snapOf(t, map[string]string{tc.rel: "module x\n"}, ".", Fetch{Manifests: []string{"**/go.mod"}})
		if err != nil {
			t.Fatalf("%s: %v", tc.rel, err)
		}
		if _, ok := snap.Files[tc.rel]; ok != tc.copied {
			t.Errorf("%s: copied = %v, want %v", tc.rel, ok, tc.copied)
		}
	}
}

func TestSnapshotSkips(t *testing.T) {
	files := map[string]string{
		"go.mod":                "a",
		"keep/go.mod":           "b",
		"vendor/go.mod":         "c",
		"node_modules/x/go.mod": "d",
		".git/go.mod":           "e",
	}
	for _, tc := range []struct {
		name string
		skip []string
		want []string
	}{
		{"nothing skipped", nil, []string{"go.mod", "keep/go.mod", "node_modules/x/go.mod", "vendor/go.mod"}},
		{"a directory skipped", []string{"vendor"}, []string{"go.mod", "keep/go.mod", "node_modules/x/go.mod"}},
		{"two directories skipped", []string{"vendor", "node_modules"}, []string{"go.mod", "keep/go.mod"}},
		{"a skip path cleaned", []string{"./vendor/"}, []string{"go.mod", "keep/go.mod", "node_modules/x/go.mod"}},
		{"a nested path skipped", []string{"node_modules/x"}, []string{"go.mod", "keep/go.mod", "vendor/go.mod"}},
	} {
		snap, _, err := snapOf(t, files, ".", Fetch{Manifests: []string{"**/go.mod"}}, tc.skip...)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		got := slices.Sorted(maps.Keys(snap.Files))
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: copied %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestSnapshotNestedRepositoryIsNotWalked(t *testing.T) {
	files := map[string]string{
		"go.mod":              "a",
		"lib/.git":            "gitdir: ../elsewhere\n",
		"lib/go.mod":          "b",
		"lib/sub/go.mod":      "c",
		"app/.git/HEAD":       "ref: refs/heads/main\n",
		"app/go.mod":          "d",
		"app/deep/go.mod":     "e",
		"plain/deeper/go.mod": "f",
	}
	snap, _, err := snapOf(t, files, ".", Fetch{Manifests: []string{"**/go.mod"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"go.mod", "plain/deeper/go.mod"}
	if got := slices.Sorted(maps.Keys(snap.Files)); !slices.Equal(got, want) {
		t.Errorf("copied %v, want %v", got, want)
	}
}

func TestSnapshotNeverFollowsLinks(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := writeTree(t, map[string]string{
		"go.mod":        "module a\n",
		"sub/go.mod":    "module b\n",
		"tool/keep.txt": "x",
	})
	links := []struct{ name, target string }{
		{"tool/go.mod", outside},        // a manifest that is a link out of the clone
		{"linked", "sub"},               // a directory link to a directory with a manifest
		{"tool/linked.go", "../go.mod"}, // a link inside the clone to a manifest
	}
	for _, l := range links {
		if err := os.Symlink(l.target, filepath.Join(root, filepath.FromSlash(l.name))); err != nil {
			t.Skipf("no symlinks: %v", err)
		}
	}
	scratch := t.TempDir()
	snap, err := Snapshot(root, ".", Fetch{Manifests: []string{"**/go.mod"}}, scratch, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"go.mod": "module a\n", "sub/go.mod": "module b\n"}
	if !maps.Equal(snap.Files, wantSums(want)) {
		t.Errorf("Files = %v, want %v", snap.Files, wantSums(want))
	}
	if got := scratchFiles(t, scratch); !maps.Equal(got, want) {
		t.Errorf("scratch holds %v, want %v", got, want)
	}
}

func TestSnapshotDoesNotBlockOnAFIFO(t *testing.T) {
	mkfifo, err := exec.LookPath("mkfifo")
	if err != nil {
		t.Skip("no mkfifo")
	}
	root := writeTree(t, map[string]string{"keep.txt": "x"})
	if out, err := exec.Command(mkfifo, filepath.Join(root, "go.mod")).CombinedOutput(); err != nil {
		t.Skipf("mkfifo: %v: %s", err, out)
	}
	scratch := t.TempDir()
	type result struct {
		snap Snap
		err  error
	}
	done := make(chan result, 1)
	go func() {
		snap, err := Snapshot(root, ".", Fetch{Manifests: []string{"go.mod"}, Stubs: []string{"**/*.mod"}}, scratch, nil)
		done <- result{snap, err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatal(r.err)
		}
		if len(r.snap.Files) != 0 || len(r.snap.Stubs) != 0 {
			t.Errorf("copied %v and stubbed %v a FIFO", r.snap.Files, r.snap.Stubs)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the snapshot blocked on a FIFO")
	}
	if got := scratchFiles(t, scratch); len(got) != 0 {
		t.Errorf("scratch holds %v after a FIFO", got)
	}
}

func TestSnapshotFileLimit(t *testing.T) {
	saved := snapFileLimit
	t.Cleanup(func() { snapFileLimit = saved })
	for _, tc := range []struct {
		name    string
		size    int
		limit   int64
		wantErr string
	}{
		{"at the limit", 10, 10, ""},
		{"over the limit", 11, 10, "go.mod is larger than 10 bytes"},
	} {
		snapFileLimit = tc.limit
		_, _, err := snapOf(t, map[string]string{"go.mod": strings.Repeat("x", tc.size)}, ".", Fetch{Manifests: []string{"go.mod"}})
		switch {
		case tc.wantErr == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
			t.Errorf("%s: err = %v, want one naming %q", tc.name, err, tc.wantErr)
		}
	}
}

func TestSnapshotWalkLimit(t *testing.T) {
	saved := snapWalkLimit
	t.Cleanup(func() { snapWalkLimit = saved })
	files := map[string]string{"a.txt": "a", "b.txt": "b", "go.mod": "m"}
	for _, tc := range []struct {
		name    string
		limit   int
		wantErr bool
	}{
		{"as many entries as the limit", 3, false},
		{"one entry over the limit", 2, true},
	} {
		snapWalkLimit = tc.limit
		_, _, err := snapOf(t, files, ".", Fetch{Manifests: []string{"go.mod"}})
		if (err != nil) != tc.wantErr {
			t.Errorf("%s: err = %v", tc.name, err)
		}
		if err != nil && !strings.Contains(err.Error(), "more than 2 entries") {
			t.Errorf("%s: err = %v, want one naming the limit", tc.name, err)
		}
	}
}

func TestSnapshotStubs(t *testing.T) {
	files := map[string]string{
		"Cargo.toml":    "[package]\n",
		"src/lib.rs":    "pub fn x() {}\n",
		"benches/b.rs":  "bench\n",
		"README.md":     "hi\n",
		"src/notes.txt": "n\n",
	}
	for _, tc := range []struct {
		name      string
		manifests []string
		stubs     []string
		copied    map[string]string
		stubbed   []string
	}{
		{
			name:      "cargo's sources are empty",
			manifests: []string{"Cargo.toml"},
			stubs:     []string{"**/*.rs"},
			copied:    map[string]string{"Cargo.toml": "[package]\n"},
			stubbed:   []string{"benches/b.rs", "src/lib.rs"},
		},
		{
			name:      "a manifest matched by a stub is copied, not stubbed",
			manifests: []string{"Cargo.toml"},
			stubs:     []string{"**/*.toml"},
			copied:    map[string]string{"Cargo.toml": "[package]\n"},
		},
		{
			name:      "no stubs",
			manifests: []string{"Cargo.toml"},
			copied:    map[string]string{"Cargo.toml": "[package]\n"},
		},
		{
			name:      "a stub without **/ matches nothing",
			manifests: []string{"Cargo.toml"},
			stubs:     []string{"*.rs"},
			copied:    map[string]string{"Cargo.toml": "[package]\n"},
		},
	} {
		snap, scratch, err := snapOf(t, files, ".", Fetch{Manifests: tc.manifests, Stubs: tc.stubs})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if !slices.Equal(snap.Stubs, tc.stubbed) {
			t.Errorf("%s: Stubs = %v, want %v", tc.name, snap.Stubs, tc.stubbed)
		}
		want := maps.Clone(tc.copied)
		for _, p := range tc.stubbed {
			want[p] = ""
		}
		if got := scratchFiles(t, scratch); !maps.Equal(got, want) {
			t.Errorf("%s: scratch holds %v, want %v", tc.name, got, want)
		}
	}
}

func TestSnapshotRefusals(t *testing.T) {
	for _, tc := range []struct {
		name    string
		files   map[string]string
		fetch   Fetch
		wantErr string
	}{
		{
			name:    "pnpm's pnpmfile is present",
			files:   map[string]string{"package.json": "{}", ".pnpmfile.cjs": "module.exports = {}"},
			fetch:   Fetch{Manifests: []string{"package.json"}, Refuse: Refusal{Exists: []string{".pnpmfile.cjs"}}},
			wantErr: ".pnpmfile.cjs is present, which this ecosystem refuses",
		},
		{
			name:    "a refused file at depth is present",
			files:   map[string]string{"package.json": "{}", "pkg/.pnpmfile.cjs": "x"},
			fetch:   Fetch{Manifests: []string{"package.json"}, Refuse: Refusal{Exists: []string{"**/.pnpmfile.cjs"}}},
			wantErr: "pkg/.pnpmfile.cjs is present",
		},
		{
			name:  "no refused file",
			files: map[string]string{"package.json": "{}"},
			fetch: Fetch{Manifests: []string{"package.json"}, Refuse: Refusal{Exists: []string{".pnpmfile.cjs"}}},
		},
		{
			name:    "a manifest holds a refused string",
			files:   map[string]string{"pnpm-workspace.yaml": "packages:\n  - a\npnpmfile: ./x.js\n"},
			fetch:   Fetch{Manifests: []string{"pnpm-workspace.yaml"}, Refuse: Refusal{Contains: map[string][]string{"pnpm-workspace.yaml": {"pnpmfile", "configDependencies"}}}},
			wantErr: `pnpm-workspace.yaml contains "pnpmfile"`,
		},
		{
			name:  "a manifest holds no refused string",
			files: map[string]string{"pnpm-workspace.yaml": "packages:\n  - a\n"},
			fetch: Fetch{Manifests: []string{"pnpm-workspace.yaml"}, Refuse: Refusal{Contains: map[string][]string{"pnpm-workspace.yaml": {"pnpmfile"}}}},
		},
		{
			name:  "a file that is not copied is not searched",
			files: map[string]string{"package.json": "{}", "pnpm-workspace.yaml": "pnpmfile: x\n"},
			fetch: Fetch{Manifests: []string{"package.json"}, Refuse: Refusal{Contains: map[string][]string{"pnpm-workspace.yaml": {"pnpmfile"}}}},
		},
	} {
		_, _, err := snapOf(t, tc.files, ".", tc.fetch)
		switch {
		case tc.wantErr == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
			t.Errorf("%s: err = %v, want one naming %q", tc.name, err, tc.wantErr)
		}
	}
}

func TestSnapshotDir(t *testing.T) {
	files := map[string]string{
		"sub/go.mod": "module s\n",
		"file.txt":   "x",
	}
	for _, tc := range []struct {
		name    string
		dir     string
		wantDir string
		wantErr string
		copied  []string
	}{
		{name: "a directory", dir: "sub", wantDir: "sub", copied: []string{"sub/go.mod"}},
		{name: "the root by empty name", dir: "", wantDir: ".", copied: []string{"sub/go.mod"}},
		{name: "the root by dot", dir: ".", wantDir: ".", copied: []string{"sub/go.mod"}},
		{name: "a dot-dot element", dir: "sub/../sub", wantErr: "no .. in a directory"},
		{name: "an absolute path", dir: "/etc", wantErr: "relative to the repository's root"},
		{name: "a link", dir: "linked", wantErr: "not a file or a link"},
		{name: "a file", dir: "file.txt", wantErr: "not a file or a link"},
		{name: "a missing directory", dir: "missing", wantErr: `dir "missing"`},
	} {
		root := writeTree(t, files)
		if err := os.Symlink("sub", filepath.Join(root, "linked")); err != nil {
			t.Skipf("no symlinks: %v", err)
		}
		scratch := t.TempDir()
		snap, err := Snapshot(root, tc.dir, Fetch{Manifests: []string{"**/go.mod"}}, scratch, nil)
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("%s: err = %v, want one naming %q", tc.name, err, tc.wantErr)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if snap.Dir != tc.wantDir {
			t.Errorf("%s: Dir = %q, want %q", tc.name, snap.Dir, tc.wantDir)
		}
		if got := slices.Sorted(maps.Keys(snap.Files)); !slices.Equal(got, tc.copied) {
			t.Errorf("%s: copied %v, want %v", tc.name, got, tc.copied)
		}
	}
}

func TestSnapshotScratch(t *testing.T) {
	for _, tc := range []struct {
		name    string
		scratch func(t *testing.T) string
		wantErr string
	}{
		{
			name:    "an empty scratch",
			scratch: func(t *testing.T) string { return t.TempDir() },
		},
		{
			name: "a scratch that holds a file",
			scratch: func(t *testing.T) string {
				d := t.TempDir()
				writeFiles(t, d, map[string]string{"old.txt": "x"})
				return d
			},
			wantErr: "is not empty",
		},
		{
			name:    "a scratch that does not exist",
			scratch: func(t *testing.T) string { return filepath.Join(t.TempDir(), "missing") },
			wantErr: "the scratch directory",
		},
	} {
		root := writeTree(t, map[string]string{"go.mod": "module a\n"})
		_, err := Snapshot(root, ".", Fetch{Manifests: []string{"go.mod"}}, tc.scratch(t), nil)
		switch {
		case tc.wantErr == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
			t.Errorf("%s: err = %v, want one naming %q", tc.name, err, tc.wantErr)
		}
	}
}

// hostRepo is a repository of the user's with go.mod and big.txt committed at
// HEAD, for the manifest differences.
func hostRepo(t *testing.T) string {
	t.Helper()
	gitEnv(t)
	repo := t.TempDir()
	var big strings.Builder
	for i := 1; i <= 300; i++ {
		big.WriteString("line " + strconv.Itoa(i) + "\n")
	}
	writeFiles(t, repo, map[string]string{"go.mod": "module a\n", "big.txt": big.String()})
	gitRun(t, repo, "init", "-q")
	gitRun(t, repo, "add", "-A")
	gitRun(t, repo, "commit", "-q", "-m", "base")
	return repo
}

// diffOf runs ManifestDiffs for the one file, with its scratch copy holding
// content, and returns that file's difference and the output directory.
func diffOf(t *testing.T, repo, file, content string) (ManifestDiff, string) {
	t.Helper()
	scratch := t.TempDir()
	writeFiles(t, scratch, map[string]string{file: content})
	out := t.TempDir()
	diffs, err := ManifestDiffs(context.Background(), repo, Snap{Files: map[string]string{file: ""}}, scratch, out)
	if err != nil {
		t.Fatal(err)
	}
	if len(diffs) != 1 || diffs[0].Path != file {
		t.Fatalf("ManifestDiffs = %+v, want one for %s", diffs, file)
	}
	return diffs[0], out
}

func TestManifestDiffs(t *testing.T) {
	repo := hostRepo(t)
	for _, tc := range []struct {
		name     string
		file     string
		content  string
		contains []string
		absent   []string
		empty    bool
	}{
		{name: "an unchanged file has no text", file: "go.mod", content: "module a\n", empty: true},
		{
			name:     "a changed go.mod",
			file:     "go.mod",
			content:  "module b\n",
			contains: []string{"--- a/go.mod\n+++ b/go.mod\n", "-module a\n", "+module b\n"},
			absent:   []string{"box-diff", "/tmp"},
		},
		{
			name:     "a file HEAD does not hold is a whole-file difference",
			file:     "new.txt",
			content:  "hello\nworld\n",
			contains: []string{"+++ b/new.txt\n", "+hello\n", "+world\n"},
			absent:   []string{"a/head"},
		},
		{
			name:     "an escape sequence is stripped",
			file:     "go.mod",
			content:  "module \x1b[31mred\x1b[0m\x07\n",
			contains: []string{"+module red\n"},
			absent:   []string{"\x1b", "\x07"},
		},
	} {
		d, _ := diffOf(t, repo, tc.file, tc.content)
		if tc.empty {
			if d.Text != "" || d.Lines != 0 || d.Bytes != 0 || d.Truncated {
				t.Errorf("%s: %+v, want no difference", tc.name, d)
			}
			continue
		}
		for _, s := range tc.contains {
			if !strings.Contains(d.Text, s) {
				t.Errorf("%s: Text lacks %q:\n%s", tc.name, s, d.Text)
			}
		}
		for _, s := range tc.absent {
			if strings.Contains(d.Text, s) {
				t.Errorf("%s: Text holds %q:\n%s", tc.name, s, d.Text)
			}
		}
		if d.Truncated || d.Full != "" {
			t.Errorf("%s: Truncated %v, Full %q, want neither", tc.name, d.Truncated, d.Full)
		}
	}
}

func TestManifestDiffsTruncatesALongDifference(t *testing.T) {
	repo := hostRepo(t)
	var changed strings.Builder
	for i := 1; i <= 300; i++ {
		changed.WriteString("changed " + strconv.Itoa(i) + "\n")
	}
	d, out := diffOf(t, repo, "big.txt", changed.String())
	if !d.Truncated {
		t.Fatal("a 300-line change was not truncated")
	}
	if n := strings.Count(d.Text, "\n"); n > 100 || len(d.Text) > 8<<10 {
		t.Errorf("Text is %d lines and %d bytes, want at most 100 lines and 8 KiB", n, len(d.Text))
	}
	if d.Lines <= 300 {
		t.Errorf("Lines = %d, want the whole difference's count", d.Lines)
	}
	wantFull := filepath.Join(out, "big.txt.diff")
	if d.Full != wantFull {
		t.Fatalf("Full = %q, want %q", d.Full, wantFull)
	}
	full, err := os.ReadFile(d.Full)
	if err != nil {
		t.Fatal(err)
	}
	if got := countLines(full); got != d.Lines || len(full) != d.Bytes {
		t.Errorf("the whole difference is %d lines and %d bytes, want %d and %d", got, len(full), d.Lines, d.Bytes)
	}
	if !strings.Contains(string(full), "+changed 300\n") || !strings.Contains(string(full), "--- a/big.txt\n+++ b/big.txt\n") {
		t.Errorf("the whole difference lacks its last line or its headers:\n%.200s", full)
	}
	if !strings.HasPrefix(d.Text, "diff --git a/big.txt b/big.txt\n") || !strings.Contains(d.Text, "--- a/big.txt\n+++ b/big.txt\n") {
		t.Errorf("Text does not start with the headers:\n%.200s", d.Text)
	}
	info, err := os.Stat(d.Full)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("the whole difference's mode is %v, want 0600", info.Mode().Perm())
	}
}

// TestStripControl is the control stripping on its own, with each sequence
// kind and the bytes that must stay.
func TestStripControl(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"\x1b[31mred\x1b[0m", "red"},
		{"\x1b[1;2Hx", "x"},
		{"\x1bcreset", "reset"},
		{"a\x07b\x08c\x7fd", "abcd"},
		{"tab\tand\nnewline\n", "tab\tand\nnewline\n"},
		{"esc at end\x1b", "esc at end"},
		{"\x1b[\nkept", "\nkept"},
	} {
		if got := string(stripControl([]byte(tc.in))); got != tc.want {
			t.Errorf("stripControl(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
