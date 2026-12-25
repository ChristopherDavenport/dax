package boxplace

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/checkout"
	"github.com/ChristopherDavenport/agentworkspace/container"
	"github.com/ChristopherDavenport/dax/internal/boxconfig"
)

const testDax = "/usr/local/bin/dax"

// fakeDocker is a container.Docker a test can tell apart. Plan never calls it.
type fakeDocker struct{ container.Docker }

// testSidecar is the egress sidecar Plan makes for testDax.
func testSidecar() *container.ProxySidecar {
	return &container.ProxySidecar{Binary: testDax, Args: []string{Word, "box", "egress"}}
}

// options is a session over a fresh directory, under the built-in box host,
// for a test to vary.
func options(t *testing.T) Options {
	return Options{Mode: agentworkspace.ModeClone, Location: t.TempDir(), Dax: testDax}
}

// expectNetwork checks the networks, proxies and the request's network Plan
// made, and that the fetch reaches its hosts through the sidecar.
func expectNetwork(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest, networks []string, proxy *container.ProxySidecar, network *agentworkspace.PlaceNetwork) {
	t.Helper()
	if !slices.Equal(opts.Networks, networks) {
		t.Errorf("Networks = %q, want %q", opts.Networks, networks)
	}
	if !reflect.DeepEqual(opts.PlaceProxy, proxy) {
		t.Errorf("PlaceProxy = %+v, want %+v", opts.PlaceProxy, proxy)
	}
	if !reflect.DeepEqual(opts.FetchProxy, testSidecar()) {
		t.Errorf("FetchProxy = %+v, want the sidecar", opts.FetchProxy)
	}
	if !reflect.DeepEqual(req.Network, network) {
		t.Errorf("Network = %+v, want %+v", req.Network, network)
	}
}

