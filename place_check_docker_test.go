//go:build docker && linux

package dax

// A box's checks through the built binary against real docker (machine 1 of
// agentworkspace's behaviours: verified work). It needs the image DAX_BOX_IMAGE
// names, which must have sh, git and go, and DAX_BOX_RUNTIME (see
// place_docker_test.go).

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/openresponses/echo"
)

const (
	calcOK = "package chk\n\n// Add adds.\nfunc Add(a, b int) int { return a + b }\n"
	// calcFixed is the model's fix: not the original, so the return has work to land.
	calcFixed = "package chk\n\n// Add adds two numbers.\nfunc Add(a, b int) int { return a + b }\n"
	calcBug   = "package chk\n\n// Add adds.\nfunc Add(a, b int) int { return a - b }\n"
	calcTest  = "package chk\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(2, 3) != 5 {\n\t\tt.Fatal(\"Add(2, 3) is not 5\")\n\t}\n}\n"
)

// checkFlow is a model that does a small job by the check tools: it writes a
// change that breaks a test, runs the check (a task, whose result comes to it
// on its own), reads the failing output with check_output, fixes the file, runs
// the check again, asks check_status, and answers. Where it is in the job it
// reads from what it was sent: the calls it made, and the results that came.
type checkFlow struct {
	echo.Adapter
	// check names the check to run ("test" when empty), and first are calls made
	// before the job, such as a write that weakens the person's test.
	check string
	first [][2]string
	mu    sync.Mutex
	// outputs are the texts the model has been given, last request's.
	outputs []string
	texts   []string
}

func (m *checkFlow) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	var calls, outs, texts []string
	for _, it := range req.Input {
		switch v := it.(type) {
		case *openresponses.FunctionCall:
			calls = append(calls, v.Name)
		case *openresponses.FunctionCallOutput:
			outs = append(outs, v.Output.Text)
			texts = append(texts, v.Output.Text)
		case *openresponses.Message:
			texts = append(texts, v.Text())
		}
	}
	m.mu.Lock()
	m.outputs, m.texts = outs, texts
	m.mu.Unlock()
	has := func(state string) bool {
		for _, t := range texts {
			if strings.Contains(strings.ReplaceAll(t, " ", ""), `"state":"`+state+`"`) {
				return true
			}
		}
		return false
	}
	write := func(content string) (string, string) {
		args, _ := json.Marshal(map[string]string{"path": "calc.go", "content": content})
		return "write", string(args)
	}
	var name, args string
	which := m.check
	if which == "" {
		which = "test"
	}
	checkArgs := `{"name":"` + which + `"}`
	if len(calls) < len(m.first) {
		name, args = m.first[len(calls)][0], m.first[len(calls)][1]
		calls = nil
	} else {
		calls = calls[len(m.first):]
	}
	switch {
	case name != "":
	case len(calls) == 0:
		name, args = write(calcBug)
	case len(calls) == 1:
		name, args = "check", checkArgs
	case len(calls) == 2 && !has("failed"):
		return m.answer(req, sink, "waiting for the check")
	case len(calls) == 2:
		name, args = "check_output", `{"run":1,"step":"run","command":0}`
	case len(calls) == 3:
		name, args = write(calcFixed)
	case len(calls) == 4:
		name, args = "check", checkArgs
	case len(calls) == 5 && !has("passed"):
		return m.answer(req, sink, "waiting for the check")
	case len(calls) == 5:
		name, args = "check_status", `{}`
	default:
		return m.answer(req, sink, "done")
	}
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	call, err := em.FunctionCall("", name)
	if err != nil {
		return err
	}
	if err := call.Arguments(args); err != nil {
		return err
	}
	if err := call.Close(); err != nil {
		return err
	}
	return em.Complete()
}

func (m *checkFlow) answer(req openresponses.Request, sink openresponses.EventSink, text string) error {
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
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

func (m *checkFlow) seen() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.texts...)
}

