package box

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// shipped is one shipped entry, by name.
func shipped(t *testing.T, name string) Ecosystem {
	t.Helper()
	got, err := Ecosystems(HostConfig{})
	if err != nil {
		t.Fatal(err)
	}
	e, ok := got[name]
	if !ok {
		t.Fatalf("no shipped entry %q", name)
	}
	return e
}

// validEcosystem is an entry that passes every check, to vary.
func validEcosystem() Ecosystem {
	return Ecosystem{
		Detect:  []string{"x.lock"},
		Caches:  []Cache{{Name: "cache", Dir: CacheDir{Path: "/var/cache/x"}, Env: "XCACHE"}},
		Env:     map[string]string{"XOFFLINE": "1"},
		Version: []string{"x", "--version"},
		Pins:    []Pin{{File: ".xversion", Match: `^\s*(\S+)`}},
	}
}

// writeFiles writes each file under dir, with its body.
func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// fakeRun is a HostRun that answers from outs, keyed by the command's words,
// and fails for a command outs does not name. It checks that each command
// runs in an empty directory that is not the test's, under env.
func fakeRun(t *testing.T, env []string, outs map[string]string) HostRun {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return func(_ context.Context, dir string, gotEnv []string, argv []string) (string, error) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return "", err
		}
		if len(entries) != 0 {
			t.Errorf("the command runs in %s, which is not empty", dir)
		}
		if dir == wd {
			t.Errorf("the command runs in the test's own directory %s", dir)
		}
		if !slices.Equal(gotEnv, env) {
			t.Errorf("the command's env is %v, want %v", gotEnv, env)
		}
		key := strings.Join(argv, " ")
		out, ok := outs[key]
		if !ok {
			return "", fmt.Errorf("no output for %s", key)
		}
		return out, nil
	}
}

