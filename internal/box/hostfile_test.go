package box

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A config that declares a secret this machine runs or reads is taken only
// from a file no one else can write, outside the project.
func TestAHostConfigThatRunsOrReadsHereNeedsItsOwnFile(t *testing.T) {
	config := func(ref string) string {
		return `{"units":{"workspace":{},"s":{"image":"node:24","command":["x"],"allow":["a.test"],"secrets":{"T":"` + ref + `"}}},"profiles":{"default":{"workspace":"workspace","mcp":["s"]}}}`
	}
	const run, read, env = "command:pass t", "file:/run/t", "env:T"
	for _, tc := range []struct {
		name string
		ref  string
		mode os.FileMode
		link bool // the config is named by a link to it
		err  string
	}{
		{name: "a command, your own file", ref: run, mode: 0o600},
		{name: "a command, readable by all", ref: run, mode: 0o644},
		{name: "a command, writable by the group", ref: run, mode: 0o620, err: "writable by group or others (mode 0620)"},
		{name: "a file, writable by others", ref: read, mode: 0o602, err: "writable by group or others (mode 0602)"},
		{name: "a command, named by a link", ref: run, mode: 0o600, link: true, err: "it is a link"},
		{name: "env alone, writable by all", ref: env, mode: 0o666},
		{name: "env alone, named by a link", ref: env, mode: 0o600, link: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "box-host.json")
			if err := os.WriteFile(path, []byte(config(tc.ref)), 0o600); err != nil {
				t.Fatal(err)
			}
			// Past the umask.
			if err := os.Chmod(path, tc.mode); err != nil {
				t.Fatal(err)
			}
			if tc.link {
				to := filepath.Join(dir, "named.json")
				if err := os.Symlink(path, to); err != nil {
					t.Fatal(err)
				}
				path = to
			}
			h, err := LoadHostConfig(path, true)
			if tc.err == "" {
				if err != nil || len(h.Units) != 2 {
					t.Fatalf("LoadHostConfig = %d units, %v", len(h.Units), err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.err) || !strings.Contains(err.Error(), path) {
				t.Errorf("LoadHostConfig = %v, want one naming %q and the path", err, tc.err)
			}
		})
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project, outside := filepath.Join(root, "project"), filepath.Join(root, "outside")
	for _, d := range []string{filepath.Join(project, "cfg"), outside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	into, alias := filepath.Join(root, "into"), filepath.Join(root, "alias")
	if err := os.Symlink(filepath.Join(project, "cfg"), into); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(project, alias); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, dir, ref, project string
		in                      bool
	}{
		{name: "outside", dir: outside, ref: run, project: project},
		{name: "in the project", dir: filepath.Join(project, "cfg"), ref: run, project: project, in: true},
		{name: "reached through a link into it", dir: into, ref: read, project: project, in: true},
		{name: "the project named by a link", dir: filepath.Join(project, "cfg"), ref: run, project: alias, in: true},
		{name: "env alone in the project", dir: filepath.Join(project, "cfg"), ref: env, project: project},
		{name: "no project known", dir: filepath.Join(project, "cfg"), ref: run},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(tc.dir, "box-host.json")
			if err := os.WriteFile(path, []byte(config(tc.ref)), 0o600); err != nil {
				t.Fatal(err)
			}
			h, err := LoadHostConfig(path, true)
			if err != nil {
				t.Fatal(err)
			}
			err = h.CheckOutside(tc.project)
			if tc.in != (err != nil) {
				t.Fatalf("CheckOutside = %v, want refused %v", err, tc.in)
			}
			if err != nil && (!strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "move it outside")) {
				t.Errorf("CheckOutside = %v, want the path and what to do", err)
			}
		})
	}
}

// ownedFile is a file of mode owned by uid, for an owner this test cannot
// make.
type ownedFile struct {
	mode fs.FileMode
	uid  uint32
}

func (f ownedFile) Name() string       { return "box-host.json" }
func (f ownedFile) Size() int64        { return 0 }
func (f ownedFile) Mode() fs.FileMode  { return f.mode }
func (f ownedFile) ModTime() time.Time { return time.Time{} }
func (f ownedFile) IsDir() bool        { return f.mode.IsDir() }
func (f ownedFile) Sys() any           { return &syscall.Stat_t{Uid: f.uid} }

func TestCheckOwn(t *testing.T) {
	for _, tc := range []struct {
		name string
		f    ownedFile
		err  string
	}{
		{name: "yours", f: ownedFile{0o600, 1000}},
		{name: "root's", f: ownedFile{0o644, 0}},
		{name: "another's", f: ownedFile{0o600, 1001}, err: "owned by user 1001"},
		{name: "root's, writable by the group", f: ownedFile{0o664, 0}, err: "writable"},
		{name: "a pipe", f: ownedFile{fs.ModeNamedPipe | 0o600, 1000}, err: "not a regular file"},
	} {
		err := checkOwn(tc.f, 1000)
		if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.err)
		}
	}
}
