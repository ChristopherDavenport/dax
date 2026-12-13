package box

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// cacheFixture is the directories a PrepareCaches test works in: the
// project, the state directory, the daemon's home, and the host's caches.
// Every one lies under base, and none inside another.
type cacheFixture struct {
	base, project, state, home, host string
}

func newCacheFixture(t *testing.T) cacheFixture {
	t.Helper()
	base := t.TempDir()
	fx := cacheFixture{
		base:    base,
		project: filepath.Join(base, "proj"),
		state:   filepath.Join(base, "state"),
		home:    filepath.Join(base, "home"),
		host:    filepath.Join(base, "host"),
	}
	for _, d := range []string{fx.project, fx.state, fx.home, fx.host} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return fx
}

// hostDir makes a host cache directory named name under the host's caches
// and returns its path.
func (fx cacheFixture) hostDir(t *testing.T, name string) string {
	t.Helper()
	d := filepath.Join(fx.host, name)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	return d
}

// cacheRun is a HostRun that answers from outs, keyed by the command's words
// joined with spaces, and fails for a command outs does not name.
func cacheRun(outs map[string]string) HostRun {
	return func(_ context.Context, _ string, _ []string, argv []string) (string, error) {
		key := strings.Join(argv, " ")
		out, ok := outs[key]
		if !ok {
			return "", fmt.Errorf("no output for %s", key)
		}
		return out, nil
	}
}

// cacheCommand is the key, for cacheRun, of the command that prints the
// directory of the named cache of eco's entry in ecos.
func cacheCommand(t *testing.T, ecos map[string]Ecosystem, eco, name string) string {
	t.Helper()
	for _, c := range ecos[eco].Caches {
		if c.Name == name && c.Dir.Command != nil {
			return strings.Join(c.Dir.Command, " ")
		}
	}
	t.Fatalf("no command for %s cache %q", eco, name)
	return ""
}

// cacheLookup is the host's environment for a PrepareCaches test: HOME and
// PATH only.
func cacheLookup(name string) (string, bool) {
	v, ok := map[string]string{"HOME": "/home/me", "PATH": "/usr/bin"}[name]
	return v, ok
}

// goOuts is what the shipped go entry's commands print for the host caches
// mod and build.
func goOuts(t *testing.T, ecos map[string]Ecosystem, mod, build string) map[string]string {
	t.Helper()
	return map[string]string{
		cacheCommand(t, ecos, "go", "mod"):   mod + "\n",
		cacheCommand(t, ecos, "go", "build"): build + "\n",
		"go env GOVERSION":                   "go1.26.12\n",
	}
}

// cacheCase is one PrepareCaches scenario: setup writes the tree's files,
// makes the host directories and returns the entries, the repositories and
// the host commands' output; answers are the fake docker's answers, by verb;
// check looks at what came back.
type cacheCase struct {
	name    string
	setup   func(t *testing.T, fx cacheFixture) (ecos map[string]Ecosystem, repos []string, outs map[string]string)
	answers map[string][]answer
	err     bool
	check   func(t *testing.T, fx cacheFixture, got CacheSet, next int)
}

