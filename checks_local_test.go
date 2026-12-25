package dax

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/openresponses/echo"
	"github.com/ChristopherDavenport/workspace-mcp/connect"

	"github.com/ChristopherDavenport/dax/ext/boxcheck"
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
	// tools are the names the first request offered, and instructions its instructions.
	tools        []string
	instructions string
}

type flowStep struct {
	name, args string
	// after is text that must have reached the model first.
	after string
}

func (m *flow) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	calls := 0
	var outs, texts []string
	m.mu.Lock()
	if m.instructions == "" {
		m.instructions = req.Instructions
	}
	if m.tools == nil {
		for _, tl := range req.Tools {
			if f, ok := tl.(*openresponses.FunctionTool); ok {
				m.tools = append(m.tools, f.Name)
			}
		}
	}
	m.mu.Unlock()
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
		local bool
		note  string
	}{
		{"local", config.Settings{ChecksFile: file}, true, ""},
		{"no file", config.Settings{}, false, ""},
		{"an executor", config.Settings{ChecksFile: file, ExecutorURL: "http://x"}, false, "that side's own"},
		{"an executor and no file", config.Settings{ExecutorURL: "http://x"}, false, ""},
		{"ssh", config.Settings{ChecksFile: file, Workspace: &config.WorkspaceSettings{SSH: &connect.SSHTarget{Host: "box", Path: "/x"}}}, false, "that side's own"},
		{"ssh and derived checks, no file", config.Settings{EcosystemChecks: []string{"all"}, Workspace: &config.WorkspaceSettings{SSH: &connect.SSHTarget{Host: "box", Path: "/x"}}}, false, ""},
		{"a box", config.Settings{ChecksFile: file, Box: &config.BoxSettings{}}, false, "box host config's checks apply"},
		{"a box and no file", config.Settings{Box: &config.BoxSettings{}}, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := checksFor(tc.s, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if (tc.note == "") != (m.Note == "") || !strings.Contains(m.Note, tc.note) {
				t.Errorf("note %q, want %q", m.Note, tc.note)
			}
			if (m.Local != nil) != tc.local {
				t.Errorf("local checks %v, want %v", m.Local != nil, tc.local)
			}
		})
	}
}

