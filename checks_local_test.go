package dax

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/openresponses/echo"
	"github.com/ChristopherDavenport/workspace-mcp/connect"

	"github.com/ChristopherDavenport/dax/internal/config"
)

// flow is a model that makes the calls it is given in order, each when what it
// waits for (a late result of the call before) has come, and ends its turn
// meanwhile; then it answers. It keeps the outputs of its calls, in order, and
// every text it was sent.
type flow struct {
	echo.Adapter
	steps []flowStep

	mu    sync.Mutex
	outs  []string
	texts []string
}

type flowStep struct {
	name, args string
	// after is text that must have reached the model first.
	after string
}

func (m *flow) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	calls := 0
	var outs, texts []string
	for _, it := range req.Input {
		switch v := it.(type) {
		case *openresponses.FunctionCall:
			calls++
		case *openresponses.FunctionCallOutput:
			outs = append(outs, v.Output.Text)
			texts = append(texts, v.Output.Text)
		case *openresponses.Message:
			texts = append(texts, v.Text())
		}
	}
	m.mu.Lock()
	m.outs, m.texts = outs, texts
	m.mu.Unlock()
	saw := func(s string) bool {
		for _, t := range texts {
			if strings.Contains(strings.ReplaceAll(t, " ", ""), strings.ReplaceAll(s, " ", "")) {
				return true
			}
		}
		return false
	}
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	if calls >= len(m.steps) || (m.steps[calls].after != "" && !saw(m.steps[calls].after)) {
		text := "done"
		if calls < len(m.steps) {
			text = "waiting"
		}
		msg, err := em.Message(openresponses.PhaseFinalAnswer)
		if err != nil {
			return err
		}
		if err := msg.Text(text); err != nil {
			return err
		}
		if err := msg.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	call, err := em.FunctionCall("", m.steps[calls].name)
	if err != nil {
		return err
	}
	if err := call.Arguments(m.steps[calls].args); err != nil {
		return err
	}
	if err := call.Close(); err != nil {
		return err
	}
	return em.Complete()
}

func (m *flow) outputs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.outs...)
}

// A local session with --checks runs the user's commands in place: the check
// fails, the model fixes the file, the check passes, check_status says the tree
// is the run's and that the result is not definitive; a write after that flips
// tree_is_run.
func TestChecksInPlaceInALocalSession(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	home(t)
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)
	git := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", project, "-c", "user.name=dax", "-c", "user.email=dax@example.com"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write(t, filepath.Join(project, "value"), "bad\n")
	git("init", "--quiet")
	git("add", ".")
	git("commit", "--quiet", "-m", "init")
	// The checks file lies outside the project.
	checks := filepath.Join(t.TempDir(), "checks.json")
	write(t, checks, `{"checks":{"test":{"description":"value is good","plan":{"run":[{"argv":["sh","-c","if [ \"$(cat value)\" = good ]; then echo fine; else echo value-is-bad; exit 1; fi"]}]}}}}`)

	model := &flow{steps: []flowStep{
		{name: "check", args: `{"name":"test"}`},
		{name: "write", args: `{"path":"value","content":"good\n"}`, after: `"state":"failed"`},
		{name: "check", args: `{"name":"test"}`},
		{name: "check_status", args: `{}`, after: `"state":"passed"`},
		{name: "write", args: `{"path":"value","content":"changed\n"}`},
		{name: "check_status", args: `{}`},
	}}
	server := httptest.NewServer(http.StripPrefix("/v1", openresponses.NewHandler(model)))
	defer server.Close()
	args := []string{
		"--provider", "openresponses", "--base-url", server.URL + "/v1", "--model", "m",
		"--sessions", filepath.Join(t.TempDir(), "sessions"), "--mode", "default", "--checks", checks, "-p", "check my work",
	}
	// The default policy allows the check tools unasked; the write is a
	// question a one-shot run cannot answer, so the user's allow rule answers.
	cfg := filepath.Join(t.TempDir(), "config.json")
	write(t, cfg, `{"policy":{"allow":["write"]}}`)
	args = append(args, "--config", cfg)
	if err := run(context.Background(), args, program{name: "dax", version: "test"}); err != nil {
		t.Fatal(err)
	}
	outs := model.outputs()
	if len(outs) != 6 {
		t.Fatalf("outputs %d, want 6: %q", len(outs), outs)
	}
	flat := func(s string) string { return strings.ReplaceAll(s, " ", "") }
	if !strings.Contains(strings.Join(model.texts, "\n"), "value-is-bad") {
		t.Errorf("the failing output was not shown to the model")
	}
	if got := flat(outs[3]); !strings.Contains(got, `"tree_is_run":"true"`) || !strings.Contains(got, `"definitive":false`) || !strings.Contains(got, `"done":["test"]`) && !strings.Contains(got, `"done":[]`) {
		t.Errorf("check_status after the pass: %s", outs[3])
	}
	if got := flat(outs[3]); strings.Contains(got, `"definitive":true`) {
		t.Errorf("an in-place pass called definitive: %s", outs[3])
	}
	if got := flat(outs[5]); !strings.Contains(got, `"tree_is_run":"false"`) {
		t.Errorf("check_status after a write: %s", outs[5])
	}
}

