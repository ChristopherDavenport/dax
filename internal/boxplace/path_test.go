package boxplace

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A cleaned PATH holds no entry a box may write a program under.
func TestCleanPath(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project, outside := filepath.Join(root, "project"), filepath.Join(root, "outside")
	other := filepath.Join(root, "other")
	for _, d := range []string{filepath.Join(project, "bin"), outside, other} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := func(to, name string) string {
		t.Helper()
		if err := os.Symlink(to, name); err != nil {
			t.Fatal(err)
		}
		return name
	}
	bin := filepath.Join(project, "bin")
	into := link(bin, filepath.Join(root, "into"))
	out := link(outside, filepath.Join(project, "out"))
	to := link(outside, filepath.Join(root, "to-outside"))
	dangling := link(filepath.Join(project, "later"), filepath.Join(root, "dangling"))
	alias := link(project, filepath.Join(root, "alias"))
	gone := filepath.Join(root, "gone")
	list := func(entries ...string) string { return strings.Join(entries, string(filepath.ListSeparator)) }
	for _, tc := range []struct {
		name, path string
		projects   []string // none: project
		kept       string
		left       []string
	}{
		{name: "relative and empty entries", path: list("", ".", "bin", "../outside", outside), kept: outside, left: []string{"", ".", "bin", "../outside"}},
		{name: "the project and under it", path: list(project, bin, outside), kept: outside, left: []string{project, bin}},
		{name: "a link into the project", path: list(into, outside), kept: outside, left: []string{into}},
		{name: "a link in the project that leads out", path: list(out, outside), kept: outside, left: []string{out}},
		{name: "a link outside is given followed", path: to, kept: outside},
		// Not said: nothing is looked up there, and it is not the project's.
		{name: "a directory that is not there, or a link to one", path: list(dangling, gone, outside), kept: outside},
		{name: "one of the project's that is not there yet", path: list(filepath.Join(project, "venv", "bin"), filepath.Join(alias, "venv"), outside), kept: outside,
			left: []string{filepath.Join(project, "venv", "bin"), filepath.Join(alias, "venv")}},
		{name: "the project by another name", path: list(bin, filepath.Join(alias, "bin"), outside), projects: []string{alias}, kept: outside,
			left: []string{bin, filepath.Join(alias, "bin")}},
		{name: "a link in the project, named by the link to it", path: list(filepath.Join(alias, "out"), outside), projects: []string{alias}, kept: outside,
			left: []string{filepath.Join(alias, "out")}},
		{name: "a link in the project by its own name, the project named by the link to it", path: list(out, outside), projects: []string{alias}, kept: outside, left: []string{out}},
		{name: "two projects", path: list(out, other, outside), projects: []string{other, project}, kept: outside, left: []string{out, other}},
		{name: "a sibling whose name begins as the project's", path: outside, projects: []string{filepath.Join(root, "out")}, kept: outside},
		{name: "none left", path: list(".", project), left: []string{".", project}},
		{name: "no PATH"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			projects := tc.projects
			if projects == nil {
				projects = []string{project}
			}
			kept, left := CleanPath(tc.path, projects...)
			if kept != tc.kept || !slices.Equal(left, tc.left) {
				t.Errorf("CleanPath(%q) = %q, left %q, want %q, left %q", tc.path, kept, left, tc.kept, tc.left)
			}
		})
	}
}

// fakeEnvironment is an Environment over a map, which says what was set and
// unset.
func fakeEnvironment(vars map[string]string) Environment {
	return Environment{
		Environ: func() []string {
			var out []string
			for name, value := range vars {
				out = append(out, name+"="+value)
			}
			return out
		},
		Setenv:   func(name, value string) error { vars[name] = value; return nil },
		Unsetenv: func(name string) error { delete(vars, name); return nil },
	}
}