// A local session over a Go module with no config at all has the check tools: check_status
// lists go-test and go-vet, running go-test asks the person once (it runs the project's
// code here), the failing test is named in the result, and the result says it is not
// definitive. With ecosystem_checks off there are no check tools.
func TestEcosystemChecksInALocalSessionWithNoConfig(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go is not on PATH")
	}
	for _, tc := range []struct {
		name string
		args []string
		on   bool
	}{{"no config", nil, true}, {"off", []string{"--ecosystem-checks", "off"}, false}} {
		t.Run(tc.name, func(t *testing.T) {
			home(t)
			project, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Chdir(project)
			write(t, filepath.Join(project, "go.mod"), "module example.com/m\n\ngo 1.21\n")
			write(t, filepath.Join(project, "m.go"), "package m\n\nfunc Add(a, b int) int { return a - b }\n")
			write(t, filepath.Join(project, "m_test.go"), "package m\n\nimport \"testing\"\n\nfunc TestAddAddsTwoNumbers(t *testing.T) {\n\tif Add(2, 3) != 5 {\n\t\tt.Fatal(\"Add(2, 3) is not 5\")\n\t}\n}\n")
			model := &flow{steps: []flowStep{
				{name: "check_status", args: `{}`},
				{name: "check", args: `{"name":"go-test"}`},
				// The check runs as a task; its result comes by itself.
				{name: "check_status", args: `{}`, after: `"state":"failed"`},
				// A second run: the first answer, "a" (for this session), holds.
				{name: "check", args: `{"name":"go-test"}`},
			}}
			server := httptest.NewServer(http.StripPrefix("/v1", openresponses.NewHandler(model)))
			defer server.Close()
			// The person's answers: yes, once.
			in, err := os.CreateTemp(t.TempDir(), "stdin")
			if err != nil {
				t.Fatal(err)
			}
			in.WriteString("a\n")
			in.Seek(0, 0)
			old := os.Stdin
			os.Stdin = in
			defer func() { os.Stdin = old }()
			var out bytes.Buffer
			oldOut := os.Stdout
			r, w, _ := os.Pipe()
			os.Stdout = w
			done := make(chan struct{})
			go func() { io.Copy(&out, r); close(done) }()
			args := append([]string{"--provider", "openresponses", "--base-url", server.URL + "/v1", "--model", "m",
				"--sessions", filepath.Join(t.TempDir(), "sessions"), "--mode", "default"}, tc.args...)
			err = run(context.Background(), append(args, "-p", "check my work"), program{name: "dax", version: "test"})
			w.Close()
			<-done
			os.Stdout = oldOut
			if err != nil {
				t.Fatal(err)
			}
			model.mu.Lock()
			tools := model.tools
			model.mu.Unlock()
			has := slices.Contains(tools, "check") && slices.Contains(tools, "check_status") && slices.Contains(tools, "check_output")
			if has != tc.on {
				t.Fatalf("the check tools offered: %v, want %v (%v)", has, tc.on, tools)
			}
			model.mu.Lock()
			told := strings.Contains(model.instructions, boxcheck.Instructions)
			model.mu.Unlock()
			if told != tc.on {
				t.Errorf("the paragraph about checks is in the prompt: %v, want %v", told, tc.on)
			}
			if !tc.on {
				return
			}
			outs := model.outputs()
			if len(outs) != 4 {
				t.Fatalf("outputs %q", outs)
			}
			flat := func(s string) string { return strings.ReplaceAll(s, " ", "") }
			model.mu.Lock()
			result := strings.Join(model.texts, "\n")
			model.mu.Unlock()
			if !strings.Contains(outs[0], "go-test") || !strings.Contains(outs[0], "go-vet") {
				t.Errorf("check_status does not list go-test and go-vet: %s", outs[0])
			}
			if n := strings.Count(out.String(), "about: check:derived:go"); n != 1 {
				t.Errorf("the run of go-test asked %d times, want once:\n%s", n, out.String())
			}
			if strings.Contains(outs[3], "denied") || strings.Contains(outs[3], "Error") {
				t.Errorf("the second run, after a session grant, was not allowed: %s", outs[3])
			}
			for _, want := range []string{`"state":"failed"`, `"definitive":false`, "TestAddAddsTwoNumbers"} {
				if !strings.Contains(flat(result), flat(want)) {
					t.Errorf("the check result lacks %s: %s", want, result)
				}
			}
		})
	}
}

// Checks are found where the session has checks: a Local is not made to find them.
func TestChecksAreFoundOnlyWhereThereAreChecks(t *testing.T) {
	file := filepath.Join(t.TempDir(), "checks.json")
	write(t, file, `{"checks":{"t":{"plan":{"run":[{"argv":["true"]}]}}}}`)
	all := []string{"all"}
	for _, tc := range []struct {
		name  string
		gomod string // where the directory has a module
		s     config.Settings
		local bool
		find  []string
	}{
		{"nothing derived", "", config.Settings{EcosystemChecks: all}, false, nil},
		{"only a project that is not listed", ".x", config.Settings{EcosystemChecks: all}, false, nil},
		{"a listed project", "a", config.Settings{EcosystemChecks: all}, true, all},
		{"a checks file", "", config.Settings{EcosystemChecks: all, ChecksFile: file}, true, all},
		{"ecosystem checks off", "", config.Settings{ChecksFile: file}, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.gomod != "" {
				if err := os.MkdirAll(filepath.Join(dir, tc.gomod), 0o755); err != nil {
					t.Fatal(err)
				}
				write(t, filepath.Join(dir, tc.gomod, "go.mod"), "module example.com/m\n\ngo 1.21\n")
			}
			m, err := checksFor(tc.s, dir)
			if err != nil {
				t.Fatal(err)
			}
			if (m.Local != nil) != tc.local || m.Local != nil && !slices.Equal(m.Local.Find, tc.find) {
				t.Errorf("local %+v, want %v finding %v", m.Local, tc.local, tc.find)
			}
		})
	}
}

