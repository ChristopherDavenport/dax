package agent

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	workspace "github.com/ChristopherDavenport/agentworkspace"
)

// ReadRootOptions keeps the roots a workspace.Local can serve and
// leaves out, with one note each, a missing one and one that overlaps
// the workspace, so NewLocal does not fail on them. A follow dir is kept.
func TestReadRootOptionsLeavesOutWhatCannotBeServed(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	proj, mod, follow := filepath.Join(base, "proj"), filepath.Join(base, "mod"), filepath.Join(base, "shared")
	for _, d := range []string{proj, mod, follow, filepath.Join(proj, "vendor")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var notes []string
	log := func(format string, args ...any) { notes = append(notes, format) }
	roots := []string{mod, filepath.Join(base, "missing"), filepath.Join(proj, "vendor"), base, follow}
	opts := ReadRootOptions(proj, roots, log)
	if len(notes) != 3 {
		t.Errorf("notes = %q, want 3 (missing, inside, above)", notes)
	}
	local, err := workspace.NewLocal(proj, nil, append(opts, workspace.WithFollowLinks(follow))...)
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	if got := workspace.ReadRootsOf(local); !slices.Equal(got, []string{mod, follow}) {
		t.Errorf("read roots = %q, want %q", got, []string{mod, follow})
	}
	if ReadRootOptions(proj, nil, log) != nil {
		t.Error("no roots gave options")
	}
	notes = nil
	if ReadRootOptions(proj, []string{filepath.Join(base, "missing")}, log) != nil || !strings.Contains(strings.Join(notes, ""), "not an existing directory") {
		t.Errorf("a missing root alone: notes %q", notes)
	}
}