func TestShippedEcosystems(t *testing.T) {
	got, err := Ecosystems(HostConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if names := sortedNames(got); !slices.Equal(names, []string{"cargo", "go", "npm", "pnpm", "uv"}) {
		t.Errorf("shipped entries are %v, want cargo, go, npm, pnpm, uv", names)
	}
	for _, tc := range []struct {
		name    string
		version []string
	}{
		{"go", []string{"go", "env", "GOVERSION"}},
		{"npm", []string{"node", "--version"}},
		{"pnpm", []string{"pnpm", "--version"}},
		{"cargo", []string{"rustc", "--version"}},
		{"uv", []string{"uv", "--version"}},
	} {
		e := got[tc.name]
		if !slices.Equal(e.Version, tc.version) {
			t.Errorf("%s version is %v, want %v", tc.name, e.Version, tc.version)
		}
		if e.Fetch == nil {
			t.Errorf("%s has no fetch section; every shipped entry has one", tc.name)
		}
	}
	if pnpm := got["pnpm"]; !slices.Equal(pnpm.Caches[0].Dir.Command, []string{"sh", "-c", `dirname "$(pnpm store path)"`}) {
		t.Errorf("pnpm store dir is %v, want the parent of pnpm store path", pnpm.Caches[0].Dir.Command)
	}
	if goE := got["go"]; len(goE.Caches) != 2 || !goE.Caches[0].ReadRoot || goE.Caches[0].Name != "mod" {
		t.Errorf("go caches are %+v, want mod (a read root) and build", goE.Caches)
	}
	if cargo := got["cargo"]; cargo.Caches[0].At != "/home/dax/.cargo/registry" || !slices.Equal(cargo.Caches[0].Replace, []string{"index/**"}) {
		t.Errorf("cargo registry is %+v, want the box's path and index replaced", cargo.Caches[0])
	}
	if uv := got["uv"]; !slices.Equal(uv.Pins[0].Version, []string{"uv", "python", "list", "--only-installed"}) {
		t.Errorf("uv's .python-version pin checks %v", uv.Pins[0].Version)
	}
}

func TestEcosystemsMerge(t *testing.T) {
	for _, tc := range []struct {
		name    string
		h       HostConfig
		count   int
		present string
		detect  []string
		absent  string
	}{
		{
			name:    "a host entry replaces go",
			h:       HostConfig{Ecosystems: map[string]*Ecosystem{"go": {Detect: []string{"go.work"}}}},
			count:   5,
			present: "go",
			detect:  []string{"go.work"},
		},
		{
			name:   "a null removes npm",
			h:      HostConfig{Ecosystems: map[string]*Ecosystem{"npm": nil}},
			count:  4,
			absent: "npm",
		},
		{
			name:    "a new entry adds itself",
			h:       HostConfig{Ecosystems: map[string]*Ecosystem{"make": {Detect: []string{"Makefile"}}}},
			count:   6,
			present: "make",
			detect:  []string{"Makefile"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Ecosystems(tc.h)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != tc.count {
				t.Errorf("%d entries, want %d: %v", len(got), tc.count, sortedNames(got))
			}
			if tc.present != "" {
				if e, ok := got[tc.present]; !ok || !slices.Equal(e.Detect, tc.detect) {
					t.Errorf("%s is %+v, want detect %v", tc.present, e, tc.detect)
				}
			}
			if _, ok := got[tc.absent]; tc.absent != "" && ok {
				t.Errorf("%s is still there", tc.absent)
			}
		})
	}
}

func TestHostConfigEcosystemsJSON(t *testing.T) {
	var h HostConfig
	if err := json.Unmarshal([]byte(`{"ecosystems":{"go":null}}`), &h); err != nil {
		t.Fatal(err)
	}
	e, ok := h.Ecosystems["go"]
	if !ok || e != nil {
		t.Fatalf("go is present %v with value %v; want present and nil", ok, e)
	}
	if err := h.Check(); err != nil {
		t.Fatalf("Check: %v", err)
	}
	got, err := Ecosystems(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got["go"]; ok {
		t.Error("go is still there after its null entry")
	}
}

func TestEcosystemsValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		key    string // the entry's name; "x" when empty
		mutate func(*Ecosystem)
		err    string // a substring of the error; empty for none
	}{
		{name: "a valid entry"},
		{name: "a bad name", key: "Bad_name", err: `"Bad_name"`},
		{name: "a name starting with a digit", key: "1x", err: `"1x"`},
		{name: "a cache with no name", mutate: func(e *Ecosystem) { e.Caches[0].Name = "" }, err: "give a name"},
		{name: "a cache name that is not a name", mutate: func(e *Ecosystem) { e.Caches[0].Name = "Big" }, err: `cache "Big"`},
		{name: "two caches with one name", mutate: func(e *Ecosystem) {
			e.Caches = append(e.Caches, Cache{Name: "cache", Dir: CacheDir{Path: "/y"}})
		}, err: "used twice"},
		{name: "a cache with no dir", mutate: func(e *Ecosystem) { e.Caches[0].Dir = CacheDir{} }, err: "give a path or a command"},
		{name: "a cache with a path and a command", mutate: func(e *Ecosystem) {
			e.Caches[0].Dir = CacheDir{Path: "/a", Command: []string{"x"}}
		}, err: "not both"},
		{name: "a relative dir", mutate: func(e *Ecosystem) { e.Caches[0].Dir = CacheDir{Path: "cache/x"} }, err: "absolute, clean"},
		{name: "a dir that is not clean", mutate: func(e *Ecosystem) { e.Caches[0].Dir = CacheDir{Path: "/a/../b"} }, err: "absolute, clean"},
		{name: "a dir with a trailing slash", mutate: func(e *Ecosystem) { e.Caches[0].Dir = CacheDir{Path: "/a/"} }, err: "absolute, clean"},
		{name: "an empty command", mutate: func(e *Ecosystem) { e.Caches[0].Dir = CacheDir{Command: []string{}} }, err: "first element is the program"},
		{name: "a command with an empty program", mutate: func(e *Ecosystem) { e.Caches[0].Dir = CacheDir{Command: []string{""}} }, err: "first element is the program"},
		{name: "a relative at", mutate: func(e *Ecosystem) { e.Caches[0].At = "rel" }, err: `at "rel"`},
		{name: "an at that is not clean", mutate: func(e *Ecosystem) { e.Caches[0].At = "/a/./b" }, err: "at"},
		{name: "a cache env that is not a name", mutate: func(e *Ecosystem) { e.Caches[0].Env = "a-b" }, err: `env "a-b"`},
		{name: "an env key that is not a name", mutate: func(e *Ecosystem) { e.Env = map[string]string{"1X": "v"} }, err: `env "1X"`},
		{name: "an absolute replace pattern", mutate: func(e *Ecosystem) { e.Caches[0].Replace = []string{"/x/**"} }, err: "replace"},
		{name: "a replace pattern with ..", mutate: func(e *Ecosystem) { e.Caches[0].Replace = []string{"../x"} }, err: "replace"},
		{name: "an empty version", mutate: func(e *Ecosystem) { e.Version = []string{} }, err: "version"},
		{name: "a version with an empty program", mutate: func(e *Ecosystem) { e.Version = []string{""} }, err: "version"},
		{name: "an absolute detect name", mutate: func(e *Ecosystem) { e.Detect = []string{"/x"} }, err: `detect "/x"`},
		{name: "a detect name with ..", mutate: func(e *Ecosystem) { e.Detect = []string{"../x"} }, err: "detect"},
		{name: "an empty detect name", mutate: func(e *Ecosystem) { e.Detect = []string{""} }, err: "detect"},
		{name: "a pin with an empty file", mutate: func(e *Ecosystem) { e.Pins[0].File = "" }, err: "pin"},
		{name: "a pin file with ..", mutate: func(e *Ecosystem) { e.Pins[0].File = "../x" }, err: "pin"},
		{name: "an absolute pin file", mutate: func(e *Ecosystem) { e.Pins[0].File = "/x" }, err: "pin"},
		{name: "a pin match that does not compile", mutate: func(e *Ecosystem) { e.Pins[0].Match = "(" }, err: "match"},
		{name: "a pin match with no group", mutate: func(e *Ecosystem) { e.Pins[0].Match = "abc" }, err: "group"},
		{name: "a pin version that is empty", mutate: func(e *Ecosystem) { e.Pins[0].Version = []string{} }, err: "version"},
		{name: "a pin version with an empty program", mutate: func(e *Ecosystem) { e.Pins[0].Version = []string{""} }, err: "version"},
		{name: "a valid fetch section", mutate: func(e *Ecosystem) {
			f := validFetch()
			e.Fetch = &f
		}},
		{name: "a fetch section with no hosts", mutate: func(e *Ecosystem) {
			f := validFetch()
			f.Hosts = nil
			e.Fetch = &f
		}, err: `ecosystems "x" fetch: hosts`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := validEcosystem()
			if tc.mutate != nil {
				tc.mutate(&e)
			}
			key := tc.key
			if key == "" {
				key = "x"
			}
			_, err := Ecosystems(HostConfig{Ecosystems: map[string]*Ecosystem{key: &e}})
			if tc.err == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("error %v, want one containing %q", err, tc.err)
			}
		})
	}
}

