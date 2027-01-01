package coding

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/tool"
)

// The folder a pass is offered for: the nearest at or above the file whose
// name holds the word, else the file's, or the folder itself, for a tool
// that reads, and none for the root, for outside the workspace, for a
// path another secret pattern asks about or for one where nothing stands.
func TestThePassOfferedForARead(t *testing.T) {
	t.Parallel()
	ws, files := local(t, askTree(t))
	offer := passRule(extension.ToolEnv{Workspace: ws, Files: files})
	for _, c := range []struct{ tool, path, dir string }{
		{"read", "cfg/secrets.yaml", "cfg"},
		{"grep", "cfg/secrets.yaml", "cfg"},
		{"ls", "a/.secrets", "a/.secrets"},
		{"glob", "secrets", "secrets"},
		{"read", "secrets/db.txt", "secrets"},
		{"read", "run/secrets/token", "run/secrets"},
		{"read", "wsmcp-secrets/x.txt", "wsmcp-secrets"},
		{"read", "wsmcp-secrets/deep/values.env", "wsmcp-secrets"},
		{"read", "wsmcp-secrets/deep/holds-secrets/a.json", "wsmcp-secrets/deep/holds-secrets"},
		{"read", ".secrets-prod/token", ".secrets-prod"},
		{"ls", "secrets/sub.d", "secrets"},
		{"ls", "wsmcp-secrets", ""}, // the folder does not ask
		{"read", "secrets/id_rsa", ""},
		{"read", "wsmcp-secrets/.env", ""},
		{"read", "credentials.md", ""},
		// Not there: the model would choose how far up the folder is.
		{"read", "cfg/zz-secret", ""},
		{"read", "a/zz-secret", ""},
		{"ls", "cfg/none/.secrets", ""},
		{"read", "harmless.txt", ""},
		{"read", "my-secret.txt", ""}, // the root
		{"read", "/etc/app/secrets.yaml", ""},
		{"read", "../cfg/secrets.yaml", ""},
		{"read", "cfg/../cfg/secrets.yaml", ""},
		{"write", "cfg/secrets.yaml", ""},
		{"edit", "cfg/secrets.yaml", ""},
		{"bash", "cfg/secrets.yaml", ""},
	} {
		args, _ := json.Marshal(map[string]string{"path": c.path})
		want := ""
		if c.dir != "" {
			want = "Read(" + passSpec + c.dir + ")"
		}
		if got := offer(context.Background(), c.tool, args); got != want {
			t.Errorf("%s %s offers %q, want %q", c.tool, c.path, got, want)
		}
	}
}

// A claim of a file of another workspace is offered no pass and passed by
// none: a pass speaks of the session's.
func TestNoPassForAFileOfAnotherWorkspace(t *testing.T) {
	t.Parallel()
	ws, files := local(t, askTree(t))
	env := extension.ToolEnv{Workspace: ws, Files: files}
	args, _ := json.Marshal(map[string]string{"path": "cfg/secrets.yaml", tool.WorkspaceArg: "w"})
	if got := passRule(env)(context.Background(), "read", args); got != "" {
		t.Errorf("offered %q", got)
	}
	if matchers(env)["read"].Match(passSpec+"cfg", args) {
		t.Error("the session's pass matches it")
	}
	if !matchers(env)["read"].Match(namedSpec, args) {
		t.Error("it does not ask for its name")
	}
}

