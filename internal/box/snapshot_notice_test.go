package box

// This file tests the directories the snapshot names when it skips them: an
// ignored directory HEAD tracks nothing under, which holds a manifest directly
// and so would have been copied. The snapshot names it, the question lists it,
// and nothing below it is read.

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// npmManifests is the fetch the npm-like cases use: every package.json, at any depth.
var npmManifests = Fetch{Manifests: []string{"**/package.json"}}

// TestSnapshotSkippedManifests: an ignored directory the walk skips for being
// untracked is named when a manifest lies directly in it, and is not named
// otherwise: not when it is tracked, when it holds only build output, when the
// manifest is deeper, when it is node_modules, or when another reason skips it.
func TestSnapshotSkippedManifests(t *testing.T) {
	for _, tc := range []struct {
		name    string
		files   map[string]string
		f       Fetch
		tracked map[string]bool
		skip    []string
		want    []string
	}{
		{
			name:  "an untracked build directory with a manifest is named",
			files: map[string]string{"packages/build/package.json": "{}\n"},
			f:     npmManifests,
			want:  []string{"packages/build"},
		},
		{
			name:    "a tracked build directory is walked and copied, not named",
			files:   map[string]string{"packages/build/package.json": "{}\n"},
			f:       npmManifests,
			tracked: map[string]bool{"packages": true, "packages/build": true},
		},
		{
			name:  "an untracked target directory of build output is not named",
			files: map[string]string{"target/debug/app": "binary\n", "target/debug/deps/x.d": "x\n"},
			f:     npmManifests,
		},
		{
			name:  "a manifest one level below an untracked directory names it",
			files: map[string]string{"vendor/newpkg/package.json": "{}\n"},
			f:     npmManifests,
			want:  []string{"vendor"},
		},
		{
			name:  "node_modules is never named, even with a manifest in it",
			files: map[string]string{"node_modules/x/package.json": "{}\n"},
			f:     npmManifests,
		},
		{
			name:    "node_modules is never named, even when tracked",
			files:   map[string]string{"node_modules/x/package.json": "{}\n"},
			f:       npmManifests,
			tracked: map[string]bool{"node_modules": true, "node_modules/x": true},
		},
		{
			name:  "a directory skipped as a mount point is not named",
			files: map[string]string{"build/package.json": "{}\n"},
			f:     npmManifests,
			skip:  []string{"build"},
		},
		{
			name:  "a pattern that names no file there is not named",
			files: map[string]string{"build/package.json": "{}\n"},
			f:     Fetch{Manifests: []string{"go.mod"}},
		},
		{
			name:  "a nested untracked ignored directory with a manifest is named by its path",
			files: map[string]string{"app/vendor/package.json": "{}\n"},
			f:     npmManifests,
			want:  []string{"app/vendor"},
		},
		{
			name:  "a manifest three levels down in an untracked directory is not named",
			files: map[string]string{"app/vendor/lib/x/package.json": "{}\n"},
			f:     npmManifests,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snap, err := Snapshot(writeTree(t, tc.files), ".", tc.f, t.TempDir(), tc.skip, tc.tracked)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(snap.SkippedManifests, tc.want) || snap.SkippedMore != 0 {
				t.Errorf("SkippedManifests = %v, SkippedMore = %d; want %v and 0", snap.SkippedManifests, snap.SkippedMore, tc.want)
			}
		})
	}
}

// TestSnapshotSkippedManifestsBound: at most 20 skipped directories are named,
// in the walk's order, and the rest are counted.
func TestSnapshotSkippedManifestsBound(t *testing.T) {
	files := map[string]string{}
	for i := range 25 {
		files[fmt.Sprintf("a%02d/build/package.json", i)] = "{}\n"
	}
	snap, err := Snapshot(writeTree(t, files), ".", npmManifests, t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for i := range maxSkippedManifests {
		want = append(want, fmt.Sprintf("a%02d/build", i))
	}
	if !slices.Equal(snap.SkippedManifests, want) || snap.SkippedMore != 5 {
		t.Errorf("SkippedManifests = %v, SkippedMore = %d; want the first %d and 5 more", snap.SkippedManifests, snap.SkippedMore, maxSkippedManifests)
	}
}

// TestSnapshotSkippedUnreadable: a skipped directory that cannot be read only
// goes unnamed; the notice never fails the snapshot.
func TestSnapshotSkippedUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a directory of mode 000")
	}
	root := writeTree(t, map[string]string{"build/package.json": "{}\n", "package.json": "{}\n"})
	if err := os.Chmod(filepath.Join(root, "build"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(root, "build"), 0o755) })
	snap, err := Snapshot(root, ".", npmManifests, t.TempDir(), nil, nil)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snap.SkippedManifests) != 0 {
		t.Errorf("SkippedManifests = %v, want none for an unreadable directory", snap.SkippedManifests)
	}
	if _, ok := snap.Files["package.json"]; !ok {
		t.Errorf("copied %v, want package.json", snap.Files)
	}
}

