package box

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fake answers docker by what each call is (verb), in order for
// repeats, and records every call.
type fake struct {
	// mu guards every field: a box daemon's calls come from its goroutines.
	mu      sync.Mutex
	answers map[string][]answer
	calls   [][]string
	// envs and stdins are each DockerCall's environment and input, by
	// its verb.
	envs   map[string][]string
	stdins map[string][]byte
}

type answer struct {
	out string
	err error
}

// verb names a docker call for the fake: its first argument, told
// apart where a box makes several kinds of one (a network's
// subcommand, the sidecar's run, start, rm and ps, the proxy check).
func verb(args []string) string {
	has := func(s string) bool { return slices.Contains(args, s) }
	sidecar := slices.ContainsFunc(args, func(a string) bool {
		return strings.HasSuffix(a, "-proxy") || strings.HasPrefix(a, labelProxy+"=") || strings.HasPrefix(a, "label="+labelProxy+"=")
	})
	unit := slices.ContainsFunc(args, func(a string) bool {
		return strings.HasPrefix(a, labelOf+"=") || a == "label="+labelOf
	})
	// A fetch's listings are told apart, so a box's own answers are not used up.
	fetch := slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "label="+labelFetch+"=") })
	// A fetch's container is labelled as a run's argument, not a listing's filter.
	fetchRun := slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, labelFetch+"=") })
	switch {
	case args[0] == "ps" && fetch:
		return "ps fetch"
	case args[0] == "network" && args[1] == "ls" && fetch:
		return "network ls fetch"
	case args[0] == "ps" && unit:
		return "ps unit"
	case args[0] == "run" && unit:
		return "run unit"
	case args[0] == "image":
		return "image " + args[1]
	case args[0] == "volume":
		return "volume " + args[1]
	case args[0] == "run" && fetchRun && !sidecar:
		// A fetch's download or ingest container; its sidecar is a "run proxy".
		return "run fetch"
	case args[0] == "run" && has("--rm"):
		// An overlay directory's wipe, the only run that removes itself.
		return "run wipe"
	case args[0] == "network" && has(EgressNetwork):
		return "network " + args[1] + " egress"
	case args[0] == "network" && args[1] == "inspect" && slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "gateway_mode_ipv4") }):
		// A network's gateway option, told apart from its subnet.
		return "network inspect gateway"
	case args[0] == "network":
		return "network " + args[1]
	case args[0] == "exec" && has("--check"):
		return "exec check"
	case sidecar && args[0] != "logs":
		return args[0] + " proxy"
	}
	return args[0]
}

func (f *fake) Docker(_ context.Context, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, args)
	v := verb(args)
	q := f.answers[v]
	if len(q) == 0 {
		return f.defaultAnswer(v), nil
	}
	a := q[0]
	if len(q) > 1 {
		f.answers[v] = q[1:]
	}
	return []byte(a.out), a.err
}

// Unless a test answers them, a network's gateway option is isolated, as a
// docker 28 reports it for a network the box made, and the docker server is
// 29, which honours the option.
func (f *fake) defaultAnswer(v string) []byte {
	switch v {
	case "network inspect gateway":
		return []byte("isolated\n")
	case "version":
		return []byte("29.0.0\n")
	}
	return nil
}

// DockerCall is Docker, with the call's environment and input kept.
func (f *fake) DockerCall(ctx context.Context, c Call) ([]byte, error) {
	v := verb(c.Args)
	f.mu.Lock()
	if f.envs == nil {
		f.envs, f.stdins = map[string][]string{}, map[string][]byte{}
	}
	f.envs[v], f.stdins[v] = c.Env, c.Stdin
	f.mu.Unlock()
	return f.Docker(ctx, c.Args...)
}

// verbs is each call's verb, except the gateway check of a network and the
// docker server's version, which the tests that need them look for in calls:
// the gateway check follows every network the box reuses or makes, and the
// version check comes before every one a Client makes, so the lists of the
// other paths leave them out.
func (f *fake) verbs() []string {
	var v []string
	for _, c := range f.calls {
		if verb(c) == "network inspect gateway" || verb(c) == "version" {
			continue
		}
		v = append(v, verb(c))
	}
	return v
}

// call is the first call whose verb is v.
func (f *fake) call(v string) []string {
	for _, c := range f.calls {
		if verb(c) == v {
			return c
		}
	}
	return nil
}

func testSpec(t *testing.T) Spec {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "dax")
	if err := os.WriteFile(bin, []byte("dax"), 0o755); err != nil {
		t.Fatal(err)
	}
	return Spec{Name: "dax-app-12345678", Dir: "/home/me/src/app", Image: "golang:1.26-bookworm", Runtime: "runsc", Memory: "4g", CPUs: 2, Pids: 512, Binary: bin, UID: 1000, GID: 1000, Rules: Rules{Internet: InternetOff}}
}

// --pids-limit is a cgroup on this machine, which a sandbox's processes
// are not counted in (gVisor's and Kata's both started 1000 processes
// under --pids-limit 100 here); their own kernel enforces a process
// limit for the box's user. Under runc that limit would count the
// user's every process on this machine, so it is left out there.
func TestRunArgsProcessLimit(t *testing.T) {
	for _, tc := range []struct {
		runtime string
		ulimit  bool
	}{
		{"runsc", true}, {"kata", true}, {"io.containerd.kata.v2", true},
		{"runc", false}, {"io.containerd.runc.v2", false},
	} {
		spec := testSpec(t)
		spec.Runtime = tc.runtime
		args := RunArgs(spec, "bin-label", "172.30.0.2", "/state/dax-app")
		joined := strings.Join(args, " ")
		if !strings.Contains(joined, "--pids-limit 512") {
			t.Errorf("%s: no --pids-limit: %s", tc.runtime, joined)
		}
		if got := strings.Contains(joined, "--ulimit nproc=512:512"); got != tc.ulimit {
			t.Errorf("%s: --ulimit nproc present = %v, want %v", tc.runtime, got, tc.ulimit)
		}
		if i := slices.Index(args, spec.Image); i < 0 || args[i+1] != "sleep" || slices.Index(args, "--ulimit") > i {
			t.Errorf("%s: an option after the image: %q", tc.runtime, args)
		}
	}
}

