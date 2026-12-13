package box

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// npmClone is a package.json with four-space indentation and a trailing
// newline, as the clone holds it before the fetch.
const npmClone = `{
    "name": "app",
    "scripts": {
        "test": "go test"
    },
    "dependencies": {
        "left": "1.0.0"
    }
}
`

// npmScratch is the same file after a fetch that bumped dependencies and
// changed scripts, which does not come back.
const npmScratch = `{
    "name": "app",
    "scripts": {
        "test": "make"
    },
    "dependencies": {
        "left": "1.3.0",
        "right": "2.0.0"
    }
}
`

// npmMerged is the clone after a bring-back of npmScratch: only dependencies
// changed.
const npmMerged = `{
    "name": "app",
    "scripts": {
        "test": "go test"
    },
    "dependencies": {
        "left": "1.3.0",
        "right": "2.0.0"
    }
}
`

// put writes files under dir, which is the clone or the scratch copy.
func put(files map[string]string) func(t *testing.T, dir string) {
	return func(t *testing.T, dir string) {
		t.Helper()
		writeFiles(t, dir, files)
	}
}

// removeFile removes name under dir.
func removeFile(name string) func(t *testing.T, dir string) {
	return func(t *testing.T, dir string) {
		t.Helper()
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
}

// linkOver replaces the file name under dir with a link to target.
func linkOver(name, target string) func(t *testing.T, dir string) {
	return func(t *testing.T, dir string) {
		t.Helper()
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Skipf("no symlinks: %v", err)
		}
	}
}

// bringCase is one bring-back: the clone before the snapshot, the fetch and
// what it did in the scratch copy, what the box did to the clone after the
// snapshot, and the result.
type bringCase struct {
	name    string
	clone   map[string]string                  // the clone's files before the snapshot
	fetch   Fetch                              // the fetch section the snapshot and the bring-back use
	edit    func(t *testing.T, scratch string) // what the fetch did in the scratch copy, nil for nothing
	box     func(t *testing.T, clone string)   // what the box did to the clone after the snapshot, nil for nothing
	want    []FetchedFile                      // what BringBack returns on success
	wantErr string                             // a substring of the refusal; "" when BringBack succeeds
	// wantClone is the clone's files after a success; nil means the clone's
	// files before the snapshot.
	wantClone map[string]string
}

