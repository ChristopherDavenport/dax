package dax

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/ChristopherDavenport/dax/internal/box"
	"github.com/ChristopherDavenport/dax/internal/executor"
)

// exitingChild is fakeChild whose executor ends with exit, as a dax
// execute that fails does.
type exitingChild struct {
	*fakeChild
	exit error
}

func (c exitingChild) Wait() error { <-c.done; return c.exit }

// A process box is made for one serve run, under its own name with an
// id; with internet off it has no network, and no sidecar; the run's
// executor is the project's. When the run's relay returns, the box is
// removed, whatever the relay returned, and the removal is said.
func TestBoxServeProcess(t *testing.T) {
	home(t)
	dir := t.TempDir()
	b, err := projectBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	hostCfg := filepath.Join(t.TempDir(), "box-host.json")
	if err := os.WriteFile(hostCfg, []byte(`{"units":{"workspace":{"lifetime":"process"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// The run ignores the interrupt and terminate signals until its box is
	// removed; the test process gets its defaults back, for the tests after.
	t.Cleanup(func() { signal.Reset(os.Interrupt, syscall.SIGTERM) })
	first := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{"experimental":{"` + executor.CapabilityKey + `":{"maxReadBytes":1024}}}}}` + "\n"
	p := program{name: "dax", version: "test"}
	host, _ := os.Hostname()
	for _, tc := range []struct {
		name string
		exit error // the executor's exit, nil for a clean session
	}{
		{name: "the session ends"},
		{name: "the executor fails", exit: errors.New("exit status 1")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &boxDocker{answers: map[string][]string{"ps": {"", "running\n"}, "container": {testImage + " " + testInstance + "\n"}}}
			var started []string
			child := newFakeChild()
			start := func(_ context.Context, argv []string) (box.Child, error) {
				started = argv
				if tc.exit != nil {
					return exitingChild{child, tc.exit}, nil
				}
				return child, nil
			}
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			saved := os.Stderr
			os.Stderr = w
			var out bytes.Buffer
			runErr := runBoxServe(context.Background(), []string{"--config", hostCfg, "--project", dir}, p, strings.NewReader(first), &out, &box.Client{Runner: d, StateDir: t.TempDir()}, start)
			os.Stderr = saved
			w.Close()
			logged, _ := io.ReadAll(r)
			if tc.exit == nil && runErr != nil {
				t.Fatal(runErr)
			}
			if tc.exit != nil && runErr == nil {
				t.Fatal("the executor's failure was lost")
			}

			var name string
			var run []string
			for _, c := range d.calls {
				if c[0] == "run" && slices.Contains(c, box.Label+"=1") {
					run = c
					if i := slices.Index(c, "--name"); i >= 0 {
						name = c[i+1]
					}
				}
			}
			if !regexp.MustCompile(`^` + regexp.QuoteMeta(b.Name) + `-[0-9a-f]{8}$`).MatchString(name) {
				t.Fatalf("the box is named %q, want %s-<8 hex>; calls %q", name, b.Name, d.calls)
			}
			hb := box.Box{Name: name, Dir: b.Dir, Project: b.Name, Image: testImage, ID: testInstance}
			want, err := hb.HostedCommand(host)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(started, want) {
				t.Errorf("started %q, want the process box's executor %q", started, want)
			}
			if !containsRun(run, []string{"--network", "none"}) || slices.ContainsFunc(run, func(a string) bool { return strings.Contains(a, "PROXY") }) {
				t.Errorf("the process box is not offline: %q", run)
			}
			for _, c := range d.calls {
				if c[0] == "run" && slices.Contains(c, name+"-proxy") {
					t.Errorf("an offline process box made a sidecar: %q", c)
				}
				if c[0] == "network" && len(c) > 1 && c[1] == "create" {
					t.Errorf("an offline process box made a network: %q", c)
				}
			}
			if !slices.ContainsFunc(d.calls, func(c []string) bool { return len(c) == 3 && c[0] == "rm" && c[2] == name }) {
				t.Errorf("the process box was not removed: %q", d.calls)
			}
			if want := "dax: box " + name + " removed\n"; !strings.Contains(string(logged), want) {
				t.Errorf("logged %q, want %q", logged, want)
			}
		})
	}
}

// dax box up makes kept boxes only: a process box would be left with no
// run to remove it, so up refuses one before it makes anything.
func TestBoxUpRefusesAProcessBox(t *testing.T) {
	home(t)
	dir := t.TempDir()
	t.Chdir(dir)
	hostCfg := filepath.Join(t.TempDir(), "box-host.json")
	if err := os.WriteFile(hostCfg, []byte(`{"units":{"workspace":{"lifetime":"process"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	d := &boxDocker{answers: map[string][]string{}}
	c := &box.Client{Runner: d, StateDir: t.TempDir()}
	err := runBoxCmd(context.Background(), []string{"box", "up", "--config", hostCfg}, program{name: "dax", version: "test"}, boxDeps{client: c}, nil, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "kept boxes only") {
		t.Fatalf("up = %v, want the refusal", err)
	}
	if len(d.calls) != 0 {
		t.Errorf("docker was run: %q", d.calls)
	}
}

// dax box status and down name every box of the project: its process
// boxes, which carry the project's name in a label, as well as its kept
// box.
func TestBoxAdminSeesProcessBoxes(t *testing.T) {
	home(t)
	dir := t.TempDir()
	t.Chdir(dir)
	b, err := projectBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	p := program{name: "dax", version: "test"}
	name := b.Name + "-1a2b3c4d"
	t.Run("status", func(t *testing.T) {
		// The kept box is not there; the process box is, running.
		d := &boxDocker{answers: map[string][]string{"ps": {"", name + "\n", name + "\trunning\t" + b.Dir + "\trunsc\t\t\t\n", ""}}}
		c := &box.Client{Runner: d, StateDir: t.TempDir()}
		var out bytes.Buffer
		if err := runBoxCmd(context.Background(), []string{"box", "status"}, p, boxDeps{client: c, ask: askInProcess(p, c), start: startExecutor}, nil, &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), name) {
			t.Errorf("status does not show the process box %s: %q", name, out.String())
		}
	})
	t.Run("down", func(t *testing.T) {
		d := &boxDocker{answers: map[string][]string{"ps": {"", name + "\n", "running\n", ""}}}
		c := &box.Client{Runner: d, StateDir: t.TempDir()}
		var out bytes.Buffer
		if err := runBoxCmd(context.Background(), []string{"box", "down"}, p, boxDeps{client: c, ask: askInProcess(p, c), start: startExecutor}, nil, &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "removed "+name) {
			t.Errorf("down printed %q, want the process box removed", out.String())
		}
		if !slices.ContainsFunc(d.calls, func(c []string) bool { return len(c) == 3 && c[0] == "rm" && c[2] == name }) {
			t.Errorf("the process box was not removed: %q", d.calls)
		}
	})
}