func TestRunArgs(t *testing.T) {
	spec := testSpec(t)
	args := RunArgs(spec, "bin-label", "172.30.0.2", "/state/dax-app")
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"run -d --init",
		"--name dax-app-12345678",
		"--label dax.box=1",
		"--label dax.box.dir=/home/me/src/app",
		"--label dax.box.runtime=runsc",
		"--label dax.box.bin=bin-label",
		"--runtime runsc",
		"--user 1000:1000",
		"--cap-drop ALL",
		"--security-opt no-new-privileges",
		"--read-only",
		"--tmpfs /tmp:exec",
		"--tmpfs /home/dax:exec,mode=1777",
		"-e HOME=/home/dax",
		"-e GOPATH=/home/dax/go",
		"-e HTTP_PROXY=http://172.30.0.2:3128 -e HTTPS_PROXY=http://172.30.0.2:3128",
		"-e http_proxy=http://172.30.0.2:3128 -e https_proxy=http://172.30.0.2:3128",
		"-e NO_PROXY=localhost,127.0.0.1 -e no_proxy=localhost,127.0.0.1",
		"--memory 4g --memory-swap 4g",
		"--cpus 2",
		"--pids-limit 512",
		"--ulimit nproc=512:512",
		"--network dax-app-12345678-net",
		"-v /home/me/src/app:/home/me/src/app",
		"-w /home/me/src/app",
		"-v " + spec.Binary + ":/usr/local/bin/dax:ro",
		"golang:1.26-bookworm sleep infinity",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("run args lack %q:\n%s", want, joined)
		}
	}
	if n := strings.Count(joined, "--network"); n != 1 {
		t.Errorf("the box is on %d networks, want its own alone:\n%s", n, joined)
	}
	if args[len(args)-3] != spec.Image {
		t.Errorf("image is not before the command: %q", args)
	}
	spec.CPUs = 1.5
	if j := strings.Join(RunArgs(spec, "b", "172.30.0.2", "/state/dax-app"), " "); !strings.Contains(j, "--cpus 1.5") {
		t.Errorf("fractional cpus: %s", j)
	}
}

func TestIsKata(t *testing.T) {
	for _, tc := range []struct {
		runtime string
		want    bool
	}{
		{"kata", true}, {"io.containerd.kata.v2", true},
		{"runsc", false}, {"runc", false}, {"io.containerd.runc.v2", false}, {"", false},
	} {
		if got := isKata(tc.runtime); got != tc.want {
			t.Errorf("isKata(%q) = %v, want %v", tc.runtime, got, tc.want)
		}
	}
}

// TestCPUArgs: a runtime that is not Kata keeps --cpus; Kata gives the VM's
// vCPU count by annotation, rounded up, and never --cpus.
func TestCPUArgs(t *testing.T) {
	const vcpus = "io.katacontainers.config.hypervisor.default_vcpus="
	host := strconv.Itoa(runtime.NumCPU())
	for _, tc := range []struct {
		name    string
		runtime string
		cpus    float64
		want    []string
	}{
		{"runsc keeps --cpus", "runsc", 2, []string{"--cpus", "2"}},
		{"kata with none gives every CPU", "kata", 0, []string{"--annotation", vcpus + host}},
		{"kata rounds 1.5 up", "kata", 1.5, []string{"--annotation", vcpus + "2"}},
		{"kata with 1", "kata", 1, []string{"--annotation", vcpus + "1"}},
		{"containerd's kata name with 4", "io.containerd.kata.v2", 4, []string{"--annotation", vcpus + "4"}},
	} {
		if got := cpuArgs(tc.runtime, tc.cpus); !slices.Equal(got, tc.want) {
			t.Errorf("%s: cpuArgs(%q, %g) = %q, want %q", tc.name, tc.runtime, tc.cpus, got, tc.want)
		}
	}
}

func TestMemArgs(t *testing.T) {
	const mem = "io.katacontainers.config.hypervisor.default_memory="
	for _, tc := range []struct {
		name, runtime, memory string
		want                  []string
	}{
		{"runsc keeps --memory", "runsc", "4g", []string{"--memory", "4g", "--memory-swap", "4g"}},
		{"kata in MiB", "kata", "4g", []string{"--annotation", mem + "4096"}},
		{"kata from megabytes", "io.containerd.kata.v2", "512m", []string{"--annotation", mem + "512"}},
		{"kata under a MiB is one", "kata", "1000k", []string{"--annotation", mem + "1"}},
		{"kata keeps a size that does not parse", "kata", "lots", []string{"--memory", "lots", "--memory-swap", "lots"}},
	} {
		if got := memArgs(tc.runtime, tc.memory); !slices.Equal(got, tc.want) {
			t.Errorf("%s: memArgs(%q, %q) = %q, want %q", tc.name, tc.runtime, tc.memory, got, tc.want)
		}
	}
}

// TestRunArgsKataHasNoMemoryFlag: a Kata box and its units are sized by
// annotation alone, since --memory makes Kata hotplug and lose the vCPUs.
func TestRunArgsKataHasNoMemoryFlag(t *testing.T) {
	spec := testSpec(t)
	spec.Runtime, spec.Memory = "kata", "4g"
	for kind, args := range map[string][]string{
		"box":  RunArgs(spec, "bin-label", "172.30.0.2", "/state/dax-app"),
		"unit": UnitRunArgs(spec, "172.30.0.2", "/state/dax-app"),
	} {
		joined := strings.Join(args, " ")
		if slices.Contains(args, "--memory") || slices.Contains(args, "--memory-swap") {
			t.Errorf("%s: a Kata container passes --memory:\n%s", kind, joined)
		}
		if !strings.Contains(joined, "--annotation io.katacontainers.config.hypervisor.default_memory=4096") {
			t.Errorf("%s: no default_memory annotation:\n%s", kind, joined)
		}
	}
}

