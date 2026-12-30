//go:build docker && linux

package dax

// A box's MCP unit beside its place, through the built binary against real
// docker: CI's "Box place (docker)" job runs it with the place's test, over
// the same image and runtime. The unit's server is testdata/unitserver, built
// static into an image of its own.

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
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

func TestBoxUnitDocker(t *testing.T) {
	image, runtime := liveSetting(t, "DAX_BOX_IMAGE"), liveSetting(t, "DAX_BOX_RUNTIME")
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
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
	project, home, built := filepath.Join(root, "project"), filepath.Join(root, "home"), filepath.Join(root, "unit")
	config := filepath.Join(home, ".config", "dax")
	for _, d := range []string{project, config, built} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	server := exec.CommandContext(ctx, "go", "build", "-o", filepath.Join(built, "unit-server"), "./testdata/unitserver")
	server.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := server.CombinedOutput(); err != nil {
		t.Fatalf("build the unit's server: %v\n%s", err, out)
	}
	write(t, filepath.Join(built, "Dockerfile"), "FROM "+image+"\nCOPY unit-server /usr/local/bin/unit-server\n")
	const unitImage = "dax-unit-ci"
	output("docker", "build", "-t", unitImage, built)

	host, err := json.Marshal(map[string]any{
		"runtime": runtime,
		"units": map[string]any{
			"workspace": map[string]any{"kind": "workspace", "image": image},
			// A secret and the hosts it is for, so it goes out through a
			// sidecar in the workspace's image.
			"echo": map[string]any{"image": unitImage, "command": []string{"unit-server"}, "description": "answers pings",
				"allow": []string{"example.com"}, "secrets": map[string]string{"VALUE": "env:DAX_UNIT_VALUE"}},
		},
		"profiles": map[string]any{"default": map[string]any{"workspace": "workspace", "mcp": []string{"echo"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(config, "box-host.json"), string(host))
	// A server of the person's that the place has no program for: the session
	// says so and goes on without it.
	write(t, filepath.Join(config, "config.json"), `{"mcp_servers": {"gone": {"command": "no-such-server"}}}`)
	const value = "the-units-own-value"
	t.Setenv("DAX_UNIT_VALUE", value)
	write(t, filepath.Join(project, "of-the-project"), "here\n")
	git := []string{"-C", project, "-c", "user.name=dax", "-c", "user.email=dax@example.com"}
	output("git", append(git, "init", "--quiet")...)
	output("git", append(git, "add", "of-the-project")...)
	output("git", append(git, "commit", "--quiet", "-m", "init")...)

	bin := buildDax(ctx, t, root)
	held := func() []string { return dockerHeld(output) }
	before := held()

	var running string
	model := &calls{
		calls: [][2]string{
			{"tool_search", `{"query":"select:mcp__echo__ping"}`},
			{"mcp__echo__ping", `{}`},
		},
		// While the session is up, after the call.
		during: func() {
			running = output("docker", "ps", "-q", "--filter", "label=io.github.christopherdavenport.workspace-mcp.box.unit=dax")
		},
	}
	sessions := filepath.Join(root, "sessions")
	out := runBuilt(ctx, t, bin, project, home, model, "--sessions", sessions, "--box")

	got := model.got()
	if len(got) != 2 || !strings.Contains(got[1], "pong value=[REDACTED VALUE]") {
		t.Errorf("the calls gave %q, want the unit's pong with its value redacted\n%s", got, out)
	}
	if !strings.Contains(out, "mcp gone: did not start: ") || !strings.Contains(out, "no-such-server") || !strings.Contains(out, "the session goes on without it") {
		t.Errorf("dax did not say that the server gone did not start:\n%s", out)
	}
	if strings.Contains(out, value) || strings.Contains(strings.Join(got, "\n"), value) {
		t.Error("the unit's value was said")
	}
	// recorded says the record holds the call's output, so the search reads
	// what was written.
	recorded := false
	if err := filepath.WalkDir(sessions, func(path string, e fs.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		recorded = recorded || bytes.Contains(b, []byte("REDACTED VALUE"))
		if bytes.Contains(b, []byte(value)) {
			t.Errorf("the unit's value is in the session's record, %s", path)
		}
		return nil
	}); err != nil || !recorded {
		t.Errorf("reading the session's record: %v; the call's output found %v", err, recorded)
	}
	if running == "" {
		t.Error("no container of the unit ran during the session")
	}
	if after := held(); !slices.Equal(after, before) {
		t.Errorf("docker holds %q after the session, %q before it", after, before)
	}
}

// calls is a model that asks for each of calls, one a response, then answers.
type calls struct {
	echo.Adapter
	calls [][2]string
	// during runs as the last call's output arrives.
	during func()

	mu      sync.Mutex
	outputs []string
}

func (m *calls) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	var outputs []string
	for _, it := range req.Input {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			outputs = append(outputs, o.Output.Text)
		}
	}
	m.mu.Lock()
	m.outputs = slices.Clone(outputs)
	m.mu.Unlock()
	if len(outputs) >= len(m.calls) {
		if m.during != nil {
			m.during()
		}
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
	next := m.calls[len(outputs)]
	call, err := em.FunctionCall("", next[0])
	if err != nil {
		return err
	}
	if err := call.Arguments(next[1]); err != nil {
		return err
	}
	if err := call.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// got is the outputs of the calls, as the model was given them.
func (m *calls) got() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.outputs)
}