func TestCacheDirJSON(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		want CacheDir
		err  bool
	}{
		{name: "a path", in: `"/home/dax/.cache/go"`, want: CacheDir{Path: "/home/dax/.cache/go"}},
		{name: "a command", in: `["go","env","GOCACHE"]`, want: CacheDir{Command: []string{"go", "env", "GOCACHE"}}},
		{name: "a number", in: `5`, err: true},
		{name: "an object", in: `{"path":"/a"}`, err: true},
		{name: "null", in: `null`, err: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var d CacheDir
			err := json.Unmarshal([]byte(tc.in), &d)
			if tc.err {
				if err == nil {
					t.Fatalf("read %+v, want an error", d)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(d, tc.want) {
				t.Fatalf("read %+v, want %+v", d, tc.want)
			}
			b, err := json.Marshal(d)
			if err != nil {
				t.Fatal(err)
			}
			var back CacheDir
			if err := json.Unmarshal(b, &back); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(back, d) {
				t.Errorf("round trip of %s gave %+v, want %+v", b, back, d)
			}
		})
	}
}

func TestMinimalEnv(t *testing.T) {
	for _, tc := range []struct {
		name   string
		e      Ecosystem
		lookup map[string]string
		want   []string
	}{
		{
			name: "the names the entry and its caches name, with their values",
			e: Ecosystem{
				Env:    map[string]string{"GOPROXY": "off", "HOME": "ignored"},
				Caches: []Cache{{Name: "mod", Env: "GOMODCACHE"}, {Name: "build", Env: "GOCACHE"}, {Name: "bare"}},
			},
			lookup: map[string]string{"HOME": "/home/dax", "PATH": "/usr/bin", "GOMODCACHE": "/m", "GOPROXY": "https://x", "SECRET": "s"},
			want:   []string{"GOMODCACHE=/m", "GOPROXY=https://x", "HOME=/home/dax", "PATH=/usr/bin"},
		},
		{
			name:   "a name lookup does not have is left out",
			e:      Ecosystem{Caches: []Cache{{Name: "build", Env: "GOCACHE"}}},
			lookup: map[string]string{"PATH": "/usr/bin"},
			want:   []string{"PATH=/usr/bin"},
		},
		{
			name:   "nothing to look up",
			e:      Ecosystem{},
			lookup: map[string]string{},
		},
		{
			name:   "an empty value is kept",
			e:      Ecosystem{},
			lookup: map[string]string{"HOME": "", "PATH": "/p"},
			want:   []string{"HOME=", "PATH=/p"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := MinimalEnv(tc.e, func(k string) (string, bool) {
				v, ok := tc.lookup[k]
				return v, ok
			})
			if !slices.Equal(got, tc.want) {
				t.Errorf("env is %v, want %v", got, tc.want)
			}
			if !slices.IsSorted(got) {
				t.Errorf("env %v is not sorted", got)
			}
		})
	}
}