func TestPrepareCaches(t *testing.T) {
	for _, tc := range []cacheCase{
		{
			name: "nothing detected",
			setup: func(t *testing.T, fx cacheFixture) (map[string]Ecosystem, []string, map[string]string) {
				ecos, err := Ecosystems(HostConfig{})
				if err != nil {
					t.Fatal(err)
				}
				return ecos, nil, nil
			},
			check: func(t *testing.T, fx cacheFixture, got CacheSet, next int) {
				if len(got.Applied) != 0 || len(got.Mounts) != 0 || len(got.Caches) != 0 || len(got.Overlays) != 0 || len(got.Env) != 0 || len(got.Notes) != 0 {
					t.Errorf("set = %+v, want nothing", got)
				}
				if next != 3 {
					t.Errorf("next = %d, want the first given, 3", next)
				}
			},
		},
		{
			name: "a go.mod in a repository",
			setup: func(t *testing.T, fx cacheFixture) (map[string]Ecosystem, []string, map[string]string) {
				repo := filepath.Join(fx.base, "repo")
				writeFiles(t, repo, map[string]string{"go.mod": "module x\n\ngo 1.26\n"})
				ecos, err := Ecosystems(HostConfig{})
				if err != nil {
					t.Fatal(err)
				}
				mod, build := fx.hostDir(t, "gomod"), fx.hostDir(t, "gobuild")
				return ecos, []string{repo}, goOuts(t, ecos, mod, build)
			},
			check: func(t *testing.T, fx cacheFixture, got CacheSet, next int) {
				mod, build := filepath.Join(fx.host, "gomod"), filepath.Join(fx.host, "gobuild")
				if !slices.Equal(got.Applied, []string{"go"}) {
					t.Errorf("applied = %v, want [go]", got.Applied)
				}
				wantMounts := []Mount{
					{Volume: true, Source: "dax-app-ov-3", Target: mod},
					{Volume: true, Source: "dax-app-ov-4", Target: build},
				}
				if !reflect.DeepEqual(got.Mounts, wantMounts) {
					t.Errorf("mounts = %+v, want %+v", got.Mounts, wantMounts)
				}
				wantCaches := []BoxCache{
					{Eco: "go", Name: "mod", At: mod, Volume: "dax-app-ov-3"},
					{Eco: "go", Name: "build", At: build, Volume: "dax-app-ov-4"},
				}
				if !reflect.DeepEqual(got.Caches, wantCaches) {
					t.Errorf("caches = %+v, want %+v", got.Caches, wantCaches)
				}
				if next != 5 {
					t.Errorf("next = %d, want 5", next)
				}
				if len(got.Overlays) != 2 || got.Overlays[0].Lower != mod || got.Overlays[1].Lower != build {
					t.Errorf("overlays = %+v, want lowers %s and %s", got.Overlays, mod, build)
				}
				wantEnv := []string{"GOCACHE=" + build, "GOMODCACHE=" + mod, "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local"}
				if !slices.Equal(got.Env, wantEnv) {
					t.Errorf("env = %q, want %q", got.Env, wantEnv)
				}
				if !slices.Equal(got.ReadRoots, []string{mod}) {
					t.Errorf("read roots = %v, want the mod cache", got.ReadRoots)
				}
				if !reflect.DeepEqual(got.Versions, map[string]string{"go": "go1.26.12"}) {
					t.Errorf("versions = %v", got.Versions)
				}
				if len(got.Notes) != 0 {
					t.Errorf("notes = %q, want none", got.Notes)
				}
			},
		},
		{
			name: "cargo home holds its caches so its tmpfs is dot cargo",
			setup: func(t *testing.T, fx cacheFixture) (map[string]Ecosystem, []string, map[string]string) {
				writeFiles(t, fx.project, map[string]string{"Cargo.toml": "[package]\n"})
				ecos, err := Ecosystems(HostConfig{})
				if err != nil {
					t.Fatal(err)
				}
				reg, git := fx.hostDir(t, "registry"), fx.hostDir(t, "git")
				outs := map[string]string{
					cacheCommand(t, ecos, "cargo", "registry"): reg + "\n",
					cacheCommand(t, ecos, "cargo", "git"):      git + "\n",
					"rustc --version":                          "rustc 1.90.0\n",
				}
				return ecos, nil, outs
			},
			check: func(t *testing.T, fx cacheFixture, got CacheSet, next int) {
				if !slices.Equal(got.Tmpfs, []string{"/home/dax/.cargo"}) {
					t.Errorf("tmpfs = %v, want [/home/dax/.cargo]", got.Tmpfs)
				}
				wantEnv := []string{"CARGO_HOME=/home/dax/.cargo", "CARGO_NET_OFFLINE=true"}
				if !slices.Equal(got.Env, wantEnv) {
					t.Errorf("env = %q, want %q", got.Env, wantEnv)
				}
				wantTargets := []string{"/home/dax/.cargo/registry", "/home/dax/.cargo/git"}
				if len(got.Mounts) != 2 || got.Mounts[0].Target != wantTargets[0] || got.Mounts[1].Target != wantTargets[1] {
					t.Errorf("mounts = %+v, want targets %v", got.Mounts, wantTargets)
				}
				if !slices.Equal(got.ReadRoots, []string{"/home/dax/.cargo/registry"}) {
					t.Errorf("read roots = %v", got.ReadRoots)
				}
				if got.Versions["cargo"] != "rustc 1.90.0" {
					t.Errorf("versions = %v", got.Versions)
				}
			},
		},
		{
			name: "a missing host cache is an empty lower under the state directory",
			setup: func(t *testing.T, fx cacheFixture) (map[string]Ecosystem, []string, map[string]string) {
				writeFiles(t, fx.project, map[string]string{"go.mod": "module x\n"})
				ecos, err := Ecosystems(HostConfig{})
				if err != nil {
					t.Fatal(err)
				}
				build := fx.hostDir(t, "gobuild")
				missing := filepath.Join(fx.host, "gomod-missing")
				return ecos, nil, goOuts(t, ecos, missing, build)
			},
			check: func(t *testing.T, fx cacheFixture, got CacheSet, next int) {
				lower := filepath.Join(fx.state, "cache-lower", "go-mod")
				fi, err := os.Stat(lower)
				if err != nil || !fi.IsDir() {
					t.Fatalf("the lower directory %s: %v, want a directory", lower, err)
				}
				if len(got.Overlays) != 2 || got.Overlays[0].Lower != lower {
					t.Errorf("overlays = %+v, want the first lower %s", got.Overlays, lower)
				}
				if len(got.Notes) != 0 {
					t.Errorf("notes = %q, want none", got.Notes)
				}
			},
		},
		{
			name: "a cache command that fails gives a note and no mounts for its entry",
			setup: func(t *testing.T, fx cacheFixture) (map[string]Ecosystem, []string, map[string]string) {
				writeFiles(t, fx.project, map[string]string{"go.mod": "module x\n"})
				ecos, err := Ecosystems(HostConfig{})
				if err != nil {
					t.Fatal(err)
				}
				// No output for the mod cache's command: the entry's caches fail together.
				return ecos, nil, map[string]string{"go env GOVERSION": "go1.26.12\n"}
			},
			check: func(t *testing.T, fx cacheFixture, got CacheSet, next int) {
				if len(got.Mounts) != 0 || len(got.Overlays) != 0 || len(got.ReadRoots) != 0 {
					t.Errorf("mounts = %+v, want none", got.Mounts)
				}
				wantEnv := []string{"GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local"}
				if !slices.Equal(got.Env, wantEnv) {
					t.Errorf("env = %q, want the entry's own %q", got.Env, wantEnv)
				}
				if len(got.Notes) != 1 || !strings.HasPrefix(got.Notes[0], "go: caches not mounted: ") {
					t.Errorf("notes = %q, want one naming go's caches", got.Notes)
				}
				if got.Versions["go"] != "go1.26.12" {
					t.Errorf("versions = %v: the version step runs after a failed cache", got.Versions)
				}
				if next != 3 {
					t.Errorf("next = %d, want 3", next)
				}
			},
		},
		{
			name: "a cache refused by CheckCache is skipped with a note",
			setup: func(t *testing.T, fx cacheFixture) (map[string]Ecosystem, []string, map[string]string) {
				writeFiles(t, fx.project, map[string]string{"go.mod": "module x\n"})
				ecos, err := Ecosystems(HostConfig{})
				if err != nil {
					t.Fatal(err)
				}
				mod := fx.hostDir(t, "gomod")
				writeFiles(t, mod, map[string]string{".ssh/config": "Host *\n"})
				build := fx.hostDir(t, "gobuild")
				return ecos, nil, goOuts(t, ecos, mod, build)
			},
			check: func(t *testing.T, fx cacheFixture, got CacheSet, next int) {
				build := filepath.Join(fx.host, "gobuild")
				if len(got.Mounts) != 1 || got.Mounts[0].Target != build {
					t.Errorf("mounts = %+v, want only the build cache at %s", got.Mounts, build)
				}
				if len(got.Notes) != 1 || !strings.HasPrefix(got.Notes[0], "go cache mod: not mounted: ") || !strings.Contains(got.Notes[0], ".ssh") {
					t.Errorf("notes = %q, want one refusal of the mod cache naming .ssh", got.Notes)
				}
				if next != 4 {
					t.Errorf("next = %d, want 4", next)
				}
			},
		},
		{
			name: "npm and pnpm both detected apply and set npm_config_offline once",
			setup: func(t *testing.T, fx cacheFixture) (map[string]Ecosystem, []string, map[string]string) {
				writeFiles(t, fx.project, map[string]string{"package.json": "{}\n", "pnpm-lock.yaml": "lockfileVersion: '9.0'\n"})
				ecos, err := Ecosystems(HostConfig{})
				if err != nil {
					t.Fatal(err)
				}
				outs := map[string]string{
					cacheCommand(t, ecos, "npm", "cache"):  fx.hostDir(t, "npmcache") + "\n",
					cacheCommand(t, ecos, "pnpm", "store"): fx.hostDir(t, "pnpmstore") + "\n",
					"node --version":                       "v22.0.0\n",
					"pnpm --version":                       "9.0.0\n",
				}
				return ecos, nil, outs
			},
			check: func(t *testing.T, fx cacheFixture, got CacheSet, next int) {
				if !slices.Equal(got.Applied, []string{"npm", "pnpm"}) {
					t.Errorf("applied = %v, want [npm pnpm]", got.Applied)
				}
				wantEnv := []string{
					"npm_config_cache=" + filepath.Join(fx.host, "npmcache"),
					"npm_config_offline=true",
					"npm_config_store_dir=" + filepath.Join(fx.host, "pnpmstore"),
					"npm_config_update_notifier=false",
				}
				if !slices.Equal(got.Env, wantEnv) {
					t.Errorf("env = %q, want %q", got.Env, wantEnv)
				}
				if len(got.Notes) != 0 {
					t.Errorf("notes = %q, want none for the same value", got.Notes)
				}
			},
		},
		{
			name: "a conflicting value from a later entry keeps the first by name and is noted",
			setup: func(t *testing.T, fx cacheFixture) (map[string]Ecosystem, []string, map[string]string) {
				writeFiles(t, fx.project, map[string]string{"package.json": "{}\n", "pnpm-lock.yaml": "lockfileVersion: '9.0'\n"})
				ecos, err := Ecosystems(HostConfig{})
				if err != nil {
					t.Fatal(err)
				}
				pnpm := ecos["pnpm"]
				pnpm.Env = map[string]string{"npm_config_offline": "false"}
				ecos["pnpm"] = pnpm
				outs := map[string]string{
					cacheCommand(t, ecos, "npm", "cache"):  fx.hostDir(t, "npmcache") + "\n",
					cacheCommand(t, ecos, "pnpm", "store"): fx.hostDir(t, "pnpmstore") + "\n",
					"node --version":                       "v22.0.0\n",
					"pnpm --version":                       "9.0.0\n",
				}
				return ecos, nil, outs
			},
			check: func(t *testing.T, fx cacheFixture, got CacheSet, next int) {
				if !slices.Contains(got.Env, "npm_config_offline=true") {
					t.Errorf("env = %q, want npm's npm_config_offline=true kept", got.Env)
				}
				want := []string{"npm_config_offline: pnpm wants false, npm set true"}
				if !slices.Equal(got.Notes, want) {
					t.Errorf("notes = %q, want %q", got.Notes, want)
				}
			},
		},
		{
			name: "two caches with the same at: the second is skipped with a note",
			setup: func(t *testing.T, fx cacheFixture) (map[string]Ecosystem, []string, map[string]string) {
				writeFiles(t, fx.project, map[string]string{"a.lock": "", "b.lock": ""})
				ecos := map[string]Ecosystem{
					"a": {Detect: []string{"a.lock"}, Caches: []Cache{{Name: "x", Dir: CacheDir{Path: fx.hostDir(t, "a")}, At: "/home/dax/shared"}}},
					"b": {Detect: []string{"b.lock"}, Caches: []Cache{{Name: "y", Dir: CacheDir{Path: fx.hostDir(t, "b")}, At: "/home/dax/shared", Env: "B_CACHE"}}},
				}
				return ecos, nil, nil
			},
			check: func(t *testing.T, fx cacheFixture, got CacheSet, next int) {
				if !slices.Equal(got.Applied, []string{"a", "b"}) {
					t.Errorf("applied = %v, want [a b]", got.Applied)
				}
				if len(got.Mounts) != 1 || got.Mounts[0].Target != "/home/dax/shared" || got.Overlays[0].Lower != filepath.Join(fx.host, "a") {
					t.Errorf("mounts = %+v, want only a's cache at /home/dax/shared", got.Mounts)
				}
				if len(got.Env) != 0 {
					t.Errorf("env = %q, want none: the skipped cache sets no variable", got.Env)
				}
				want := []string{"b cache y: not mounted: the box already has a cache at /home/dax/shared"}
				if !slices.Equal(got.Notes, want) {
					t.Errorf("notes = %q, want %q", got.Notes, want)
				}
				if next != 4 {
					t.Errorf("next = %d, want 4", next)
				}
			},
		},
		{
			name: "a version command that fails gives a note and no version",
			setup: func(t *testing.T, fx cacheFixture) (map[string]Ecosystem, []string, map[string]string) {
				writeFiles(t, fx.project, map[string]string{"go.mod": "module x\n"})
				ecos, err := Ecosystems(HostConfig{})
				if err != nil {
					t.Fatal(err)
				}
				mod, build := fx.hostDir(t, "gomod"), fx.hostDir(t, "gobuild")
				outs := goOuts(t, ecos, mod, build)
				delete(outs, "go env GOVERSION")
				return ecos, nil, outs
			},
			check: func(t *testing.T, fx cacheFixture, got CacheSet, next int) {
				if len(got.Mounts) != 2 {
					t.Errorf("mounts = %+v, want both go caches still mounted", got.Mounts)
				}
				if _, ok := got.Versions["go"]; ok {
					t.Errorf("versions = %v, want no go version", got.Versions)
				}
				if len(got.Notes) != 1 || !strings.HasPrefix(got.Notes[0], "go: go env GOVERSION failed on this machine: ") {
					t.Errorf("notes = %q, want one naming the failed version command", got.Notes)
				}
			},
		},
		{
			name: "an overlay whose path cannot be named is a note and not mounted",
			setup: func(t *testing.T, fx cacheFixture) (map[string]Ecosystem, []string, map[string]string) {
				writeFiles(t, fx.project, map[string]string{"x.lock": ""})
				// A host directory with a comma in its name cannot be an overlay's lower.
				comma := filepath.Join(fx.base, "a,b")
				if err := os.MkdirAll(comma, 0o755); err != nil {
					t.Fatal(err)
				}
				ecos := map[string]Ecosystem{"x": {Detect: []string{"x.lock"}, Caches: []Cache{{Name: "c", Dir: CacheDir{Path: comma}}}}}
				return ecos, nil, nil
			},
			check: func(t *testing.T, fx cacheFixture, got CacheSet, next int) {
				if len(got.Mounts) != 0 || len(got.Overlays) != 0 || next != 3 {
					t.Errorf("mounts = %+v, next = %d; want no overlay and the first number given, 3", got.Mounts, next)
				}
				if len(got.Notes) != 1 || !strings.HasPrefix(got.Notes[0], "x cache c: not mounted: ") || !strings.Contains(got.Notes[0], "holds ':' or ','") {
					t.Errorf("notes = %q, want one naming the path", got.Notes)
				}
			},
		},
		{
			name: "a docker failure making an overlay is an error",
			setup: func(t *testing.T, fx cacheFixture) (map[string]Ecosystem, []string, map[string]string) {
				writeFiles(t, fx.project, map[string]string{"x.lock": ""})
				ecos := map[string]Ecosystem{"x": {Detect: []string{"x.lock"}, Caches: []Cache{{Name: "c", Dir: CacheDir{Path: fx.hostDir(t, "c")}}}}}
				return ecos, nil, nil
			},
			answers: map[string][]answer{"volume create": {{err: errors.New("no space left on device")}}},
			err:     true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newCacheFixture(t)
			ecos, repos, outs := tc.setup(t, fx)
			tree := Tree{Project: fx.project}
			for _, r := range repos {
				tree.Repos = append(tree.Repos, TreeRepo{Path: r, Depth: 1})
			}
			fk := &fake{answers: tc.answers}
			c := &Client{Runner: fk}
			got, next, err := c.PrepareCaches(t.Context(), ecos, CacheInput{
				Box:       "dax-app",
				StateDir:  fx.state,
				Next:      3,
				Tree:      tree,
				Forbidden: []string{fx.project},
				HostHome:  fx.home,
				Lookup:    cacheLookup,
				Run:       cacheRun(outs),
			})
			if tc.err {
				if err == nil {
					t.Fatalf("PrepareCaches = %+v, want an error", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if n := len(filterVerb(fk.allCalls(), "volume create")); n != len(got.Overlays) {
				t.Errorf("volume create %d times for %d overlays", n, len(got.Overlays))
			}
			tc.check(t, fx, got, next)
		})
	}
}

// TestCheckVersions is the box's versions checked against this machine's and
// a repository's pins: one docker exec of each applied entry's version
// command in the box, and the notes the session is told.
func TestCheckVersions(t *testing.T) {
	const cargoLine = "rustc 1.95.0 (abc 2026-01-01)"
	for _, tc := range []struct {
		name    string
		ecos    map[string]Ecosystem // nil: the shipped entries
		applied []string
		host    map[string]string // the machine's versions, CacheSet.Versions
		files   map[string]string // written to the repository
		exec    []answer          // the box's answers to docker exec, in order
		want    []string
	}{
		{
			name:    "the same version gives no note",
			applied: []string{"cargo"},
			host:    map[string]string{"cargo": "rustc 1.90.0"},
			exec:    []answer{{out: "rustc 1.90.0\n"}},
		},
		{
			name:    "a different version gives the note",
			applied: []string{"cargo"},
			host:    map[string]string{"cargo": "rustc 1.90.0"},
			exec:    []answer{{out: cargoLine + "\n"}},
			want:    []string{"cargo: this machine has rustc 1.90.0, the box has " + cargoLine + "; the build cache may miss"},
		},
		{
			name:    "an exec that fails gives the note",
			applied: []string{"cargo"},
			host:    map[string]string{"cargo": "rustc 1.90.0"},
			exec:    []answer{{err: errors.New("no such container: dax-app-12345678")}},
			want:    []string{"cargo: rustc --version failed in the box: no such container: dax-app-12345678"},
		},
		{
			name:    "a pin the box does not have is a warning",
			applied: []string{"cargo"},
			host:    map[string]string{"cargo": cargoLine},
			files:   map[string]string{"rust-toolchain.toml": "[toolchain]\nchannel = \"1.80.0\"\n"},
			exec:    []answer{{out: cargoLine + "\n"}},
			want:    []string{"rust-toolchain.toml asks for cargo 1.80.0, the box has " + cargoLine},
		},
		{
			name:    "an entry with no version is skipped",
			ecos:    map[string]Ecosystem{"x": {Detect: []string{"x.lock"}}},
			applied: []string{"x"},
			files:   map[string]string{"rust-toolchain.toml": "[toolchain]\nchannel = \"1.80.0\"\n"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ecos := tc.ecos
			if ecos == nil {
				var err error
				if ecos, err = Ecosystems(HostConfig{}); err != nil {
					t.Fatal(err)
				}
			}
			repo := filepath.Join(t.TempDir(), "repo")
			if err := os.MkdirAll(repo, 0o755); err != nil {
				t.Fatal(err)
			}
			writeFiles(t, repo, tc.files)
			fk := &fake{answers: map[string][]answer{"exec": tc.exec}}
			c := &Client{Runner: fk}
			got := c.CheckVersions(t.Context(), "dax-app-12345678", ecos, CacheSet{Applied: tc.applied, Versions: tc.host}, []string{repo})
			if !slices.Equal(got, tc.want) {
				t.Errorf("notes = %q, want %q", got, tc.want)
			}
			if n := len(filterVerb(fk.allCalls(), "exec")); n != len(tc.exec) {
				t.Errorf("docker exec %d times, want %d", n, len(tc.exec))
			}
		})
	}
}
