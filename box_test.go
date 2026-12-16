package dax

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/internal/box"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/handshake"
)

// boxDocker answers docker by its first argument, each answer once and
// the last for ever, and records the calls. A network has a subnet
// unless the test says otherwise.
type boxDocker struct {
	answers map[string][]string
	calls   [][]string
}

func (d *boxDocker) Docker(_ context.Context, args ...string) ([]byte, error) {
	d.calls = append(d.calls, args)
	if args[0] == "ps" && slices.Contains(args, "label=dax.box.of") {
		// A unit's container: none until the box host made one, then
		// running with the label it was made with.
		for _, c := range slices.Backward(d.calls) {
			if c[0] != "run" || !slices.ContainsFunc(c, func(a string) bool { return strings.HasPrefix(a, "dax.box.of=") }) {
				continue
			}
			for _, a := range c {
				if label, ok := strings.CutPrefix(a, "dax.box.spec="); ok {
					return []byte("running\t" + label + "\n"), nil
				}
			}
		}
		return nil, nil
	}
	if len(args) > 1 && args[0] == "network" && args[1] == "inspect" && slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "gateway_mode_ipv4") }) {
		// The gateway check of a network: isolated, as a docker of 28 or
		// newer makes it.
		return []byte("isolated\n"), nil
	}
	if args[0] == "version" {
		// The Docker Engine's version: 28 or newer, as a box needs.
		return []byte("29.9.2\n"), nil
	}
	q, ok := d.answers[args[0]]
	if !ok && args[0] == "network" {
		q = []string{"172.30.0.0/16 \n"}
	}
	if !ok && args[0] == "container" {
		// docker container inspect of a running box: its image's digest
		// and its ID.
		q = []string{testImage + " " + testInstance + "\n"}
	}
	if len(q) == 0 {
		return nil, nil
	}
	out := q[0]
	if len(q) > 1 {
		d.answers[args[0]] = q[1:]
	}
	return []byte(out), nil
}

// runBoxProxy is `dax box proxy args...`; what it prints goes to stdout.
func runBoxProxy(ctx context.Context, args []string, p program, stdout io.Writer) error {
	return runBoxCmd(ctx, append([]string{"box", "proxy"}, args...), p, boxDeps{}, nil, stdout)
}

// runBoxServe is `dax box serve args...`, the box host, over in and
// out, making boxes through c and starting their executors with start.
func runBoxServe(ctx context.Context, args []string, p program, in io.Reader, out io.Writer, c *box.Client, start func(context.Context, []string) (box.Child, error)) error {
	return runBoxCmd(ctx, append([]string{"box", "serve"}, args...), p, boxDeps{client: c, start: start}, in, out)
}

// runBoxCmd runs args in dax's command tree with dax box acting through
// d, its input in (nil: standard input) and its output out.
func runBoxCmd(ctx context.Context, args []string, p program, d boxDeps, in io.Reader, out io.Writer) error {
	root := newRootCmd(p)
	if old, _, err := root.Find([]string{"box"}); err == nil && old != root {
		root.RemoveCommand(old)
	}
	root.AddCommand(newBoxCmd(p, d))
	if in != nil {
		root.SetIn(in)
	}
	root.SetOut(out)
	return execute(ctx, root, args)
}

// The sidecar's dax runs `dax box proxy`; its --check is what the box's
// check runs against it.
func TestBoxProxyCheck(t *testing.T) {
	rules := filepath.Join(t.TempDir(), box.RulesFile)
	srv := httptest.NewServer(box.NewProxy(rules, t.Logf))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	if err := runBoxProxy(context.Background(), []string{"--check", addr}, program{name: "dax"}, &bytes.Buffer{}); err != nil {
		t.Errorf("box proxy --check %s: %v", addr, err)
	}
}

