package box

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// treeFile is one entry of a test tree: a regular file with its body, a
// directory, or a link to target, where {out} in a target is the test's
// outside directory. mode and mtime, when not zero, are set after the entry
// is made.
type treeFile struct {
	body  string
	link  string
	dir   bool
	mode  fs.FileMode
	mtime time.Time
}

// makeTree makes the entries of files under root, each parent made first.
func makeTree(t *testing.T, root string, files map[string]treeFile, out string) {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, rel := range slices.Sorted(maps.Keys(files)) {
		f := files[rel]
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		var err error
		switch {
		case f.dir:
			err = os.MkdirAll(p, 0o755)
		case f.link != "":
			err = os.Symlink(strings.ReplaceAll(f.link, "{out}", out), p)
		default:
			err = os.WriteFile(p, []byte(f.body), 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
		if f.mode != 0 {
			if err := os.Chmod(p, f.mode); err != nil {
				t.Fatal(err)
			}
		}
		if !f.mtime.IsZero() {
			if err := os.Chtimes(p, f.mtime, f.mtime); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// treeOf reads root as a map from each path under it to what is there: "dir",
// "file " and the content, or "link " and the target. It never follows a link.
func treeOf(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch {
		case d.IsDir():
			out[rel] = "dir"
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			out[rel] = "link " + target
		default:
			body, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			out[rel] = "file " + string(body)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestIngestCases runs one cache's ingest over a staging tree and a cache
// tree, and checks the cache's whole tree afterwards and the counts.
func TestIngestCases(t *testing.T) {
	cases := []struct {
		name    string
		noFrom  bool                // the staging directory is not made
		from    map[string]treeFile // the staging cache
		to      map[string]treeFile // the box's cache before the ingest; nil when the ingest makes it
		replace []string
		want    map[string]string // the box's cache after, as treeOf reads it
		result  IngestResult
	}{
		{
			name: "a new file and a new nested directory are copied",
			from: map[string]treeFile{
				"a.txt":     {body: "a"},
				"d":         {dir: true},
				"d/e":       {dir: true},
				"d/e/b.txt": {body: "b"},
			},
			want:   map[string]string{"a.txt": "file a", "d": "dir", "d/e": "dir", "d/e/b.txt": "file b"},
			result: IngestResult{Copied: 2},
		},
		{
			name: "an empty staging cache copies nothing",
			from: map[string]treeFile{},
			want: map[string]string{},
		},
		{
			name: "an existing file is kept with its content",
			from: map[string]treeFile{"a.txt": {body: "new"}},
			to:   map[string]treeFile{"a.txt": {body: "old"}},
			want: map[string]string{"a.txt": "file old"},
			result: IngestResult{
				Kept: 1,
			},
		},
		{
			name:    "an existing file under a replace pattern is replaced",
			from:    map[string]treeFile{"index": {dir: true}, "index/x.json": {body: "new"}, "index/y": {body: "y"}},
			to:      map[string]treeFile{"index": {dir: true}, "index/x.json": {body: "old"}},
			replace: []string{"index/**"},
			want:    map[string]string{"index": "dir", "index/x.json": "file new", "index/y": "file y"},
			result:  IngestResult{Copied: 1, Replaced: 1},
		},
		{
			name:    "an existing file no replace pattern names is kept",
			from:    map[string]treeFile{"other": {dir: true}, "other/x": {body: "new"}},
			to:      map[string]treeFile{"other": {dir: true}, "other/x": {body: "old"}},
			replace: []string{"index/**"},
			want:    map[string]string{"other": "dir", "other/x": "file old"},
			result:  IngestResult{Kept: 1},
		},
		{
			name: "a symlink is recreated with the same target",
			from: map[string]treeFile{"link": {link: "target/x"}},
			want: map[string]string{"link": "link target/x"},
			result: IngestResult{
				Copied: 1,
			},
		},
		{
			name: "an existing symlink is left as it is",
			from: map[string]treeFile{"l": {link: "new-target"}},
			to:   map[string]treeFile{"l": {link: "old-target"}},
			want: map[string]string{"l": "link old-target"},
			result: IngestResult{
				Kept: 1,
			},
		},
		{
			name:   "a missing staging directory has nothing to ingest",
			noFrom: true,
			to:     map[string]treeFile{"keep": {body: "k"}},
			want:   map[string]string{"keep": "file k"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			from := filepath.Join(base, "staging")
			to := filepath.Join(base, "cache")
			out := filepath.Join(base, "out")
			if !tc.noFrom {
				makeTree(t, from, tc.from, out)
			}
			if tc.to != nil {
				makeTree(t, to, tc.to, out)
			}
			res, err := Ingest([]IngestCache{{From: from, To: to, Replace: tc.replace}})
			if err != nil {
				t.Fatal(err)
			}
			if res != tc.result {
				t.Errorf("result = %+v, want %+v", res, tc.result)
			}
			if got := treeOf(t, to); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("cache = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestIngestKeepsModeAndMtime checks that a copied file keeps its permission
// bits and modification time, and that a copied directory keeps its
// permission bits.
func TestIngestKeepsModeAndMtime(t *testing.T) {
	base := t.TempDir()
	from := filepath.Join(base, "staging")
	to := filepath.Join(base, "cache")
	mtime := time.Date(2024, time.March, 4, 5, 6, 7, 0, time.UTC)
	makeTree(t, from, map[string]treeFile{
		"d":       {dir: true, mode: 0o750},
		"d/a.txt": {body: "a", mode: 0o640, mtime: mtime},
	}, filepath.Join(base, "out"))
	if _, err := Ingest([]IngestCache{{From: from, To: to}}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(to, "d", "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o640 {
		t.Errorf("file mode = %v, want 0640", fi.Mode().Perm())
	}
	if !fi.ModTime().Equal(mtime) {
		t.Errorf("file mtime = %v, want %v", fi.ModTime(), mtime)
	}
	di, err := os.Stat(filepath.Join(to, "d"))
	if err != nil {
		t.Fatal(err)
	}
	if di.Mode().Perm() != 0o750 {
		t.Errorf("directory mode = %v, want 0750", di.Mode().Perm())
	}
}

// TestIngestRefusesAWriteThroughALink checks that a link or a file where the
// cache holds a directory, or the other way round, is an error that names the
// path, and that nothing is written through the link: the outside directory
// stays empty.
func TestIngestRefusesAWriteThroughALink(t *testing.T) {
	cases := []struct {
		name  string
		from  map[string]treeFile
		to    map[string]treeFile
		named string // the part of the error's path the error must name
	}{
		{
			name:  "a symlinked directory under the cache",
			from:  map[string]treeFile{"sub": {dir: true}, "sub/file.txt": {body: "f"}},
			to:    map[string]treeFile{"sub": {link: "{out}"}},
			named: "cache/sub",
		},
		{
			name:  "a symlinked directory deeper down",
			from:  map[string]treeFile{"a": {dir: true}, "a/b": {dir: true}, "a/b/c.txt": {body: "c"}},
			to:    map[string]treeFile{"a": {dir: true}, "a/b": {link: "{out}"}},
			named: "cache/a/b",
		},
		{
			name:  "a file where the cache has a directory",
			from:  map[string]treeFile{"d": {dir: true}, "d/x": {body: "x"}},
			to:    map[string]treeFile{"d": {body: "file"}},
			named: "cache/d",
		},
		{
			name:  "a directory where the cache has a file",
			from:  map[string]treeFile{"f": {body: "x"}},
			to:    map[string]treeFile{"f": {dir: true}},
			named: "cache/f",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			from := filepath.Join(base, "staging")
			to := filepath.Join(base, "cache")
			out := filepath.Join(base, "out")
			if err := os.Mkdir(out, 0o755); err != nil {
				t.Fatal(err)
			}
			makeTree(t, from, tc.from, out)
			makeTree(t, to, tc.to, out)
			_, err := Ingest([]IngestCache{{From: from, To: to}})
			if err == nil {
				t.Fatal("no error, want a refusal")
			}
			if !strings.Contains(err.Error(), tc.named) {
				t.Errorf("error %q does not name %q", err, tc.named)
			}
			if got := treeOf(t, out); len(got) != 0 {
				t.Errorf("something was written through the link: %v", got)
			}
		})
	}
}

// TestIngestRefusesRelativePaths checks that a cache whose paths are not
// absolute is an error before anything is copied.
func TestIngestRefusesRelativePaths(t *testing.T) {
	cases := []struct {
		name     string
		from, to string
	}{
		{"a relative staging directory", "staging", filepath.Join(t.TempDir(), "cache")},
		{"a relative cache", filepath.Join(t.TempDir(), "staging"), "cache"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Ingest([]IngestCache{{From: tc.from, To: tc.to}}); err == nil {
				t.Error("no error, want one for a path that is not absolute")
			}
		})
	}
}

// TestMatchReplace checks the replace patterns: ** matches zero or more
// elements, and other elements are path.Match, one element each.
func TestMatchReplace(t *testing.T) {
	cases := []struct {
		pattern, rel string
		want         bool
	}{
		{"index/**", "index/a/b", true},
		{"index/**", "index/x", true},
		{"index/**", "indexed/x", false},
		{"index/**", "other/x", false},
		{"simple-v*/**", "simple-v16/pypi/x.rmp", true},
		{"simple-v*/**", "simple/x", false},
		{"a/*/c", "a/b/c", true},
		{"a/*/c", "a/b/d/c", false},
		{"a/*/c", "a/c", false},
		{"**", "x/y/z", true},
		{"**", "x", true},
		{"a/b", "a/b", true},
		{"a/b", "a/c", false},
		{"a/b", "a/b/c", false},
	}
	for _, tc := range cases {
		if got := matchReplace(tc.pattern, tc.rel); got != tc.want {
			t.Errorf("matchReplace(%q, %q) = %v, want %v", tc.pattern, tc.rel, got, tc.want)
		}
	}
}
