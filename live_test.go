//go:build (ssh || docker) && linux

package dax

// What the live tests share (ssh_live_test.go, place_docker_test.go): the
// built binary, a model server that asks for one tool call, and the run of
// the one against the other. CI runs them; go test without their tags does
// not build them.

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
)

// liveSetting is the variable name, which the test cannot run without. In
// CI its absence fails: a skipped test passes go test.
func liveSetting(t *testing.T, name string) string {
	t.Helper()
	v := os.Getenv(name)
	switch {
	case v != "":
		return v
	case os.Getenv("CI") != "":
		t.Fatalf("%s is not set, and this job runs the test", name)
	}
	t.Skipf("%s is not set", name)
	return ""
}

// buildDax builds dax, static so that a box's image runs it, into dir.
func buildDax(ctx context.Context, t *testing.T, dir string) string {
	t.Helper()
	bin := filepath.Join(dir, "dax")
	build := exec.CommandContext(ctx, "go", "build", "-o", bin, "./cmd/dax")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build dax: %v\n%s", err, out)
	}
	return bin
}

// oneCall is a model that asks for one call of the tool name, then answers.
type oneCall struct {
	echo.Adapter
	name, args string
	// during, when set, runs as the call's output arrives, while the
	// session is up.
	during func()

	mu     sync.Mutex
	output string
}

func (m *oneCall) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	for _, it := range req.Input {
		o, ok := it.(*openresponses.FunctionCallOutput)
		if !ok {
			continue
		}
		m.mu.Lock()
		m.output = o.Output.Text
		m.mu.Unlock()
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
	call, err := em.FunctionCall("", m.name)
	if err != nil {
		return err
	}
	if err := call.Arguments(m.args); err != nil {
		return err
	}
	if err := call.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// got is the output of the call, as the model was given it.
func (m *oneCall) got() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.output
}

// runBuilt runs bin once, -p, in dir with model behind a server here and
// args added, under a home of its own, and returns what it wrote.
func runBuilt(ctx context.Context, t *testing.T, bin, dir, home string, model openresponses.Adapter, args ...string) string {
	t.Helper()
	server := httptest.NewServer(http.StripPrefix("/v1", openresponses.NewHandler(model)))
	defer server.Close()
	cmd := exec.CommandContext(ctx, bin, append([]string{
		"--provider", "openresponses", "--base-url", server.URL + "/v1", "--model", "m",
		"--mode", "bypassPermissions",
	}, append(args, "-p", "do it")...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"), "XDG_CACHE_HOME="+filepath.Join(home, ".cache"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("dax %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	t.Logf("dax %s:\n%s", strings.Join(args, " "), out)
	return string(out)
}
