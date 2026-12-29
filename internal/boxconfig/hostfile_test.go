package boxconfig

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A config that declares a secret or allows groups is taken only from a file no one else can
// write, and one in the project, whatever it declares, makes no box.
func TestAHostConfigsFile(t *testing.T) {
	// config is a config whose one MCP unit has the secret ref, none for "".
	config := func(ref string) string {
		secrets := ""
		if ref != "" {
			secrets = `,"allow":["a.test"],"secrets":{"T":"` + ref + `"}`
		}
		return `{"units":{"workspace":{},"s":{"image":"node:24","command":["x"]` + secrets + `}},"profiles":{"default":{"workspace":"workspace","mcp":["s"]}}}`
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
		{name: "a command, named by a link", ref: run, mode: 0o600, link: true},
		{name: "a command, a link to a file others can write", ref: run, mode: 0o622, link: true, err: "writable by group or others (mode 0622)"},
		{name: "env alone, writable by all", ref: env, mode: 0o666, err: "writable by group or others (mode 0666)"},
		{name: "env alone, named by a link", ref: env, mode: 0o600, link: true},
		{name: "no secret, writable by all", mode: 0o666},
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

	for body, want := range map[string]string{
		`{"groups":true}`: "it allows groups, so it must be a regular file",
		`{"fetch_allow":{"go":["storage.example.com"]}}`: "it sets fetch_allow, so it must be a regular file",
		`{"groups":false}`: "",
	} {
		path := filepath.Join(t.TempDir(), "box-host.json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadHostConfig(path, true); err != nil {
			t.Errorf("%s in your own file: %v", body, err)
		}
		if err := os.Chmod(path, 0o664); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadHostConfig(path, true); want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s, writable by the group: %v, want %q", body, err, want)
		}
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
	link := func(to, name string) {
		t.Helper()
		if err := os.Symlink(to, name); err != nil {
			t.Fatal(err)
		}
	}
	link(filepath.Join(project, "cfg"), into)
	link(project, alias)
	// Links to a config: a good chain, relative and absolute, as a dotfile
	// manager makes; one into the project; one in the project that leads out;
	// and a chain through the project.
	links, inside := filepath.Join(root, "links"), filepath.Join(project, "links")
	for _, d := range []string{links, inside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	good, toProject := filepath.Join(links, "good"), filepath.Join(links, "to-project")
	fromProject, through := filepath.Join(inside, "from-project"), filepath.Join(links, "through")
	for _, d := range []string{good, toProject, fromProject, through} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const name = "box-host.json"
	link(filepath.Join(outside, name), filepath.Join(links, "hop"))
	link("../hop", filepath.Join(good, name))
	link(filepath.Join(project, "cfg", name), filepath.Join(toProject, name))
	link(filepath.Join(outside, name), filepath.Join(fromProject, name))
	link(filepath.Join(fromProject, name), filepath.Join(through, name))
	for _, tc := range []struct {
		name, dir, ref, project string
		// at is where the file is, when dir only holds a link to it.
		at string
		in bool
	}{
		{name: "outside", dir: outside, ref: run, project: project},
		{name: "a good link", dir: good, at: outside, ref: run, project: project},
		{name: "a link into the project", dir: toProject, at: filepath.Join(project, "cfg"), ref: run, project: project, in: true},
		{name: "a link in the project that leads out", dir: fromProject, at: outside, ref: run, project: project, in: true},
		{name: "a chain through the project", dir: through, at: outside, ref: run, project: project, in: true},
		{name: "in the project", dir: filepath.Join(project, "cfg"), ref: run, project: project, in: true},
		{name: "reached through a link into it", dir: into, ref: read, project: project, in: true},
		{name: "the project named by a link", dir: filepath.Join(project, "cfg"), ref: run, project: alias, in: true},
		{name: "env alone in the project", dir: filepath.Join(project, "cfg"), ref: env, project: project, in: true},
		{name: "no secret in the project", dir: filepath.Join(project, "cfg"), project: project, in: true},
		{name: "no secret outside", dir: outside, project: project},
		{name: "no project known", dir: filepath.Join(project, "cfg"), ref: run},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(tc.dir, name)
			file := path
			if tc.at != "" {
				file = filepath.Join(tc.at, name)
			}
			if err := os.WriteFile(file, []byte(config(tc.ref)), 0o600); err != nil {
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
			if err != nil && (!strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "outside the project")) {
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
	// A link's owner is held to the same, whatever its mode says.
	for uid, ok := range map[uint32]bool{1000: true, 0: true, 1001: false} {
		if err := checkOwner(ownedFile{fs.ModeSymlink | 0o777, uid}, 1000); (err == nil) != ok {
			t.Errorf("a link of user %d: %v", uid, err)
		}
	}
}

// The home directory as the project holds the default config, and the advice
// names no place that would be in it too.
func TestAHostConfigWhenTheHomeDirectoryIsTheProject(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	path, err := HostConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := LoadHostConfig(path, false)
	if err != nil {
		t.Fatal(err)
	}
	err = h.CheckOutside(home)
	if err == nil || !strings.Contains(err.Error(), "start dax in a directory that does not hold it") || strings.Contains(err.Error(), "~/") {
		t.Errorf("CheckOutside = %v", err)
	}
}
