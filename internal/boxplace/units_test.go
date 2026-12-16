package boxplace

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/container"
	"github.com/ChristopherDavenport/dax/internal/boxconfig"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"
	"github.com/ChristopherDavenport/workspace-mcp/unit"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const testImage = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// unitDocker is a container.EnvDocker with no docker, for a unit's start: it
// records each call with the environment it was given, and each container
// runs until it is removed.
type unitDocker struct {
	mu    sync.Mutex
	calls []dockerCall
	next  int
	boxes map[string]*unitBox
	// failCreate fails every create, and failList every ps, with this on
	// standard error; hangList holds every ps until its context ends.
	failCreate, failList string
	hangList             bool
	// listed is what every ps writes.
	listed string
	// onCreate, when set, runs as a create is asked for.
	onCreate func()
}

type dockerCall struct{ args, env []string }

type unitBox struct {
	name            string
	killed          chan struct{}
	once            sync.Once
	running, ran    bool
	startedAt       time.Time
	receivedSecrets []string
}

func (d *unitDocker) Run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	return d.RunEnv(ctx, nil, args, stdin, stdout, stderr)
}

func (d *unitDocker) recorded() []dockerCall {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.calls)
}

// count is the number of calls whose first word is word.
func (d *unitDocker) count(word string) int {
	n := 0
	for _, c := range d.recorded() {
		if c.args[0] == word {
			n++
		}
	}
	return n
}

func (d *unitDocker) left() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.boxes)
}

func (d *unitDocker) find(ref string) (string, *unitBox) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for id, b := range d.boxes {
		if id == ref || b.name == ref {
			return id, b
		}
	}
	return "", nil
}

