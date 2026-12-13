package dax

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/dax/internal/box"
)

// versionDocker is boxDocker with `go env GOVERSION` answered in the box by
// version. boxDocker answers exec by its first argument alone, and Ensure's
// own execs come before the version check, so the answer is given here.
type versionDocker struct {
	*boxDocker
	version string
}

// Docker answers the box's `go env GOVERSION` with version and records the
// call; any other call is boxDocker's.
func (d versionDocker) Docker(ctx context.Context, args ...string) ([]byte, error) {
	if len(args) == 5 && args[0] == "exec" && slices.Equal(args[2:], []string{"go", "env", "GOVERSION"}) {
		d.mu.Lock()
		d.calls = append(d.calls, args)
		d.mu.Unlock()
		return []byte(d.version + "\n"), nil
	}
	return d.boxDocker.Docker(ctx, args...)
}

// volumeAt is the source of the volume mount of run whose target is dst.
func volumeAt(run []string, dst string) (string, bool) {
	for i := 0; i+1 < len(run); i++ {
		if run[i] != "--mount" {
			continue
		}
		src, ok := strings.CutPrefix(run[i+1], "type=volume,src=")
		if !ok {
			continue
		}
		if s, d, found := strings.Cut(src, ",dst="); found && d == dst {
			return s, true
		}
	}
	return "", false
}

// hasNote reports whether one of notes contains sub.
func hasNote(notes []string, sub string) bool {
	return slices.ContainsFunc(notes, func(n string) bool { return strings.Contains(n, sub) })
}

// A clone box mounts the caches of the ecosystems that apply to its project,
// as overlays at their paths, with the variables that keep the box offline,
// and it says when its go is not this machine's. A repository with no
// ecosystem files gets no caches and no ecosystems note.
func TestACloneBoxMountsItsEcosystemsCaches(t *testing.T) {
	home(t)
	cloneGit(t)
	for _, tc := range []struct {
		name    string
		detect  string   // a file written into the repository, "" for none
		version string   // the go version the box has
		caches  bool     // whether go's caches are mounted
		want    []string // notes that must be said and returned, as substrings
		not     []string // notes that must not be, as substrings
	}{
		{
			name:    "a repository with a go.mod gets go's caches, and a box with this machine's go has no version note",
			detect:  "go.mod",
			version: "go1.26.12",
			caches:  true,
			want:    []string{"ecosystems: go"},
			not:     []string{"the build cache may miss"},
		},
		{
			name:    "a box with another go is told which go each has",
			detect:  "go.mod",
			version: "go1.25.0",
			caches:  true,
			want:    []string{"ecosystems: go", "go: this machine has go1.26.12, the box has go1.25.0; the build cache may miss"},
		},
		{
			name:    "a repository with no ecosystem files gets no caches",
			version: "go1.26.12",
			not:     []string{"ecosystems:", "the build cache may miss", "GOPROXY"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			makeRepo(t, dir)
			if tc.detect != "" {
				if err := os.WriteFile(filepath.Join(dir, tc.detect), []byte("module example.com/app\n\ngo 1.26\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			// The host's go answers for the caches' directories and its version.
			mod, build := t.TempDir(), t.TempDir()
			prev := boxHostRun
			t.Cleanup(func() { boxHostRun = prev })
			boxHostRun = func(_ context.Context, _ string, _ []string, argv []string) (string, error) {
				switch strings.Join(argv, " ") {
				case "go env GOMODCACHE":
					return mod + "\n", nil
				case "go env GOCACHE":
					return build + "\n", nil
				case "go env GOVERSION":
					return "go1.26.12\n", nil
				}
				return "", fmt.Errorf("the test has no host command %q", argv)
			}

			d := &boxDocker{answers: map[string][]string{
				"info":      {`{"SecurityOptions":["name=seccomp"],"OperatingSystem":"Ubuntu 24.04"}`},
				"ps":        {"", "running\n"},
				"container": {testImage + " " + testInstance + "\n"},
			}}
			c := &box.Client{Runner: versionDocker{boxDocker: d, version: tc.version}, StateDir: t.TempDir(), StateRoot: t.TempDir()}
			r := box.Resolved{Workspace: box.Settings{
				Profile: box.DefaultProfile, Unit: box.DefaultUnit, Kind: box.KindWorkspace,
				Image: box.DefaultImage, Runtime: box.DefaultRuntime, Memory: box.DefaultMemory, CPUs: box.DefaultCPUs, Pids: box.DefaultPids,
				Files: box.Files{Project: box.FilesClone}, Lifetime: box.LifetimeProcess, Rules: box.Rules{Internet: box.InternetOff},
			}}
			ecos, err := box.Ecosystems(box.HostConfig{})
			if err != nil {
				t.Fatal(err)
			}
			var said []string
			b, notes, err := ensureBox(context.Background(), c, dir, r, ecos, "1a2b3c4d", func(s string) { said = append(said, s) })
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range tc.want {
				if !hasNote(notes, want) {
					t.Errorf("the notes %q do not include %q", notes, want)
				}
				if !hasNote(said, want) {
					t.Errorf("the box was not told %q: said %q", want, said)
				}
			}
			for _, not := range tc.not {
				if hasNote(notes, not) {
					t.Errorf("the notes %q include %q", notes, not)
				}
			}

			var run []string
			for _, call := range d.calls {
				if call[0] == "run" && slices.Contains(call, box.Label+"=1") {
					run = call
				}
			}
			if run == nil {
				t.Fatalf("the box was not run: %q", d.calls)
			}
			for _, dst := range []string{mod, build} {
				src, ok := volumeAt(run, dst)
				if ok != tc.caches {
					t.Errorf("the box mounts a cache at %s: %v, want %v: %q", dst, ok, tc.caches, run)
				}
				if ok && !strings.HasPrefix(src, b.Name+"-ov-") {
					t.Errorf("the cache at %s is the volume %s, want one of the box's overlays", dst, src)
				}
			}
			for _, env := range []string{"GOPROXY=off", "GOMODCACHE=" + mod} {
				if got := containsRun(run, []string{"-e", env}); got != tc.caches {
					t.Errorf("the box is given -e %s: %v, want %v: %q", env, got, tc.caches, run)
				}
			}
		})
	}
}

// A host config whose ecosystems do not check refuses every start of the box
// host, before a box is made or docker runs.
func TestBoxStartRefusesAnInvalidEcosystem(t *testing.T) {
	for _, tc := range []struct {
		name string
		h    box.HostConfig
		err  string // a part of the refusal
	}{
		{
			name: "an ecosystem whose name is not one",
			h:    box.HostConfig{Ecosystems: map[string]*box.Ecosystem{"Go": {Detect: []string{"go.mod"}}}},
			err:  `ecosystems "Go"`,
		},
		{
			name: "a cache whose directory is not an absolute path",
			h: box.HostConfig{Ecosystems: map[string]*box.Ecosystem{"go": {
				Detect: []string{"go.mod"},
				Caches: []box.Cache{{Name: "mod", Dir: box.CacheDir{Path: "relative/mod"}}},
			}}},
			err: `dir "relative/mod"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := boxStart(&box.Client{}, tc.h, boxProject{dir: t.TempDir()}, nil, "1a2b3c4d", func(string) {}, nil)
			_, err := start(context.Background(), box.Request{})
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("the start = %v, want a refusal with %q", err, tc.err)
			}
		})
	}
}
