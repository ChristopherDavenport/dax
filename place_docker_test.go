//go:build docker && linux

package dax

// A box's place through the built binary against real docker. CI's "Box
// place (docker)" job builds the image (bash, git and busybox's wget) and
// names it in DAX_BOX_IMAGE, and the runtime in DAX_BOX_RUNTIME. The place's
// offering is dax workspace-mcp serve in the container, and its allow
// network goes through a sidecar running dax workspace-mcp box egress.

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBoxPlaceDocker(t *testing.T) {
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
	held := func() []string { return dockerHeld(output) }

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
		"runtime": runtime,
		"units": map[string]any{"workspace": map[string]any{
			"kind": "workspace", "image": image,
			"internet": "allow", "allow": []string{"example.com"}, "exfiltration": "accepted",
		}},
		"profiles": map[string]any{"default": map[string]any{"workspace": "workspace"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(config, "box-host.json"), string(host))
	git := []string{"-C", project, "-c", "user.name=dax", "-c", "user.email=dax@example.com"}
	write(t, filepath.Join(project, "of-the-project"), "here\n")
	output("git", append(git, "init", "--quiet")...)
	output("git", append(git, "add", "of-the-project")...)
	output("git", append(git, "commit", "--quiet", "-m", "init")...)
	// Ignored by git: .env stays out of the place, and its neighbour does not.
	write(t, filepath.Join(project, ".git", "info", "exclude"), ".env\n*.local\n")
	write(t, filepath.Join(project, ".env"), "TOKEN=1\n")
	write(t, filepath.Join(project, "settings.local"), "here\n")

	bin := buildDax(ctx, t, root)
	before := held()

	// One call in the place: the allowed host through the sidecar (a host
	// of the internet, so tried more than once), another refused, and a
	// commit for the return to land.
	command, err := json.Marshal(map[string]string{"command": strings.Join([]string{
		`for i in 1 2 3 4 5; do wget -T 10 -q -O /dev/null http://example.com/ && { echo allowed-ok; break; }; sleep 3; done`,
		`if wget -T 10 -q -O /dev/null http://example.org/; then echo refused-not; else echo refused-ok; fi`,
		`test ! -e .env && test -f settings.local && echo secret-out-ok`,
		`echo in-the-place > made && git add made && git -c user.name=dax -c user.email=dax@example.com commit -qm made-in-the-place && echo committed-ok`,
	}, "\n")})
	if err != nil {
		t.Fatal(err)
	}
	model := &oneCall{name: "bash", args: string(command)}
	out := runBuilt(ctx, t, bin, project, home, model, "--sessions", filepath.Join(root, "sessions"), "--box")

	for _, want := range []string{"allowed-ok", "refused-ok", "committed-ok", "secret-out-ok"} {
		if !strings.Contains(model.got(), want) {
			t.Errorf("the call in the place did not say %s:\n%s", want, model.got())
		}
	}
	for _, want := range []string{"made (clone, network allow)", " returned:", "landed on ", ".env is not in the place"} {
		if !strings.Contains(out, want) {
			t.Errorf("dax did not say %q", want)
		}
	}
	if log := output("git", append(git, "log", "--all", "--format=%s")...); !strings.Contains(log, "made-in-the-place") {
		t.Errorf("the place's commit did not come back: %q", log)
	}
	if _, err := os.Stat(filepath.Join(project, "made")); err == nil {
		t.Error("the place wrote the project's own tree")
	}
	if after := held(); !slices.Equal(after, before) {
		t.Errorf("docker holds %q after the return, %q before the session", after, before)
	}
}

// dockerHeld is what docker holds under the names dax and its place maker give, run by
// output: others use this machine's docker too. The egress sidecars' shared network
// stays, and is left out.
func dockerHeld(output func(string, ...string) string) []string {
	var out []string
	for kind, args := range map[string][]string{
		"container": {"ps", "-a", "--format", "{{.Names}}"},
		"network":   {"network", "ls", "--format", "{{.Name}}"},
		"volume":    {"volume", "ls", "-q"},
	} {
		for _, name := range strings.Fields(output("docker", args...)) {
			if ours := strings.HasPrefix(name, "agentworkspace-") || strings.HasPrefix(name, "dax-"); ours && name != "agentworkspace-egress" {
				out = append(out, kind+" "+name)
			}
		}
	}
	slices.Sort(out)
	return out
}
