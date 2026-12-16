package dax

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/checkout"

	"github.com/ChristopherDavenport/dax/internal/boxplace"
)

// planted is a project with a docker, a git and a key command of its own in
// bin, as a box could write them, and others outside it, each script adding to
// a log its name and the PATH it ran with.
type planted struct {
	project, bin, outside string
	ran                   string // the log
}

func plant(t *testing.T) planted {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := planted{project: filepath.Join(root, "project"), outside: filepath.Join(root, "outside"), ran: filepath.Join(root, "ran")}
	p.bin = filepath.Join(p.project, "bin")
	for dir, whose := range map[string]string{p.bin: "planted", p.outside: "outside"} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"docker", "git", "keycmd"} {
			script := "#!/bin/sh\necho \"" + whose + " " + name + " $PATH\" >> '" + p.ran + "'\necho a-key\n"
			if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
		}
	}
	return p
}

// path is a PATH with the project's bin ahead of the others.
func (p planted) path() string {
	return strings.Join([]string{p.bin, "bin", p.outside}, string(filepath.ListSeparator))
}

// check reports whether the programs named ran from outside, with no project
// entry in their PATH, and none of the project's ran.
func (p planted) check(t *testing.T, names ...string) {
	t.Helper()
	data, err := os.ReadFile(p.ran)
	if err != nil && len(names) > 0 {
		t.Fatal(err)
	}
	var want []string
	for _, name := range names {
		want = append(want, "outside "+name+" "+p.outside)
	}
	if got := strings.TrimSuffix(string(data), "\n"); got != strings.Join(want, "\n") {
		t.Errorf("ran:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}
}

// stderrOf is what f writes to standard error.
func stderrOf(t *testing.T, f func()) string {
	t.Helper()
	file, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	old := os.Stderr
	os.Stderr = file
	defer func() { os.Stderr = old }()
	f()
	data, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

const leftOutLine = "box: a box may write the project, so nothing is looked up there: "

// A box session looks nothing up in its project: not the key command, which is
// run as the provider is made, nor docker and git.
func TestABoxSessionRunsNothingOfTheProjects(t *testing.T) {
	for _, tc := range []struct {
		name  string
		clean bool // PATH holds nothing of the project's
	}{
		{name: "the project on PATH"},
		{name: "a clean PATH says nothing", clean: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := home(t)
			p := plant(t)
			t.Chdir(p.project)
			path, docker := p.path(), filepath.Join(p.project, ".docker")
			if tc.clean {
				path, docker = p.outside, p.outside
			}
			t.Setenv("PATH", path)
			t.Setenv("DOCKER_CONFIG", docker)
			cfg := filepath.Join(h, "config.json")
			write(t, cfg, `{"box":{},"provider":"openresponses","base_url":"http://127.0.0.1:1","model":"m","api_key_command":["keycmd"]}`)

			stop := errors.New("stop at the box server")
			prog := program{name: "dax", version: "test", boxServer: func(context.Context, boxplace.Options, boxplace.ServerSettings) (*boxplace.Server, error) {
				// The box server and its place maker run these by name.
				for _, name := range []string{"docker", "git"} {
					if err := exec.Command(name).Run(); err != nil {
						return nil, err
					}
				}
				return nil, stop
			}}
			var err error
			said := stderrOf(t, func() {
				err = run(context.Background(), sessionArgs([]string{"--config", cfg}), prog)
			})
			if !errors.Is(err, stop) {
				t.Fatalf("run = %v, want it to reach the box server\n%s", err, said)
			}
			p.check(t, "keycmd", "docker", "git")
			if tc.clean {
				if strings.Contains(said, leftOutLine) || os.Getenv("DOCKER_CONFIG") != docker {
					t.Errorf("said %q with DOCKER_CONFIG %q, want nothing left out", said, os.Getenv("DOCKER_CONFIG"))
				}
				return
			}
			want := leftOutLine + `left out of PATH "` + p.bin + `", "bin"; unset DOCKER_CONFIG` + "\n"
			if strings.Count(said, want) != 1 {
				t.Errorf("said %q, want the line %q once", said, want)
			}
			if _, set := os.LookupEnv("DOCKER_CONFIG"); set {
				t.Error("DOCKER_CONFIG is still set")
			}
		})
	}
}

// A session with no box keeps its environment: its tools run here.
func TestASessionWithoutABoxKeepsItsPath(t *testing.T) {
	h := home(t)
	p := plant(t)
	t.Chdir(p.project)
	// /bin is there for false.
	path, docker := p.path()+string(filepath.ListSeparator)+"/usr/bin:/bin", filepath.Join(p.project, ".docker")
	t.Setenv("DOCKER_CONFIG", docker)
	// The key command ends the session where a box's would have been cleaned
	// already.
	cfg := filepath.Join(h, "config.json")
	write(t, cfg, `{"provider":"openresponses","base_url":"http://127.0.0.1:1","model":"m","api_key_command":["false"]}`)
	t.Setenv("PATH", path)
	var err error
	said := stderrOf(t, func() {
		err = run(context.Background(), sessionArgs([]string{"--config", cfg}), program{name: "dax", version: "test"})
	})
	if err == nil || !strings.Contains(err.Error(), "api key command") {
		t.Fatalf("run = %v, want the key command's failure", err)
	}
	if got := os.Getenv("PATH"); got != path || os.Getenv("DOCKER_CONFIG") != docker || strings.Contains(said, leftOutLine) {
		t.Errorf("PATH %q, DOCKER_CONFIG %q, said %q, want them kept and nothing said", got, os.Getenv("DOCKER_CONFIG"), said)
	}
}

// execMaker runs docker and git by name when the maker is made and at each
// end, as the place maker does.
type execMaker struct{ fakeMaker }

func (m *execMaker) run() error {
	for _, name := range []string{"docker", "git"} {
		if err := exec.Command(name).Run(); err != nil {
			return err
		}
	}
	return nil
}

func (m *execMaker) Status(context.Context, string) (workspace.PlaceStatus, error) {
	return workspace.PlaceStatus{}, m.run()
}

func (m *execMaker) Discards(context.Context, string) (workspace.DiscardList, error) {
	return workspace.DiscardList{}, nil
}

func (m *execMaker) Abandon(context.Context, string) (workspace.Returned, error) {
	return workspace.Returned{}, m.run()
}

// dax box runs no docker or git of the project's it acts on, the place's or
// this directory's.
func TestBoxCommandsRunNothingOfTheProjects(t *testing.T) {
	const id = "0000000000aa"
	for _, tc := range []struct {
		name  string
		args  []string
		away  bool // run from another directory than the place's project
		other bool // the place is over another directory than the one run from
		runs  bool // the maker runs docker and git
		keeps bool // PATH
	}{
		{name: "status", args: []string{"status"}, runs: true},
		{name: "down", args: []string{"down", "--abandon"}, runs: true},
		{name: "down by ID from elsewhere", args: []string{"down", "--abandon", id}, away: true, runs: true},
		{name: "down by ID of another project's place", args: []string{"down", "--abandon", id}, other: true, runs: true},
		{name: "ls runs neither", args: []string{"ls"}, keeps: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home(t)
			p := plant(t)
			t.Chdir(p.project)
			if tc.away {
				t.Chdir(t.TempDir())
			}
			t.Setenv("PATH", p.path())
			state := t.TempDir()
			dir := filepath.Join(state, id)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			location := p.project
			if tc.other {
				location = t.TempDir()
			}
			if err := checkout.WriteManifest(dir, checkout.Manifest{ID: id, Version: 1, Location: location, Made: true, Persistent: true}); err != nil {
				t.Fatal(err)
			}
			m := &execMaker{}
			d := boxDeps{
				maker:    func() (placeMaker, error) { return m, nil },
				stateDir: func() string { return state },
				terminal: func() bool { return false },
			}
			var err error
			said := stderrOf(t, func() {
				err = runBoxCmd(context.Background(), append([]string{"box"}, tc.args...), program{name: "dax", version: "test"}, d, strings.NewReader(""), io.Discard)
			})
			if err != nil {
				t.Fatalf("%v\n%s", err, said)
			}
			var ran []string
			if tc.runs {
				ran = []string{"docker", "git"}
			}
			p.check(t, ran...)
			if tc.keeps {
				if os.Getenv("PATH") != p.path() || said != "" {
					t.Errorf("PATH %q, said %q, want it kept", os.Getenv("PATH"), said)
				}
				return
			}
			// "bin" is relative, and left out wherever the command runs.
			if want := leftOutLine + `left out of PATH "` + p.bin + `", "bin"` + "\n"; said != want {
				t.Errorf("said %q, want %q", said, want)
			}
		})
	}
}
