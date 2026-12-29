package coding

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ChristopherDavenport/agentturn"
	workspace "github.com/ChristopherDavenport/agentworkspace"
)

// rootedDirs makes a workspace and a read root beside it holding a
// file, a .env and a key.
func rootedDirs(t *testing.T) (dir, root string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, root = filepath.Join(base, "work"), filepath.Join(base, "root")
	for _, d := range []string{dir, filepath.Join(root, "pkg")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"pkg/a.go", ".env", "key.pem", "pkg/.env.local"} {
		if err := os.WriteFile(filepath.Join(root, n), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir, root
}

// The shipped rules over a read root: a read of a file there (its
// subject ref:<path>) runs as a read in the workspace does, a
// secret-looking name there gets the verdict the same name in the
// workspace gets, a write or an edit there does not run, and bash is
// decided as it was before roots: a read of a root through bash is no
// file tool's, so a compound command with it still asks.
func TestTheShippedRulesOverAReadRoot(t *testing.T) {
	t.Parallel()
	dir, root := rootedDirs(t)
	eng := engineOver(t, dir, defaults, workspace.WithReadRoots(root))
	plain := engine(t, dir, defaults)
	path := func(p string) string {
		b, _ := json.Marshal(map[string]string{"path": p})
		return string(b)
	}
	for _, tc := range []struct {
		name, tool, args string
		want             agentturn.ToolAction
		like             string // a workspace path whose read gets the same verdict
	}{
		{"read a file", "read", path(filepath.Join(root, "pkg", "a.go")), agentturn.Allow, "a.go"},
		{"ls the root", "ls", path(root), agentturn.Allow, "."},
		{"glob the root", "glob", `{"pattern":"**/*.go","path":"` + root + `"}`, agentturn.Allow, ""},
		{"grep the root", "grep", `{"pattern":"x","path":"` + root + `"}`, agentturn.Allow, ""},
		{"read a .env", "read", path(filepath.Join(root, ".env")), agentturn.Defer, ".env"},
		{"read a .env below", "read", path(filepath.Join(root, "pkg", ".env.local")), agentturn.Defer, "pkg/.env.local"},
		{"read a key", "read", path(filepath.Join(root, "key.pem")), agentturn.Defer, "key.pem"},
		{"grep a key", "grep", `{"pattern":"x","path":"` + filepath.Join(root, "key.pem") + `"}`, agentturn.Defer, ""},
		{"write into the root", "write", `{"path":"` + filepath.Join(root, "b.go") + `","content":"x"}`, agentturn.Defer, ""},
		{"edit in the root", "edit", `{"path":"` + filepath.Join(root, "pkg", "a.go") + `","old_string":"x","new_string":"y"}`, agentturn.Defer, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := would(t, eng, tc.tool, tc.args)
			if v.Action != tc.want {
				t.Fatalf("= %v (%s [%s]), want %v", v.Action, v.Reason, v.Subject, tc.want)
			}
			if tc.like != "" {
				if w := would(t, eng, "read", path(tc.like)); w.Action != v.Action {
					t.Errorf("= %v, but the workspace's %s gets %v", v.Action, tc.like, w.Action)
				}
			}
		})
	}
	for _, cmd := range []string{
		"cat " + filepath.Join(root, "pkg", "a.go"),
		"cat " + filepath.Join(root, "pkg", "a.go") + " && echo done",
		"cat " + filepath.Join(root, ".env"),
	} {
		t.Run("bash "+cmd, func(t *testing.T) {
			got, before := would(t, eng, "bash", bash(cmd)), would(t, plain, "bash", bash(cmd))
			if got.Action != before.Action {
				t.Errorf("= %v (%s), but without read roots %v", got.Action, got.Reason, before.Action)
			}
			if got.Action == agentturn.Allow {
				t.Errorf("= allow (%s); a read root's bash read asks", got.Reason)
			}
		})
	}
}