// TestRunArgsCPUs: a Kata box and its MCP units get their CPUs as the VM's
// vCPUs by annotation, with no --cpus; under gVisor they keep --cpus.
func TestRunArgsCPUs(t *testing.T) {
	const vcpus = "io.katacontainers.config.hypervisor.default_vcpus="
	for _, tc := range []struct {
		name, runtime string
		cpus          float64
		want          []string
	}{
		{"runsc", "runsc", 2, []string{"--cpus", "2"}},
		{"kata", "kata", 2, []string{"--annotation", vcpus + "2"}},
		{"containerd's kata rounds 1.5 up", "io.containerd.kata.v2", 1.5, []string{"--annotation", vcpus + "2"}},
	} {
		spec := testSpec(t)
		spec.Runtime, spec.CPUs = tc.runtime, tc.cpus
		for kind, args := range map[string][]string{
			"box":  RunArgs(spec, "bin-label", "172.30.0.2", "/state/dax-app"),
			"unit": UnitRunArgs(spec, "172.30.0.2", "/state/dax-app"),
		} {
			joined := " " + strings.Join(args, " ") + " "
			if want := " " + strings.Join(tc.want, " ") + " "; !strings.Contains(joined, want) {
				t.Errorf("%s %s: args lack %q:\n%s", tc.name, kind, strings.TrimSpace(want), joined)
			}
			for _, flag := range []string{"--cpus", "--annotation"} {
				if slices.Contains(args, flag) && !slices.Contains(tc.want, flag) {
					t.Errorf("%s %s: unexpected %s in %s", tc.name, kind, flag, joined)
				}
			}
		}
	}
}

func TestSidecarArgs(t *testing.T) {
	spec := testSpec(t)
	args := SidecarArgs(spec, "bin-label", "172.30.0.2", "/state/dax-app-12345678")
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"run -d --init",
		"--name dax-app-12345678-proxy",
		"--label dax.box.proxy=dax-app-12345678",
		"--label dax.box.bin=bin-label",
		"--runtime runc",
		"--user 1000:1000",
		"--cap-drop ALL",
		"--security-opt no-new-privileges",
		"--read-only",
		"--memory 128m --memory-swap 128m",
		"--pids-limit 64",
		"--network name=dax-box-egress",
		"--network name=dax-app-12345678-net,ip=172.30.0.2",
		"-v " + spec.Binary + ":/usr/local/bin/dax:ro",
		"-v /state/dax-app-12345678:/etc/dax-box:ro",
		"golang:1.26-bookworm /usr/local/bin/dax box proxy --listen 172.30.0.2:3128 --rules /etc/dax-box/egress.json",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("sidecar args lack %q:\n%s", want, joined)
		}
	}
	if slices.Contains(args, Label+"=1") {
		t.Errorf("the sidecar is labelled a box, so List would show it: %s", joined)
	}
	if strings.Contains(joined, spec.Dir) {
		t.Errorf("the sidecar mounts the project: %s", joined)
	}
}

func TestNameFor(t *testing.T) {
	for _, tc := range []struct{ dir, prefix string }{
		{"/home/me/src/app", "dax-app-"},
		{"/home/me/src/My App!", "dax-my-app-"},
		{"/home/me/src/.hidden", "dax-hidden-"},
		{"/", "dax-root-"},
		{"/x/" + strings.Repeat("a", 40), "dax-" + strings.Repeat("a", 32) + "-"},
	} {
		got := NameFor(tc.dir)
		if !strings.HasPrefix(got, tc.prefix) || len(got) != len(tc.prefix)+8 {
			t.Errorf("NameFor(%q) = %q, want %q and eight hex digits", tc.dir, got, tc.prefix)
		}
		if NameFor(tc.dir) != got {
			t.Errorf("NameFor(%q) is not stable", tc.dir)
		}
	}
	if NameFor("/a/app") == NameFor("/b/app") {
		t.Error("two projects with one base share a name")
	}
}

