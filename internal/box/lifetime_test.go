package box

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A process box is one `dax box serve` run's: named with its id, labelled
// with it and its project, and with no internet it has no network at all.
func processSpec(t *testing.T, internet Rules) Spec {
	t.Helper()
	s := testSpec(t)
	s.Project = s.Name
	s.Lifetime = LifetimeProcess
	s.ID = "1a2b3c4d"
	s.Name += "-" + s.ID
	s.Rules = internet
	return s
}

func TestCheckUnitLifetime(t *testing.T) {
	for _, tc := range []struct {
		name string
		mcp  bool // the unit is an MCP unit, beside a workspace one
		unit Unit
		err  string // what the refusal names, "" for none
	}{
		{name: "a workspace unit with no lifetime", unit: Unit{}},
		{name: "kept", unit: Unit{Lifetime: LifetimeKept}},
		{name: "process", unit: Unit{Lifetime: LifetimeProcess}},
		{name: "forever", unit: Unit{Lifetime: "forever"}, err: `units.ws.lifetime "forever": want kept or process`},
		{name: "process on an MCP unit", mcp: true, unit: Unit{Image: "node:24", Command: []string{"gh"}, Lifetime: LifetimeProcess}, err: `units.gh.lifetime "process": a workspace unit's`},
		{name: "kept on an MCP unit", mcp: true, unit: Unit{Image: "node:24", Command: []string{"gh"}, Lifetime: LifetimeKept}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := HostConfig{Units: map[string]Unit{"ws": {}}, Profiles: map[string]Profile{"default": {Workspace: "ws"}}}
			if tc.mcp {
				h.Units["gh"] = tc.unit
				h.Profiles["default"] = Profile{Workspace: "ws", MCP: []string{"gh"}}
			} else {
				h.Units["ws"] = tc.unit
			}
			err := h.Check()
			if tc.err == "" && err != nil {
				t.Fatalf("Check: %v", err)
			}
			if tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
				t.Fatalf("Check error = %v, want one naming %q", err, tc.err)
			}
		})
	}
}

// A session's lifetime ask for its workspace box: process is always
// granted, kept is refused for a unit that says process only, an empty ask
// takes the unit's default, and an MCP unit beside it stays kept.
func TestResolveLifetime(t *testing.T) {
	for _, tc := range []struct {
		name     string
		declared string // the workspace unit's lifetime
		asked    string // the session's lifetime
		mcp      bool   // an MCP unit is in the profile beside it
		want     string // the workspace box's lifetime, when granted
		err      string // what the refusal names, "" for none
	}{
		{name: "no ask on a unit that says nothing", want: LifetimeProcess},
		{name: "kept on a unit that says nothing", asked: LifetimeKept, want: LifetimeKept},
		{name: "process on a unit that says nothing", asked: LifetimeProcess, want: LifetimeProcess},
		{name: "no ask on a kept unit", declared: LifetimeKept, want: LifetimeKept},
		{name: "kept on a kept unit", declared: LifetimeKept, asked: LifetimeKept, want: LifetimeKept},
		{name: "process on a kept unit", declared: LifetimeKept, asked: LifetimeProcess, want: LifetimeProcess},
		{name: "no ask on a process unit", declared: LifetimeProcess, want: LifetimeProcess},
		{name: "kept on a process unit", declared: LifetimeProcess, asked: LifetimeKept, err: `lifetime "kept": profile default's workspace unit ws is process only`},
		{name: "process on a process unit", declared: LifetimeProcess, asked: LifetimeProcess, want: LifetimeProcess},
		{name: "a lifetime that is neither", asked: "forever", err: `lifetime "forever": want kept or process`},
		{name: "a lifetime that is neither on a process unit", declared: LifetimeProcess, asked: "forever", err: `lifetime "forever": want kept or process`},
		{name: "an MCP unit beside a process ask stays kept", mcp: true, asked: LifetimeProcess, want: LifetimeProcess},
		{name: "an MCP unit beside a kept ask on a kept unit stays kept", mcp: true, declared: LifetimeKept, asked: LifetimeKept, want: LifetimeKept},
		{name: "an MCP unit beside a kept ask on a process unit is refused", mcp: true, declared: LifetimeProcess, asked: LifetimeKept, err: `lifetime "kept": profile default's workspace unit ws is process only`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := HostConfig{Units: map[string]Unit{"ws": {Lifetime: tc.declared}}, Profiles: map[string]Profile{"default": {Workspace: "ws"}}}
			if tc.mcp {
				h.Units["gh"] = Unit{Image: "node:24", Command: []string{"gh"}}
				h.Profiles["default"] = Profile{Workspace: "ws", MCP: []string{"gh"}}
			}
			got, err := h.Resolve(Request{Lifetime: tc.asked})
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("Resolve error = %v, want one naming %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if got.Workspace.Lifetime != tc.want {
				t.Errorf("the workspace box is %s, want %s", got.Workspace.Lifetime, tc.want)
			}
			for _, u := range got.Units {
				if u.Lifetime != LifetimeKept {
					t.Errorf("the MCP unit %s is %s, want kept", u.Unit, u.Lifetime)
				}
			}
		})
	}
}