func TestPlan(t *testing.T) {
	// withWorkspace is a host config whose profile's workspace unit is u.
	withWorkspace := func(u boxconfig.Unit) boxconfig.HostConfig {
		return boxconfig.HostConfig{Units: map[string]boxconfig.Unit{"workspace": u}}
	}
	// net is a place network of mode and hosts.
	net := func(mode string, hosts ...string) *agentworkspace.PlaceNetwork {
		return &agentworkspace.PlaceNetwork{Mode: mode, Hosts: hosts}
	}
	const none, allow = "none", "allow"
	allowHosts := []string{"proxy.golang.org", "*.githubusercontent.com"}
	// the built-in workspace unit's limits: 2 CPUs, 4 GiB, 512 processes.
	builtin := agentworkspace.MakeLimits{CPUs: 2, MemoryBytes: 4 << 30, PIDs: 512}
	// mcpHost is a profile whose workspace unit has one MCP unit, gh.
	mcpHost := boxconfig.HostConfig{
		Units:    map[string]boxconfig.Unit{"workspace": {}, "gh": {Image: "node:24", Command: []string{"gh-mcp"}}},
		Profiles: map[string]boxconfig.Profile{"default": {Workspace: "workspace", MCP: []string{"gh"}}},
	}
	// fake is the docker seam a case hands Plan.
	fake := &fakeDocker{}

	for _, tc := range []struct {
		name  string
		host  boxconfig.HostConfig
		req   boxconfig.Request
		files map[string]string // written into the location before Plan
		edit  func(*Options)
		err   string
		check func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest)
	}{
		{
			name: "internet off, the built-in unit",
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				expectNetwork(t, opts, req, []string{none}, nil, net(none))
				if req.Image != boxconfig.DefaultImage || req.Runtime != boxconfig.DefaultRuntime {
					t.Errorf("image %q runtime %q, want the built-in %q and %q", req.Image, req.Runtime, boxconfig.DefaultImage, boxconfig.DefaultRuntime)
				}
				if req.Limits != builtin {
					t.Errorf("Limits = %+v, want %+v", req.Limits, builtin)
				}
				if opts.MaxLimits != (agentworkspace.MakeLimits{}) {
					t.Errorf("MaxLimits = %+v, want none", opts.MaxLimits)
				}
			},
		},
		{
			name: "internet off, given the unit's own",
			host: withWorkspace(boxconfig.Unit{Internet: boxconfig.InternetOff}),
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				expectNetwork(t, opts, req, []string{none}, nil, net(none))
			},
		},
		{
			name: "internet allow",
			host: withWorkspace(boxconfig.Unit{Allow: allowHosts, Exfiltration: boxconfig.ExfiltrationAccepted}),
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				expectNetwork(t, opts, req, []string{none, allow}, testSidecar(), net(allow, allowHosts...))
			},
		},
		{
			name: "internet on",
			host: withWorkspace(boxconfig.Unit{Internet: boxconfig.InternetOn, Exfiltration: boxconfig.ExfiltrationAccepted}),
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				expectNetwork(t, opts, req, []string{none, allow}, testSidecar(), net(allow, "*"))
			},
		},
		{
			name: "a tightening to off",
			host: withWorkspace(boxconfig.Unit{Allow: allowHosts, Exfiltration: boxconfig.ExfiltrationAccepted}),
			req:  boxconfig.Request{Tighten: boxconfig.Tighten{Internet: boxconfig.InternetOff}},
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				expectNetwork(t, opts, req, []string{none}, nil, net(none))
			},
		},
		{
			name: "a tightening to fewer hosts",
			host: withWorkspace(boxconfig.Unit{Allow: allowHosts, Exfiltration: boxconfig.ExfiltrationAccepted}),
			req:  boxconfig.Request{Tighten: boxconfig.Tighten{Allow: []string{"*.githubusercontent.com"}}},
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				expectNetwork(t, opts, req, []string{none, allow}, testSidecar(), net(allow, "*.githubusercontent.com"))
			},
		},
		{
			name: "limits converted, the host's as the maximum",
			host: boxconfig.HostConfig{
				Limits: boxconfig.Limits{Memory: "8g", CPUs: 4, Pids: 1024},
				Units:  map[string]boxconfig.Unit{"workspace": {Memory: "2g", CPUs: 1, Pids: 64}},
			},
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				if want := (agentworkspace.MakeLimits{CPUs: 1, MemoryBytes: 2 << 30, PIDs: 64}); req.Limits != want {
					t.Errorf("request Limits = %+v, want %+v", req.Limits, want)
				}
				if want := (agentworkspace.MakeLimits{CPUs: 4, MemoryBytes: 8 << 30, PIDs: 1024}); opts.MaxLimits != want {
					t.Errorf("MaxLimits = %+v, want %+v", opts.MaxLimits, want)
				}
			},
		},
		{
			name: "a tightened memory carried through",
			req:  boxconfig.Request{Tighten: boxconfig.Tighten{Memory: "512m", CPUs: 1, Pids: 64}},
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				if want := (agentworkspace.MakeLimits{CPUs: 1, MemoryBytes: 512 << 20, PIDs: 64}); req.Limits != want {
					t.Errorf("Limits = %+v, want %+v", req.Limits, want)
				}
			},
		},
		{
			name: "a tightening that widens memory is refused",
			req:  boxconfig.Request{Tighten: boxconfig.Tighten{Memory: "8g"}},
			err:  "tighten.memory 8g is more than profile",
		},
		{
			name: "a unit's bad memory",
			host: boxconfig.HostConfig{Units: map[string]boxconfig.Unit{"workspace": {Memory: "lots"}}},
			err:  `memory "lots"`,
		},
		{
			name: "the host's bad memory",
			host: boxconfig.HostConfig{Limits: boxconfig.Limits{Memory: "1t"}},
			err:  `memory "1t"`,
		},
		{
			name: "runtime from the unit",
			host: withWorkspace(boxconfig.Unit{Runtime: "io.containerd.kata.v2"}),
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				if req.Runtime != "io.containerd.kata.v2" {
					t.Errorf("Runtime = %q, want the unit's", req.Runtime)
				}
			},
		},
		{
			name: "runtime from the host",
			host: boxconfig.HostConfig{Runtime: "kata"},
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				if req.Runtime != "kata" {
					t.Errorf("Runtime = %q, want the host's", req.Runtime)
				}
			},
		},
		{
			name: "mode, persistence and workdir carried",
			edit: func(o *Options) { o.Mode = agentworkspace.ModeRW; o.Persistent = true; o.Workdir = "src" },
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				if req.Mode != agentworkspace.ModeRW || !req.Persistent || req.Workdir != "src" {
					t.Errorf("mode %q persistent %v workdir %q, want rw, true, src", req.Mode, req.Persistent, req.Workdir)
				}
			},
		},
		{
			name:  "a Go project is detected",
			files: map[string]string{"go.mod": "module x\n"},
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				if want := []string{"go"}; !slices.Equal(req.Ecosystems, want) {
					t.Errorf("Ecosystems = %q, want %q", req.Ecosystems, want)
				}
				if len(opts.Ecosystems) == 0 {
					t.Error("the maker's ecosystems are empty")
				}
			},
		},
		{
			name:  "projects below the root are detected, each ecosystem once",
			files: map[string]string{"api/go.mod": "module x\n", "cli/go.mod": "module y\n", "tools/x/Cargo.toml": "[package]\n"},
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				if want := []string{"cargo", "go"}; !slices.Equal(req.Ecosystems, want) {
					t.Errorf("Ecosystems = %q, want %q", req.Ecosystems, want)
				}
			},
		},
		{
			name: "no project is detected",
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				if len(req.Ecosystems) != 0 {
					t.Errorf("Ecosystems = %q, want none", req.Ecosystems)
				}
			},
		},
		{
			name: "the offering and the docker seam",
			edit: func(o *Options) { o.Docker = fake },
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				if opts.MaxPlaces != 64 {
					t.Errorf("MaxPlaces = %d, want 64: the maker's own cap is over every session of the machine", opts.MaxPlaces)
				}
				if opts.Offering != testDax {
					t.Errorf("Offering = %q, want %q", opts.Offering, testDax)
				}
				if opts.Docker != container.Docker(fake) {
					t.Errorf("Docker = %v, want the fake", opts.Docker)
				}
			},
		},
		{
			name: "a profile's MCP units run beside the place",
			host: mcpHost,
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				if req.Image != boxconfig.DefaultImage {
					t.Errorf("image %q, want the workspace's", req.Image)
				}
			},
		},
		{
			name: "a unit that mounts files is refused",
			host: boxconfig.HostConfig{
				Units:    map[string]boxconfig.Unit{"workspace": {}, "rag": {Image: "node:24", Command: []string{"rag"}, Files: &boxconfig.Files{Project: boxconfig.FilesRO}}},
				Profiles: map[string]boxconfig.Profile{"default": {Workspace: "workspace", MCP: []string{"rag"}}},
			},
			err: "units.rag.files (project ro): a unit mounts nothing now",
		},
		{
			name: "a unit's secrets are refused",
			host: withWorkspace(boxconfig.Unit{Kind: boxconfig.KindWorkspace, Secrets: map[string]string{"T": "env:T"}}),
			err:  "units.workspace.secrets: a place is given no secrets",
		},
		{
			name: "a unit's command is refused",
			host: withWorkspace(boxconfig.Unit{Kind: boxconfig.KindWorkspace, Command: []string{"x"}}),
			err:  "units.workspace.command: a workspace unit runs",
		},
		{
			name: "a unit's build is planned: its tag is the image",
			host: withWorkspace(boxconfig.Unit{Build: &boxconfig.Build{Base: boxconfig.DefaultImage, Run: []string{"go version"}}}),
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				b := boxconfig.Build{Base: boxconfig.DefaultImage, Run: []string{"go version"}}
				if req.Image != b.Tag("workspace") {
					t.Errorf("image %q, want the build's tag %q", req.Image, b.Tag("workspace"))
				}
			},
		},
		{
			name: "a unit's state directory is refused",
			host: withWorkspace(boxconfig.Unit{Files: &boxconfig.Files{Project: boxconfig.FilesRW, State: boxconfig.FilesRW}}),
			err:  "units.workspace.files.state: a place has no state directory",
		},
		{
			name: "a unit's project read-only is refused",
			host: withWorkspace(boxconfig.Unit{Files: &boxconfig.Files{Project: boxconfig.FilesRO}}),
			err:  "units.workspace.files.project \"ro\": a place mounts",
		},
		{
			name: "no such profile",
			req:  boxconfig.Request{Profile: "big"},
			err:  `profile "big"`,
		},
		{
			name: "a relative location is refused",
			edit: func(o *Options) { o.Location = "relative/dir" },
			err:  "not an absolute, clean path",
		},
		{
			name: "a location that is not clean is refused",
			edit: func(o *Options) { o.Location += "/." },
			err:  "not an absolute, clean path",
		},
		{
			name: "a relative dax binary is refused",
			edit: func(o *Options) { o.Dax = "dax" },
			err:  "not an absolute path",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := options(t)
			o.Host = tc.host
			o.Request = tc.req
			for name, body := range tc.files {
				if err := os.MkdirAll(filepath.Dir(filepath.Join(o.Location, name)), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(o.Location, name), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.edit != nil {
				tc.edit(&o)
			}
			opts, req, err := Plan(t.Context(), o)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("Plan error = %v, want one naming %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Plan: %v", err)
			}
			tc.check(t, opts, req)
		})
	}
}