func TestBoxRefusalsOnTheCommandLine(t *testing.T) {
	h := home(t)
	t.Chdir(t.TempDir())
	cfg := filepath.Join(h, "executor.json")
	if err := os.WriteFile(cfg, []byte(`{"executor":{"command":"ssh host dax execute"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	p := program{name: "dax", version: "test"}
	for _, tc := range []struct {
		args  []string
		wants string
	}{
		{[]string{"--box", "--executor", "ssh host dax execute"}, "give --box=false to use this executor"},
		{[]string{"--box", "--config", cfg}, `give --executor "" to run them in a box`},
		{[]string{"--box-host", "ssh://build"}, "--box-host goes with --box"},
		{[]string{"--box-profile", "go"}, "--box-profile goes with --box"},
		{[]string{"--box", "--box-host", "build"}, "box.host"},
		{[]string{"--box", "--box-profile", "--privileged"}, "--box-profile"},
		{[]string{"--box-internet", "on"}, "--box-internet goes with --box"},
		{[]string{"--box", "--box-internet", "sideways"}, "want off, on or allow"},
		{[]string{"sessions", "list", "--box", "--executor", "ssh host dax execute"}, "give --box=false"},
	} {
		err := run(context.Background(), sessionArgs(tc.args), p)
		if err == nil || !strings.Contains(err.Error(), tc.wants) {
			t.Errorf("%v: err = %v, want %q", tc.args, err, tc.wants)
		}
	}
}

// containsRun reports whether call is a docker run with the words of
// want next to each other in it.
func containsRun(call, want []string) bool {
	if len(call) == 0 || call[0] != "run" {
		return false
	}
	for i := 0; i+len(want) <= len(call); i++ {
		if slices.Equal(call[i:i+len(want)], want) {
			return true
		}
	}
	return false
}

type fakeChild struct {
	inW  *io.PipeWriter
	out  *io.PipeReader
	done chan struct{}
	got  *lockedBuffer
}

func newFakeChild() *fakeChild {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := &fakeChild{inW: inW, out: outR, done: make(chan struct{}), got: &lockedBuffer{}}
	go func() {
		defer close(c.done)
		io.Copy(c.got, inR)
		outW.Write([]byte("{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}\n"))
		outW.Close()
	}()
	return c
}

func (c *fakeChild) Stdin() io.WriteCloser { return c.inW }
func (c *fakeChild) Stdout() io.Reader     { return c.out }
func (c *fakeChild) Wait() error           { <-c.done; return nil }

func TestBoxServe(t *testing.T) {
	home(t)
	dir := t.TempDir()
	b, err := projectBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	hostCfg := filepath.Join(t.TempDir(), "box-host.json")
	if err := os.WriteFile(hostCfg, []byte(`{"default_profile":"go","units":{"go":{"image":"golang:1.26-bookworm","allow":["proxy.golang.org"],"exfiltration":"accepted"},"vm":{"runtime":"io.containerd.kata.v2"}},"profiles":{"go":{"workspace":"go"},"vm":{"workspace":"vm"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	init := func(box string) string {
		return `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{"experimental":{"` + handshake.Key + `":{"maxReadBytes":1024` + box + `}}}}}` + "\n"
	}
	p := program{name: "dax", version: "test"}
	for _, tc := range []struct {
		name     string
		args     []string
		first    string
		err      string
		rules    string   // the box's internet after it
		runWith  []string // words next to each other in the box's docker run
		noDigest bool     // docker reports no image digest
		// The place statement execute is given: its isolation and memory.
		isolation workspace.Runtime
		memory    int64
	}{
		{name: "the default profile", args: []string{"--config", hostCfg, "--project", dir}, first: init(""), rules: "allow proxy.golang.org", runWith: []string{"--runtime", "runsc"}, isolation: workspace.RuntimeRunsc, memory: 4 << 30},
		{name: "a profile by name", args: []string{"--config", hostCfg, "--project", dir}, first: init(`,"box":{"profile":"vm"}`), rules: "off", runWith: []string{"--runtime", "io.containerd.kata.v2"}, isolation: workspace.RuntimeKata, memory: 4 << 30},
		{name: "a tightening", args: []string{"--config", hostCfg, "--project", dir}, first: init(`,"box":{"tighten":{"internet":"off","memory":"1g"}}`), rules: "off", runWith: []string{"--memory", "1g"}, isolation: workspace.RuntimeRunsc, memory: 1 << 30},
		{name: "a widening", args: []string{"--config", hostCfg, "--project", dir}, first: init(`,"box":{"tighten":{"internet":"on"}}`), err: "more than profile go's allow"},
		{name: "an MCP server", args: []string{"--config", hostCfg, "--project", dir}, first: init(`,"box":{"mcp":["github"]}`), err: "not one of profile go's MCP units (none)"},
		{name: "no box host config: the built-in", args: []string{"--project", dir}, first: init(""), rules: "off", runWith: []string{"golang:1.26-bookworm", "sleep", "infinity"}, isolation: workspace.RuntimeRunsc, memory: 4 << 30},
		{name: "a box host config that is not there", args: []string{"--config", "/nonexistent.json", "--project", dir}, first: init(""), err: "box host config"},
		{name: "a project that is not there", args: []string{"--project", "/nonexistent/project"}, first: init(""), err: "nonexistent"},
		{name: "an argument", args: []string{"x"}, err: "unexpected argument"},
		// A container's executor names its image's digest, so a box
		// docker reports none of is refused at start, saying so, rather
		// than handed to a dax execute that refuses it (#203's review).
		{name: "no image digest", args: []string{"--project", dir}, first: init(""), err: "did not report box", noDigest: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &boxDocker{answers: map[string][]string{"ps": {"", "", "running\t\t\n"}, "container": {testImage + " " + testInstance + "\n"}}}
			if tc.noDigest {
				d.answers["container"] = []string{""}
			}
			state := t.TempDir()
			var started []string
			child := newFakeChild()
			start := func(_ context.Context, argv []string) (box.Child, error) {
				started = argv
				return child, nil
			}
			var out bytes.Buffer
			err := runBoxServe(context.Background(), tc.args, p, strings.NewReader(tc.first), &out, &box.Client{Runner: d, StateDir: state}, start)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want %q", err, tc.err)
				}
				if tc.first != "" && !strings.Contains(out.String(), tc.err) && !strings.Contains(err.Error(), "box host config") {
					t.Errorf("the session was told %q, want the reason %q", out.String(), tc.err)
				}
				if started != nil {
					t.Errorf("an executor was started after a refusal: %q", started)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			hb := b
			hb.Image, hb.ID = testImage, testInstance
			host, _ := os.Hostname()
			// The place the box host gave execute is the case's unit.
			place := placeArg(t, started)
			if place.Isolation == nil || place.Isolation.Runtime != tc.isolation || place.Limits == nil || place.Limits.MemoryBytes != tc.memory {
				t.Errorf("the executor's place = %+v, want runtime %s and %d bytes of memory", place, tc.isolation, tc.memory)
			}
			want, err := hb.HostedCommand(host, place)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(started, want) {
				t.Errorf("started %q, want the box's executor %q", started, want)
			}
			if child.got.String() != tc.first {
				t.Errorf("the executor was sent %q, want the session's initialize as it came", child.got.String())
			}
			if !strings.Contains(out.String(), `"result"`) {
				t.Errorf("the session was sent %q, want the executor's answer", out.String())
			}
			if !slices.ContainsFunc(d.calls, func(c []string) bool {
				return c[0] == "run" && slices.Contains(c, box.Label+"=1") && containsRun(c, tc.runWith)
			}) {
				t.Errorf("no box run with %q in %q", tc.runWith, d.calls)
			}
			r, err := box.ReadRules(filepath.Join(state, b.Name, box.RulesFile))
			if err != nil || r.String() != tc.rules {
				t.Errorf("the box's internet = %v (%v), want %s", r, err, tc.rules)
			}
		})
	}
}

// placeArg is the place statement an argv's --place-json carries,
// decoded; the test fails when the argv has none.
func placeArg(t *testing.T, argv []string) workspace.Place {
	t.Helper()
	i := slices.Index(argv, "--place-json")
	if i < 0 || i+1 >= len(argv) {
		t.Fatalf("the executor's command %q has no --place-json", argv)
	}
	var p workspace.Place
	if err := json.Unmarshal([]byte(argv[i+1]), &p); err != nil {
		t.Fatalf("--place-json: %v", err)
	}
	return p
}

// A real session's handshake goes through the box host: the executor
// client dials runBoxServe over pipes, the box host makes the box
// (a fake docker) and starts the test binary as the dax execute in it,
// and the client gets that executor's workspace and tools, whichever
// handshake (server/discover or initialize) its SDK opens with.
func TestBoxServeRelaysARealSession(t *testing.T) {
	home(t)
	dir := t.TempDir()
	root := t.TempDir()
	var started []string
	start := func(ctx context.Context, argv []string) (box.Child, error) {
		started = argv
		cmd := exec.CommandContext(ctx, os.Args[0])
		cmd.Env = append(os.Environ(), executeRoot+"="+root)
		cmd.Stderr = os.Stderr
		stdin, err := cmd.StdinPipe()
		if err != nil {
			return nil, err
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return nil, err
		}
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return cmdChild{cmd: cmd, stdin: stdin, stdout: stdout}, nil
	}
	for _, tc := range []struct {
		name string
		box  json.RawMessage
		err  string
	}{
		{name: "the default profile", box: json.RawMessage(`{}`)},
		{name: "a refused profile", box: json.RawMessage(`{"profile":"big"}`), err: `profile \"big\"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			img, id := "sha256:"+strings.Repeat("ab", 32), strings.Repeat("c0", 32)
			d := &boxDocker{answers: map[string][]string{"ps": {"", "", "running\t\t\n"}, "container": {img + " " + id + "\n"}}}
			toHost, fromSession := io.Pipe()
			toSession, fromHost := io.Pipe()
			served := make(chan error, 1)
			go func() {
				err := runBoxServe(ctx, []string{"--project", dir}, program{name: "dax", version: "test"}, toHost, fromHost, &box.Client{Runner: d, StateDir: t.TempDir()}, start)
				fromHost.Close()
				served <- err
			}()
			dial := func(context.Context) (sdk.Transport, error) {
				return &sdk.IOTransport{Reader: toSession, Writer: fromSession}, nil
			}
			r, err := connect.Dial(ctx, dial, connect.ConnectOptions{Name: "dax", Version: "test", Box: tc.box})
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), strings.ReplaceAll(tc.err, `\"`, `"`)) {
					t.Fatalf("Dial error = %v, want the box host's reason %q", err, tc.err)
				}
				fromSession.Close()
				<-served
				return
			}
			if err != nil {
				fromSession.Close()
				t.Fatalf("Dial: %v (the box host: %v)", err, <-served)
			}
			if desc := r.Descriptor(); desc.Kind != "container" || desc.Ref != testImage || desc.Root != root {
				t.Errorf("descriptor = %+v, want the in-box executor's", desc)
			}
			// What the box host resolved reaches the session, in the
			// handshake's answer: the built-in profile, its workspace unit.
			var info box.BoxInfo
			if err := json.Unmarshal(r.Box(), &info); err != nil || info.Profile != box.DefaultProfile || len(info.Units) != 1 || info.Units[0].Name != box.DefaultUnit || info.Units[0].Files != "project rw" || info.Units[0].Internet != box.InternetOff {
				t.Errorf("the session was told the box %s (%v)", r.Box(), err)
			}
			tools, err := r.Tools(ctx)
			if err != nil || len(tools) == 0 {
				t.Errorf("tools = %v, %v", tools, err)
			}
			// The executor in the box is told the image the box runs, its
			// container and this machine, the box's name its project (#155).
			name := box.NameFor(dir)
			// Its place statement (--place-json) sits between the project
			// and the host, and --observe after it.
			want := []string{"--ref", img, "--instance", id, "--project", name, "--place-json"}
			if a := strings.Join(started, " "); !strings.Contains(a, strings.Join(want, " ")) || !strings.Contains(a, " --observe --host ") {
				t.Errorf("the box host started %q, want %q in it, then --observe and --host", a, want)
			}
			r.Close()
			fromSession.Close()
			select {
			case <-served:
			case <-ctx.Done():
				t.Fatal("the box host did not end with the session")
			}
		})
	}
}

// A unit's server, through the box host: the box host offers the
// session's units as the workspace's servers, and an
// agentworkspace/servers.start of one's name makes the unit's container
// (a fake docker) and runs the server in it (a stand-in docker that
// runs it here), answered by the box host, the executor never asked.
func TestBoxServeUnit(t *testing.T) {
	home(t)
	dir := t.TempDir()
	hostCfg := filepath.Join(t.TempDir(), "box-host.json")
	if err := os.WriteFile(hostCfg, []byte(`{"units":{"workspace":{},"echo":{"image":"node:24","command":["cat"],"files":{"project":"ro"},"description":"echoes what it is sent"}},"profiles":{"default":{"workspace":"workspace","mcp":["echo"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	stand := filepath.Join(t.TempDir(), "docker")
	if err := os.WriteFile(stand, []byte("#!/bin/sh\n[ \"$1\" = exec ] || exit 2\nshift\n[ \"$1\" = -i ] && shift\nshift\nexec \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := projectBox(dir)
	if err != nil {
		t.Fatal(err)
	}
	d := &boxDocker{answers: map[string][]string{"ps": {"", "", "running\t\t\n"}}}
	c := &box.Client{Runner: d, StateDir: t.TempDir(), DataDir: t.TempDir(), DockerPath: stand}
	child := newFakeChild()
	start := func(context.Context, []string) (box.Child, error) { return child, nil }
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	served := make(chan error, 1)
	go func() {
		err := runBoxServe(context.Background(), []string{"--config", hostCfg, "--project", dir}, program{name: "dax", version: "test"}, inR, outW, c, start)
		// Nothing reads the session's side once the box host has ended:
		// a write to it fails rather than blocking the test until the
		// package's timeout.
		inR.CloseWithError(fmt.Errorf("the box host ended: %v", err))
		outW.Close()
		served <- err
	}()
	lines := make(chan string, 16)
	go func() {
		br := bufio.NewReader(outR)
		for {
			line, err := br.ReadString('\n')
			if line != "" {
				lines <- line
			}
			if err != nil {
				close(lines)
				return
			}
		}
	}()
	next := func() string {
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatalf("the box host ended: %v", <-served)
			}
			return l
		case <-time.After(10 * time.Second):
			t.Fatal("no answer from the box host")
		}
		return ""
	}
	// The unit's container is made on its first start (boxDocker answers
	// its ps from the run the box host gave).
	io.WriteString(inW, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{"experimental":{"`+handshake.Key+`":{"box":{}}}}}}`+"\n")
	// The fake executor answers the initialize when its input ends; the
	// box host's own answers come first.
	io.WriteString(inW, `{"jsonrpc":"2.0","id":5,"method":"agentworkspace/servers.list","params":{}}`+"\n")
	if got := next(); !strings.Contains(got, `"servers":[{"name":"echo","description":"echoes what it is sent"}]`) {
		t.Fatalf("servers.list answered %s", got)
	}
	io.WriteString(inW, `{"jsonrpc":"2.0","id":2,"method":"agentworkspace/servers.start","params":{"name":"echo"}}`+"\n")
	got := next()
	if !strings.Contains(got, `"id":"unit-1"`) {
		t.Fatalf("start answered %s", got)
	}
	io.WriteString(inW, `{"jsonrpc":"2.0","id":3,"method":"agentworkspace/process.write","params":{"id":"unit-1","data":"aGkK"}}`+"\n")
	io.WriteString(inW, `{"jsonrpc":"2.0","id":4,"method":"agentworkspace/process.read","params":{"id":"unit-1","fd":1}}`+"\n")
	for range 2 {
		if l := next(); strings.Contains(l, `"id":4`) && !strings.Contains(l, `"data":"aGkK"`) {
			t.Fatalf("read answered %s", l)
		}
	}
	inW.Close()
	init := next()
	if !strings.Contains(init, `"result"`) {
		t.Fatalf("the executor's answer: %s", init)
	}
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	if strings.Contains(child.got.String(), "servers.") {
		t.Errorf("the executor was sent the box host's servers methods: %s", child.got.String())
	}
	if !slices.ContainsFunc(d.calls, func(c []string) bool {
		return c[0] == "run" && slices.Contains(c, "dax.box.of="+b.Name) && containsRun(c, []string{"-v", dir + ":" + dir + ":ro"})
	}) {
		t.Errorf("no unit run with the project read-only in %q", d.calls)
	}
}

// The box host's checkouts are withdrawn: its --checkout and --ref are
// refused by the command before anything runs, and the box host and the
// client's pull are refused too, before any git runs in a directory a box
// writes.
func TestBoxCheckoutWithdrawn(t *testing.T) {
	ctx := context.Background()
	p := program{name: "dax", version: "test"}
	c := &box.Client{Runner: &boxDocker{}, StateDir: t.TempDir()}
	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{}}}` + "\n"
	for _, tc := range []struct {
		args []string
		flag string
	}{
		{[]string{"--checkout", "https://github.com/me/app"}, "--checkout"},
		{[]string{"--checkout", "https://github.com/me/app", "--project", "/p"}, "--checkout"},
		{[]string{"--ref", "main"}, "--ref"},
	} {
		err := runBoxServe(ctx, tc.args, p, strings.NewReader(init), io.Discard, c, nil)
		want := tc.flag + " is withdrawn: the box host ran git in a directory the box writes"
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "give --project, a clone you keep yourself") {
			t.Errorf("dax box serve %q: err = %v, want a refusal naming %q", tc.args, err, want)
		}
	}
	if _, err := boxAdmin(ctx, c, boxProject{dir: t.TempDir()}, box.MethodPull, nil); err == nil || !strings.Contains(err.Error(), "pull is withdrawn") {
		t.Errorf("the box host's pull: err = %v, want the withdrawal", err)
	}
	dir := t.TempDir()
	t.Chdir(dir)
	var out bytes.Buffer
	if err := runBoxCmd(ctx, []string{"box", "pull", "--config", filepath.Join(dir, "config.json")}, p, boxDeps{client: c}, nil, &out); err == nil || !strings.Contains(err.Error(), "pull is withdrawn: it ran git on the box host") {
		t.Errorf("dax box pull: err = %v, want the withdrawal", err)
	}
}

// internal/box spells the older key itself, since it does not import
// handshake; the two must stay the same, or an older client is served the
// default box rather than refused.
func TestTheBoxHostsOldKeyIsTheHandshakesOldKey(t *testing.T) {
	if box.OldKey != handshake.OldKey {
		t.Errorf("box.OldKey = %q, handshake.OldKey = %q", box.OldKey, handshake.OldKey)
	}
}

// A box host config a box could rewrite, or that another could, refuses the
// session that asks for a box, and not a request that looks at one or ends it.
func TestABoxHostConfigRefusesABoxAndNotALook(t *testing.T) {
	home(t)
	dir := t.TempDir()
	inProject := filepath.Join(dir, "box-host.json")
	write(t, inProject, `{}`)
	writable := filepath.Join(t.TempDir(), "box-host.json")
	write(t, writable, `{"units":{"workspace":{},"s":{"image":"node:24","command":["x"],"allow":["a.test"],"secrets":{"T":"env:T"}}},"profiles":{"default":{"workspace":"workspace","mcp":["s"]}}}`)
	// Past the umask.
	if err := os.Chmod(writable, 0o666); err != nil {
		t.Fatal(err)
	}
	p := program{name: "dax", version: "test"}
	for _, cfg := range []struct{ name, path, refused string }{
		{"a config in the project", inProject, "lies in the project"},
		{"a config others can write", writable, "writable by group or others"},
	} {
		for _, method := range []string{box.MethodStatus, box.MethodDown, "initialize"} {
			t.Run(cfg.name+", "+method, func(t *testing.T) {
				d := &boxDocker{answers: map[string][]string{}}
				start := func(context.Context, []string) (box.Child, error) {
					return nil, errors.New("an executor was started")
				}
				var out bytes.Buffer
				err := runBoxServe(context.Background(), []string{"--config", cfg.path, "--project", dir}, p,
					strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"`+method+`"}`+"\n"), &out,
					&box.Client{Runner: d, StateDir: t.TempDir()}, start)
				if method == "initialize" {
					if err == nil || !strings.Contains(err.Error(), cfg.refused) || !strings.Contains(out.String(), cfg.refused) {
						t.Errorf("a session: %v, told %q, want %q", err, out.String(), cfg.refused)
					}
					if slices.ContainsFunc(d.calls, func(c []string) bool { return c[0] == "run" }) {
						t.Errorf("a box was made: %q", d.calls)
					}
					return
				}
				if err != nil || !strings.Contains(out.String(), `"result"`) || strings.Contains(out.String(), cfg.refused) {
					t.Errorf("%s: %v, answered %q", method, err, out.String())
				}
			})
		}
	}
}