// What the person reads is a sentence of what the pass lets through.
func TestThePassInWords(t *testing.T) {
	t.Parallel()
	for rule, want := range map[string]string{
		"Read(" + passSpec + "app/cfg)":           `reading files named "secret" in app/cfg/ and the folders under it`,
		"read(" + passSpec + "app/cfg)":           `reading files named "secret" in app/cfg/ and the folders under it`,
		"Read(" + passSpec + "run/Secrets)":       "reading files in run/Secrets/ and the folders under it",
		"Read(" + passSpec + "run/secrets/deep)":  "reading files in run/secrets/deep/ and the folders under it",
		"Read(" + passSpec + "k8s-secrets)":       "reading files in k8s-secrets/ and the folders under it, except secrets/ folders",
		"Read(" + passSpec + "k8s-secrets/prod)":  "reading files in k8s-secrets/prod/ and the folders under it, except secrets/ folders",
		"Read(" + passSpec + "x-secrets/secrets)": "reading files in x-secrets/secrets/ and the folders under it",
		// No pass of dax-coding's.
		"Read(app/*)":                    "",
		"bash(rm:*)":                     "",
		"write(" + passSpec + "app/cfg)": "",
		"Read(" + passSpec + ".)":        "",
		"Read(" + passSpec + "../app)":   "",
	} {
		if got := passWords(rule); got != want {
			t.Errorf("passWords(%q) = %q, want %q", rule, got, want)
		}
	}
}

// A pass's rule matches what is under its folder and asks for a name alone.
func TestWhatThePassRuleMatches(t *testing.T) {
	t.Parallel()
	ws, files := local(t, askTree(t))
	match := matchers(extension.ToolEnv{Workspace: ws, Files: files})["read"].Match
	for _, c := range []struct {
		dir, path string
		matches   bool
	}{
		{"secrets", "secrets/db.txt", true},
		{"secrets", "secrets", true},
		{"secrets", "secrets/sub.d", true},
		{"secrets", "secrets/id_rsa", false},
		{"secrets", "SECRETS/db.txt", false},
		{"secrets", "secrets2/db.txt", false},
		{"secrets", "secrets/../my-secret.txt", false},
		{"cfg", "cfg/secrets.yaml", true},
		{"cfg", "cfg/sub/deep-secret", true},
		{"cfg", "cfg/.secret", true},
		// What asks for a folder kept below the one passed goes on asking.
		{"a", "a/.secrets/x", false},
		{"a", "a/.secrets/my-secret", false},
		{"a", "a/secret/x", false},
		{"a", "a/.secrets", false},
		{"run", "run/secrets/token", false},
		{"a/.secrets", "a/.secrets/my-secret", true},
		{"a/.secrets", "a/.secrets", true},
		{"run/secrets", "run/secrets/token", true},
		// A folder that merely holds the word covers those under it that
		// do too, and no folder secrets are kept in.
		{"wsmcp-secrets", "wsmcp-secrets/x.txt", true},
		{"wsmcp-secrets/deep", "wsmcp-secrets/deep/values.env", true},
		{"wsmcp-secrets", "wsmcp-secrets/deep/values.env", true},
		{"wsmcp-secrets", "wsmcp-secrets/deep/holds-secrets/a.json", true},
		{"wsmcp-secrets", "wsmcp-secrets/secrets/tok", false},
		{"wsmcp-secrets", "wsmcp-secrets/deep/.secret/tok", false},
		{"wsmcp-secrets/secrets", "wsmcp-secrets/secrets/tok", true},
		{"wsmcp-secrets/deep", "wsmcp-secrets/deep/holds-secrets/a.json", true},
		// A folder secrets are kept in covers those below it too.
		{"a/secrets", "a/secrets/k8s-secrets/x.yaml", true},
		// A folder with no such name covers none of them.
		{"cfg", "cfg/k8s-secrets/x.yaml", false},
		{"wsmcp-secrets/deep/holds-secrets", "wsmcp-secrets/deep/holds-secrets/a.json", true},
		{"cfg", "my-secret.txt", false},
		{".", "my-secret.txt", false},
		{"", "my-secret.txt", false},
		{"..", "../my-secret.txt", false},
		{"/etc", "/etc/secrets.yaml", false},
	} {
		args, _ := json.Marshal(map[string]string{"path": c.path})
		if got := match(passSpec+c.dir, args); got != c.matches {
			t.Errorf("pass %q matches %q: %v", c.dir, c.path, got)
		}
	}
}
