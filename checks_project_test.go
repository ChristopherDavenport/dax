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
	t.Parallel()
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
			m, err := checksFor(tc.s, dir)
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

// A project that is found and gets no check is named in the place statement, with why.
func TestAProjectWithNoCheckIsNamedInTheStatement(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "package.json"), `{"scripts":{"test":"vitest run"}}`)
	// A yarn project has no check: its lockfile is not one a fetch or a check reads.
	write(t, filepath.Join(dir, "yarn.lock"), "")
	for enabled, want := range map[string]int{"typescript": 1, "go": 0} {
		m, err := checksFor(config.Settings{EcosystemChecks: []string{enabled}}, dir)
		if err != nil {
			t.Fatal(err)
		}
		if m.Local != nil || len(m.PlaceNotes) != want {
			t.Fatalf("%s: local checks %v, notes %+v", enabled, m.Local, m.PlaceNotes)
		}
		if want > 0 && (!strings.HasPrefix(m.PlaceNotes[0].Text, "ecosystem checks: no check for ") || !strings.Contains(m.PlaceNotes[0].Text, "lockfile")) {
			t.Errorf("note %q", m.PlaceNotes[0].Text)
		}
	}
}

// A check whose whole ask would be over the bound is not offered, with a note saying so
// (its name cleaned); a check under it is.
func TestAProjectCheckTooLongToShowIsNotOffered(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	long := strings.Repeat("x", 5000)
	write(t, filepath.Join(dir, "workspace.md"), "---\nchecks:\n  small:\n    run: [\"true\"]\n  huge:\n    run: [\"true\", \""+long+"\"]\n---\nBody.\n")
	checks, _, notes := projectHere(dir, nil, nil, nil)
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
