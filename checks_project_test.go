package dax

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/workspace-mcp/connect"

	"github.com/ChristopherDavenport/dax/internal/config"
)

// The project's workspace.md is read only where the tools act in this machine's own
// directory: with project_file "on" a box, an executor (command or URL), ssh, a dialed
// workspace and a hub get no project check and no project text from this machine's files.
func TestAProjectFileIsReadOnlyInThisMachinesDirectory(t *testing.T) {
	for _, tc := range []struct {
		name string
		s    config.Settings
		here bool
	}{
		{"this directory", config.Settings{}, true},
		{"an executor command", config.Settings{Executor: []string{"x"}}, false},
		{"an executor url", config.Settings{ExecutorURL: "http://x"}, false},
		{"ssh", config.Settings{Workspace: &config.WorkspaceSettings{SSH: &connect.SSHTarget{Host: "box", Path: "/x"}}}, false},
		{"a served workspace", config.Settings{Workspace: &config.WorkspaceSettings{}}, false},
		{"a box", config.Settings{Box: &config.BoxSettings{}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, filepath.Join(dir, "workspace.md"), "---\nchecks:\n  hello:\n    run: [\"true\"]\n---\nProject body.\n")
			tc.s.ProjectFile = true
			m, err := checksFor(tc.s, dir, 0)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(m.ProjectText) > 0; got != tc.here {
				t.Errorf("project text %v, want %v", got, tc.here)
			}
			if got := m.Local != nil; got != tc.here {
				t.Errorf("local checks %v, want %v", got, tc.here)
			}
		})
	}
}

// A check whose whole ask would be over the bound is not offered, with a note saying so
// (its name cleaned); a check under it is.
func TestAProjectCheckTooLongToShowIsNotOffered(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("x", 5000)
	write(t, filepath.Join(dir, "workspace.md"), "---\nchecks:\n  small:\n    run: [\"true\"]\n  huge:\n    run: [\"true\", \""+long+"\"]\n---\nBody.\n")
	checks, _, notes := projectHere(dir, nil, nil)
	if len(checks) != 1 || checks[0].Name != "small" {
		t.Fatalf("offered %+v", checks)
	}
	const want = "workspace.md: check huge is too long to show in full before it runs, so it is not offered here"
	var found bool
	for _, n := range notes {
		found = found || n == want
	}
	if !found {
		t.Errorf("no note %q in %q", want, notes)
	}
}