// The checks file must lie outside the project, in the session's own words.
func TestAChecksFileInsideTheProjectIsRefused(t *testing.T) {
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(project, "checks.json")
	write(t, file, `{"checks":{"t":{"plan":{"run":[{"argv":["true"]}]}}}}`)
	if _, err := loadChecksFile(file, project); err == nil || !strings.Contains(err.Error(), "must be outside the project") {
		t.Errorf("a file in the project: %v", err)
	}
	link := filepath.Join(t.TempDir(), "link.json")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	if _, err := loadChecksFile(link, project); err == nil || !strings.Contains(err.Error(), "must be outside the project") {
		t.Errorf("a link to a file in the project: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "checks.json")
	for text, want := range map[string]string{
		`{"checks":{"t":{"plan":{"run":[{"argv":["true"]}],"restore":["**/*_test.go"]}}}}`: "restore",
		`{"checks":{}}`: "names no check",
		`{"checks":{"t":{"plan":{"run":[{"argv":["true"]}]}}},"x":1}`: "unknown field",
	} {
		write(t, outside, text)
		if _, err := loadChecksFile(outside, project); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", text, err, want)
		}
	}
	write(t, outside, `{"checks":{"t":{"plan":{"run":[{"argv":["true"]}]}}}}`)
	if l, err := loadChecksFile(outside, project); err != nil || len(l.Checks) != 1 || l.KeptRuns != 8 {
		t.Errorf("a good file: %+v, %v", l, err)
	}
}

// Where the tools run elsewhere the file is not sent: it does not apply, and
// one line says so; a box's checks are the box host config's.
func TestChecksFilesDoNotCrossToWhereTheToolsRun(t *testing.T) {
	file := filepath.Join(t.TempDir(), "checks.json")
	write(t, file, `{"checks":{"t":{"plan":{"run":[{"argv":["true"]}]}}}}`)
	for _, tc := range []struct {
		name  string
		s     config.Settings
		boxes int
		claim bool
		note  string
	}{
		{"local", config.Settings{ChecksFile: file}, 0, true, ""},
		{"no file", config.Settings{}, 0, false, ""},
		{"an executor", config.Settings{ChecksFile: file, ExecutorURL: "http://x"}, 0, true, "that side's own"},
		{"an executor and no file", config.Settings{ExecutorURL: "http://x"}, 0, true, ""},
		{"ssh", config.Settings{ChecksFile: file, Workspace: &config.WorkspaceSettings{SSH: &connect.SSHTarget{Host: "box", Path: "/x"}}}, 0, true, "that side's own"},
		{"a box with checks", config.Settings{ChecksFile: file, Box: &config.BoxSettings{}}, 1, true, "box host config's checks apply"},
		{"a box with none", config.Settings{Box: &config.BoxSettings{}}, 0, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := checksFor(tc.s, t.TempDir(), tc.boxes)
			if err != nil {
				t.Fatal(err)
			}
			if m.Claim != tc.claim || (tc.note == "") != (m.Note == "") || !strings.Contains(m.Note, tc.note) {
				t.Errorf("claim %v note %q, want %v %q", m.Claim, m.Note, tc.claim, tc.note)
			}
			if (m.Local != nil) != (tc.name == "local") {
				t.Errorf("local checks %v", m.Local != nil)
			}
		})
	}
}
