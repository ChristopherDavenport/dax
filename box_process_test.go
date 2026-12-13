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
	"sync"
	"syscall"
	"testing"
	"time"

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

// daemonSpawn is boxDeps' spawn in these tests: the daemon argv names runs in
// this process, as `dax box daemon` would, its box made through c and its
// executors started by start. The returned channel gets the daemon's end.
func daemonSpawn(p program, c *box.Client, start func(context.Context, []string) (box.Child, error)) (spawnFunc, <-chan error) {
	done := make(chan error, 1)
	return func(argv []string, _ string) error {
		go func() {
			done <- runBoxCmd(context.Background(), argv[1:], p, boxDeps{client: c, start: start}, nil, io.Discard)
		}()
		return nil
	}, done
}

// waitDaemon is the daemon's end, which must come.
func waitDaemon(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(30 * time.Second):
		t.Fatal("the box's daemon did not finish")
		return nil
	}
}

// A process box is made by its daemon for the run's first session: named
// with an id, and with internet off it has no network, and no sidecar. The
// run ends with its connection, which does not end the box: the daemon
// finishes it once no session has been connected for the grace period, and
// says so.
func TestBoxServeProcess(t *testing.T) {
	home(t)
	dir := t.TempDir()
	b, err := projectBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	// The project is no repository, so it is rw here: a clone needs one, and
	// the clone is not what this test is about.
	hostCfg := filepath.Join(t.TempDir(), "box-host.json")
	if err := os.WriteFile(hostCfg, []byte(`{"units":{"workspace":{"lifetime":"process","files":{"project":"rw"}}},"process_grace":"200ms"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// The run and its daemon ignore the interrupt and terminate signals; the
	// test process gets its defaults back, for the tests after.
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
			c := &box.Client{Runner: d, StateDir: t.TempDir(), StateRoot: t.TempDir()}
			var mu sync.Mutex
			var started []string
			start := func(_ context.Context, argv []string) (box.Child, error) {
				mu.Lock()
				started = argv
				mu.Unlock()
				child := newFakeChild()
				if tc.exit != nil {
					return exitingChild{child, tc.exit}, nil
				}
				return child, nil
			}
			spawn, done := daemonSpawn(p, c, start)
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			saved := os.Stderr
			os.Stderr = w
			var out bytes.Buffer
			runErr := runBoxCmd(context.Background(), []string{"box", "serve", "--config", hostCfg, "--project", dir}, p, boxDeps{client: c, start: start, spawn: spawn}, strings.NewReader(first), &out)
			daemonErr := waitDaemon(t, done)
			os.Stderr = saved
			w.Close()
			logged, _ := io.ReadAll(r)
			// The run ends with its session; a failed executor is the daemon's
			// to log, since the run only pipes.
			if runErr != nil {
				t.Fatal(runErr)
			}
			if daemonErr != nil {
				t.Fatal(daemonErr)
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
			mu.Lock()
			got := started
			mu.Unlock()
			if !slices.Equal(got, want) {
				t.Errorf("started %q, want the process box's executor %q", got, want)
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
			if tc.exit != nil && !strings.Contains(string(logged), "exit status 1") {
				t.Errorf("logged %q, want the executor's failure", logged)
			}
		})
	}
}

// A reattach names the box by its name and token and reaches the same
// daemon, so the box is not made again. A wrong token is refused by the
// daemon. A finish with the token removes the box and answers its result;
// after that a reattach is told the box was finished.
func TestBoxServeReattach(t *testing.T) {
	home(t)
	dir := t.TempDir()
	// The project is no repository, so it is rw here, as in TestBoxServeProcess.
	hostCfg := filepath.Join(t.TempDir(), "box-host.json")
	if err := os.WriteFile(hostCfg, []byte(`{"units":{"workspace":{"lifetime":"process","files":{"project":"rw"}}},"process_grace":"1h"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { signal.Reset(os.Interrupt, syscall.SIGTERM) })
	p := program{name: "dax", version: "test"}
	d := &boxDocker{answers: map[string][]string{"ps": {"", "running\n"}, "container": {testImage + " " + testInstance + "\n"}}}
	c := &box.Client{Runner: d, StateDir: t.TempDir(), StateRoot: t.TempDir()}
	start := func(context.Context, []string) (box.Child, error) { return newFakeChild(), nil }
	spawn, done := daemonSpawn(p, c, start)
	serve := func(in string) (string, error) {
		var out bytes.Buffer
		err := runBoxCmd(context.Background(), []string{"box", "serve", "--config", hostCfg, "--project", dir}, p, boxDeps{client: c, start: start, spawn: spawn}, strings.NewReader(in), &out)
		return out.String(), err
	}

	// The first run makes the box and its daemon, and ends with its session.
	first := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{"experimental":{"` + executor.CapabilityKey + `":{"maxReadBytes":1024}}}}}` + "\n"
	if _, err := serve(first); err != nil {
		t.Fatal(err)
	}
	// The daemon's state directory is the box's name; its token is in it.
	dirs, err := os.ReadDir(c.StateRoot)
	if err != nil || len(dirs) != 1 {
		t.Fatalf("the state root holds %v (%v), want the one box's directory", dirs, err)
	}
	name := dirs[0].Name()
	tok, err := os.ReadFile(filepath.Join(c.StateRoot, name, "token"))
	if err != nil {
		t.Fatal(err)
	}
	attach := func(id, token string) string {
		return `{"jsonrpc":"2.0","id":` + id + `,"method":"initialize","params":{"capabilities":{"experimental":{"` + executor.CapabilityKey + `":{"maxReadBytes":1024,"attach":{"box":"` + name + `","token":"` + token + `"}}}}}}` + "\n"
	}

	if out, err := serve(attach("2", "nope")); err != nil || !strings.Contains(out, `"error"`) {
		t.Errorf("a wrong token: answer %q (%v), want the daemon's refusal", out, err)
	}
	if out, err := serve(attach("3", string(tok))); err != nil || !strings.Contains(out, `"result"`) {
		t.Errorf("a reattach with the token: answer %q (%v), want the box's answer", out, err)
	}
	finish := `{"jsonrpc":"2.0","id":4,"method":"dax/box.finish","params":{"box":"` + name + `","token":"` + string(tok) + `"}}` + "\n"
	if out, err := serve(finish); err != nil || !strings.Contains(out, `"removed":true`) {
		t.Errorf("finish: answer %q (%v), want the box removed", out, err)
	}
	if err := waitDaemon(t, done); err != nil {
		t.Fatalf("the daemon: %v", err)
	}

	var runs, removes int
	for _, c := range d.calls {
		if c[0] == "run" && slices.Contains(c, name) {
			runs++
		}
		if c[0] == "rm" && c[len(c)-1] == name {
			removes++
		}
	}
	if runs != 1 {
		t.Errorf("the box was made %d times, want once: the reattach reached the same daemon", runs)
	}
	if removes == 0 {
		t.Errorf("the box was not removed: %q", d.calls)
	}
	if raw, err := os.ReadFile(filepath.Join(c.StateRoot, name, "result.json")); err != nil || !strings.Contains(string(raw), `"removed":true`) {
		t.Errorf("the result is %q (%v), want the box removed", raw, err)
	}
	if out, err := serve(attach("5", string(tok))); err == nil || !strings.Contains(err.Error(), "was finished") {
		t.Errorf("a reattach after finish: answer %q (%v), want the box was finished", out, err)
	}
}

// A box serve that reattaches to a box with no daemon says so: a box that
// was never made is gone; a name that is no box's is refused, before any
// state is read.
func TestBoxServeReattachRefused(t *testing.T) {
	home(t)
	p := program{name: "dax", version: "test"}
	for _, tc := range []struct {
		name, box string
		want      string
	}{
		{name: "a box with no state is gone", box: "dax-app-12345678-1a2b3c4d", want: "is gone"},
		{name: "a name with a slash is refused", box: "dax-app/../x", want: "is not a box's name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &box.Client{Runner: &boxDocker{answers: map[string][]string{}}, StateRoot: t.TempDir()}
			first := `{"jsonrpc":"2.0","id":9,"method":"initialize","params":{"capabilities":{"experimental":{"` + executor.CapabilityKey + `":{"attach":{"box":"` + tc.box + `","token":"00"}}}}}}` + "\n"
			var out bytes.Buffer
			err := runBoxCmd(context.Background(), []string{"box", "serve"}, p, boxDeps{client: c}, strings.NewReader(first), &out)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(out.String(), tc.want) {
				t.Errorf("box serve = %v, answer %q; want the refusal with %q", err, out.String(), tc.want)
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

// dax box up makes a kept box whatever a workspace unit says but process: a
// unit that says nothing, and one that says kept, give the box the kept label.
func TestBoxUpMakesAKeptBox(t *testing.T) {
	home(t)
	dir := t.TempDir()
	t.Chdir(dir)
	for _, tc := range []struct {
		name string
		unit string // the workspace unit's JSON in the box host config
	}{
		{name: "a unit that says nothing", unit: `{}`},
		{name: "a unit that says kept", unit: `{"lifetime":"kept"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hostCfg := filepath.Join(t.TempDir(), "box-host.json")
			if err := os.WriteFile(hostCfg, []byte(`{"units":{"workspace":`+tc.unit+`}}`), 0o600); err != nil {
				t.Fatal(err)
			}
			d := &boxDocker{answers: map[string][]string{"ps": {"", "", "running\t\t\n"}, "container": {testImage + " " + testInstance + "\n"}}}
			c := &box.Client{Runner: d, StateDir: t.TempDir(), StateRoot: t.TempDir()}
			if err := runBoxCmd(context.Background(), []string{"box", "up", "--config", hostCfg}, program{name: "dax", version: "test"}, boxDeps{client: c}, nil, io.Discard); err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(d.calls, func(c []string) bool { return c[0] == "run" && slices.Contains(c, box.Label+"=1") })
			if i < 0 {
				t.Fatalf("up made no box: %q", d.calls)
			}
			if !containsRun(d.calls[i], []string{"--label", "dax.box.lifetime=" + box.LifetimeKept}) {
				t.Errorf("up made the box with %q, want the kept lifetime", d.calls[i])
			}
		})
	}
}

// dax box down with no live daemon removes the box as it always did: a
// process box whose state directory is missing, or whose token is there with
// no daemon listening on its socket, is removed by the box host itself.
func TestBoxDownWithNoDaemonRemoves(t *testing.T) {
	home(t)
	dir := t.TempDir()
	t.Chdir(dir)
	b, err := projectBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	name := b.Name + "-1a2b3c4d"
	p := program{name: "dax", version: "test"}
	for _, tc := range []struct {
		name  string
		token bool // the box's state directory holds a token and no socket
	}{
		{name: "no state directory"},
		{name: "a token and no daemon listening", token: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.token {
				if err := os.MkdirAll(filepath.Join(root, name), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, name, "token"), []byte("00"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			d := &boxDocker{answers: map[string][]string{"ps": {"", name + "\n", "running\n", ""}}}
			c := &box.Client{Runner: d, StateDir: t.TempDir(), StateRoot: root}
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
