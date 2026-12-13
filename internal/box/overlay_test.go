package box

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCheckOverlayHost(t *testing.T) {
	errDaemon := errors.New("Cannot connect to the Docker daemon")
	for _, tc := range []struct {
		name    string
		answers []answer
		err     string // a substring of the error; empty for none
		is      error  // what the error must wrap, when set
	}{
		{
			name:    "rootful linux",
			answers: []answer{{out: `{"SecurityOptions":["name=apparmor","name=seccomp,profile=builtin"],"OperatingSystem":"Ubuntu 24.04 LTS"}`}},
		},
		{
			name:    "rootless refused",
			answers: []answer{{out: `{"SecurityOptions":["name=seccomp,profile=builtin","name=rootless"],"OperatingSystem":"Ubuntu 24.04 LTS"}`}},
			err:     "rootless",
		},
		{
			name:    "docker desktop refused",
			answers: []answer{{out: `{"SecurityOptions":["name=seccomp,profile=builtin"],"OperatingSystem":"Docker Desktop"}`}},
			err:     "Docker Desktop",
		},
		{
			name:    "docker error wrapped",
			answers: []answer{{err: errDaemon}},
			err:     "docker info",
			is:      errDaemon,
		},
		{
			name:    "malformed json",
			answers: []answer{{out: "not json"}},
			err:     "docker info",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{answers: map[string][]answer{"info": tc.answers}}
			c := &Client{Runner: f}
			err := c.CheckOverlayHost(context.Background())
			if tc.err == "" && err != nil {
				t.Fatalf("CheckOverlayHost: %v", err)
			}
			if tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
				t.Fatalf("CheckOverlayHost error = %v, want one naming %q", err, tc.err)
			}
			if tc.is != nil && !errors.Is(err, tc.is) {
				t.Errorf("CheckOverlayHost error = %v, want it to wrap %v", err, tc.is)
			}
			if want := []string{"info", "--format", "{{json .}}"}; !slices.Equal(f.calls[0], want) {
				t.Errorf("docker call = %q, want %q", f.calls[0], want)
			}
		})
	}
}

func TestCheckOverlayPath(t *testing.T) {
	for _, tc := range []struct {
		path string
		ok   bool
	}{
		{path: "/home/chris/proj", ok: true},
		{path: "/home/chris/my proj/x", ok: true},
		{path: "/home/chris/a:b", ok: false},
		{path: "/home/chris/a,b", ok: false},
		{path: "proj", ok: false},
		{path: "", ok: false},
	} {
		err := CheckOverlayPath(tc.path)
		if (err == nil) != tc.ok {
			t.Errorf("CheckOverlayPath(%q) = %v, want ok %v", tc.path, err, tc.ok)
		}
	}
}

// setMetacopy points metacopyFile at a file made when present is true,
// or at a path that does not exist, for the rest of the test.
func setMetacopy(t *testing.T, present bool) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "metacopy")
	if present {
		if err := os.WriteFile(path, []byte("Y\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := metacopyFile
	metacopyFile = path
	t.Cleanup(func() { metacopyFile = old })
}

func TestMakeOverlay(t *testing.T) {
	for _, tc := range []struct {
		name     string
		metacopy bool
	}{
		{name: "no metacopy in the kernel", metacopy: false},
		{name: "metacopy in the kernel", metacopy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setMetacopy(t, tc.metacopy)
			base := t.TempDir()
			lower := filepath.Join(base, "lower")
			dir := filepath.Join(base, "ov")
			if err := os.Mkdir(lower, 0o755); err != nil {
				t.Fatal(err)
			}
			f := &fake{}
			c := &Client{Runner: f}
			ov, err := c.MakeOverlay(context.Background(), "dax-box", lower, dir, 2)
			if err != nil {
				t.Fatalf("MakeOverlay: %v", err)
			}
			upper := filepath.Join(dir, "2", "upper")
			work := filepath.Join(dir, "2", "work")
			want := Overlay{Volume: "dax-box-ov-2", Lower: lower, Upper: upper, Work: work}
			if ov != want {
				t.Errorf("overlay = %+v, want %+v", ov, want)
			}
			for _, p := range []string{upper, work} {
				fi, err := os.Stat(p)
				if err != nil || !fi.IsDir() {
					t.Fatalf("directory %s: %v", p, err)
				}
				if perm := fi.Mode().Perm(); perm != 0o700 {
					t.Errorf("%s mode = %o, want 700", p, perm)
				}
			}
			opts := "lowerdir=" + lower + ",upperdir=" + upper + ",workdir=" + work
			if tc.metacopy {
				opts += ",metacopy=on"
			}
			wantArgs := []string{
				"volume", "create", "--driver", "local",
				"--opt", "type=overlay", "--opt", "device=overlay", "--opt", "o=" + opts,
				"--label", "dax.box.owner=dax-box", "dax-box-ov-2",
			}
			if got := f.call("volume create"); !slices.Equal(got, wantArgs) {
				t.Errorf("volume create = %q,\n want %q", got, wantArgs)
			}
		})
	}
}

func TestMakeOverlayRefuses(t *testing.T) {
	base := t.TempDir()
	good := filepath.Join(base, "lower")
	if err := os.Mkdir(good, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		lower string
		dir   string
		err   string
	}{
		{name: "comma in lower", lower: filepath.Join(base, "a,b"), dir: filepath.Join(base, "ov"), err: "','"},
		{name: "colon in dir", lower: good, dir: filepath.Join(base, "a:b"), err: "':'"},
		{name: "relative dir", lower: good, dir: "ov", err: "not absolute"},
		{name: "missing lower", lower: filepath.Join(base, "missing"), dir: filepath.Join(base, "ov"), err: "missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setMetacopy(t, false)
			f := &fake{}
			c := &Client{Runner: f}
			_, err := c.MakeOverlay(context.Background(), "dax-box", tc.lower, tc.dir, 0)
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("MakeOverlay error = %v, want one naming %q", err, tc.err)
			}
			if len(f.calls) != 0 {
				t.Errorf("docker calls = %q, want none", f.verbs())
			}
		})
	}
}