// cloneState returns each entry under dir by its slash-separated path: a
// regular file's content, and a link as "-> target", which is not followed, so
// that a dangling link the box made is compared as it is.
func cloneState(t *testing.T, dir string) map[string]string {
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
		if d.Type()&fs.ModeSymlink != 0 {
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			got[filepath.ToSlash(rel)] = "-> " + target
			return nil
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

// runBringCase takes the snapshot, applies the case's changes, and checks the
// result: a refusal writes nothing, and a success writes exactly wantClone,
// with no temporary file left behind.
func runBringCase(t *testing.T, tc bringCase) {
	t.Helper()
	root := writeTree(t, tc.clone)
	scratch := t.TempDir()
	snap, err := Snapshot(root, ".", tc.fetch, scratch, nil, nil)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if tc.edit != nil {
		tc.edit(t, scratch)
	}
	if tc.box != nil {
		tc.box(t, root)
	}
	before := cloneState(t, root)
	got, err := BringBack(snap, tc.fetch, scratch)
	if tc.wantErr != "" {
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Fatalf("BringBack error = %v, want one containing %q", err, tc.wantErr)
		}
		if after := cloneState(t, root); !maps.Equal(after, before) {
			t.Errorf("the clone changed on a refusal: %v, want %v", after, before)
		}
		return
	}
	if err != nil {
		t.Fatalf("BringBack: %v", err)
	}
	if !slices.Equal(got, tc.want) {
		t.Errorf("BringBack returned %+v, want %+v", got, tc.want)
	}
	want := tc.wantClone
	if want == nil {
		want = tc.clone
	}
	if after := cloneState(t, root); !maps.Equal(after, want) {
		t.Errorf("the clone holds %q, want %q", after, want)
	}
}

func TestBringBackFetch(t *testing.T) {
	goFetch := Fetch{Manifests: []string{"go.mod"}, Back: Back{Whole: []string{"go.mod", "go.sum"}}}
	npmFetch := Fetch{
		Manifests: []string{"package.json"},
		Back:      Back{JSONFields: map[string][]string{"package.json": {"dependencies"}}},
	}
	lockFetch := Fetch{
		Manifests: []string{"package.json"},
		Back: Back{
			Whole:      []string{"package-lock.json"},
			JSONFields: map[string][]string{"package.json": {"dependencies"}},
		},
	}
	for _, tc := range []bringCase{
		{
			name:  "go.mod changed and go.sum created beside it come back whole",
			clone: map[string]string{"go.mod": "module a\n"},
			fetch: goFetch,
			edit:  put(map[string]string{"go.mod": "module a\n\ngo 1.26\n", "go.sum": "h1:abc\n"}),
			want:  []FetchedFile{{Path: "go.mod", How: "whole"}, {Path: "go.sum", How: "new"}},
			wantClone: map[string]string{
				"go.mod": "module a\n\ngo 1.26\n",
				"go.sum": "h1:abc\n",
			},
		},
		{
			name:  "unchanged files write nothing",
			clone: map[string]string{"go.mod": "module a\n", "go.sum": "h1:x\n"},
			fetch: goFetch,
		},
		{
			name:  "a nested manifest and the file beside it come back",
			clone: map[string]string{"go.mod": "module a\n", "sub/go.mod": "module b\n"},
			fetch: Fetch{Manifests: []string{"**/go.mod"}, Back: Back{Whole: []string{"**/go.mod", "**/go.sum"}}},
			edit:  put(map[string]string{"sub/go.mod": "module b\n\ngo 1.26\n", "sub/go.sum": "h1:b\n"}),
			want:  []FetchedFile{{Path: "sub/go.mod", How: "whole"}, {Path: "sub/go.sum", How: "new"}},
			wantClone: map[string]string{
				"go.mod":     "module a\n",
				"sub/go.mod": "module b\n\ngo 1.26\n",
				"sub/go.sum": "h1:b\n",
			},
		},
		{
			name:      "dependencies come back and scripts stay, four-space indent and newline kept",
			clone:     map[string]string{"package.json": npmClone},
			fetch:     npmFetch,
			edit:      put(map[string]string{"package.json": npmScratch}),
			want:      []FetchedFile{{Path: "package.json", How: "fields dependencies"}},
			wantClone: map[string]string{"package.json": npmMerged},
		},
		{
			name:  "a dependencies member removed in scratch is removed in the clone",
			clone: map[string]string{"package.json": npmClone},
			fetch: npmFetch,
			edit: put(map[string]string{"package.json": `{
    "name": "app",
    "scripts": {
        "test": "make"
    }
}
`}),
			want: []FetchedFile{{Path: "package.json", How: "fields dependencies"}},
			wantClone: map[string]string{"package.json": `{
    "name": "app",
    "scripts": {
        "test": "go test"
    }
}
`},
		},
		{
			name:  "a listed member the clone lacks is appended in scratch order",
			clone: map[string]string{"package.json": npmClone},
			fetch: Fetch{
				Manifests: []string{"package.json"},
				Back:      Back{JSONFields: map[string][]string{"package.json": {"dependencies", "devDependencies"}}},
			},
			edit: put(map[string]string{"package.json": `{
    "name": "app",
    "scripts": {
        "test": "make"
    },
    "dependencies": {
        "left": "1.3.0"
    },
    "devDependencies": {
        "tap": "2.0.0"
    }
}
`}),
			want: []FetchedFile{{Path: "package.json", How: "fields dependencies,devDependencies"}},
			wantClone: map[string]string{"package.json": `{
    "name": "app",
    "scripts": {
        "test": "go test"
    },
    "dependencies": {
        "left": "1.3.0"
    },
    "devDependencies": {
        "tap": "2.0.0"
    }
}
`},
		},
		{
			name:  "a compact clone takes the two-space default and keeps having no newline",
			clone: map[string]string{"package.json": `{"name":"app","dependencies":{"left":"1.0.0"}}`},
			fetch: npmFetch,
			edit:  put(map[string]string{"package.json": `{"name":"x","dependencies":{"left":"1.3.0"}}`}),
			want:  []FetchedFile{{Path: "package.json", How: "fields dependencies"}},
			wantClone: map[string]string{"package.json": "{\n  \"name\": \"app\",\n" +
				"  \"dependencies\": {\n    \"left\": \"1.3.0\"\n  }\n}"},
		},
		{
			name:    "a scratch package.json that is not an object is refused",
			clone:   map[string]string{"package.json": npmClone},
			fetch:   npmFetch,
			edit:    put(map[string]string{"package.json": "[]\n"}),
			wantErr: "want a JSON object",
		},
		{
			name:  "a new package-lock.json beside package.json comes back as new",
			clone: map[string]string{"package.json": npmClone},
			fetch: lockFetch,
			edit: put(map[string]string{
				"package.json":      npmScratch,
				"package-lock.json": "{\"lockfileVersion\": 3}\n",
			}),
			want: []FetchedFile{{Path: "package-lock.json", How: "new"}, {Path: "package.json", How: "fields dependencies"}},
			wantClone: map[string]string{
				"package.json":      npmMerged,
				"package-lock.json": "{\"lockfileVersion\": 3}\n",
			},
		},
		{
			name:  "a new file that matches only a JSONFields key is written whole and says new",
			clone: map[string]string{"package.json": npmClone},
			fetch: Fetch{
				Manifests: []string{"package.json"},
				Back: Back{JSONFields: map[string][]string{
					"package.json":      {"dependencies"},
					"package-lock.json": {"packages"},
				}},
			},
			edit: put(map[string]string{"package-lock.json": "{\"packages\": {}}\n"}),
			want: []FetchedFile{{Path: "package-lock.json", How: "new"}},
			wantClone: map[string]string{
				"package.json":      npmClone,
				"package-lock.json": "{\"packages\": {}}\n",
			},
		},
		{
			name:  "a manifest changed in neither list is refused and nothing is written",
			clone: map[string]string{"package.json": npmClone, "pnpm-workspace.yaml": "packages:\n  - a\n"},
			fetch: Fetch{
				Manifests: []string{"package.json", "pnpm-workspace.yaml"},
				Back:      Back{JSONFields: map[string][]string{"package.json": {"dependencies"}}},
			},
			edit: put(map[string]string{
				"package.json":        npmScratch,
				"pnpm-workspace.yaml": "packages:\n  - b\n",
			}),
			wantErr: "pnpm-workspace.yaml changed in the fetch and is not one the ecosystem brings back",
		},
		{
			name:    "a go.mod the box changed after the snapshot is refused",
			clone:   map[string]string{"go.mod": "module a\n"},
			fetch:   goFetch,
			edit:    put(map[string]string{"go.mod": "module b\n"}),
			box:     put(map[string]string{"go.mod": "module box\n"}),
			wantErr: "go.mod changed in the box since the snapshot",
		},
		{
			name:    "a go.mod the box replaced with a link after the snapshot is refused",
			clone:   map[string]string{"go.mod": "module a\n"},
			fetch:   goFetch,
			edit:    put(map[string]string{"go.mod": "module b\n"}),
			box:     linkOver("go.mod", "elsewhere"),
			wantErr: "go.mod changed in the box since the snapshot",
		},
		{
			name:  "a go.sum the box created after the snapshot is refused when the fetch made one too",
			clone: map[string]string{"go.mod": "module a\n"},
			fetch: goFetch,
			edit: put(map[string]string{
				"go.mod": "module a\n\ngo 1.26\n",
				"go.sum": "h1:fetch\n",
			}),
			box:     put(map[string]string{"go.sum": "h1:box\n"}),
			wantErr: "go.sum changed in the box since the snapshot",
		},
		{
			name:    "a manifest the fetch replaced with a link is refused",
			clone:   map[string]string{"go.mod": "module a\n"},
			fetch:   goFetch,
			edit:    linkOver("go.mod", "elsewhere"),
			wantErr: "go.mod was deleted or replaced by the fetch",
		},
		{
			name:    "a manifest the fetch deleted is refused",
			clone:   map[string]string{"go.mod": "module a\n"},
			fetch:   goFetch,
			edit:    removeFile("go.mod"),
			wantErr: "go.mod was deleted or replaced by the fetch",
		},
		{
			name:  "a stub changed in scratch is ignored",
			clone: map[string]string{"Cargo.toml": "[package]\nname = \"a\"\n", "lib.rs": "x"},
			fetch: Fetch{
				Manifests: []string{"Cargo.toml"},
				Stubs:     []string{"**/*.rs"},
				Back:      Back{Whole: []string{"**/lib.rs"}},
			},
			edit: put(map[string]string{"lib.rs": "fn main() {}\n"}),
		},
		{
			name:  "a file in a directory with no copied manifest is not brought back",
			clone: map[string]string{"go.mod": "module a\n"},
			fetch: Fetch{Manifests: []string{"go.mod"}, Back: Back{Whole: []string{"**/go.sum"}}},
			edit:  put(map[string]string{"other/go.sum": "h1:x\n"}),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runBringCase(t, tc)
		})
	}
}