func TestEnsure(t *testing.T) {
	spec := testSpec(t)
	bin, err := binaryLabel(spec.Binary)
	if err != nil {
		t.Fatal(err)
	}
	row := func(state, spec, bin string) answer { return answer{out: state + "\t" + spec + "\t" + bin + "\n"} }
	side := func(state, bin string) answer { return answer{out: state + "\t" + bin + "\n"} }
	same := specLabel(spec)
	subnet := answer{out: "172.30.0.0/16 \n"}
	gone := answer{err: errors.New("docker network: network dax-app-12345678-net not found")}
	// What making a box on its network, with its sidecar, then checking
	// it, takes.
	made := []string{"ps proxy", "network inspect egress", "run proxy", "run", "ps", "exec", "exec check"}
	for _, tc := range []struct {
		name    string
		answers map[string][]answer
		verbs   []string
		err     string
		warned  bool
		ip      string // the sidecar's address the box was made with
	}{
		{
			name:    "absent, no network: network made with a subnet, sidecar, box, checked",
			answers: map[string][]answer{"ps": {{}, row("running", same, bin)}, "network inspect": {gone, subnet}},
			verbs:   append([]string{"ps", "network inspect", "network create", "network inspect", "network rm", "network create"}, made...),
			ip:      "172.30.0.2",
		},
		{
			name:    "absent, network left behind: network kept",
			answers: map[string][]answer{"ps": {{}, row("running", same, bin)}, "network inspect": {{out: "10.9.8.0/24 fd00::/64 \n"}}},
			verbs:   append([]string{"ps", "network inspect"}, made...),
			ip:      "10.9.8.2",
		},
		{
			name: "absent, no egress network: made",
			answers: map[string][]answer{"ps": {{}, row("running", same, bin)}, "network inspect": {subnet},
				"network inspect egress": {{err: errors.New("not found")}}},
			verbs: []string{"ps", "network inspect", "ps proxy", "network inspect egress", "network create egress", "run proxy", "run", "ps", "exec", "exec check"},
			ip:    "172.30.0.2",
		},
		{
			name:    "absent, a sidecar of another dax left behind: made again",
			answers: map[string][]answer{"ps": {{}, row("running", same, bin)}, "network inspect": {subnet}, "ps proxy": {side("exited", "old")}},
			verbs:   []string{"ps", "network inspect", "ps proxy", "rm proxy", "network inspect egress", "run proxy", "run", "ps", "exec", "exec check"},
			ip:      "172.30.0.2",
		},
		{
			name:    "running, sidecar running: used as they are",
			answers: map[string][]answer{"ps": {row("running", same, bin)}, "ps proxy": {side("running", bin)}},
			verbs:   []string{"ps", "ps proxy"},
		},
		{
			name:    "running, sidecar stopped: sidecar started and checked",
			answers: map[string][]answer{"ps": {row("running", same, bin)}, "ps proxy": {side("exited", bin)}, "network inspect": {subnet}},
			verbs:   []string{"ps", "ps proxy", "network inspect", "ps proxy", "start proxy", "exec check"},
		},
		{
			name:    "running, sidecar gone: sidecar made and checked",
			answers: map[string][]answer{"ps": {row("running", same, bin)}, "network inspect": {subnet}},
			verbs:   []string{"ps", "ps proxy", "network inspect", "ps proxy", "network inspect egress", "run proxy", "exec check"},
		},
		{
			name:    "stopped: sidecar started first, then the box, checked",
			answers: map[string][]answer{"ps": {row("exited", same, bin), row("running", same, bin)}, "ps proxy": {side("exited", bin)}, "network inspect": {subnet}},
			verbs:   []string{"ps", "network inspect", "ps proxy", "start proxy", "start", "ps", "exec", "exec check"},
		},
		{
			name:    "stopped, its network gone: refused",
			answers: map[string][]answer{"ps": {row("exited", same, bin)}, "network inspect": {gone}},
			verbs:   []string{"ps", "network inspect"},
			err:     "network is gone",
		},
		{
			name:    "other settings: refused",
			answers: map[string][]answer{"ps": {row("running", "other", bin)}},
			verbs:   []string{"ps"},
			err:     "other settings (image, runtime, limits or user) than these; remove it with `dax box down dax-app-12345678`",
		},
		{
			name:    "dax changed: box and sidecar made again with a warning",
			answers: map[string][]answer{"ps": {row("running", same, "old"), row("running", same, bin)}, "network inspect": {subnet}},
			verbs:   append([]string{"ps", "rm", "rm proxy", "network rm", "network inspect"}, made...),
			warned:  true,
			ip:      "172.30.0.2",
		},
		{
			name:    "unknown runtime: refused, never another",
			answers: map[string][]answer{"ps": {{}}, "network inspect": {subnet}, "run": {{err: errors.New("docker run: docker: Error response from daemon: unknown or invalid runtime name: runsc")}}},
			verbs:   []string{"ps", "network inspect", "ps proxy", "network inspect egress", "run proxy", "run"},
			err:     "runtime not registered",
		},
		{
			name:    "dax does not run in the image",
			answers: map[string][]answer{"ps": {{}, row("running", same, bin)}, "network inspect": {subnet}, "exec": {{err: errors.New("docker exec: exec format error")}}},
			verbs:   []string{"ps", "network inspect", "ps proxy", "network inspect egress", "run proxy", "run", "ps", "exec"},
			err:     "glibc",
		},
		{
			name:    "sidecar does not answer",
			answers: map[string][]answer{"ps": {{}, row("running", same, bin)}, "network inspect": {subnet}, "exec check": {{err: errors.New("docker exec: connection refused")}}, "logs": {{out: "listen: address in use"}}},
			verbs:   append(append([]string{"ps", "network inspect"}, made...), "logs"),
			err:     "does not answer",
		},
		{
			name:    "made by another session meanwhile: that box used",
			answers: map[string][]answer{"ps": {{}, row("running", same, bin)}, "network inspect": {subnet}, "ps proxy": {{}, side("running", bin)}, "run": {{err: errors.New(`docker run: docker: Error response from daemon: Conflict. The container name "/dax-app-12345678" is already in use`)}}},
			verbs:   []string{"ps", "network inspect", "ps proxy", "network inspect egress", "run proxy", "run", "ps", "ps proxy"},
		},
		{
			name:    "sidecar made by another session meanwhile: taken",
			answers: map[string][]answer{"ps": {{}, row("running", same, bin)}, "network inspect": {subnet}, "run proxy": {{err: errors.New("docker run: Conflict. The container name is already in use")}}},
			verbs:   append([]string{"ps", "network inspect"}, made...),
			ip:      "172.30.0.2",
		},
		{
			name:    "taken twice: refused",
			answers: map[string][]answer{"ps": {{}, {}}, "network inspect": {subnet, subnet}, "run": {{err: errors.New("docker run: is already in use")}, {err: errors.New("docker run: is already in use")}}},
			verbs:   []string{"ps", "network inspect", "ps proxy", "network inspect egress", "run proxy", "run", "ps", "network inspect", "ps proxy", "network inspect egress", "run proxy", "run"},
			err:     "already in use",
		},
		{
			name:    "did not stay up",
			answers: map[string][]answer{"ps": {{}, row("exited", same, bin)}, "network inspect": {subnet}, "logs": {{out: "sleep: not found"}}},
			verbs:   []string{"ps", "network inspect", "ps proxy", "network inspect egress", "run proxy", "run", "ps", "logs"},
			err:     "sleep: not found",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{answers: tc.answers}
			warned := false
			c := &Client{Runner: f, Warn: func(string) { warned = true }, StateDir: t.TempDir()}
			b, err := c.Ensure(context.Background(), spec)
			if tc.err == "" && err != nil {
				t.Fatalf("Ensure: %v", err)
			}
			if tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
				t.Fatalf("Ensure error = %v, want one naming %q", err, tc.err)
			}
			// A box made or found ends with what it runs read (#155).
			want := tc.verbs
			if tc.err == "" {
				want = append(slices.Clone(want), "container")
			}
			if !slices.Equal(f.verbs(), want) {
				t.Errorf("docker calls = %q,\n                 want %q", f.verbs(), want)
			}
			if warned != tc.warned {
				t.Errorf("warned = %v, want %v", warned, tc.warned)
			}
			if b.Name != spec.Name || b.Dir != spec.Dir {
				t.Errorf("box = %+v", b)
			}
			for _, call := range f.calls {
				if verb(call) == "run" && !slices.Contains(call, "runsc") {
					t.Errorf("run without the spec's runtime: %q", call)
				}
				if verb(call) == "network create" && !slices.Contains(call, "--internal") {
					t.Errorf("the box's network is not internal: %q", call)
				}
				if verb(call) == "network create" && !slices.Contains(call, isolatedGateway) {
					t.Errorf("the box's network has a gateway on this machine: %q", call)
				}
			}
			if tc.ip != "" {
				if run := strings.Join(f.call("run"), " "); !strings.Contains(run, "HTTPS_PROXY=http://"+tc.ip+":3128") {
					t.Errorf("box not told its sidecar at %s: %s", tc.ip, run)
				}
				if run := strings.Join(f.call("run proxy"), " "); !strings.Contains(run, ",ip="+tc.ip) {
					t.Errorf("sidecar not at %s: %s", tc.ip, run)
				}
			}
			if creates := filterVerb(f.calls, "network create"); len(creates) == 2 && !slices.Contains(creates[1], "--subnet") {
				t.Errorf("the network is not made again with its subnet: %q", creates[1])
			}
			_, statErr := os.Stat(filepath.Join(c.StateDir, spec.Name, RulesFile))
			// A box refused for its settings keeps its rules; any other
			// run writes them first.
			if wrote := statErr == nil; wrote == strings.Contains(tc.err, "other settings") {
				t.Errorf("rules written = %v for %q", wrote, tc.name)
			}
		})
	}
}