func TestRunArgsLifetime(t *testing.T) {
	kept := testSpec(t)
	for _, tc := range []struct {
		name     string
		spec     Spec
		want     []string // in the run's arguments, together
		notWant  []string
		labels   []string
		noLabels []string
	}{
		{
			name:    "process, no internet: no network, no proxy",
			spec:    processSpec(t, Rules{Internet: InternetOff}),
			want:    []string{"--name dax-app-12345678-1a2b3c4d", "--network none"},
			notWant: []string{"--network dax-app-12345678-1a2b3c4d-net", "proxy", "PROXY"},
			labels:  []string{"--label dax.box.lifetime=process", "--label dax.box.id=1a2b3c4d", "--label dax.box.project=dax-app-12345678"},
		},
		{
			name:    "process, internet allowed: as the kept box, under its own network",
			spec:    processSpec(t, Rules{Internet: InternetAllow, Allow: []string{"proxy.golang.org"}}),
			want:    []string{"HTTPS_PROXY=http://172.30.0.2:3128", "--network dax-app-12345678-1a2b3c4d-net"},
			notWant: []string{"--network none"},
			labels:  []string{"--label dax.box.lifetime=process", "--label dax.box.id=1a2b3c4d", "--label dax.box.project=dax-app-12345678"},
		},
		{
			name:     "kept, no internet: as today",
			spec:     kept,
			want:     []string{"HTTPS_PROXY=http://172.30.0.2:3128", "--network dax-app-12345678-net"},
			notWant:  []string{"--network none"},
			labels:   []string{"--label dax.box.lifetime=kept"},
			noLabels: []string{"dax.box.id=", "dax.box.project="},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := RunArgs(tc.spec, "bin-label", "172.30.0.2", "/state/x")
			joined := strings.Join(args, " ")
			for _, w := range tc.want {
				if !strings.Contains(joined, w) {
					t.Errorf("run args lack %q: %s", w, joined)
				}
			}
			for _, w := range tc.notWant {
				if strings.Contains(joined, w) {
					t.Errorf("run args have %q: %s", w, joined)
				}
			}
			for _, w := range tc.labels {
				if !strings.Contains(joined, w) {
					t.Errorf("run args lack label %q: %s", w, joined)
				}
			}
			for _, w := range tc.noLabels {
				if strings.Contains(joined, w) {
					t.Errorf("run args have label %q: %s", w, joined)
				}
			}
			if n := strings.Count(joined, "--network"); n != 1 {
				t.Errorf("the box is on %d networks, want one:\n%s", n, joined)
			}
		})
	}
}

func TestOfflineProcessBoxMakesNoSidecar(t *testing.T) {
	spec := processSpec(t, Rules{Internet: InternetOff})
	bin, err := binaryLabel(spec.Binary)
	if err != nil {
		t.Fatal(err)
	}
	same := specLabel(spec)
	row := func(state string) answer {
		return answer{out: state + "\t" + same + "\t" + bin + "\t\t" + spec.Project + "\n"}
	}
	for _, tc := range []struct {
		name    string
		answers map[string][]answer
		verbs   []string
	}{
		{
			name:    "absent: made with no network, checked, and the box's name read",
			answers: map[string][]answer{"ps": {{}, row("running")}},
			verbs:   []string{"ps", "run", "ps", "exec", "container"},
		},
		{
			name:    "running: used as it is, with no sidecar to ask",
			answers: map[string][]answer{"ps": {row("running")}},
			verbs:   []string{"ps", "container"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{answers: tc.answers}
			c := &Client{Runner: f, StateDir: t.TempDir(), DataDir: t.TempDir()}
			b, err := c.Ensure(context.Background(), spec)
			if err != nil {
				t.Fatalf("Ensure: %v", err)
			}
			if !slices.Equal(f.verbs(), tc.verbs) {
				t.Errorf("docker calls = %q, want %q", f.verbs(), tc.verbs)
			}
			if b.Project != spec.Project || b.Name != spec.Name {
				t.Errorf("box = %+v", b)
			}
			for _, v := range []string{"network create", "network inspect", "run proxy", "ps proxy", "start proxy", "rm proxy"} {
				if slices.Contains(f.verbs(), v) {
					t.Errorf("an offline box called %q", v)
				}
			}
		})
	}
}

func TestHostedCommandProject(t *testing.T) {
	for _, tc := range []struct {
		name    string
		box     Box
		project string
	}{
		{"a kept box is its project", Box{Name: "dax-app-12345678", Dir: "/src/app"}, "dax-app-12345678"},
		{"a process box names its project, not its container", Box{Name: "dax-app-12345678-1a2b3c4d", Project: "dax-app-12345678", Dir: "/src/app"}, "dax-app-12345678"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := tc.box
			b.Image, b.ID = "sha256:"+strings.Repeat("ab", 32), "c0ffee000001"
			argv, err := b.HostedCommand("")
			if err != nil {
				t.Fatal(err)
			}
			i := slices.Index(argv, "--project")
			if i < 0 || i+1 >= len(argv) || argv[i+1] != tc.project {
				t.Errorf("--project = %q, want %q: %q", argv[i+1:], tc.project, argv)
			}
			if argv[3] != tc.box.Name {
				t.Errorf("the container is %q, want %q", argv[3], tc.box.Name)
			}
		})
	}
}