// The environment loses what leads into a project, says so, and keeps the rest.
func TestLeaveProjects(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	project, outside := filepath.Join(home, "project"), filepath.Join(root, "outside")
	for _, d := range []string{filepath.Join(project, "bin"), outside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	alias, into := filepath.Join(root, "alias"), filepath.Join(root, "into")
	for link, to := range map[string]string{alias: project, into: filepath.Join(project, "bin")} {
		if err := os.Symlink(to, link); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(project, "bin")
	list := func(entries ...string) string { return strings.Join(entries, string(filepath.ListSeparator)) }
	const prefix = "box: a box may write the project, so nothing is looked up there: "
	for _, tc := range []struct {
		name     string
		vars     map[string]string // beside HOME
		dir      string            // none: project
		projects []string          // none: project
		want     map[string]string // none: vars
		said     string            // after prefix; "" for no line
		noHome   bool
	}{
		{name: "nothing of the project's", vars: map[string]string{"PATH": outside, "DOCKER_CONFIG": outside, "LD_LIBRARY_PATH": "/usr/lib", "VIRTUAL_ENV": project}},
		{name: "the PATH", vars: map[string]string{"PATH": list(bin, "", outside, into)},
			want: map[string]string{"PATH": outside},
			said: `left out of PATH "` + bin + `", "", "` + into + `"`},
		{name: "nothing left", vars: map[string]string{"PATH": list(".", bin)},
			want: map[string]string{"PATH": "/usr/bin:/bin"},
			said: `left out of PATH ".", "` + bin + `"; nothing is left of PATH, so it is /usr/bin:/bin`},
		{name: "an empty PATH", vars: map[string]string{"PATH": ""}, want: map[string]string{"PATH": "/usr/bin:/bin"},
			said: "nothing is left of PATH, so it is /usr/bin:/bin"},
		{name: "no PATH is made", vars: map[string]string{}},
		{name: "DOCKER_CONFIG in the project", vars: map[string]string{"DOCKER_CONFIG": project + "/.docker"}, want: map[string]string{}, said: "unset DOCKER_CONFIG"},
		{name: "DOCKER_CONFIG by a link", vars: map[string]string{"DOCKER_CONFIG": alias + "/.docker"}, want: map[string]string{}, said: "unset DOCKER_CONFIG"},
		{name: "a relative DOCKER_CONFIG", vars: map[string]string{"DOCKER_CONFIG": ".docker"}, want: map[string]string{}, said: "unset DOCKER_CONFIG"},
		{name: "a relative DOCKER_CONFIG elsewhere", dir: outside, vars: map[string]string{"DOCKER_CONFIG": ".docker"}},
		{name: "the loader's variables that name the project", vars: map[string]string{
			"LD_LIBRARY_PATH": "/usr/lib:" + project + "/lib", "LD_PRELOAD": into + "/x.so", "DYLD_INSERT_LIBRARIES": alias + "/x.dylib",
			"LD_AUDIT": "/usr/lib/x.so", "GIT_DIR": project + "/.git", "PYTHONPATH": project,
		}, want: map[string]string{"LD_AUDIT": "/usr/lib/x.so", "GIT_DIR": project + "/.git", "PYTHONPATH": project},
			said: "unset DYLD_INSERT_LIBRARIES, LD_LIBRARY_PATH, LD_PRELOAD"},
		{name: "the loader's variables that lead to the working directory", vars: map[string]string{
			"LD_LIBRARY_PATH": "/opt/lib:", "DYLD_LIBRARY_PATH": "lib", "DYLD_FRAMEWORK_PATH": "/a;b", "LD_PRELOAD": "/usr/lib/a.so ./x.so",
			"LD_RUN_PATH": "", "LD_AUDIT": "x.so", "LD_BIND_NOW": "1",
		}, want: map[string]string{"LD_RUN_PATH": "", "LD_AUDIT": "x.so", "LD_BIND_NOW": "1"},
			said: "unset DYLD_FRAMEWORK_PATH, DYLD_LIBRARY_PATH, LD_LIBRARY_PATH, LD_PRELOAD"},
		{name: "both", vars: map[string]string{"PATH": list(bin, outside), "DOCKER_CONFIG": project},
			want: map[string]string{"PATH": outside},
			said: `left out of PATH "` + bin + `"; unset DOCKER_CONFIG`},
		{name: "a project that holds home", projects: []string{home}, vars: map[string]string{"PATH": list(bin, outside), "DOCKER_CONFIG": project}},
		{name: "the home directory by a link", projects: []string{root}, vars: map[string]string{"PATH": list(bin, outside)}},
		{name: "the root and no project", projects: []string{"/", ""}, vars: map[string]string{"PATH": list(bin, outside), "LD_LIBRARY_PATH": "/opt/."}},
		{name: "the root with no home", noHome: true, projects: []string{"/"}, vars: map[string]string{"PATH": list(bin, outside)}},
		{name: "one of two is no project", projects: []string{home, project}, vars: map[string]string{"PATH": list(bin, outside)},
			want: map[string]string{"PATH": outside}, said: `left out of PATH "` + bin + `"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vars := maps.Clone(tc.vars)
			want := tc.want
			if want == nil {
				want = tc.vars
			}
			want = maps.Clone(want)
			if !tc.noHome {
				vars["HOME"], want["HOME"] = home, home
			}
			dir, projects := tc.dir, tc.projects
			if dir == "" {
				dir = project
			}
			if projects == nil {
				projects = []string{project}
			}
			said := tc.said
			if said != "" {
				said = prefix + said
			}
			line, err := LeaveProjects(fakeEnvironment(vars), dir, projects...)
			if err != nil || line != said || !maps.Equal(vars, want) {
				t.Errorf("LeaveProjects = %q, %v, leaving %q\nwant %q, leaving %q", line, err, vars, said, want)
			}
		})
	}
}