func TestResolveCaches(t *testing.T) {
	tmp := t.TempDir()
	env := []string{"HOME=/h", "PATH=/p"}
	goMod := []string{"go", "env", "GOMODCACHE"}
	cmdKey := strings.Join(goMod, " ")
	for _, tc := range []struct {
		name   string
		caches []Cache
		outs   map[string]string
		want   []ResolvedCache
		err    bool
	}{
		{
			name:   "a path that is there",
			caches: []Cache{{Name: "mod", Dir: CacheDir{Path: tmp}, Env: "GOMODCACHE", ReadRoot: true, Replace: []string{"index/**"}}},
			want:   []ResolvedCache{{Name: "mod", Host: tmp, At: tmp, Env: "GOMODCACHE", ReadRoot: true, Replace: []string{"index/**"}}},
		},
		{
			name:   "a path that is missing",
			caches: []Cache{{Name: "git", Dir: CacheDir{Path: filepath.Join(tmp, "nope")}}},
			want:   []ResolvedCache{{Name: "git", Host: filepath.Join(tmp, "nope"), At: filepath.Join(tmp, "nope"), Missing: true}},
		},
		{
			name:   "an at that differs from the host",
			caches: []Cache{{Name: "registry", Dir: CacheDir{Path: tmp}, At: "/home/dax/.cargo/registry"}},
			want:   []ResolvedCache{{Name: "registry", Host: tmp, At: "/home/dax/.cargo/registry"}},
		},
		{
			name:   "a command that prints a path",
			caches: []Cache{{Name: "mod", Dir: CacheDir{Command: goMod}, Env: "GOMODCACHE"}},
			outs:   map[string]string{cmdKey: tmp + "\n"},
			want:   []ResolvedCache{{Name: "mod", Host: tmp, At: tmp, Env: "GOMODCACHE"}},
		},
		{
			name:   "a command that prints a missing path",
			caches: []Cache{{Name: "mod", Dir: CacheDir{Command: goMod}}},
			outs:   map[string]string{cmdKey: filepath.Join(tmp, "gone") + "\n"},
			want:   []ResolvedCache{{Name: "mod", Host: filepath.Join(tmp, "gone"), At: filepath.Join(tmp, "gone"), Missing: true}},
		},
		{
			name:   "a command with empty output",
			caches: []Cache{{Name: "mod", Dir: CacheDir{Command: goMod}}},
			outs:   map[string]string{cmdKey: "\n"},
			err:    true,
		},
		{
			name:   "a command with two lines",
			caches: []Cache{{Name: "mod", Dir: CacheDir{Command: goMod}}},
			outs:   map[string]string{cmdKey: tmp + "\n" + tmp + "\n"},
			err:    true,
		},
		{
			name:   "a command with a relative path",
			caches: []Cache{{Name: "mod", Dir: CacheDir{Command: goMod}}},
			outs:   map[string]string{cmdKey: "rel/dir\n"},
			err:    true,
		},
		{
			name:   "a command that fails",
			caches: []Cache{{Name: "mod", Dir: CacheDir{Command: goMod}}},
			err:    true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := fakeRun(t, env, tc.outs)
			got, err := ResolveCaches(t.Context(), run, Ecosystem{Caches: tc.caches}, env)
			if tc.err {
				if err == nil {
					t.Fatalf("resolved %+v, want an error", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("resolved %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestRunOnHost(t *testing.T) {
	dir := t.TempDir()
	physical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=/home/dax"}
	for _, tc := range []struct {
		name   string
		argv   []string
		want   string
		errHas string
	}{
		{name: "the directory and the environment it gets", argv: []string{"sh", "-c", `pwd -P; echo "$HOME"`}, want: physical + "\n/home/dax\n"},
		{name: "stderr in the error", argv: []string{"sh", "-c", "echo boom >&2; exit 3"}, errHas: "boom"},
		{name: "no command", argv: nil, errHas: "no command"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := RunOnHost(t.Context(), dir, env, tc.argv)
			if tc.errHas != "" {
				if err == nil || !strings.Contains(err.Error(), tc.errHas) {
					t.Fatalf("error %v, want one containing %q", err, tc.errHas)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if out != tc.want {
				t.Errorf("stdout %q, want %q", out, tc.want)
			}
		})
	}
}

func TestAtOrWithin(t *testing.T) {
	for _, tc := range []struct {
		parent, p string
		want      bool
	}{
		{"/a/b", "/a/b", true},
		{"/a/b", "/a/b/c", true},
		{"/a/b", "/a/bc", false},
		{"/a/bc", "/a/b", false},
		{"/", "/x", true},
		{"/a/b", "/a", false},
		{"/a/b", "/a/b/../c", false},
	} {
		if got := atOrWithin(tc.parent, tc.p); got != tc.want {
			t.Errorf("atOrWithin(%q, %q) = %v, want %v", tc.parent, tc.p, got, tc.want)
		}
	}
}

func TestCheckCache(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home", "dax")
	project := filepath.Join(base, "work", "app")
	sibling := filepath.Join(base, "work", "appx")
	repo := filepath.Join(base, "work", "lib")
	fine := filepath.Join(base, "work", "cache")
	sshy := filepath.Join(base, "sshy")
	gh := filepath.Join(base, "gh")
	npmy := filepath.Join(base, "npmy")
	for _, d := range []string{home, project, sibling, repo, fine, sshy, gh, npmy} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFiles(t, base, map[string]string{
		"sshy/.ssh/id":        "k",
		"gh/.config/gh/hosts": "h",
		"npmy/.npmrc":         "t",
		"work/lib/.git/HEAD":  "ref",
	})
	for _, tc := range []struct {
		name      string
		c         ResolvedCache
		forbidden []string
		err       string // a substring of the error; empty for none
	}{
		{name: "a fine directory", c: ResolvedCache{Name: "c", Host: fine, At: fine}, forbidden: []string{project, repo + "/.git"}},
		{name: "the home directory", c: ResolvedCache{Name: "c", Host: home, At: home}, err: "home directory"},
		{name: "an ancestor of home", c: ResolvedCache{Name: "c", Host: filepath.Dir(home), At: filepath.Dir(home)}, err: "ancestors"},
		{name: "the root", c: ResolvedCache{Name: "c", Host: "/", At: "/", Missing: true}, err: "ancestors"},
		{name: "a directory holding .ssh", c: ResolvedCache{Name: "c", Host: sshy, At: sshy}, err: ".ssh"},
		{name: "a directory holding .config/gh", c: ResolvedCache{Name: "c", Host: gh, At: gh}, err: ".config/gh"},
		{name: "a directory holding an .npmrc", c: ResolvedCache{Name: "c", Host: npmy, At: npmy}, err: ".npmrc"},
		{name: "inside the project", c: ResolvedCache{Name: "c", Host: filepath.Join(project, "cache"), At: filepath.Join(project, "cache")}, forbidden: []string{project}, err: "git directory"},
		{name: "the project itself", c: ResolvedCache{Name: "c", Host: project, At: project}, forbidden: []string{project}, err: "git directory"},
		{name: "containing a git directory", c: ResolvedCache{Name: "c", Host: repo, At: repo}, forbidden: []string{repo + "/.git"}, err: "git directory"},
		{name: "a sibling sharing a prefix", c: ResolvedCache{Name: "c", Host: sibling, At: sibling}, forbidden: []string{project}},
		{name: "an at inside the project", c: ResolvedCache{Name: "c", Host: fine, At: filepath.Join(project, "x")}, forbidden: []string{project}, err: `at "`},
		{name: "an at that is home", c: ResolvedCache{Name: "c", Host: fine, At: home}, err: "home directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckCache(tc.c, home, tc.forbidden)
			if tc.err == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("error %v, want one containing %q", err, tc.err)
			}
		})
	}
}

func TestDetect(t *testing.T) {
	goEntry := shipped(t, "go")
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  bool
	}{
		{name: "a go.mod", files: map[string]string{"go.mod": "module x\n"}, want: true},
		{name: "a go.work alone", files: map[string]string{"go.work": "go 1.26\n"}, want: true},
		{name: "neither", files: map[string]string{"main.go": "package main\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, tc.files)
			if got := Detect(dir, goEntry); got != tc.want {
				t.Errorf("Detect = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPinWarnings(t *testing.T) {
	env := []string{"HOME=/h", "PATH=/p"}
	uvList := "uv python list --only-installed"
	for _, tc := range []struct {
		name       string
		entry      string
		files      map[string]string
		outs       map[string]string
		versionOut string
		want       []string
	}{
		{
			name:       "a matching pin gives no warning",
			entry:      "go",
			files:      map[string]string{"go.mod": "module x\n\ntoolchain go1.26.12\n"},
			versionOut: "go1.26.12\n",
		},
		{
			name:       "a differing pin warns",
			entry:      "go",
			files:      map[string]string{"go.mod": "module x\n\ntoolchain go1.25.1\n"},
			versionOut: "go1.26.12\n",
			want:       []string{"go.mod asks for go 1.25.1, the box has go1.26.12"},
		},
		{
			name:       "no pin file gives no warning",
			entry:      "go",
			versionOut: "go1.26.12\n",
		},
		{
			name:       "a file with no match gives no warning",
			entry:      "go",
			files:      map[string]string{"go.mod": "module x\n"},
			versionOut: "go1.26.12\n",
		},
		{
			name:       "a pin's own version command is the one compared",
			entry:      "uv",
			files:      map[string]string{".python-version": "3.13\n"},
			outs:       map[string]string{uvList: "cpython-3.13.1-linux\n"},
			versionOut: "uv 0.9.0\n",
		},
		{
			name:       "a pin's own version command that differs warns with its first line",
			entry:      "uv",
			files:      map[string]string{".python-version": "3.13\n"},
			outs:       map[string]string{uvList: "cpython-3.12.1-linux\ncpython-3.12.2-linux\n"},
			versionOut: "uv 0.9.0\n",
			want:       []string{".python-version asks for uv 3.13, the box has cpython-3.12.1-linux"},
		},
		{
			name:       "a pin whose version command fails warns",
			entry:      "uv",
			files:      map[string]string{".python-version": "3.13\n"},
			versionOut: "uv 0.9.0\n",
			want:       []string{".python-version: the box's version command for it failed: no output for " + uvList},
		},
		{
			name:       "a match past the first 64 KiB is not read",
			entry:      "go",
			files:      map[string]string{"go.mod": strings.Repeat("\n", 64<<10) + "toolchain go1.25.1\n"},
			versionOut: "go1.26.12\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, tc.files)
			got := PinWarnings(t.Context(), tc.entry, fakeRun(t, env, tc.outs), dir, shipped(t, tc.entry), tc.versionOut, env)
			if !slices.Equal(got, tc.want) {
				t.Errorf("warnings %q, want %q", got, tc.want)
			}
		})
	}
}