func TestRemoveOverlays(t *testing.T) {
	const image = "dax-image"
	for _, tc := range []struct {
		name    string
		answers map[string][]answer
		dir     string // under the test's base; empty for no directory, else made when "ov"
		want    []string
		err     string // a substring of the error; empty for none
		gone    bool   // the directory is removed
	}{
		{
			name:    "removes only the box's overlay volumes then wipes",
			answers: map[string][]answer{"volume ls": {{out: "dax-box-ov-0\ndax-box-ov-1\ndax-box-other\n"}}},
			dir:     "ov",
			want:    []string{"volume ls", "volume rm", "volume rm", "run wipe"},
			gone:    true,
		},
		{
			name: "a failing volume rm still wipes and its error is returned",
			answers: map[string][]answer{
				"volume ls": {{out: "dax-box-ov-0\ndax-box-ov-1\n"}},
				"volume rm": {{err: errors.New("volume is in use")}, {}},
			},
			dir:  "ov",
			want: []string{"volume ls", "volume rm", "volume rm", "run wipe"},
			err:  "volume is in use",
			gone: true,
		},
		{
			name:    "a failing wipe keeps the directory for a retry",
			answers: map[string][]answer{"volume ls": {{out: "dax-box-ov-0\n"}}, "run wipe": {{err: errors.New("no such image")}}},
			dir:     "ov",
			want:    []string{"volume ls", "volume rm", "run wipe"},
			err:     "no such image",
			gone:    false,
		},
		{
			name:    "a failing list still wipes",
			answers: map[string][]answer{"volume ls": {{err: errors.New("daemon down")}}},
			dir:     "ov",
			want:    []string{"volume ls", "run wipe"},
			err:     "daemon down",
			gone:    true,
		},
		{
			name:    "no directory means no wipe",
			answers: map[string][]answer{"volume ls": {{out: "dax-box-ov-0\n"}}},
			want:    []string{"volume ls", "volume rm"},
		},
		{
			name:    "a directory that is not there is not wiped",
			answers: map[string][]answer{"volume ls": {{}}},
			dir:     "gone",
			want:    []string{"volume ls"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			dir := ""
			if tc.dir != "" {
				dir = filepath.Join(base, tc.dir)
			}
			if tc.dir == "ov" {
				if err := os.MkdirAll(filepath.Join(dir, "0", "upper"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			f := &fake{answers: tc.answers}
			c := &Client{Runner: f}
			err := c.RemoveOverlays(context.Background(), "dax-box", image, dir)
			if tc.err == "" && err != nil {
				t.Fatalf("RemoveOverlays: %v", err)
			}
			if tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
				t.Fatalf("RemoveOverlays error = %v, want one naming %q", err, tc.err)
			}
			if !slices.Equal(f.verbs(), tc.want) {
				t.Errorf("docker calls = %q, want %q", f.verbs(), tc.want)
			}
			// The volume ls, the rm of each overlay volume and the wipe, by name.
			if got := f.call("volume ls"); !slices.Equal(got, []string{"volume", "ls", "-q", "--filter", "label=dax.box.owner=dax-box"}) {
				t.Errorf("volume ls = %q", got)
			}
			for _, call := range f.calls {
				if verb(call) == "volume rm" && !strings.HasPrefix(call[len(call)-1], "dax-box-ov-") {
					t.Errorf("removed %q, want only the box's overlay volumes", call[len(call)-1])
				}
			}
			if tc.dir == "ov" && slices.Contains(tc.want, "run wipe") {
				wantWipe := []string{"run", "--rm", "--user", "0:0", "--network", "none", "-v", dir + ":/s", image, "sh", "-c", "rm -rf /s/* /s/.[!.]*"}
				if got := f.call("run wipe"); !slices.Equal(got, wantWipe) {
					t.Errorf("wipe = %q,\n want %q", got, wantWipe)
				}
			}
			if tc.dir == "ov" {
				_, statErr := os.Stat(dir)
				if present := statErr == nil; present == tc.gone {
					t.Errorf("directory %s present = %v, want gone %v", dir, present, tc.gone)
				}
			}
		})
	}
}
