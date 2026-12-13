package box

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// TestDiscarded is what the outside overlay's upper directory holds against
// the project under it: each layout, the paths reported in order, the total
// and the cap. The whiteout case cannot be made without root (mknod), so
// whiteouts are not in this table; TestIsWhiteout covers what it can.
func TestDiscarded(t *testing.T) {
	write := func(t *testing.T, p string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name    string
		build   func(t *testing.T, upper, lower string)
		noUpper bool // the upper directory is not made
		max     int  // the cap; 0 means the default of 200
		want    []string
		total   int
		wantErr bool
	}{
		{
			name:  "a new file at the top",
			build: func(t *testing.T, upper, lower string) { write(t, filepath.Join(upper, "new.txt")) },
			want:  []string{"new.txt"}, total: 1,
		},
		{
			name: "a file in an existing directory reports only the file",
			build: func(t *testing.T, upper, lower string) {
				write(t, filepath.Join(lower, "src", "main.go"))
				write(t, filepath.Join(upper, "src", "new.go"))
			},
			want: []string{"src/new.go"}, total: 1,
		},
		{
			name: "a new directory with files is reported once, with a slash",
			build: func(t *testing.T, upper, lower string) {
				write(t, filepath.Join(upper, "build", "a.o"))
				write(t, filepath.Join(upper, "build", "sub", "b.o"))
			},
			want: []string{"build/"}, total: 1,
		},
		{
			name: "a directory that is a file in lower is reported with a slash",
			build: func(t *testing.T, upper, lower string) {
				write(t, filepath.Join(lower, "x"))
				write(t, filepath.Join(upper, "x", "y"))
			},
			want: []string{"x/"}, total: 1,
		},
		{
			name: "a symbolic link is reported as it is",
			build: func(t *testing.T, upper, lower string) {
				if err := os.Symlink("/etc/passwd", filepath.Join(upper, "link")); err != nil {
					t.Fatal(err)
				}
			},
			want: []string{"link"}, total: 1,
		},
		{
			name: "a directory that is a symbolic link in lower is not walked into",
			build: func(t *testing.T, upper, lower string) {
				write(t, filepath.Join(lower, "real", "f"))
				if err := os.Symlink(filepath.Join(lower, "real"), filepath.Join(lower, "link")); err != nil {
					t.Fatal(err)
				}
				write(t, filepath.Join(upper, "link", "new.txt"))
			},
			want: []string{"link/"}, total: 1,
		},
		{
			name: "entries are reported in lexical order",
			build: func(t *testing.T, upper, lower string) {
				write(t, filepath.Join(upper, "b.txt"))
				write(t, filepath.Join(upper, "a", "x.txt"))
				write(t, filepath.Join(upper, "c.txt"))
			},
			want: []string{"a/", "b.txt", "c.txt"}, total: 3,
		},
		{
			name: "the cap keeps the first of the reports and counts them all",
			build: func(t *testing.T, upper, lower string) {
				write(t, filepath.Join(upper, "a"))
				write(t, filepath.Join(upper, "b"))
				write(t, filepath.Join(upper, "c"))
				write(t, filepath.Join(upper, "d", "x"))
			},
			max:  2,
			want: []string{"a", "b"}, total: 4,
		},
		{
			name:    "a missing upper directory has nothing to discard",
			noUpper: true,
			want:    nil, total: 0,
		},
		{
			name: "an upper that is a file cannot be listed",
			build: func(t *testing.T, upper, lower string) {
				if err := os.Remove(upper); err != nil {
					t.Fatal(err)
				}
				write(t, upper)
			},
			wantErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			upper, lower := filepath.Join(root, "upper"), filepath.Join(root, "lower")
			if err := os.MkdirAll(upper, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(lower, 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.noUpper {
				if err := os.RemoveAll(upper); err != nil {
					t.Fatal(err)
				}
			}
			if tc.build != nil {
				tc.build(t, upper, lower)
			}
			max := tc.max
			if max == 0 {
				max = MaxDiscarded
			}
			paths, total, err := Discarded(upper, lower, max)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Discarded error = %v, want an error %t", err, tc.wantErr)
			}
			if !slices.Equal(paths, tc.want) || total != tc.total {
				t.Errorf("Discarded = %q, %d; want %q, %d", paths, total, tc.want, tc.total)
			}
		})
	}
}

// TestIsWhiteout is what isWhiteout can be shown without root: a regular file
// and a directory are not whiteouts. A whiteout is a character device with
// device number 0, which needs mknod, so the device case is not run here.
func TestIsWhiteout(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		path string
	}{
		{name: "a regular file", path: file},
		{name: "a directory", path: dir},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fi, err := os.Lstat(tc.path)
			if err != nil {
				t.Fatal(err)
			}
			if isWhiteout(fi) {
				t.Errorf("isWhiteout(%s) = true, want false", tc.name)
			}
		})
	}
}