func TestDataDirsExactNames(t *testing.T) {
	data := t.TempDir()
	for _, n := range []string{"dax-a-1", "dax-a-10", "dax-a-1-rag", "dax-a-1-1a2b3c4d"} {
		if err := os.MkdirAll(filepath.Join(data, n), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	c := &Client{DataDir: data}
	got, err := c.dataDirs("dax-a-1")
	if err != nil || !slices.Equal(got, []string{filepath.Join(data, "dax-a-1")}) {
		t.Errorf("dataDirs(dax-a-1) = %q, %v: want its own directory alone", got, err)
	}
	got, err = c.dataDirs("dax-a-1-rag", "dax-a-10", "dax-gone")
	if err != nil || !slices.Equal(got, []string{filepath.Join(data, "dax-a-1-rag"), filepath.Join(data, "dax-a-10")}) {
		t.Errorf("dataDirs of three names = %q, %v", got, err)
	}
	// A unit whose container is gone is found by its name's form, but a
	// process box's own id is never a unit, nor another box's.
	orphans, err := c.orphanDirs("dax-a-1")
	if err != nil || !slices.Equal(orphans, []string{filepath.Join(data, "dax-a-1-rag")}) {
		t.Errorf("orphanDirs(dax-a-1) = %q, %v: want dax-a-1-rag alone", orphans, err)
	}
}

func TestUnitStateKey(t *testing.T) {
	data := t.TempDir()
	c := &Client{DataDir: data}
	spec := processSpec(t, Rules{Internet: InternetOff})
	spec.Files = Files{Project: FilesRO, State: FilesRW}
	spec.Name = UnitName(spec.Name, "rag")
	spec.StateKey = UnitName(spec.Project, "rag")
	if err := c.prepare(context.Background(), &spec); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(data, spec.StateKey)); err != nil {
		t.Errorf("the state directory is not keyed by StateKey: %v", err)
	}
	if _, err := os.Stat(filepath.Join(data, spec.Name)); !os.IsNotExist(err) {
		t.Errorf("the state directory is also named for the container: %v", err)
	}
	spec.StateKey = ""
	if err := c.prepare(context.Background(), &spec); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(data, spec.Name)); err != nil {
		t.Errorf("without a StateKey the directory is the container's: %v", err)
	}
}

func TestRemoveProcessBoxKeepsItsProjectsState(t *testing.T) {
	data := t.TempDir()
	for _, n := range []string{"dax-app-12345678-rag", "dax-app-12345678"} {
		if err := os.MkdirAll(filepath.Join(data, n), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f := &fake{answers: map[string][]answer{
		"ps":      {{out: "running\tspec\tbin\t\tdax-app-12345678\n"}},
		"ps unit": {{out: "dax-app-12345678-1a2b3c4d-rag\trunning\tdax-app-12345678-1a2b3c4d\trag\trunsc\tproject ro, state rw\t/src/a\n"}},
	}}
	c := &Client{Runner: f, StateDir: t.TempDir(), DataDir: data}
	if err := c.Remove(context.Background(), "dax-app-12345678-1a2b3c4d", true); err != nil {
		t.Fatal(err)
	}
	// The unit's state is the project's, shared across runs, so --state
	// removes that; the project's box directory is not the run's.
	if _, err := os.Stat(filepath.Join(data, "dax-app-12345678-rag")); !os.IsNotExist(err) {
		t.Errorf("the project's unit state is still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(data, "dax-app-12345678")); err != nil {
		t.Errorf("another box's directory went: %v", err)
	}
	if got := f.call("rm"); got == nil || got[len(got)-1] != "dax-app-12345678-1a2b3c4d-rag" {
		t.Errorf("the unit container was not removed: %q", f.calls)
	}
}

func TestBoxesOfAProject(t *testing.T) {
	f := &fake{answers: map[string][]answer{
		"ps": {{out: "running\tspec\tbin\t\tdax-app-1\n"}, {out: "dax-app-1-1a2b3c4d\ndax-app-1-5e6f7a8b\n"}},
	}}
	got, err := (&Client{Runner: f}).Boxes(context.Background(), "dax-app-1")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"dax-app-1", "dax-app-1-1a2b3c4d", "dax-app-1-5e6f7a8b"}; !slices.Equal(got, want) {
		t.Errorf("Boxes = %q, want %q", got, want)
	}
	if last := f.calls[len(f.calls)-1]; !slices.Contains(last, "label=dax.box.project=dax-app-1") {
		t.Errorf("the process boxes are not found by their project label: %q", last)
	}
}
