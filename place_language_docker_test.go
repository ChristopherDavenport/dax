//go:build docker && linux

package dax

// A box's language servers through the built binary against real docker: the box
// host config's language_servers has the place's own program run gopls inside
// the container, and dax-language's tools reach it. It needs the image
// DAX_BOX_IMAGE names, which must have sh, git, go and gopls, and DAX_BOX_RUNTIME
// (see place_docker_test.go).

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/openresponses/echo"
)

// callSeq is a model that makes the calls it is given, one for each answer
// it has had (a call's output), then answers; it keeps the outputs.
type callSeq struct {
	echo.Adapter
	calls [][2]string

	mu   sync.Mutex
	outs []string
}

func (m *callSeq) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	var outs []string
	for _, it := range req.Input {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			outs = append(outs, o.Output.Text)
		}
	}
	m.mu.Lock()
	m.outs = outs
	m.mu.Unlock()
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	if len(outs) >= len(m.calls) {
		msg, err := em.Message(openresponses.PhaseFinalAnswer)
		if err != nil {
			return err
		}
		if err := msg.Text("done"); err != nil {
			return err
		}
		if err := msg.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	call, err := em.FunctionCall("", m.calls[len(outs)][0])
	if err != nil {
		return err
	}
	if err := call.Arguments(m.calls[len(outs)][1]); err != nil {
		return err
	}
	if err := call.Close(); err != nil {
		return err
	}
	return em.Complete()
}

func (m *callSeq) outputs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.outs)
}

// A box whose host config turns on the go language server: the model asks where
// Hello is defined (the server starts in the container), asks the servers' state
// (ready), the session returns, and no container is left. The run is
// bypassPermissions, so the question a start asks is not observed here; the
// agent's own test has the person asked once.
func TestBoxLanguageDocker(t *testing.T) {
	image, runtime := liveSetting(t, "DAX_BOX_IMAGE"), liveSetting(t, "DAX_BOX_RUNTIME")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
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
	host, err := json.Marshal(map[string]any{
		"runtime":          runtime,
		"units":            map[string]any{"workspace": map[string]any{"kind": "workspace", "image": image}},
		"profiles":         map[string]any{"default": map[string]any{"workspace": "workspace"}},
		"language_servers": []string{"go"},
	})
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(config, "box-host.json"), string(host))
	git := []string{"-C", project, "-c", "user.name=dax", "-c", "user.email=dax@example.com"}
	write(t, filepath.Join(project, "go.mod"), "module example.com/m\n\ngo 1.21\n")
	write(t, filepath.Join(project, "a.go"), "package m\n\n// Hello says hi.\nfunc Hello() string { return \"hi\" }\n")
	write(t, filepath.Join(project, "b.go"), "package m\n\nfunc Use() string { return Hello() }\n")
	output("git", append(git, "init", "--quiet")...)
	output("git", append(git, "add", ".")...)
	output("git", append(git, "commit", "--quiet", "-m", "init")...)

	bin := buildDax(ctx, t, root)
	before := dockerHeld(output)
	model := &callSeq{calls: [][2]string{
		{"definition", `{"file":"b.go","line":3,"symbol":"Hello"}`},
		{"language_server", `{"action":"status"}`},
	}}
	out := runBuilt(ctx, t, bin, project, home, model, "--sessions", filepath.Join(root, "sessions"), "--box")

	outs := model.outputs()
	if len(outs) != 2 {
		t.Fatalf("outputs %q, want two", outs)
	}
	if !strings.Contains(outs[0], "a.go:4") {
		t.Errorf("definition answered %q, want a.go:4", outs[0])
	}
	if !strings.Contains(outs[1], "ready") {
		t.Errorf("language_server status answered %q, want the go server ready", outs[1])
	}
	if !strings.Contains(out, " returned:") {
		t.Errorf("dax did not say the place was returned:\n%s", out)
	}
	if after := dockerHeld(output); !slices.Equal(after, before) {
		t.Errorf("docker holds %q after the return, %q before the session", after, before)
	}
}