func (d *unitDocker) RunEnv(ctx context.Context, env, args []string, _ io.Reader, stdout, stderr io.Writer) (int, error) {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	d.mu.Lock()
	d.calls = append(d.calls, dockerCall{slices.Clone(args), slices.Clone(env)})
	d.mu.Unlock()
	say := func(s string) (int, error) { io.WriteString(stdout, s+"\n"); return 0, nil }
	fail := func(s string) (int, error) { io.WriteString(stderr, s+"\n"); return 1, nil }
	switch args[0] {
	case "context":
		return say("unix:///var/run/docker.sock")
	case "version":
		return say("28.0.0")
	case "image":
		if slices.Contains(args, "{{.Id}}") {
			return say(testImage)
		}
		return say(`["PATH=/usr/local/bin:/usr/bin"]`)
	case "create":
		if d.onCreate != nil {
			d.onCreate()
		}
		if d.failCreate != "" {
			return fail(d.failCreate)
		}
		b := &unitBox{killed: make(chan struct{}), receivedSecrets: slices.Clone(env)}
		for i := 1; i < len(args)-1; i++ {
			if args[i] == "--name" {
				b.name = args[i+1]
			}
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		d.next++
		id := fmt.Sprintf("%064x", d.next)
		if d.boxes == nil {
			d.boxes = map[string]*unitBox{}
		}
		d.boxes[id] = b
		return say(id)
	case "cp":
		tw := tar.NewWriter(stdout)
		tw.WriteHeader(&tar.Header{Name: "serve", Typeflag: tar.TypeReg, Mode: 0o755})
		return 0, nil
	case "start":
		_, b := d.find(args[len(args)-1])
		if b == nil {
			return fail("no such container")
		}
		d.mu.Lock()
		b.running, b.ran, b.startedAt = true, true, time.Now().UTC()
		d.mu.Unlock()
		select {
		case <-b.killed:
		case <-ctx.Done():
			return -1, ctx.Err()
		}
		d.mu.Lock()
		b.running = false
		d.mu.Unlock()
		return 137, nil
	case "kill", "rm":
		id, b := d.find(args[len(args)-1])
		if b == nil {
			return fail("Error response from daemon: No such container: " + args[len(args)-1])
		}
		b.once.Do(func() { close(b.killed) })
		if args[0] == "rm" {
			d.mu.Lock()
			delete(d.boxes, id)
			d.mu.Unlock()
		}
		return 0, nil
	case "ps":
		if d.hangList {
			<-ctx.Done()
			return -1, ctx.Err()
		}
		if d.failList != "" {
			return fail(d.failList)
		}
		io.WriteString(stdout, d.listed)
		return 0, nil
	case "run":
		return say("sidecar")
	case "exec":
		return 0, nil
	case "inspect":
		if strings.Contains(strings.Join(args, " "), "IPAddress") {
			return say("10.9.0.2")
		}
		_, b := d.find(args[len(args)-1])
		if b == nil {
			return fail("Error response from daemon: No such container: " + args[len(args)-1])
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		started := "0001-01-01T00:00:00Z"
		if b.ran {
			started = b.startedAt.Format(time.RFC3339Nano)
		}
		state, _ := json.Marshal(map[string]any{"Running": b.running, "ExitCode": 0, "StartedAt": started})
		return say(string(state))
	case "network":
		if args[1] == "inspect" {
			if strings.Contains(strings.Join(args, " "), "enable_icc") {
				return say("false")
			}
			return say("isolated")
		}
		return 0, nil
	}
	return fail("unitDocker: unknown command " + strings.Join(args, " "))
}

// hasImages is a Runner that holds every image.
type hasImages struct{}

func (hasImages) Docker(context.Context, ...string) ([]byte, error) { return []byte(testImage), nil }

// unitOptions are a session's options over d, for a unit of the box host.
func unitOptions(t *testing.T, d container.Docker) Options {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	o := options(t)
	o.Dax, o.Docker, o.LockDir = self, d, t.TempDir()
	o.Images = &Images{Runner: hasImages{}}
	o.Environ = []string{"PATH=" + os.Getenv("PATH")}
	return o
}

// resolvedUnit is the MCP unit "gh" of a box host that gives it u.
func resolvedUnit(t *testing.T, u boxconfig.Unit) []boxconfig.Settings {
	t.Helper()
	if u.Image == "" {
		u.Image = "node:24"
	}
	if u.Command == nil {
		u.Command = []string{"serve"}
	}
	h := boxconfig.HostConfig{Units: map[string]boxconfig.Unit{"workspace": {}, "gh": u}, Profiles: map[string]boxconfig.Profile{"default": {Workspace: "workspace", MCP: []string{"gh"}}}}
	r, err := h.Resolve(boxconfig.Request{})
	if err != nil {
		t.Fatal(err)
	}
	return r.Units
}

func unitsOf(t *testing.T, o Options, u boxconfig.Unit) (*units, error) {
	t.Helper()
	got, err := newUnits(context.Background(), o, resolvedUnit(t, u), "golang:1.26", "dax", imagesOf(o, func(string) {}))
	if got != nil {
		t.Cleanup(func() { got.Close() })
	}
	return got, err
}

func TestMapUnit(t *testing.T) {
	base := func(edit func(*boxconfig.Settings)) boxconfig.Settings {
		s := boxconfig.Settings{Unit: "gh", Description: "the tracker", Command: []string{"serve", "--all"}, Runtime: "runsc", Memory: "512m", CPUs: 1.5, Pids: 64, Rules: boxconfig.Rules{Internet: boxconfig.InternetOff}}
		if edit != nil {
			edit(&s)
		}
		return s
	}
	want := func(edit func(*unit.Unit)) unit.Unit {
		u := unit.Unit{Name: "gh", Description: "the tracker", Image: testImage, Command: []string{"serve", "--all"}, Runtime: container.RuntimeRunsc, Limits: container.Limits{CPUs: 1.5, MemoryBytes: 512 << 20, PIDs: 64}}
		if edit != nil {
			edit(&u)
		}
		return u
	}
	runtime := func(name string, r container.Runtime, by string) (boxconfig.Settings, unit.Unit) {
		return base(func(s *boxconfig.Settings) { s.Runtime = name }), want(func(u *unit.Unit) { u.Runtime, u.RuntimeName = r, by })
	}
	type row struct {
		name string
		in   boxconfig.Settings
		want unit.Unit
		err  string
	}
	rows := []row{
		{name: "internet off is no network", in: base(nil), want: want(nil)},
		{name: "allow is its hosts", in: base(func(s *boxconfig.Settings) {
			s.Rules = boxconfig.Rules{Internet: boxconfig.InternetAllow, Allow: []string{"api.github.com", "*.example.com"}}
		}), want: want(func(u *unit.Unit) { u.Hosts = []string{"api.github.com", "*.example.com"} })},
		{name: "on is every host", in: base(func(s *boxconfig.Settings) { s.Rules.Internet = boxconfig.InternetOn }), want: want(func(u *unit.Unit) { u.Hosts = []string{"*"} })},
		{name: "an internet of no kind", in: base(func(s *boxconfig.Settings) { s.Rules.Internet = "some" }), err: `internet "some"`},
		{name: "a bad memory", in: base(func(s *boxconfig.Settings) { s.Memory = "lots" }), err: `memory "lots"`},
		{name: "a project mount", in: base(func(s *boxconfig.Settings) { s.Files = boxconfig.Files{Project: boxconfig.FilesRO} }), err: "mounts files (project ro)"},
		{name: "a state directory", in: base(func(s *boxconfig.Settings) { s.Files = boxconfig.Files{State: boxconfig.FilesRW} }), err: "mounts files (state rw)"},
	}
	for _, rt := range []struct {
		name string
		r    container.Runtime
		by   string
	}{
		{"kata", container.RuntimeKata, ""},
		{"runc", container.RuntimeRunc, ""},
		{"io.containerd.kata.v2", container.RuntimeKata, "io.containerd.kata.v2"},
		{"runsc-debug", container.RuntimeRunsc, "runsc-debug"},
		{"io.containerd.runc.v2", container.RuntimeRunc, "io.containerd.runc.v2"},
		// Of none of the three: nothing claims it is a sandbox.
		{"sysbox-runc", container.RuntimeRunc, "sysbox-runc"},
	} {
		in, w := runtime(rt.name, rt.r, rt.by)
		rows = append(rows, row{name: "runtime " + rt.name, in: in, want: w})
	}
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			got, err := mapUnit(tc.in, testImage, nil)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("mapUnit error = %v, want one naming %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("mapUnit =\n%+v\nwant\n%+v", got, tc.want)
			}
		})
	}
}