// TestSnapshotSkippedManifestLink: a link named as a manifest, directly in an
// untracked build directory, is not named, and is not followed.
func TestSnapshotSkippedManifestLink(t *testing.T) {
	root := writeTree(t, map[string]string{"build/README": "x\n", "outside/keep": "x\n"})
	if err := os.WriteFile(filepath.Join(root, "outside", "package.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "outside", "package.json"), filepath.Join(root, "build", "package.json")); err != nil {
		t.Fatal(err)
	}
	snap, err := Snapshot(root, ".", npmManifests, t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.SkippedManifests) != 0 || snap.SkippedMore != 0 {
		t.Errorf("SkippedManifests = %v, SkippedMore = %d; want none for a link", snap.SkippedManifests, snap.SkippedMore)
	}
	if got := slices.Sorted(maps.Keys(snap.Files)); !slices.Equal(got, []string{"outside/package.json"}) {
		t.Errorf("copied %v, want only outside/package.json", got)
	}
}

// TestFetchQuestionLeftOut: the question names the untracked build directory
// with a manifest, and no other directory the snapshot skips for a reason of
// its own: a tracked one is copied, build output has no manifest, and
// node_modules is never named.
func TestFetchQuestionLeftOut(t *testing.T) {
	const head = "Left out: 1 directory with a manifest that your HEAD does not track (the snapshot skips build, vendor and the like unless tracked); commit them to fetch for them:\n"
	for _, tc := range []struct {
		name  string
		clone map[string]string
		want  string // a line the question holds; "" when it holds no Left out line
	}{
		{
			name:  "an untracked build directory with a manifest is named",
			clone: map[string]string{"packages/build/package.json": "{}\n"},
			want:  head + "  packages/build\n",
		},
		{
			name:  "a directory HEAD tracks is copied, not named",
			clone: map[string]string{"packages/vendor/package.json": "{}\n"},
		},
		{
			name:  "build output with no manifest is not named",
			clone: map[string]string{"target/debug/app": "binary\n"},
		},
		{
			name:  "node_modules is never named",
			clone: map[string]string{"node_modules/x/package.json": "{}\n"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newFJProject(t)
			writeFiles(t, p.repo, map[string]string{"packages/vendor/package.json": "{}\n"})
			gitRun(t, p.repo, "add", "-A")
			gitRun(t, p.repo, "commit", "-q", "-m", "vendor")
			clone := map[string]string{"packages/vendor/package.json": "{}\n"}
			maps.Copy(clone, tc.clone)
			writeFiles(t, p.clone, clone)
			f := fjFetch()
			f.Manifests = []string{"go.mod", "go.sum", "**/package.json"}
			c := &Client{Runner: &fake{}}
			got, err := c.PrepareFetch(t.Context(), p.state, fjEcos(f), FetchRequest{Ecosystem: "go", Dir: p.repo})
			if err != nil {
				t.Fatalf("PrepareFetch: %v", err)
			}
			if tc.want == "" {
				if strings.Contains(got.Text, "Left out:") {
					t.Errorf("the question names a directory it should not:\n%s", got.Text)
				}
				return
			}
			if !strings.Contains(got.Text, tc.want) {
				t.Errorf("the question lacks %q:\n%s", tc.want, got.Text)
			}
		})
	}
}

// TestFetchQuestionLeftOutBound: a question names at most the directories it
// is given, then says how many more there are, and the count's noun agrees.
func TestFetchQuestionLeftOutBound(t *testing.T) {
	var names []string
	for i := range maxSkippedManifests {
		names = append(names, fmt.Sprintf("a%02d/build", i))
	}
	for _, tc := range []struct {
		name  string
		dirs  []string
		more  int
		want  []string // lines of the question, in order, the Left out block
		count string
	}{
		{
			name:  "one directory",
			dirs:  []string{"packages/build"},
			want:  []string{"  packages/build"},
			count: "Left out: 1 directory with",
		},
		{
			name:  "a bound with the rest counted",
			dirs:  names,
			more:  5,
			want:  []string{"  a00/build", "  a19/build", "  and 5 more"},
			count: "Left out: 25 directories with",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := fetchQuestion(FetchPrepared{
				Ecosystem:        "go",
				Repo:             "/r",
				Dir:              ".",
				Hosts:            []string{"proxy.golang.org"},
				Commands:         [][]string{{"go", "mod", "download"}},
				SkippedManifests: tc.dirs,
				SkippedMore:      tc.more,
			})
			if !strings.Contains(q, tc.count) {
				t.Errorf("the question lacks %q:\n%s", tc.count, q)
			}
			for _, line := range tc.want {
				if !strings.Contains(q, line+"\n") {
					t.Errorf("the question lacks the line %q:\n%s", line, q)
				}
			}
		})
	}
}