// A local session over a folder of repositories: check_status with a dir finds the check
// of one not listed, running it asks once for its directory, the yes for the session holds
// for it, and a listed check still asks.
func TestACheckFoundInALocalSession(t *testing.T) {
	for _, bin := range []string{"go", "git"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip(bin + " is not on PATH")
		}
	}
	home(t)
	folder, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(folder)
	const dir = ".work/my repo"
	for _, d := range []string{"a", dir} {
		repo := filepath.Join(folder, d)
		if err := os.MkdirAll(repo, 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(repo, "go.mod"), "module example.com/m\n\ngo 1.21\n")
		write(t, filepath.Join(repo, "m_test.go"), "package m\n\nimport \"testing\"\n\nfunc TestFails(t *testing.T) { t.Fatal(\"no\") }\n")
		if out, err := exec.Command("git", "-C", repo, "init", "--quiet").CombinedOutput(); err != nil {
			t.Fatalf("git init: %v\n%s", err, out)
		}
	}
	const name = "go-test-work-my-repo"
	model := &flow{steps: []flowStep{
		{name: "check_status", args: `{}`},
		{name: "check_status", args: `{"dir":"` + dir + `"}`},
		{name: "check", args: `{"name":"` + name + `"}`},
		{name: "check_status", args: `{}`, after: `"state":"failed"`},
		{name: "check", args: `{"name":"` + name + `"}`},
		{name: "check", args: `{"name":"go-test-a"}`},
	}}
	server := httptest.NewServer(http.StripPrefix("/v1", openresponses.NewHandler(model)))
	defer server.Close()
	in, err := os.CreateTemp(t.TempDir(), "stdin")
	if err != nil {
		t.Fatal(err)
	}
	in.WriteString("a\n")
	in.Seek(0, 0)
	old := os.Stdin
	os.Stdin = in
	defer func() { os.Stdin = old }()
	var out bytes.Buffer
	oldOut := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	done := make(chan struct{})
	go func() { io.Copy(&out, r); close(done) }()
	err = run(context.Background(), []string{"--provider", "openresponses", "--base-url", server.URL + "/v1", "--model", "m",
		"--sessions", filepath.Join(t.TempDir(), "sessions"), "--mode", "default", "-p", "check my work"}, program{name: "dax", version: "test"})
	w.Close()
	<-done
	os.Stdout = oldOut
	if err != nil {
		t.Fatal(err)
	}
	outs := model.outputs()
	if len(outs) != 6 {
		t.Fatalf("outputs %q\n%s", outs, out.String())
	}
	if !strings.Contains(outs[0], "go-test-a") || strings.Contains(outs[0], name) {
		t.Errorf("the checks listed at the start: %s", outs[0])
	}
	if !strings.Contains(outs[1], name) {
		t.Fatalf("check_status with a dir did not find %s: %s", name, outs[1])
	}
	said := out.String()
	if n := strings.Count(said, "about: check:found:"+dir+":"); n != 1 {
		t.Errorf("the found check asked %d times, want once:\n%s", n, said)
	}
	if !strings.Contains(said, "check(check:found:"+dir+":") {
		t.Errorf("no grant of the directory was offered:\n%s", said)
	}
	if strings.Contains(outs[4], "denied") || strings.Contains(outs[4], "Error") {
		t.Errorf("the second run, after a session grant, was not allowed: %s", outs[4])
	}
	if n := strings.Count(said, "about: check:derived:go"); n != 1 {
		t.Errorf("the listed check asked %d times, want once: the grant is not its own\n%s", n, said)
	}
}