func filterVerb(calls [][]string, v string) [][]string {
	var out [][]string
	for _, c := range calls {
		if verb(c) == v {
			out = append(out, c)
		}
	}
	return out
}

func TestEnsureRules(t *testing.T) {
	spec := testSpec(t)
	bin, err := binaryLabel(spec.Binary)
	if err != nil {
		t.Fatal(err)
	}
	running := func() *fake {
		return &fake{answers: map[string][]answer{
			"ps":       {{out: "running\t" + specLabel(spec) + "\t" + bin + "\n"}},
			"ps proxy": {{out: "running\t" + bin + "\n"}},
		}}
	}
	dir := t.TempDir()
	var warns, notices []string
	c := &Client{StateDir: dir, Warn: func(m string) { warns = append(warns, m) }, Notice: func(m string) { notices = append(notices, m) }}
	path := filepath.Join(dir, spec.Name, RulesFile)
	for _, step := range []struct {
		rules  Rules
		warn   string // what a warning names, "" for none
		notice bool
	}{
		{Rules{Internet: InternetOff}, "", true},
		{Rules{Internet: InternetOff}, "", true},
		{Rules{Internet: InternetAllow, Allow: []string{"proxy.golang.org"}}, "off -> allow proxy.golang.org", false},
		{Rules{Internet: InternetAllow, Allow: []string{"proxy.golang.org"}}, "", false},
		{Rules{Internet: InternetOn}, "allow proxy.golang.org -> on", false},
	} {
		warns, notices = nil, nil
		c.Runner = running()
		spec.Rules = step.rules
		if _, err := c.Ensure(context.Background(), spec); err != nil {
			t.Fatal(err)
		}
		got, err := ReadRules(path)
		if err != nil || !got.Same(step.rules) {
			t.Errorf("rules file = %+v (%v), want %+v", got, err, step.rules)
		}
		if step.warn == "" && len(warns) > 0 || step.warn != "" && (len(warns) != 1 || !strings.Contains(warns[0], step.warn) || !strings.Contains(warns[0], "every session")) {
			t.Errorf("rules %v: warnings %q, want one naming %q", step.rules, warns, step.warn)
		}
		if (len(notices) == 1) != step.notice {
			t.Errorf("rules %v: notices %q", step.rules, notices)
		}
	}
	if fi, err := os.Stat(filepath.Dir(path)); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("state directory mode: %v %v", fi.Mode(), err)
	}
}

