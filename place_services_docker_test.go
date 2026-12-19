//go:build docker && linux

package dax

// A box's services through the built binary against real docker (machine 4 of
// agentworkspace's behaviours: a service). It needs the image DAX_BOX_IMAGE names, which
// must have sh, git, go and wget, DAX_BOX_RUNTIME (see place_docker_test.go), and
// busybox:latest on the host (a maker never pulls). Run it with:
//
//	DAX_BOX_IMAGE=... DAX_BOX_RUNTIME=runc go test -tags docker -run TestBoxServicesDocker -count=1 -timeout 30m .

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

const servicesCompose = `services:
  web:
    image: busybox:latest
    command: ["sh", "-c", "mkdir -p /data/www && echo hello-from-service > /data/www/index.html && exec httpd -f -p 8080 -h /data/www"]
    volumes:
      - data:/data
    expose:
      - "8080"
    healthcheck:
      test: ["CMD-SHELL", "wget -q -O- http://127.0.0.1:8080/"]
      interval: 1s
      retries: 20
volumes:
  data:
`

const servicesTest = `package svc

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestWeb(t *testing.T) {
	resp, err := http.Get("http://web:8080/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if got := strings.TrimSpace(string(b)); got != "hello-from-service" {
		t.Fatalf("web said %q", got)
	}
}
`

// servicesFlow is a model that uses the services by their tools: services, a request to
// the service from the place by bash, a restart, and the check that names the service.
// Each step waits for the result of the one before (a restart and a check are tasks,
// whose results come on their own), found by a text the result holds.
type servicesFlow struct {
	echo.Adapter
	mu    sync.Mutex
	texts []string
}

func (m *servicesFlow) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	var calls, texts []string
	for _, it := range req.Input {
		switch v := it.(type) {
		case *openresponses.FunctionCall:
			calls = append(calls, v.Name)
		case *openresponses.FunctionCallOutput:
			texts = append(texts, strings.ReplaceAll(v.Output.Text, " ", ""))
		case *openresponses.Message:
			// A task's result comes to the model by itself, as a message (as checkFlow reads it).
			texts = append(texts, strings.ReplaceAll(v.Text(), " ", ""))
		}
	}
	m.mu.Lock()
	m.texts = texts
	m.mu.Unlock()
	seen := func(want string) bool {
		for _, t := range texts {
			if strings.Contains(t, want) {
				return true
			}
		}
		return false
	}
	steps := []struct{ name, args, result string }{
		{"services", `{}`, `"services":[`},
		{"bash", `{"command":"wget -q -O- http://web:8080/"}`, "hello-from-service"},
		{"service_restart", `{"name":"web"}`, "restartedempty"},
		{"check", `{"name":"svc-test"}`, `"state":"`},
	}
	n := len(calls)
	if n > len(steps) {
		n = len(steps)
	}
	if n > 0 && !seen(steps[n-1].result) {
		return m.say(req, sink, "waiting")
	}
	if n == len(steps) {
		return m.say(req, sink, "done")
	}
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	call, err := em.FunctionCall("", steps[n].name)
	if err != nil {
		return err
	}
	if err := call.Arguments(steps[n].args); err != nil {
		return err
	}
	if err := call.Close(); err != nil {
		return err
	}
	return em.Complete()
}

func (m *servicesFlow) say(req openresponses.Request, sink openresponses.EventSink, text string) error {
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

func (m *servicesFlow) seen() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.texts...)
}

// A session in a box with a compose file in the project's own commit: the place has a
// service web, reached by name with no route out; the model lists it, fetches its page
// from the place, restarts it (it comes back empty and started twice), and runs a check
// that names it, whose run has its own instance and passes, definitively. At the return
// docker holds nothing the session made.
func TestBoxServicesDocker(t *testing.T) {
	image, runtime := liveSetting(t, "DAX_BOX_IMAGE"), liveSetting(t, "DAX_BOX_RUNTIME")
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()
	output := func(name string, args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if out, err := exec.CommandContext(ctx, "docker", "image", "inspect", "busybox:latest").CombinedOutput(); err != nil {
		t.Skipf("busybox:latest is not on this machine (a maker never pulls): %v\n%s", err, out)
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
		"runtime":  runtime,
		"units":    map[string]any{"workspace": map[string]any{"kind": "workspace", "image": image}},
		"services": map[string]any{"file": "compose.yaml", "images": []string{"busybox:latest"}},
		"profiles": map[string]any{"default": map[string]any{
			"workspace": "workspace",
			"checks": map[string]any{"svc-test": map[string]any{
				"description": "go test over the tree, with the service web",
				"services":    []string{"web"},
				"plan": map[string]any{
					"build": []any{map[string]any{"argv": []string{"go", "test", "-c", "-o", "{out}/t.test", "."}}},
					"run":   []any{map[string]any{"argv": []string{"{out}/t.test", "-test.v"}}},
				},
			}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(config, "box-host.json"), string(host))
	git := []string{"-C", project, "-c", "user.name=dax", "-c", "user.email=dax@example.com"}
	write(t, filepath.Join(project, "go.mod"), "module example.com/svc\n\ngo 1.21\n")
	write(t, filepath.Join(project, "svc_test.go"), servicesTest)
	write(t, filepath.Join(project, "compose.yaml"), servicesCompose)
	output("git", append(git, "init", "--quiet")...)
	output("git", append(git, "add", ".")...)
	output("git", append(git, "commit", "--quiet", "-m", "init")...)
	before := dockerHeld(output)

	bin := buildDax(ctx, t, root)
	model := &servicesFlow{}
	runBuilt(ctx, t, bin, project, home, model, "--sessions", filepath.Join(root, "sessions"), "--box")

	all := strings.Join(model.seen(), "\n")
	for _, want := range []string{
		`"name":"web"`,              // services lists web
		`"state":"ready"`,           // ready
		"hello-from-service",        // the place reached it by name
		"restartedempty",            // the restart's sentence
		`"starts":2`,                // started twice
		`"definitive":true`,         // the check is definitive
		`"state":"passed"`,          // and passed against its own instance of web
		`"services":[{"name":"web"`, // listing the service it ran with
	} {
		if !strings.Contains(all, want) {
			t.Errorf("the model was never shown %s:\n%s", want, all)
		}
	}
	if after := dockerHeld(output); !slices.Equal(after, before) {
		t.Errorf("docker holds %q after the session, %q before it", after, before)
	}
}