// A local session reads the project's workspace.md only when the user's config says
// project_file "on": then its check is offered, the first run asks naming the check, the file
// and the commands (a yes for the session holds for the same file), and its body is in the
// statement the model reads, each line prefixed. Off (the default) offers nothing of it.
func TestAProjectFileInALocalSession(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  string
		on   bool
	}{{"on", `{"project_file":"on","ecosystem_checks":"off"}`, true}, {"default", `{"ecosystem_checks":"off"}`, false}} {
		t.Run(tc.name, func(t *testing.T) {
			home(t)
			project, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Chdir(project)
			write(t, filepath.Join(project, "workspace.md"), "---\nchecks:\n  hello:\n    description: says hello\n    run: [\"true\", \"--marker-arg\"]\n---\nProject marker line one.\n")
			model := &flow{steps: []flowStep{
				{name: "check_status", args: `{}`},
				{name: "check", args: `{"name":"hello"}`},
				{name: "check_status", args: `{}`, after: `"state":"passed"`},
				{name: "check", args: `{"name":"hello"}`},
			}}
			server := httptest.NewServer(http.StripPrefix("/v1", openresponses.NewHandler(model)))
			defer server.Close()
			in, err := os.CreateTemp(t.TempDir(), "stdin")
			if err != nil {
				t.Fatal(err)
			}
			in.WriteString("a\n")
			in.Seek(0, 0)
			old := os.Stdin
			os.Stdin = in
			defer func() { os.Stdin = old }()
			var out bytes.Buffer
			oldOut := os.Stdout
			r, w, _ := os.Pipe()
			os.Stdout = w
			done := make(chan struct{})
			go func() { io.Copy(&out, r); close(done) }()
			cfg := filepath.Join(t.TempDir(), "config.json")
			write(t, cfg, tc.cfg)
			args := []string{"--provider", "openresponses", "--base-url", server.URL + "/v1", "--model", "m",
				"--sessions", filepath.Join(t.TempDir(), "sessions"), "--mode", "default", "--config", cfg, "-p", "check my work"}
			err = run(context.Background(), args, program{name: "dax", version: "test"})
			w.Close()
			<-done
			os.Stdout = oldOut
			if err != nil {
				t.Fatal(err)
			}
			model.mu.Lock()
			has := slices.Contains(model.tools, "check")
			told := strings.Contains(model.instructions, "  | Project marker line one.") && strings.Contains(model.instructions, "written by the project")
			model.mu.Unlock()
			if has != tc.on || told != tc.on {
				t.Fatalf("check offered %v, project text in the statement %v, want %v (%v)", has, told, tc.on, model.tools)
			}
			if !tc.on {
				return
			}
			outs := model.outputs()
			if len(outs) != 4 {
				t.Fatalf("outputs %q", outs)
			}
			if !strings.Contains(outs[0], "hello") || !strings.Contains(outs[0], "from workspace.md") {
				t.Errorf("check_status does not list hello from the file: %s", outs[0])
			}
			if n := strings.Count(out.String(), "about: check:project:"); n != 1 {
				t.Errorf("the run asked %d times, want once:\n%s", n, out.String())
			}
			for _, want := range []string{`"hello"`, "workspace.md", "[true --marker-arg]"} {
				if !strings.Contains(out.String(), want) {
					t.Errorf("the ask lacks %s:\n%s", want, out.String())
				}
			}
			if strings.Contains(outs[3], "denied") || strings.Contains(outs[3], "Error") {
				t.Errorf("the second run after the session grant: %s", outs[3])
			}
			if flat := strings.ReplaceAll(outs[2], " ", ""); !strings.Contains(flat, `"definitive":false`) || strings.Contains(flat, `"definitive":true`) {
				t.Errorf("a project check run in place is definitive: %s", outs[2])
			}
		})
	}
}