func TestCheckMounts(t *testing.T) {
	const home = "/home/me"
	for _, tc := range []struct {
		dir, bin string
		err      string
	}{
		{dir: "/home/me/src/app", bin: "/home/me/go/bin/dax"},
		{dir: "/srv/app", bin: "/usr/local/bin/dax"},
		{dir: "/home/meow", bin: "/usr/bin/dax"},
		{dir: "/", bin: "/usr/bin/dax", err: "home directory"},
		{dir: "/home", bin: "/usr/bin/dax", err: "home directory"},
		{dir: "/home/me", bin: "/usr/bin/dax", err: "home directory"},
		{dir: "/home/me/", bin: "/usr/bin/dax", err: "home directory"},
		{dir: "/home/me/a:b", bin: "/usr/bin/dax", err: "colon"},
		{dir: "/home/me/src/app", bin: "/opt/x:y/dax", err: "colon"},
	} {
		err := CheckMounts(Spec{Dir: tc.dir, Binary: tc.bin}, home)
		if tc.err == "" && err != nil {
			t.Errorf("CheckMounts(%q, %q) = %v", tc.dir, tc.bin, err)
		}
		if tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("CheckMounts(%q, %q) = %v, want one naming %q", tc.dir, tc.bin, err, tc.err)
		}
	}
}

func TestEnsureRefusesHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	if h, err := filepath.EvalSymlinks(home); err == nil {
		home = h
	}
	spec := testSpec(t)
	spec.Dir = home
	f := &fake{}
	if _, err := (&Client{Runner: f, StateDir: t.TempDir()}).Ensure(context.Background(), spec); err == nil {
		t.Fatal("Ensure made a box over the home directory")
	}
	if len(f.calls) != 0 {
		t.Errorf("docker was run: %q", f.calls)
	}
}

func TestEnsureMissingBinary(t *testing.T) {
	spec := testSpec(t)
	spec.Binary = filepath.Join(t.TempDir(), "gone")
	f := &fake{}
	if _, err := (&Client{Runner: f, StateDir: t.TempDir()}).Ensure(context.Background(), spec); err == nil {
		t.Fatal("Ensure made a box without a dax to mount")
	}
	if len(f.calls) != 0 {
		t.Errorf("docker was run: %q", f.calls)
	}
}

func TestSpecLabelCoversTheSettings(t *testing.T) {
	base := testSpec(t)
	for name, change := range map[string]func(*Spec){
		"image":   func(s *Spec) { s.Image = "debian" },
		"runtime": func(s *Spec) { s.Runtime = "runc" },
		"memory":  func(s *Spec) { s.Memory = "8g" },
		"cpus":    func(s *Spec) { s.CPUs = 4 },
		"pids":    func(s *Spec) { s.Pids = 64 },
		"uid":     func(s *Spec) { s.UID = 0 },
		"dir":     func(s *Spec) { s.Dir = "/elsewhere" },
	} {
		s := base
		change(&s)
		if specLabel(s) == specLabel(base) {
			t.Errorf("a change of %s keeps the label", name)
		}
	}
	for name, change := range map[string]func(*Spec){
		"binary": func(s *Spec) { s.Binary = "/other/dax" },
		"rules":  func(s *Spec) { s.Rules = Rules{Internet: InternetOn} },
	} {
		s := base
		change(&s)
		if specLabel(s) != specLabel(base) {
			t.Errorf("the %s is in the spec label; a change of it makes no other box", name)
		}
	}
}

// A clone box mounts its mounts in order where the project's own mount
// was, not the project, and starts in its workdir.
func TestRunArgsClone(t *testing.T) {
	spec := testSpec(t)
	spec.Files = Files{Project: FilesClone}
	spec.Workdir = "/home/me/src/app/sub"
	spec.Mounts = []Mount{
		{Source: "/state/box/clones/0", Target: "/home/me/src/app"},
		{Source: "/home/me/src/app/.git/objects", Target: ObjectsMount + "/0", ReadOnly: true},
		{Volume: true, Source: "dax-app-12345678-ov-0", Target: "/home/me/src/app/node_modules"},
		{Volume: true, Source: "dax-app-12345678-ov-1", Target: "/home/me/src/app/cache", ReadOnly: true},
	}
	joined := strings.Join(RunArgs(spec, "bin-label", "172.30.0.2", "/state/dax-app"), " ")
	for _, want := range []string{
		"--label dax.box.files=project clone",
		"-v /state/box/clones/0:/home/me/src/app" +
			" -v /home/me/src/app/.git/objects:/dax/objects/0:ro" +
			" --mount type=volume,src=dax-app-12345678-ov-0,dst=/home/me/src/app/node_modules" +
			" --mount type=volume,src=dax-app-12345678-ov-1,dst=/home/me/src/app/cache,readonly" +
			" -w /home/me/src/app/sub -v " + spec.Binary + ":/usr/local/bin/dax:ro",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("run args lack %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "-v /home/me/src/app:/home/me/src/app") {
		t.Errorf("a clone box mounts the project itself:\n%s", joined)
	}
}

// A clone box makes its tmpfs directories and sets its variables after its
// mounts and the default variables, so the caches' values win; a box that is
// not a clone is given neither.
func TestRunArgsCacheSettings(t *testing.T) {
	for _, tc := range []struct {
		name   string
		files  Files
		want   string   // a substring of the run arguments
		absent []string // substrings the run arguments do not have
	}{
		{
			name:  "clone",
			files: Files{Project: FilesClone},
			want: "-v /state/box/clones/0:/home/me/src/app" +
				" --tmpfs /home/dax/.cargo:exec,uid=1000,gid=1000,mode=0755" +
				" -e CARGO_HOME=/home/dax/.cargo -e CARGO_NET_OFFLINE=true" +
				" -w /home/me/src/app/sub",
		},
		{
			name:   "not a clone",
			want:   "-v /home/me/src/app:/home/me/src/app -w /home/me/src/app/sub",
			absent: []string{"--tmpfs /home/dax/.cargo", "CARGO_HOME="},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := testSpec(t)
			spec.Files = tc.files
			spec.Workdir = "/home/me/src/app/sub"
			spec.Mounts = []Mount{{Source: "/state/box/clones/0", Target: "/home/me/src/app"}}
			spec.Tmpfs = []string{"/home/dax/.cargo"}
			spec.Env = []string{"CARGO_HOME=/home/dax/.cargo", "CARGO_NET_OFFLINE=true"}
			args := RunArgs(spec, "bin-label", "172.30.0.2", "/state/dax-app")
			joined := strings.Join(args, " ")
			if !strings.Contains(joined, tc.want) {
				t.Errorf("run args lack %q:\n%s", tc.want, joined)
			}
			for _, a := range tc.absent {
				if strings.Contains(joined, a) {
					t.Errorf("run args have %q:\n%s", a, joined)
				}
			}
			if i, j := slices.Index(args, "GOPATH=/home/dax/go"), slices.Index(args, "CARGO_HOME=/home/dax/.cargo"); j >= 0 && j < i {
				t.Errorf("CARGO_HOME comes before the default GOPATH, so docker would not take it:\n%s", joined)
			}
		})
	}
}

