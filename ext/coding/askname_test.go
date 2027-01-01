package coding

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/policy"
)

// askTree is a workspace with the files and folders the asks for names are
// held against.
func askTree(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{
		"wsmcp-secrets/README.md", "wsmcp-secrets/x.txt", "wsmcp-secrets/.env", "wsmcp-secrets/notes",
		"wsmcp-secrets/deep/holds-secrets/a.json",
		".worktrees/wsmcp-secrets/go.mod",
		"secrets/db.txt", "secrets/secrets.go", "secrets/id_rsa", "secrets/sub.d/a", "secrets/vendor.js/a", "a/.secrets/x", "a/secret/x",
		"my-secret.txt", "secret.md", "Secret.GO", "credentials.md", "Client_Secret", "my-secret.json", "my-secret.sh", "secret.md.bak",
		"cfg/secrets.yaml", "cfg/secret.go", "run/secrets/token", "harmless.txt",
		"a/.secrets/my-secret", "cfg/.secret", "cfg/sub/deep-secret",
		"k8s-secrets.bak/prod.yaml", "k8s-secrets.bak/main.go", ".secrets-prod/token", "wsmcp-secrets/deep/values.env",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for link, to := range map[string]string{
		"harmless-link":  "my-secret.txt",
		"into-secrets":   "secrets",
		"my-secret-link": "harmless.txt",
		"docs-secrets":   "wsmcp-secrets",
	} {
		if err := os.Symlink(to, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// askedNames is what each path asks when read: by its name, by a folder
// above it, by where a link leads, or by another of the secret patterns.
// Source and documents ask for neither name, save where another pattern
// does.
var askedNames = []struct {
	path string
	asks bool
}{
	{"wsmcp-secrets/README.md", false},
	{"wsmcp-secrets/x.txt", true},
	{"wsmcp-secrets/notes", true},
	{"wsmcp-secrets/deep/holds-secrets/a.json", true},
	{"wsmcp-secrets/deep/values.env", true},
	{"k8s-secrets.bak/prod.yaml", true},
	{"k8s-secrets.bak/main.go", false},
	{".secrets-prod/token", true},
	{"wsmcp-secrets/.env", true},
	{"secrets/db.txt", true},
	{"secrets/secrets.go", false},
	{"secrets/id_rsa", true},
	{"my-secret.txt", true},
	{"my-secret.json", true},
	{"my-secret.sh", true},
	{"secret.md", false},
	{"secret.md.bak", true},
	{"Secret.GO", false},
	{"cfg/secrets.yaml", true},
	{"cfg/secret.go", false},
	{"credentials.md", true},
	{"Client_Secret", true},
	{"a/.secrets/x", true},
	{"a/secret/x", true},
	{"run/secrets/token", true},
	{"SECRETS/db.txt", true},
	{"missing-secret", true},
	{"harmless.txt", false},
	// A link asks when its name does, or what it leads to.
	{"harmless-link", true},
	{"my-secret-link", true},
	{"into-secrets/db.txt", true},
	{"into-secrets/secrets.go", false},
}

// askedFolders is what each folder asks when listed or searched.
var askedFolders = []struct {
	path string
	asks bool
}{
	{"wsmcp-secrets", false},
	{".worktrees/wsmcp-secrets", false},
	{"wsmcp-secrets/deep/holds-secrets", false},
	{"docs-secrets", false},
	{"k8s-secrets.bak", false},
	{".secrets-prod", false},
	{"wsmcp-secrets/deep", false},
	{"secrets", true},
	{"secrets/sub.d", true},
	{"secrets/vendor.js", true},
	{"a/.secrets", true},
	{"a/secret", true},
	{"into-secrets", true},
}

// The policy asks about a file named like a secret, or standing under a
// folder that is, whichever tool reads it, and not about source or a
// document, nor about a folder whose name merely holds the word.
func TestWhatAsksForItsName(t *testing.T) {
	t.Parallel()
	dir := askTree(t)
	eng := engine(t, dir, defaults)
	args := func(m map[string]any) string {
		b, _ := json.Marshal(m)
		return string(b)
	}
	check := func(t *testing.T, tool, args string, asks bool) {
		t.Helper()
		v := would(t, eng, tool, args)
		want := agentturn.Allow
		if asks {
			want = agentturn.Defer
		}
		if v.Action != want {
			t.Errorf("%s %s = %v (%s [%s]), want %v", tool, args, v.Action, v.Reason, v.Subject, want)
		}
	}
	for _, c := range askedNames {
		t.Run(c.path, func(t *testing.T) {
			check(t, "read", args(map[string]any{"path": c.path}), c.asks)
			check(t, "read", args(map[string]any{"path": filepath.Join(dir, c.path)}), c.asks)
			check(t, "grep", args(map[string]any{"pattern": "x", "path": c.path}), c.asks)
			check(t, "glob", args(map[string]any{"pattern": "*", "path": c.path}), c.asks)
			check(t, "ls", args(map[string]any{"path": c.path}), c.asks)
			check(t, "bash", bash("cat "+c.path), c.asks)
		})
	}
	for _, c := range askedFolders {
		t.Run(c.path, func(t *testing.T) {
			check(t, "ls", args(map[string]any{"path": c.path}), c.asks)
			check(t, "ls", args(map[string]any{"paths": []string{"cfg", c.path}}), c.asks)
			check(t, "grep", args(map[string]any{"pattern": "x", "path": c.path}), c.asks)
			check(t, "glob", args(map[string]any{"pattern": "*", "path": c.path}), c.asks)
			check(t, "bash", bash("ls "+c.path), false) // ls in bash lists and reads nothing
		})
	}
	// A line outside the safe subset asks anyway: what it asks about is
	// the rule, and the rule is the name's only where the name asks.
	for _, c := range []struct {
		line string
		asks bool
	}{
		{"cat wsmcp-secrets/x.txt", true},
		{"cat < wsmcp-secrets/x.txt", true},
		{"cat wsmcp-secrets/README.md", false},
		{"cat < my-secret.txt", true},
		{"cat < secrets/db.txt", true},
		// git -C is outside the safe subset: it asks by default, and no
		// read is claimed of it for a rule about a file to name.
		{"git -C wsmcp-secrets show HEAD -- x.txt", false},
		{"git -C secrets show HEAD -- db.txt", false},
		{"git show HEAD -- wsmcp-secrets/x.txt", true},
		{"git log -p -- wsmcp-secrets", false},
		{"git show HEAD -- my-secret.txt", true},
		{"git log -p -- wsmcp-secrets/README.md", false},
		{"git diff -- wsmcp-secrets/.env", true},
		{"cd wsmcp-secrets && cat x.txt", true},
		{"cd secrets && cat db.txt", true},
		{"head -n 1 wsmcp-secrets/README.md", false},
		{"grep -n x wsmcp-secrets/x.txt", true},
		{"grep -n x my-secret.txt", true},
	} {
		t.Run(c.line, func(t *testing.T) {
			v := would(t, eng, "bash", bash(c.line))
			byName := v.Rule != nil && strings.HasPrefix(v.Rule.Spec, "named:")
			bySecret := byName || v.Rule != nil && strings.HasPrefix(v.Rule.Spec, "ci:")
			if c.asks && !bySecret {
				t.Errorf("%s = %v (%s [%s]), want asked for the file", c.line, v.Action, v.Reason, v.Subject)
			}
			if !c.asks && bySecret {
				t.Errorf("%s = %v (%s [%s]), want not asked for the file", c.line, v.Action, v.Reason, v.Subject)
			}
		})
	}
	// A user's own allow rule lifts the ask for the name, as it did.
	s := defaults
	s.User = Rules{Allow: []string{"Read(*secret*.txt)"}}
	if got, why := decideIn(t, dir, s, "read", `{"path":"my-secret.txt"}`); got != agentturn.Allow {
		t.Errorf("read with the user's allow = %v (%s)", got, why)
	}
	if got, why := decideIn(t, dir, s, "read", `{"path":"my-secret.json"}`); got != agentturn.Defer {
		t.Errorf("read past the user's allow = %v (%s)", got, why)
	}
}

// acceptEdits asks on a write for a file's own name and for the folders
// secrets are kept in: a folder whose name merely holds the word is asked
// about for reads alone.
func TestWhatAcceptEditsAsksForAName(t *testing.T) {
	t.Parallel()
	dir := askTree(t)
	s := defaults
	s.Mode = policy.ModeAcceptEdits
	eng := engine(t, dir, s)
	for _, c := range []struct {
		path string
		asks bool
	}{
		{"wsmcp-secrets/x.txt", false},
		{"wsmcp-secrets/new.txt", false},
		{"wsmcp-secrets/new-secret.txt", true},
		{"wsmcp-secrets/.env", true},
		{"secrets/new.txt", true},
		{"secrets/new.go", false},
		{"new-secret.txt", true},
		{"new-secret.go", false},
		{"harmless-link", true},
	} {
		b, _ := json.Marshal(map[string]string{"path": c.path, "content": ""})
		v := would(t, eng, "write", string(b))
		want := agentturn.Allow
		if c.asks {
			want = agentturn.Defer
		}
		if v.Action != want {
			t.Errorf("write %s = %v (%s), want %v", c.path, v.Action, v.Reason, want)
		}
	}
}

// What a box's copy leaves out is LooksSecret's, which holds the word
// anywhere, as before.
func TestLooksSecretIsWiderThanTheAsk(t *testing.T) {
	t.Parallel()
	for _, p := range []string{"wsmcp-secrets/x.txt", "secrets/secrets.go", "secret.md", "a/holds-secrets/y"} {
		if !LooksSecret(p) {
			t.Errorf("LooksSecret(%q) = false", p)
		}
	}
}