// TestSummary is what a return carried back, in the lines a session shows.
func TestSummary(t *testing.T) {
	const head = "0123456789abcdef0123"
	for _, tc := range []struct {
		name string
		r    agentworkspace.Returned
		want string
	}{
		{name: "nothing", want: "nothing to return"},
		{
			name: "a repository landed",
			r:    agentworkspace.Returned{Repos: []agentworkspace.ReturnedRepo{{Path: "app", Branch: "workspace/abc/main", Head: head, Commits: 3}}},
			want: "app: landed on workspace/abc/main at 0123456789ab (3 commits)",
		},
		{
			name: "a short head is shown whole",
			r:    agentworkspace.Returned{Repos: []agentworkspace.ReturnedRepo{{Path: ".", Branch: "b", Head: "abc", Commits: 1}}},
			want: ".: landed on b at abc (1 commit)",
		},
		{
			name: "a repository with no new work",
			r:    agentworkspace.Returned{Repos: []agentworkspace.ReturnedRepo{{Path: ".", Head: head}}},
			want: ".: no new work (at 0123456789ab)",
		},
		{
			name: "a repository not landed, retryable, its bundle kept",
			r:    agentworkspace.Returned{Repos: []agentworkspace.ReturnedRepo{{Path: "app", Err: "ref moved", Retryable: true, Bundle: "/state/app.bundle"}}},
			want: "app: not landed: ref moved (retryable) bundle kept at /state/app.bundle",
		},
		{
			name: "a repository not landed, its clone kept",
			r:    agentworkspace.Returned{Repos: []agentworkspace.ReturnedRepo{{Path: "app", Err: "pack failed", Clone: "/state/app"}}},
			want: "app: not landed: pack failed clone kept at /state/app",
		},
		{
			name: "discards",
			r:    agentworkspace.Returned{Discards: agentworkspace.DiscardList{Total: 2, Bytes: 4096}},
			want: "discarded 2 files outside the repositories (4096 bytes)",
		},
		{
			name: "no discards is not said",
			r:    agentworkspace.Returned{Discards: agentworkspace.DiscardList{Items: []agentworkspace.Discard{{Path: "x"}}}},
			want: "nothing to return",
		},
		{
			name: "lost worktrees, review and notes in order",
			r: agentworkspace.Returned{
				LostWorktrees: []string{"a", "b"},
				Review:        []agentworkspace.ReviewItem{{Path: ".gitmodules", Reason: "a gitlink"}},
				Notes:         []string{"the resume branch is gone"},
			},
			want: "lost worktrees: a, b\nreview: .gitmodules: a gitlink\nthe resume branch is gone",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Summary(tc.r); got != tc.want {
				t.Errorf("Summary = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseMemory(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int64
		err  bool
	}{
		{in: "", want: 0},
		{in: "0", want: 0},
		{in: "1024", want: 1024},
		{in: "8b", want: 8},
		{in: "2k", want: 2 << 10},
		{in: "512m", want: 512 << 20},
		{in: "4g", want: 4 << 30},
		{in: "4G", want: 4 << 30},
		{in: "1.5g", err: true},
		{in: "4gb", err: true},
		{in: "-1g", err: true},
		{in: " 4g", err: true},
		{in: "lots", err: true},
		{in: "99999999999g", err: true},
	} {
		t.Run(tc.in, func(t *testing.T) {
			got, err := parseMemory(tc.in)
			if tc.err {
				if err == nil {
					t.Fatalf("parseMemory(%q) = %d, want an error", tc.in, got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("parseMemory(%q) = %d, want %d", tc.in, got, tc.want)
			}
		})
	}
}

// The session's directory being the project's own ("." below the location) asks for no
// working directory: the box derives checks only for a place that starts at its location,
// and an echoed "." made it start "below" it.
func TestAWorkdirOfDotIsNoWorkdir(t *testing.T) {
	for _, tc := range []struct{ in, want string }{{"", ""}, {".", ""}, {"src", "src"}} {
		o := Options{Location: t.TempDir(), Dax: "/usr/bin/dax", Workdir: tc.in}
		_, req, err := Plan(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		if req.Workdir != tc.want {
			t.Errorf("Workdir %q: the request's is %q, want %q", tc.in, req.Workdir, tc.want)
		}
	}
}

// The person is told which ecosystems a place gets and by which files, below the
// project's root as well as at it.
func TestPlanSaysTheEcosystemsItFound(t *testing.T) {
	o := options(t)
	if err := os.MkdirAll(filepath.Join(o.Location, "api"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(o.Location, "api", "go.mod"), []byte("module x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var said []string
	o.Say = func(s string) { said = append(said, s) }
	if _, _, err := Plan(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	if want := []string{"box: ecosystems: go (api/go.mod)"}; !slices.Equal(said, want) {
		t.Errorf("said %q, want %q", said, want)
	}
}