// What a place refuses of a unit is the session's error, and nothing is made.
func TestNewUnitsRefusals(t *testing.T) {
	for _, tc := range []struct {
		name string
		unit boxconfig.Unit
		err  string
	}{
		{name: "a secret and no network", unit: boxconfig.Unit{Secrets: map[string]string{"TOKEN": "env:T"}}, err: "a secret and no network"},
		{name: "a secret and every host", unit: boxconfig.Unit{Internet: boxconfig.InternetOn, Secrets: map[string]string{"TOKEN": "env:T"}}, err: `the host "*"`},
		{name: "a variable docker reads", unit: boxconfig.Unit{Allow: []string{"api.github.com"}, Secrets: map[string]string{"DOCKER_HOST": "env:T"}}, err: "DOCKER_HOST"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &unitDocker{}
			_, err := unitsOf(t, unitOptions(t, d), tc.unit)
			if err == nil || !strings.Contains(err.Error(), tc.err) || !strings.Contains(err.Error(), "gh") {
				t.Fatalf("newUnits = %v, want one naming %q and the unit", err, tc.err)
			}
			if n := d.count("create"); n != 0 {
				t.Errorf("%d containers made", n)
			}
		})
	}
}

// A unit's secrets are read when it is started and not before; their values are
// in the environment of the docker create that takes them and in no argument,
// and a command reads none of the model's key.
func TestAUnitsSecretsAreReadAtItsStart(t *testing.T) {
	ctx := context.Background()
	d := &unitDocker{}
	o := unitOptions(t, d)
	marker := filepath.Join(t.TempDir(), "ran")
	token := filepath.Join(t.TempDir(), "value")
	write := func(v string) {
		if err := os.WriteFile(token, []byte(v+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("first-value")
	o.Environ = append(o.Environ, "UNIT_TOKEN=env-value", "ANTHROPIC_API_KEY=the-models-key", "PLAIN=plain")
	o.PassEnv = []string{"UNIT_TOKEN", "ANTHROPIC_API_KEY"}
	o.Never = []string{"ANTHROPIC_API_KEY"}
	u, err := unitsOf(t, o, boxconfig.Unit{Allow: []string{"api.github.com"}, Secrets: map[string]string{
		"FROM_ENV":     "env:UNIT_TOKEN",
		"FROM_FILE":    "file:" + token,
		"FROM_COMMAND": `command:touch ` + marker + `; printf %s "key=${ANTHROPIC_API_KEY:-none},$PLAIN"`,
	}})
	if err != nil {
		t.Fatal(err)
	}
	list, err := u.Servers(ctx)
	if err != nil || len(list) != 1 || !list[0].Secrets {
		t.Fatalf("Servers = %+v, %v", list, err)
	}
	p, ok := u.Place("gh")
	if !ok || p.Secrets == nil || !slices.Equal(p.Secrets.Names, []string{"FROM_COMMAND", "FROM_ENV", "FROM_FILE"}) {
		t.Fatalf("Place = %+v, %v", p.Secrets, ok)
	}
	u.Digest()
	if _, err := os.Stat(marker); err == nil || d.count("create") != 0 {
		t.Fatal("a unit's secret was read, or a container made, before its start")
	}

	// start starts the unit and gives what its create was given.
	start := func() []string {
		t.Helper()
		n := d.count("create")
		proc, err := u.StartServer(ctx, "gh", io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { proc.Close() })
		var env []string
		for _, c := range d.recorded() {
			if c.args[0] == "create" {
				env = c.env
			} else if len(c.env) != 0 {
				t.Errorf("docker %s was given %d variables, only create takes a value", c.args[0], len(c.env))
			}
			for _, a := range c.args {
				for _, v := range []string{"env-value", "first-value", "second-value", "the-models-key", "key=none"} {
					if strings.Contains(a, v) {
						t.Errorf("docker %s has %q in an argument", c.args[0], v)
					}
				}
			}
		}
		if d.count("create") != n+1 {
			t.Fatalf("%d creates, want %d", d.count("create"), n+1)
		}
		slices.Sort(env)
		return env
	}
	want := []string{"FROM_COMMAND=key=none,plain", "FROM_ENV=env-value", "FROM_FILE=first-value"}
	if got := start(); !slices.Equal(got, want) {
		t.Errorf("create was given %q, want %q", got, want)
	}
	// The same values: the starter is kept (it asks docker's endpoint once).
	endpoints := d.count("context")
	start()
	if d.count("context") != endpoints {
		t.Error("a starter was made again for the same values")
	}
	// A value that changed is read at the next start.
	write("second-value")
	want[2] = "FROM_FILE=second-value"
	if got := start(); !slices.Equal(got, want) {
		t.Errorf("create was given %q, want %q", got, want)
	}

	if err := u.Close(); err != nil {
		t.Fatal(err)
	}
	if n := d.left(); n != 0 {
		t.Errorf("%d containers left after Close", n)
	}
	if _, err := u.StartServer(ctx, "gh", io.Discard); err == nil {
		t.Error("a unit started after Close")
	}
}

// A start that fails says the cause, and no secret's value.
func TestAUnitThatCannotStartSaysWhy(t *testing.T) {
	const value = "s3cr3t-value"
	for _, tc := range []struct {
		name string
		ref  string
		env  []string
		pass []string
		fail string // docker create's standard error
		want []string
		not  []string
	}{
		{name: "the model's key", ref: "env:ANTHROPIC_API_KEY", env: []string{"ANTHROPIC_API_KEY=" + value}, pass: []string{"ANTHROPIC_API_KEY"},
			want: []string{`unit "gh"`, "secret TOKEN", "ANTHROPIC_API_KEY holds the model's key"}},
		{name: "a credential executor.pass_env does not name", ref: "env:GH_TOKEN", env: []string{"GH_TOKEN=" + value},
			want: []string{"secret TOKEN: env:GH_TOKEN: not set"}},
		{name: "a command that reads the model's key", ref: `command:printf %s "$ANTHROPIC_API_KEY"`, env: []string{"ANTHROPIC_API_KEY=" + value}, pass: []string{"ANTHROPIC_API_KEY"},
			want: []string{"secret TOKEN: command:: the command gave nothing"}, not: []string{"printf"}},
		{name: "a command that fails", ref: "command:echo " + value + " >&2; exit 3",
			want: []string{"secret TOKEN: command:: the command failed (exit 3)"}},
		{name: "docker that says a value", ref: "command:echo " + value, fail: "bad value " + value + " for TOKEN",
			want: []string{"bad value [REDACTED TOKEN] for TOKEN"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &unitDocker{failCreate: tc.fail}
			o := unitOptions(t, d)
			o.Environ = append(o.Environ, tc.env...)
			o.PassEnv, o.Never = tc.pass, []string{"ANTHROPIC_API_KEY"}
			u, err := unitsOf(t, o, boxconfig.Unit{Allow: []string{"api.github.com"}, Secrets: map[string]string{"TOKEN": tc.ref}})
			if err != nil {
				t.Fatal(err)
			}
			_, err = u.StartServer(context.Background(), "gh", io.Discard)
			if err == nil {
				t.Fatal("the unit started")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q, want it to say %q", err, w)
				}
			}
			for _, n := range append(tc.not, value) {
				if strings.Contains(err.Error(), n) {
					t.Errorf("error %q holds %q", err, n)
				}
			}
			if tc.fail == "" && d.count("create") != 0 {
				t.Error("a container was made")
			}
			if _, err := u.StartServer(context.Background(), "other", io.Discard); !errors.Is(err, agentworkspace.ErrNoServer) {
				t.Errorf("a name the box has not: %v", err)
			}
		})
	}
}

// An earlier start's cause, never taken, is not there once another begins.
func TestAStartDropsTheCauseBeforeIt(t *testing.T) {
	d := &unitDocker{failCreate: "the first cause"}
	u, err := unitsOf(t, unitOptions(t, d), boxconfig.Unit{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := u.StartServer(ctx, "gh", io.Discard); err == nil {
		t.Fatal("the unit started")
	}
	var during error
	asked := false
	d.onCreate = func() { asked, during = true, u.failure("gh") }
	d.failCreate = "the second cause"
	if _, err := u.StartServer(ctx, "gh", io.Discard); err == nil {
		t.Fatal("the unit started")
	}
	if !asked || during != nil {
		t.Errorf("asked %v: the earlier cause %v while a start runs, want none", asked, during)
	}
	if got := u.failure("gh"); got == nil || !strings.Contains(got.Error(), "the second cause") {
		t.Errorf("failure = %v, want the second start's", got)
	}
}

// A command: line's PATH holds no entry a box may write a program under.
func TestCommandPath(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project, outside := filepath.Join(root, "project"), filepath.Join(root, "outside")
	for _, d := range []string{filepath.Join(project, "bin"), outside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := func(to, name string) string {
		t.Helper()
		if err := os.Symlink(to, name); err != nil {
			t.Fatal(err)
		}
		return name
	}
	into := link(filepath.Join(project, "bin"), filepath.Join(root, "into"))
	out := link(outside, filepath.Join(project, "out"))
	to := link(outside, filepath.Join(root, "to-outside"))
	dangling := link(filepath.Join(project, "later"), filepath.Join(root, "dangling"))
	alias := link(project, filepath.Join(root, "alias"))
	list := func(entries ...string) string { return strings.Join(entries, string(filepath.ListSeparator)) }
	const system = "/usr/bin:/bin"
	for _, tc := range []struct{ name, path, project, want string }{
		{name: "relative and empty entries", path: list("", ".", "bin", "../outside", outside), want: outside},
		{name: "the project and under it", path: list(project, filepath.Join(project, "bin"), outside), want: outside},
		{name: "a link into the project", path: list(into, outside), want: outside},
		{name: "a link in the project that leads out", path: list(out, outside), want: outside},
		{name: "a link outside is given followed", path: to, want: outside},
		{name: "a directory that is not there, or a link to one", path: list(dangling, filepath.Join(root, "gone"), outside), want: outside},
		{name: "the project by another name", path: list(filepath.Join(project, "bin"), filepath.Join(alias, "bin"), outside), project: alias, want: outside},
		{name: "a sibling whose name begins as the project's", path: outside, project: filepath.Join(root, "out"), want: outside},
		{name: "none left", path: list(".", project), want: system},
		{name: "no PATH", want: system},
	} {
		t.Run(tc.name, func(t *testing.T) {
			at := tc.project
			if at == "" {
				at = project
			}
			if got := commandPath(tc.path, at); got != tc.want {
				t.Errorf("commandPath(%q) = %q, want %q", tc.path, got, tc.want)
			}
		})
	}
}

// A command: line's environment has nothing that leads into the project.
func TestCommandEnviron(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project, alias := filepath.Join(root, "project"), filepath.Join(root, "alias")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(project, alias); err != nil {
		t.Fatal(err)
	}
	// Each with whether it is kept, over the project by its own name and by
	// the link to it.
	kept := map[string]bool{
		"LD_PRELOAD=/usr/lib/x.so":                false,
		"LD_LIBRARY_PATH=/usr/lib":                false,
		"DYLD_INSERT_LIBRARIES=/usr/lib/x.dylib":  false,
		"ROOT=" + project:                         false,
		"GIT_DIR=" + project + "/.git":            false,
		"PYTHONPATH=/usr/lib:" + project + "/lib": false,
		"FLAGS=-I" + project + "/include -O2":     false,
		"URL=file://" + project:                   false,
		"BY_A_LINK=" + alias + "/lib":             false,
		"LIST=/usr:" + alias:                      false,
		"SIBLING=" + project + "-2/lib":           true,
		"ABOVE=" + root:                           true,
		"LDFLAGS=-L/usr/lib":                      true,
		"EMPTY=":                                  true,
		"WORD=project":                            true,
	}
	var env []string
	for kv := range kept {
		env = append(env, kv)
	}
	for _, at := range []string{project, alias} {
		got := commandEnviron(env, at)
		for kv, want := range kept {
			if slices.Contains(got, kv) != want {
				t.Errorf("over %s: %s kept %v, want %v", at, kv, !want, want)
			}
		}
		if !slices.Contains(got, "PATH=/usr/bin:/bin") {
			t.Errorf("over %s: no PATH in %q", at, got)
		}
	}
}

// A command: line finds no program of the project's, and runs in the home
// directory, or in / when that is unknown: never in this process's directory.
func TestACommandRunsAwayFromTheProject(t *testing.T) {
	ctx := context.Background()
	o := unitOptions(t, &unitDocker{})
	tools, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mint := func(dir, says string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "mint"), []byte("#!/bin/sh\necho "+says+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	mint(filepath.Join(o.Location, "bin"), "of-the-project")
	mint(tools, "outside")
	o.Environ = []string{"PATH=" + strings.Join([]string{filepath.Join(o.Location, "bin"), ".", tools}, string(filepath.ListSeparator)),
		"LD_LIBRARY_PATH=/opt/lib", "GIT_DIR=" + o.Location + "/.git", "KEPT=kept"}
	for _, tc := range []struct{ name, home, ref, want string }{
		{name: "a program", home: home, ref: "command:mint", want: "outside"},
		{name: "the loader's variables and the project's", home: home, ref: `command:printf %s "${LD_LIBRARY_PATH:-none},${GIT_DIR:-none},$KEPT"`, want: "none,none,kept"},
		{name: "the home directory", home: home, ref: "command:pwd -P", want: home},
		{name: "no home directory", ref: "command:pwd -P", want: "/"},
		{name: "a relative home directory", home: ".", ref: "command:pwd -P", want: "/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", tc.home)
			got, err := resolver(o)(ctx, tc.ref)
			if err != nil || got != tc.want {
				t.Errorf("%s = %q, %v, want %q", tc.ref, got, err, tc.want)
			}
		})
	}
}

// The sweep says what failed, and is cut short without a word.
func TestSweep(t *testing.T) {
	for _, tc := range []struct {
		name string
		d    *unitDocker
		cut  bool
		want string
	}{
		{name: "nothing left", d: &unitDocker{}},
		{name: "docker fails", d: &unitDocker{failList: "cannot connect\nto docker"}, want: "box: sweep: the units: "},
		{name: "cut short", d: &unitDocker{hangList: true}, cut: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := unitOptions(t, tc.d)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cut {
				time.AfterFunc(50*time.Millisecond, cancel)
			}
			var said []string
			sweep(ctx, o, "dax", func(line string) { said = append(said, line) })
			got := strings.Join(said, "|")
			if tc.want == "" && got != "" || !strings.Contains(got, tc.want) || strings.ContainsRune(got, '\n') {
				t.Errorf("said %q, want %q", got, tc.want)
			}
		})
	}
}

// The box server offers the units before a place is made: each listed with its
// statement, read without a start. A start that fails reaches the client as a
// refusal with no cause, which the server's StartFailure has, with no value.
func TestTheServerOffersTheUnitsBesideThePlace(t *testing.T) {
	ctx := context.Background()
	d := &unitDocker{failCreate: "no such runtime for s3cr3t-value"}
	o := unitOptions(t, d)
	o.Environ = append(o.Environ, "UNIT_TOKEN=s3cr3t-value")
	o.PassEnv = []string{"UNIT_TOKEN"}
	o.Host = boxconfig.HostConfig{
		Units: map[string]boxconfig.Unit{"workspace": {}, "gh": {Image: "node:24", Command: []string{"serve"}, Description: "the tracker",
			Allow: []string{"api.github.com"}, Secrets: map[string]string{"TOKEN": "env:UNIT_TOKEN"}}},
		Profiles: map[string]boxconfig.Profile{"default": {Workspace: "workspace", MCP: []string{"gh"}}},
	}
	srv, err := NewServer(ctx, o, ServerSettings{Name: "dax", Version: "test", Sets: []toolset.Builder{toolset.Standard()}})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ct, st := sdk.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, st); err != nil {
		t.Fatal(err)
	}
	r, err := connect.Dial(ctx, func(context.Context) (sdk.Transport, error) { return ct, nil }, connect.ConnectOptions{Name: "dax", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	list, err := r.Servers(ctx)
	if err != nil || len(list) != 1 || list[0].Name != "gh" || list[0].Description != "the tracker" || !list[0].Secrets {
		t.Fatalf("Servers = %+v, %v", list, err)
	}
	p, err := r.ServerPlace(ctx, "gh")
	if err != nil || p == nil || p.Isolation == nil || p.Isolation.Runtime != agentworkspace.RuntimeRunsc {
		t.Fatalf("ServerPlace = %+v, %v", p, err)
	}
	if d.count("create") != 0 {
		t.Fatal("reading the statement started the unit")
	}
	proc, err := r.StartServer(ctx, "gh", io.Discard)
	if err == nil {
		proc.Close()
		t.Fatal("the unit started")
	}
	if strings.Contains(err.Error(), "s3cr3t-value") {
		t.Errorf("the client was told %q", err)
	}
	cause := srv.StartFailure("gh")
	if cause == nil || !strings.Contains(cause.Error(), "no such runtime for [REDACTED TOKEN]") || strings.Contains(cause.Error(), "s3cr3t-value") {
		t.Errorf("StartFailure = %v, want the cause and no value", cause)
	}
	if again := srv.StartFailure("gh"); again != nil {
		t.Errorf("a cause taken is still there: %v", again)
	}
	if err := srv.CloseUnits(); err != nil {
		t.Errorf("CloseUnits: %v", err)
	}
	if _, err := r.StartServer(ctx, "gh", io.Discard); err == nil {
		t.Error("a unit started after CloseUnits")
	}
}
