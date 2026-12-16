package boxplace

import (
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
