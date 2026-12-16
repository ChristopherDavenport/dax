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
	// Outside to a link in the project to a directory outside.
	through := link(out, filepath.Join(root, "through"))
	relative := link("project/out", filepath.Join(root, "relative"))
	plain := link("to-outside", filepath.Join(root, "plain"))
	loop := filepath.Join(root, "loop")
	link(loop, loop)
	// deep leads into the project, so that "deep/.." is one directory to the
	// system and another with the path cleaned.
	deep := link(bin, filepath.Join(outside, "deep"))
	elsewhere := filepath.Join(root, "elsewhere")
	if err := os.MkdirAll(filepath.Join(elsewhere, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	link(filepath.Join(elsewhere, "sub"), filepath.Join(outside, "away"))
	link(bin, filepath.Join(outside, "tools"))
	physical := deep + "/.."
	cleaned := filepath.Join(outside, "away") + "/../tools"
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
		{name: "a link outside is given as written", path: list(to, plain, outside+"/"), kept: list(to, plain, outside+"/")},
		{name: "a way that passes a link in the project", path: list(through, relative, outside), kept: outside, left: []string{through, relative}},
		{name: "a directory that is not there is kept", path: list(gone, outside), kept: list(gone, outside)},
		{name: "a link to what the project has not yet", path: list(dangling, outside), kept: outside, left: []string{dangling}},
		{name: "links in a circle", path: list(loop, outside), kept: outside, left: []string{loop}},
		{name: "into the project as the system takes it", path: list(physical, outside), kept: outside, left: []string{physical}},
		{name: "into the project with the path cleaned", path: list(cleaned, outside), kept: outside, left: []string{cleaned}},
		{name: "one of the project's that is not there yet", path: list(filepath.Join(project, "venv", "bin"), filepath.Join(alias, "venv"), outside), kept: outside,
			left: []string{filepath.Join(project, "venv", "bin"), filepath.Join(alias, "venv")}},
		{name: "the project by another name", path: list(bin, filepath.Join(alias, "bin"), outside), projects: []string{alias}, kept: outside,
			left: []string{bin, filepath.Join(alias, "bin")}},
		{name: "a project that is not there, named through a link", path: list(filepath.Join(to, "gone", "bin"), outside), projects: []string{filepath.Join(to, "gone")}, kept: outside,
			left: []string{filepath.Join(to, "gone", "bin")}},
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

// A project is compared as a directory too, not by its names alone: here it has
// a name that neither of its own says, as with another case on a disk that
// does not tell them apart, or a bind mount.
func TestAProjectByAnotherName(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, other := filepath.Join(root, "project"), filepath.Join(root, "other")
	for _, d := range []string{filepath.Join(dir, "bin"), filepath.Join(other, "bin")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(root, "alias")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	// Given as followed, though it is not: the name alone does not say it.
	for _, tc := range []struct {
		followed string
		want     bool
	}{
		{followed: alias, want: true},
		{followed: filepath.Join(alias, "bin"), want: true},
		{followed: filepath.Join(alias, "venv", "bin"), want: true},
		{followed: filepath.Join(other, "bin")},
		{followed: root},
	} {
		if got := projectAt(dir).holds(tc.followed); got != tc.want {
			t.Errorf("holds(%q) = %v, want %v", tc.followed, got, tc.want)
		}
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
	through, away := filepath.Join(root, "through"), filepath.Join(project, "away")
	for link, to := range map[string]string{away: outside, through: away, filepath.Join(outside, "deep"): bin} {
		if err := os.Symlink(to, link); err != nil {
			t.Fatal(err)
		}
	}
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
			"LD_LIBRARY_PATH": list("/usr/lib", project+"/lib", "/opt/lib"), "DYLD_LIBRARY_PATH": list(into, "/usr/lib", through),
			"LD_PRELOAD": into + "/x.so", "DYLD_INSERT_LIBRARIES": alias + "/x.dylib",
			"LD_RUN_PATH": list("/usr/lib", bin), "LD_DEBUG_OUTPUT": project + "/log",
			"LD_AUDIT": "/usr/lib/x.so", "GIT_DIR": project + "/.git", "PYTHONPATH": project,
		}, want: map[string]string{"LD_LIBRARY_PATH": list("/usr/lib", "/opt/lib"), "DYLD_LIBRARY_PATH": "/usr/lib",
			"LD_AUDIT": "/usr/lib/x.so", "GIT_DIR": project + "/.git", "PYTHONPATH": project},
			said: `left out of DYLD_LIBRARY_PATH "` + into + `", "` + through + `"; left out of LD_LIBRARY_PATH "` + project + `/lib"; unset DYLD_INSERT_LIBRARIES, LD_DEBUG_OUTPUT, LD_PRELOAD, LD_RUN_PATH`},
		{name: "a search path keeps what it has outside", vars: map[string]string{"LD_LIBRARY_PATH": "/usr/local/cuda/lib64:", "DYLD_FRAMEWORK_PATH": "/a;b"},
			want: map[string]string{"LD_LIBRARY_PATH": "/usr/local/cuda/lib64", "DYLD_FRAMEWORK_PATH": "/a"},
			said: `left out of DYLD_FRAMEWORK_PATH "b"; left out of LD_LIBRARY_PATH ""`},
		{name: "a search path with nothing left", vars: map[string]string{"DYLD_LIBRARY_PATH": "lib", "LD_LIBRARY_PATH": ":."},
			want: map[string]string{}, said: "unset DYLD_LIBRARY_PATH, LD_LIBRARY_PATH"},
		{name: "the loader's other variables that lead to the working directory", vars: map[string]string{
			"LD_PRELOAD": "/usr/lib/a.so ./x.so", "DYLD_INSERT_LIBRARIES": "sub/x.dylib", "LD_AUDIT": "x.so", "LD_BIND_NOW": "1",
		}, want: map[string]string{"LD_AUDIT": "x.so", "LD_BIND_NOW": "1"}, said: "unset DYLD_INSERT_LIBRARIES, LD_PRELOAD"},
		{name: "what loads nothing, and what has nothing to drop", vars: map[string]string{
			"LD_RUN_PATH": "lib:./x", "LD_DEBUG_OUTPUT": "./log", "LD_LIBRARY_PATH": "/a;/b", "DYLD_LIBRARY_PATH": "",
		}},
		{name: "both", vars: map[string]string{"PATH": list(bin, outside), "DOCKER_CONFIG": project},
			want: map[string]string{"PATH": outside},
			said: `left out of PATH "` + bin + `"; unset DOCKER_CONFIG`},
		{name: "a project that holds home", projects: []string{home}, vars: map[string]string{"PATH": list(bin, outside), "DOCKER_CONFIG": project}},
		{name: "the home directory by a link", projects: []string{root}, vars: map[string]string{"PATH": list(bin, outside)}},
		{name: "a DOCKER_CONFIG whose way passes the project", vars: map[string]string{"DOCKER_CONFIG": through}, want: map[string]string{}, said: "unset DOCKER_CONFIG"},
		{name: "a relative DOCKER_CONFIG with .. past a link", dir: outside, vars: map[string]string{"DOCKER_CONFIG": "deep/../.docker"}, want: map[string]string{}, said: "unset DOCKER_CONFIG"},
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