// The files label names the project as the box mounts it: clone for a
// clone box, rw for every other, with the state beside it.
func TestFilesLabel(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files Files
		want  string
	}{
		{name: "no files", want: "project rw"},
		{name: "rw", files: Files{Project: FilesRW}, want: "project rw"},
		{name: "rw and state", files: Files{Project: FilesRW, State: FilesRW}, want: "project rw, state rw"},
		{name: "clone", files: Files{Project: FilesClone}, want: "project clone"},
		{name: "clone and state", files: Files{Project: FilesClone, State: FilesRW}, want: "project clone, state rw"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := testSpec(t)
			spec.Files = tc.files
			if joined := strings.Join(RunArgs(spec, "b", "172.30.0.2", "/state/dax-app"), " "); !strings.Contains(joined, labelFiles+"="+tc.want+" ") {
				t.Errorf("the files label is not %q:\n%s", tc.want, joined)
			}
		})
	}
}

// The spec label covers the mounts of a clone box, and a spec without any
// keeps the label it had before mounts: the label of testSpec, as it was.
func TestSpecLabelMounts(t *testing.T) {
	base := testSpec(t)
	if got := specLabel(base); got != "af4724e110c13e98" {
		t.Errorf("specLabel(testSpec) = %s, want the label a box made before mounts has", got)
	}
	mount := Mount{Source: "/s/clones/0", Target: base.Dir}
	with := func(m ...Mount) Spec {
		s := base
		s.Mounts = m
		return s
	}
	for name, s := range map[string]Spec{
		"a source":  with(Mount{Source: "/s/clones/1", Target: base.Dir}),
		"a target":  with(Mount{Source: "/s/clones/0", Target: "/elsewhere"}),
		"read-only": with(Mount{Source: "/s/clones/0", Target: base.Dir, ReadOnly: true}),
		"a volume":  with(Mount{Volume: true, Source: "/s/clones/0", Target: base.Dir}),
		"one more":  with(mount, Mount{Volume: true, Source: "dax-app-12345678-ov-0", Target: base.Dir + "/node_modules"}),
	} {
		if specLabel(s) == specLabel(with(mount)) {
			t.Errorf("a change of %s keeps the label", name)
		}
	}
	if specLabel(with(mount)) == specLabel(base) {
		t.Error("a clone box's label is the label of a box with no mounts")
	}
}

// The spec label keeps its value with no variables and no tmpfs directories,
// as a box made before them has, and each variable or directory makes
// another box.
func TestSpecLabelEnvAndTmpfs(t *testing.T) {
	base := testSpec(t)
	want := specLabel(base)
	empty := base
	empty.Env, empty.Tmpfs = []string{}, []string{}
	if got := specLabel(empty); got != want {
		t.Errorf("empty variables and directories change the label: %s, want %s", got, want)
	}
	for _, tc := range []struct {
		name   string
		change func(*Spec)
	}{
		{"a variable", func(s *Spec) { s.Env = []string{"GOPROXY=off"} }},
		{"another variable's value", func(s *Spec) { s.Env = []string{"GOPROXY=direct"} }},
		{"a tmpfs directory", func(s *Spec) { s.Tmpfs = []string{"/home/dax/.cargo"} }},
		{"another tmpfs directory", func(s *Spec) { s.Tmpfs = []string{"/home/dax/.npm"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := base
			tc.change(&s)
			if specLabel(s) == want {
				t.Errorf("a change of %s keeps the label", tc.name)
			}
		})
	}
}

func TestSidecarIP(t *testing.T) {
	for _, tc := range []struct{ subnet, ip, err string }{
		{"172.30.0.0/16", "172.30.0.2", ""},
		{"10.9.8.0/24", "10.9.8.2", ""},
		{"10.9.8.4/31", "", "too small"},
	} {
		c := &Client{Runner: &fake{answers: map[string][]answer{"network inspect": {{out: tc.subnet + " "}}}}}
		ip, err := c.proxyIP(context.Background(), "b")
		if ip != tc.ip || (tc.err == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), tc.err) {
			t.Errorf("subnet %s: ip %q, err %v; want %q, %q", tc.subnet, ip, err, tc.ip, tc.err)
		}
	}
}

