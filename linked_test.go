package dax

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/openresponses"
)

// A session in a directory of links to two of three clones, beside a go.work,
// has both as one workspace: it searches, edits, asks gopls and runs a check
// across them. The clones' directory is a read root too, by which the third
// clone is read and none is written, as in a session with no links.
func TestASessionOverSeveralClones(t *testing.T) {
	t.Parallel()
	for _, bin := range []string{"go", "git", "gopls"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip(bin + " is not on PATH")
		}
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	clones, project, plain := filepath.Join(base, "clones"), filepath.Join(base, "project"), filepath.Join(base, "plain")
	for name, text := range map[string]string{
		"clones/a/go.mod":     "module example.com/a\n\ngo 1.21\n",
		"clones/a/a.go":       "package a\n\n// Greet greets.\nfunc Greet() string { return \"bad\" }\n",
		"clones/b/go.mod":     "module example.com/b\n\ngo 1.21\n\nrequire example.com/a v0.0.0\n",
		"clones/b/b_test.go":  "package b\n\nimport (\n\t\"testing\"\n\n\t\"example.com/a\"\n)\n\nfunc TestGreet(t *testing.T) {\n\tif a.Greet() != \"good\" {\n\t\tt.Fatal(a.Greet())\n\t}\n}\n",
		"clones/other/go.mod": "module example.com/other\n\ngo 1.21\n",
		"clones/other/o.go":   "package other\n\nfunc Greet() {}\n",
		"project/go.work":     "go 1.21\n\nuse (\n\t./a\n\t./b\n)\n",
		"plain/f":             "",
	} {
		file := filepath.Join(base, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, file, text)
	}
	for _, r := range []string{"a", "b", "other"} {
		if out, err := exec.Command("git", "-C", filepath.Join(clones, r), "init", "--quiet").CombinedOutput(); err != nil {
			t.Fatalf("git init: %v\n%s", err, out)
		}
	}
	for _, r := range []string{"a", "b"} {
		if err := os.Symlink(filepath.Join(clones, r), filepath.Join(project, r)); err != nil {
			t.Fatal(err)
		}
	}
	cfg := filepath.Join(base, "config.json")
	b, err := json.Marshal(map[string]any{
		"follow_links": []string{clones}, "allowed": map[string]any{"read_roots": []string{clones}},
		"language_servers": []string{"go"},
		"policy":           map[string]any{"allow": []string{"write", "edit", "check", "language_server", "references"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	write(t, cfg, string(b))
	run := func(dir string, steps []flowStep) []string {
		t.Helper()
		model := &flow{steps: steps}
		server := httptest.NewServer(http.StripPrefix("/v1", openresponses.NewHandler(model)))
		defer server.Close()
		// The yes is for the start of gopls. The go.work here counts, whatever this test runs with.
		said, stderr, err := startDax(t, dir, "y\n", []string{"GOWORK=", "GOFLAGS="}, "--provider", "openresponses", "--base-url", server.URL+"/v1", "--model", "m",
			"--sessions", filepath.Join(t.TempDir(), "sessions"), "--mode", "default", "--config", cfg, "-p", "go")
		if err != nil {
			t.Fatalf("dax: %v\n%s%s", err, said, stderr)
		}
		if strings.Contains(said, "left out") {
			t.Errorf("a read root was left out:\n%s", said)
		}
		outs := model.outputs()
		if len(outs) != len(steps) {
			t.Fatalf("outputs %q\n%s", outs, said)
		}
		return outs
	}
	other := filepath.Join(clones, "other", "o.go")

	outs := run(project, []flowStep{
		{name: "glob", args: `{"pattern":"**/*.go"}`},
		{name: "grep", args: `{"pattern":"Greet\\(\\)","output_mode":"files"}`},
		{name: "references", args: `{"file":"a/a.go","line":4,"symbol":"Greet"}`},
		{name: "check_status", args: `{}`},
		{name: "read", args: `{"path":"a/a.go"}`},
		{name: "edit", args: `{"path":"a/a.go","old_string":"bad","new_string":"good"}`},
		{name: "check", args: `{"name":"go-test-b"}`},
		{name: "write", args: `{"path":"b/new.txt","content":"x"}`, after: `"state":"passed"`},
		{name: "read", args: `{"path":"` + other + `"}`},
		{name: "write", args: `{"path":"` + other + `","content":"x"}`},
		{name: "write", args: `{"path":"` + filepath.Join(clones, "a", "a.go") + `","content":"x"}`},
	})
	for i, want := range map[int]string{
		0: "a/a.go\nb/b_test.go", 1: "a/a.go\nb/b_test.go", 2: "b/b_test.go:10", 3: "go-test-b", 4: "Greet greets", 8: "package other",
	} {
		if !strings.Contains(outs[i], want) {
			t.Errorf("output %d = %q, want %q in it", i, outs[i], want)
		}
	}
	if strings.Contains(outs[0]+outs[1]+outs[3], "other") {
		t.Errorf("the clone with no link is among the project's: %q", outs[:4])
	}
	for name, want := range map[string]string{"a/a.go": "\"good\"", "b/new.txt": "x", "other/o.go": "package other"} {
		if got, _ := os.ReadFile(filepath.Join(clones, name)); !strings.Contains(string(got), want) {
			t.Errorf("%s = %q, want %q in it", name, got, want)
		}
	}

	outs = run(plain, []flowStep{
		{name: "read", args: `{"path":"` + other + `"}`},
		{name: "write", args: `{"path":"` + other + `","content":"x"}`},
	})
	if got, _ := os.ReadFile(other); !strings.Contains(outs[0], "package other") || string(got) != "package other\n\nfunc Greet() {}\n" {
		t.Errorf("with no links: read %q, write %q, file %q", outs[0], outs[1], got)
	}
}
