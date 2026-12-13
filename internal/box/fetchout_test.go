package box

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReadOutFile checks what the daemon reads of a fetch's out directory: a
// regular file's last bytes and its whole size, and nothing through a link,
// whatever the link points at, or a directory.
func TestReadOutFile(t *testing.T) {
	cases := []struct {
		name  string
		make  func(t *testing.T, dir string) // makes the file "f" in dir, or nothing
		limit int64
		want  string
		size  int64
		err   string // part of the error, "" for none
	}{
		{
			name:  "a regular file is read whole",
			make:  func(t *testing.T, dir string) { writeTestFile(t, filepath.Join(dir, "f"), "hello") },
			limit: 64,
			want:  "hello",
			size:  5,
		},
		{
			name:  "a larger file gives its last bytes and its size",
			make:  func(t *testing.T, dir string) { writeTestFile(t, filepath.Join(dir, "f"), "abcdef") },
			limit: 3,
			want:  "def",
			size:  6,
		},
		{
			name:  "an empty file is empty",
			make:  func(t *testing.T, dir string) { writeTestFile(t, filepath.Join(dir, "f"), "") },
			limit: 3,
		},
		{
			name: "a link to a file in the directory is refused",
			make: func(t *testing.T, dir string) {
				writeTestFile(t, filepath.Join(dir, "target"), "secret")
				mustSymlink(t, "target", filepath.Join(dir, "f"))
			},
			limit: 64,
			err:   "not a regular file",
		},
		{
			name: "a link to a file outside the directory is refused",
			make: func(t *testing.T, dir string) {
				writeTestFile(t, filepath.Join(filepath.Dir(dir), "outside"), "secret")
				mustSymlink(t, filepath.Join(filepath.Dir(dir), "outside"), filepath.Join(dir, "f"))
			},
			limit: 64,
			err:   "not a regular file",
		},
		{
			name:  "a link to a device is refused",
			make:  func(t *testing.T, dir string) { mustSymlink(t, "/dev/zero", filepath.Join(dir, "f")) },
			limit: 64,
			err:   "not a regular file",
		},
		{
			name:  "a directory is refused",
			make:  func(t *testing.T, dir string) { mustMkdir(t, filepath.Join(dir, "f")) },
			limit: 64,
			err:   "not a regular file",
		},
		{
			name:  "a missing file is missing",
			make:  func(t *testing.T, dir string) {},
			limit: 64,
			err:   "no such file",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "out")
			mustMkdir(t, dir)
			tc.make(t, dir)
			data, size, err := readOutFile(dir, "f", tc.limit)
			if tc.err == "" && err != nil {
				t.Fatalf("readOutFile: %v", err)
			}
			if tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
				t.Fatalf("readOutFile error = %v, want one with %q", err, tc.err)
			}
			if tc.err != "" {
				return
			}
			if string(data) != tc.want || size != tc.size {
				t.Errorf("readOutFile = %q, %d; want %q, %d", data, size, tc.want, tc.size)
			}
		})
	}
}

// writeTestFile writes data to name, mode 0600.
func writeTestFile(t *testing.T, name, data string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

// mustSymlink makes the link name pointing at target.
func mustSymlink(t *testing.T, target, name string) {
	t.Helper()
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
}