func TestListAndRemove(t *testing.T) {
	dir := t.TempDir()
	if err := WriteRules(filepath.Join(dir, "dax-a-1", RulesFile), Rules{Internet: InternetAllow, Allow: []string{"proxy.golang.org", "*.github.com"}}); err != nil {
		t.Fatal(err)
	}
	f := &fake{answers: map[string][]answer{"ps": {
		{out: "dax-a-1\trunning\t/src/a\trunsc\ndax-b-2\texited\t/src/b\trunsc-ptrace\n"},
		{},
	}}}
	c := &Client{Runner: f, StateDir: dir}
	boxes, err := c.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []Info{
		{Name: "dax-a-1", State: "running", Dir: "/src/a", Runtime: "runsc", Internet: "allow proxy.golang.org,*.github.com", Unit: DefaultUnit, Files: "project rw"},
		{Name: "dax-b-2", State: "exited", Dir: "/src/b", Runtime: "runsc-ptrace", Internet: "?", Unit: DefaultUnit, Files: "project rw"},
	}
	if !slices.Equal(boxes, want) {
		t.Errorf("List = %+v, want %+v", boxes, want)
	}
	if !slices.Contains(f.calls[0], "label=dax.box=1") {
		t.Errorf("List does not filter by the box label: %q", f.calls[0])
	}
	// The second ps finds nothing, nor is a sidecar or network left:
	// not a box, so nothing is removed.
	if err := c.Remove(context.Background(), "someone-elses", false); err == nil || !strings.Contains(err.Error(), "no box") {
		t.Errorf("Remove of a container that is not a box: %v", err)
	}
	if slices.ContainsFunc(f.verbs(), func(v string) bool { return strings.HasPrefix(v, "rm") || v == "network rm" }) {
		t.Errorf("something was removed: %q", f.calls)
	}
	// Rules left behind by a box removed without them are its, and go:
	// a box host's state outlives a box removed elsewhere.
	if err := c.Remove(context.Background(), "dax-a-1", false); err != nil {
		t.Errorf("Remove of a box's rules alone: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "dax-a-1")); !os.IsNotExist(err) {
		t.Errorf("the rules are still there: %v", err)
	}
}

func TestRemove(t *testing.T) {
	dir := t.TempDir()
	if err := WriteRules(filepath.Join(dir, "dax-a-1", RulesFile), Rules{Internet: InternetOn}); err != nil {
		t.Fatal(err)
	}
	f := &fake{answers: map[string][]answer{
		"ps":         {{out: "running\tspec\tbin\n"}},
		"ps proxy":   {{out: "running\tbin\n"}},
		"network ls": {{out: "dax-a-1-net\n"}},
	}}
	c := &Client{Runner: f, StateDir: dir}
	if err := c.Remove(context.Background(), "dax-a-1", false); err != nil {
		t.Fatal(err)
	}
	if want := []string{"ps", "ps unit", "rm", "ps fetch", "network ls fetch", "ps proxy", "rm proxy", "network ls", "network rm"}; !slices.Equal(f.verbs(), want) {
		t.Errorf("docker calls = %q, want %q", f.verbs(), want)
	}
	if got := f.call("network rm"); got[len(got)-1] != "dax-a-1-net" {
		t.Errorf("network rm %q", got)
	}
	for _, c := range f.calls {
		if slices.Contains(c, EgressNetwork) {
			t.Errorf("the shared egress network was touched: %q", c)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "dax-a-1")); !os.IsNotExist(err) {
		t.Errorf("state directory left: %v", err)
	}
	// A box removed by hand leaves its sidecar and network: down still
	// removes them.
	f = &fake{answers: map[string][]answer{"ps proxy": {{out: "exited\tbin\n"}}, "network ls": {{out: "dax-a-1-net\n"}}}}
	c.Runner = f
	if err := c.Remove(context.Background(), "dax-a-1", false); err != nil {
		t.Fatalf("Remove of what a box left: %v", err)
	}
	if want := []string{"ps", "ps unit", "ps fetch", "network ls fetch", "ps proxy", "rm proxy", "network ls", "network rm"}; !slices.Equal(f.verbs(), want) {
		t.Errorf("docker calls = %q, want %q", f.verbs(), want)
	}
}

func TestQuote(t *testing.T) {
	for _, tc := range []struct {
		argv []string
		want string
	}{
		{[]string{"docker", "exec", "-i", "dax-a-1"}, "docker exec -i dax-a-1"},
		{[]string{"--root", "/home/me/my app"}, "--root '/home/me/my app'"},
		{[]string{"it's"}, `'it'\''s'`},
		{[]string{""}, "''"},
	} {
		if got := Quote(tc.argv); got != tc.want {
			t.Errorf("Quote(%q) = %s, want %s", tc.argv, got, tc.want)
		}
	}
}

// #155: the box host's command names the image the box runs as the
// workspace's ref, its container as the instance and the box host as
// the host, with the box's name as the project; a box docker said
// nothing of, or something else, has no command.
func TestEnsureReadsTheImageAndContainer(t *testing.T) {
	img, id := "sha256:"+strings.Repeat("ab", 32), strings.Repeat("c0", 32)
	for _, tc := range []struct {
		name, out string
		hosted    bool
	}{
		{"reported", img + " " + id + "\n", true},
		{"not reported", "", false},
		{"not a digest", "golang:1.26 " + id + "\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := testSpec(t)
			bin, err := binaryLabel(spec.Binary)
			if err != nil {
				t.Fatal(err)
			}
			f := &fake{answers: map[string][]answer{
				"container":       {{out: tc.out}},
				"ps":              {{}, {out: "running\t" + specLabel(spec) + "\t" + bin + "\n"}},
				"network inspect": {{out: "10.9.8.0/24 \n"}},
			}}
			c := &Client{Runner: f, StateDir: t.TempDir()}
			b, err := c.Ensure(context.Background(), spec)
			if err != nil {
				t.Fatal(err)
			}
			argv, err := b.HostedCommand("buildhost")
			if !tc.hosted {
				// No digest is no executor: dax execute refuses a
				// container named otherwise (#203's review).
				if err == nil || !strings.Contains(err.Error(), "did not report box dax-app-12345678's image digest") {
					t.Errorf("hosted command %q, %v; want refused for want of the digest", argv, err)
				}
				return
			}
			want := "docker exec -i dax-app-12345678 " + Binary + " execute --root /home/me/src/app --kind container --ref " + img + " --instance " + id + " --project dax-app-12345678 --host buildhost"
			if got := strings.Join(argv, " "); err != nil || got != want {
				t.Errorf("hosted command\n%s (%v)\nwant\n%s", got, err, want)
			}
		})
	}
}