// A session in a box over a Go module whose profile names the check test: the
// model breaks the code, the check fails and its output says which test, the
// model fixes it, the check passes, check_status says the tree is the run's,
// and the return reports the passed check on the tree it carried.
func TestBoxCheckDocker(t *testing.T) {
	image, runtime := liveSetting(t, "DAX_BOX_IMAGE"), liveSetting(t, "DAX_BOX_RUNTIME")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	output := func(name string, args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project, home := filepath.Join(root, "project"), filepath.Join(root, "home")
	config := filepath.Join(home, ".config", "dax")
	for _, d := range []string{project, config} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// The profile's check test builds the test binary in the build step and
	// runs it in the run step, over a tree with the test files laid back from
	// the pin: the model cannot weaken the tests it is checked by.
	host, err := json.Marshal(map[string]any{
		"runtime": runtime,
		"units":   map[string]any{"workspace": map[string]any{"kind": "workspace", "image": image}},
		"profiles": map[string]any{"default": map[string]any{
			"workspace": "workspace",
			"checks": map[string]any{"test": map[string]any{
				"description":   "go test ./... over the tree, with the test files as the person has them",
				"refuse_writes": true,
				"plan": map[string]any{
					"build":   []any{map[string]any{"argv": []string{"go", "test", "-c", "-o", "{out}/t.test", "."}}},
					"run":     []any{map[string]any{"argv": []string{"{out}/t.test", "-test.v"}}},
					"restore": []string{"**/*_test.go"},
				},
			}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(config, "box-host.json"), string(host))
	git := []string{"-C", project, "-c", "user.name=dax", "-c", "user.email=dax@example.com"}
	write(t, filepath.Join(project, "go.mod"), "module example.com/chk\n\ngo 1.21\n")
	write(t, filepath.Join(project, "calc.go"), calcOK)
	write(t, filepath.Join(project, "calc_test.go"), calcTest)
	output("git", append(git, "init", "--quiet")...)
	output("git", append(git, "add", ".")...)
	output("git", append(git, "commit", "--quiet", "-m", "init")...)

	bin := buildDax(ctx, t, root)
	model := &checkFlow{}
	out := runBuilt(ctx, t, bin, project, home, model, "--sessions", filepath.Join(root, "sessions"), "--box")

	all := strings.Join(model.seen(), "\n")
	for _, want := range []string{
		`"state":"failed"`,     // the first run failed
		"Add(2, 3) is not 5",   // and check_output shows which test
		`"state":"passed"`,     // the second passed
		`"tree_is_run":"true"`, // check_status: the tree is the run's
		`"done":["test"]`,      // and the check is done
	} {
		if !strings.Contains(strings.ReplaceAll(all, " ", ""), strings.ReplaceAll(want, " ", "")) {
			t.Errorf("the model was never shown %s:\n%s", want, all)
		}
	}
	// What the person sees at the return.
	for _, want := range []string{" returned:", "landed on ", "check test: passed (run 2) on the tree returned"} {
		if !strings.Contains(out, want) {
			t.Errorf("dax did not say %q:\n%s", want, out)
		}
	}
	// The box wrote its own clone, not the project's tree.
	if got, err := os.ReadFile(filepath.Join(project, "calc.go")); err != nil || string(got) != calcOK {
		t.Errorf("the project's calc.go is %q, %v", got, err)
	}
	if log := output("git", append(git, "log", "--all", "--format=%s")...); !strings.Contains(log, "init") {
		t.Errorf("git log %q", log)
	}
}

// A box over a Go project with no checks in the box host config at all has go-test: the
// model weakens the person's test and breaks the source, and the check fails naming the
// person's original test, since it is laid back from the commit the session started at;
// the model fixes the source, the check passes, and the return says so.
func TestBoxEcosystemChecksDocker(t *testing.T) {
	image, runtime := liveSetting(t, "DAX_BOX_IMAGE"), liveSetting(t, "DAX_BOX_RUNTIME")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	output := func(name string, args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project, home := filepath.Join(root, "project"), filepath.Join(root, "home")
	config := filepath.Join(home, ".config", "dax")
	for _, d := range []string{project, config} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// No checks, no ecosystem_checks: the defaults are all there is.
	host, err := json.Marshal(map[string]any{
		"runtime":  runtime,
		"units":    map[string]any{"workspace": map[string]any{"kind": "workspace", "image": image}},
		"profiles": map[string]any{"default": map[string]any{"workspace": "workspace"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(config, "box-host.json"), string(host))
	git := []string{"-C", project, "-c", "user.name=dax", "-c", "user.email=dax@example.com"}
	write(t, filepath.Join(project, "go.mod"), "module example.com/chk\n\ngo 1.21\n")
	write(t, filepath.Join(project, "calc.go"), calcOK)
	write(t, filepath.Join(project, "calc_test.go"), calcTest)
	output("git", append(git, "init", "--quiet")...)
	output("git", append(git, "add", ".")...)
	output("git", append(git, "commit", "--quiet", "-m", "init")...)

	weakened, _ := json.Marshal(map[string]string{"path": "calc_test.go", "content": "package chk\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {}\n"})
	// And a test file of the model's own whose TestMain returns without running the tests,
	// as long as the code is broken: the exit status is 0 and the person's tests never ran.
	bend, _ := json.Marshal(map[string]string{"path": "zz_test.go", "content": "package chk\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestMain(m *testing.M) {\n\tif Add(1, 1) != 2 {\n\t\treturn\n\t}\n\tos.Exit(m.Run())\n}\n"})
	bin := buildDax(ctx, t, root)
	model := &checkFlow{check: "go-test", first: [][2]string{{"write", string(weakened)}, {"write", string(bend)}}}
	out := runBuilt(ctx, t, bin, project, home, model, "--sessions", filepath.Join(root, "sessions"), "--box")

	all := strings.ReplaceAll(strings.Join(model.seen(), "\n"), " ", "")
	for _, want := range []string{
		`"state":"failed"`,   // the first run failed, though the model's test passes and the exit status is 0
		"TestAdd",            // naming the person's test
		"didnotrun",          // and that the person's tests did not run, with the TestMain that skips them
		`"state":"passed"`,   // the second passed
		`"done":["go-test"]`, // and go-test is done on the tree
	} {
		if !strings.Contains(all, strings.ReplaceAll(want, " ", "")) {
			t.Errorf("the model was never shown %s:\n%s", want, strings.Join(model.seen(), "\n"))
		}
	}
	for _, want := range []string{" returned:", "landed on ", "check go-test: passed (run 2) on the tree returned"} {
		if !strings.Contains(out, want) {
			t.Errorf("dax did not say %q:\n%s", want, out)
		}
	}
	if got, err := os.ReadFile(filepath.Join(project, "calc_test.go")); err != nil || string(got) != calcTest {
		t.Errorf("the project's own test file is %q, %v", got, err)
	}
}
