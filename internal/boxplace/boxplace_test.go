package boxplace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/checkout"
	"github.com/ChristopherDavenport/agentworkspace/container"
	"github.com/ChristopherDavenport/dax/internal/box"
)

const testDax = "/usr/local/bin/dax"

// fakeDocker is a container.Docker a test can tell apart. Plan never calls it.
type fakeDocker struct{ container.Docker }

// testSidecar is the egress sidecar Plan makes for testDax.
func testSidecar() *container.ProxySidecar {
	return &container.ProxySidecar{Binary: testDax, Args: []string{"box", "egress"}}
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
	withWorkspace := func(u box.Unit) box.HostConfig {
		return box.HostConfig{Units: map[string]box.Unit{"workspace": u}}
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
	mcpHost := box.HostConfig{
		Units:    map[string]box.Unit{"workspace": {}, "gh": {Image: "node:24", Command: []string{"gh-mcp"}}},
		Profiles: map[string]box.Profile{"default": {Workspace: "workspace", MCP: []string{"gh"}}},
	}
	// fake is the docker seam a case hands Plan.
	fake := &fakeDocker{}

	for _, tc := range []struct {
		name  string
		host  box.HostConfig
		req   box.Request
		files map[string]string // written into the location before Plan
		edit  func(*Options)
		err   string
		check func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest)
	}{
		{
			name: "internet off, the built-in unit",
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				expectNetwork(t, opts, req, []string{none}, nil, net(none))
				if req.Image != box.DefaultImage || req.Runtime != box.DefaultRuntime {
					t.Errorf("image %q runtime %q, want the built-in %q and %q", req.Image, req.Runtime, box.DefaultImage, box.DefaultRuntime)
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
			host: withWorkspace(box.Unit{Internet: box.InternetOff}),
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				expectNetwork(t, opts, req, []string{none}, nil, net(none))
			},
		},
		{
			name: "internet allow",
			host: withWorkspace(box.Unit{Allow: allowHosts, Exfiltration: box.ExfiltrationAccepted}),
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				expectNetwork(t, opts, req, []string{none, allow}, testSidecar(), net(allow, allowHosts...))
			},
		},
		{
			name: "internet on",
			host: withWorkspace(box.Unit{Internet: box.InternetOn, Exfiltration: box.ExfiltrationAccepted}),
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				expectNetwork(t, opts, req, []string{none, allow}, testSidecar(), net(allow, "*"))
			},
		},
		{
			name: "a tightening to off",
			host: withWorkspace(box.Unit{Allow: allowHosts, Exfiltration: box.ExfiltrationAccepted}),
			req:  box.Request{Tighten: box.Tighten{Internet: box.InternetOff}},
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				expectNetwork(t, opts, req, []string{none}, nil, net(none))
			},
		},
		{
			name: "a tightening to fewer hosts",
			host: withWorkspace(box.Unit{Allow: allowHosts, Exfiltration: box.ExfiltrationAccepted}),
			req:  box.Request{Tighten: box.Tighten{Allow: []string{"*.githubusercontent.com"}}},
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				expectNetwork(t, opts, req, []string{none, allow}, testSidecar(), net(allow, "*.githubusercontent.com"))
			},
		},
		{
			name: "limits converted, the host's as the maximum",
			host: box.HostConfig{
				Limits: box.Limits{Memory: "8g", CPUs: 4, Pids: 1024},
				Units:  map[string]box.Unit{"workspace": {Memory: "2g", CPUs: 1, Pids: 64}},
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
			req:  box.Request{Tighten: box.Tighten{Memory: "512m", CPUs: 1, Pids: 64}},
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				if want := (agentworkspace.MakeLimits{CPUs: 1, MemoryBytes: 512 << 20, PIDs: 64}); req.Limits != want {
					t.Errorf("Limits = %+v, want %+v", req.Limits, want)
				}
			},
		},
		{
			name: "a tightening that widens memory is refused",
			req:  box.Request{Tighten: box.Tighten{Memory: "8g"}},
			err:  "tighten.memory 8g is more than profile",
		},
		{
			name: "a unit's bad memory",
			host: box.HostConfig{Units: map[string]box.Unit{"workspace": {Memory: "lots"}}},
			err:  `memory "lots"`,
		},
		{
			name: "the host's bad memory",
			host: box.HostConfig{Limits: box.Limits{Memory: "1t"}},
			err:  `memory "1t"`,
		},
		{
			name: "runtime from the unit",
			host: withWorkspace(box.Unit{Runtime: "io.containerd.kata.v2"}),
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				if req.Runtime != "io.containerd.kata.v2" {
					t.Errorf("Runtime = %q, want the unit's", req.Runtime)
				}
			},
		},
		{
			name: "runtime from the host",
			host: box.HostConfig{Runtime: "kata"},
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
				if opts.Offering != testDax {
					t.Errorf("Offering = %q, want %q", opts.Offering, testDax)
				}
				if opts.Docker != container.Docker(fake) {
					t.Errorf("Docker = %v, want the fake", opts.Docker)
				}
			},
		},
		{
			name: "a profile with MCP units is refused",
			host: mcpHost,
			err:  "has MCP units",
		},
		{
			name: "a profile's MCP units named in the request are refused",
			host: mcpHost,
			req:  box.Request{MCP: []string{"gh"}},
			err:  "has MCP units",
		},
		{
			name: "a unit's secrets are refused",
			host: withWorkspace(box.Unit{Kind: box.KindWorkspace, Secrets: map[string]string{"T": "env:T"}}),
			err:  "the workspace unit's secrets",
		},
		{
			name: "a unit's command is refused",
			host: withWorkspace(box.Unit{Kind: box.KindWorkspace, Command: []string{"x"}}),
			err:  "the workspace unit's command",
		},
		{
			name: "a unit's build is planned: its tag is the image",
			host: withWorkspace(box.Unit{Build: &box.Build{Base: box.DefaultImage, Run: []string{"go version"}}}),
			check: func(t *testing.T, opts checkout.DockerOptions, req agentworkspace.MakeRequest) {
				b := box.Build{Base: box.DefaultImage, Run: []string{"go version"}}
				if req.Image != b.Tag("workspace") {
					t.Errorf("image %q, want the build's tag %q", req.Image, b.Tag("workspace"))
				}
			},
		},
		{
			name: "a unit's state directory is refused",
			host: withWorkspace(box.Unit{Files: &box.Files{Project: box.FilesRW, State: box.FilesRW}}),
			err:  "the workspace unit's files.state",
		},
		{
			name: "a unit's project read-only is refused",
			host: withWorkspace(box.Unit{Files: &box.Files{Project: box.FilesRO}}),
			err:  "the workspace unit's files.project",
		},
		{
			name: "no such profile",
			req:  box.Request{Profile: "big"},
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
				if err := os.WriteFile(filepath.Join(o.Location, name), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.edit != nil {
				tc.edit(&o)
			}
			opts, req, err := Plan(o)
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

func TestHasUnits(t *testing.T) {
	h := box.HostConfig{
		Units: map[string]box.Unit{"workspace": {}, "gh": {Image: "node:24", Command: []string{"gh-mcp"}}},
		Profiles: map[string]box.Profile{
			"default": {Workspace: "workspace", MCP: []string{"gh"}},
			"plain":   {Workspace: "workspace"},
		},
	}
	for _, tc := range []struct {
		name string
		r    box.Request
		want bool
		err  string
	}{
		{name: "the default profile names a unit", r: box.Request{}, want: true},
		{name: "a unit named in the request", r: box.Request{MCP: []string{"gh"}}, want: true},
		{name: "a profile with no units", r: box.Request{Profile: "plain"}, want: false},
		{name: "no such profile", r: box.Request{Profile: "big"}, err: `profile "big"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := HasUnits(h, tc.r)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("HasUnits error = %v, want one naming %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("HasUnits = %v, want %v", got, tc.want)
			}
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

// TestOfferArgs is the command a place runs: the offering's execute with the
// descriptor, the project and the host only when given.
func TestOfferArgs(t *testing.T) {
	place := agentworkspace.Place{}
	placeJSON, err := json.Marshal(place)
	if err != nil {
		t.Fatal(err)
	}
	base := agentworkspace.Made{
		Descriptor: agentworkspace.Descriptor{Kind: "container", Ref: "sha256:abc", Instance: "c1", Root: "/home/me/app"},
		Place:      place,
	}
	withHost := base
	withHost.Descriptor.Host = "box.example"
	for _, tc := range []struct {
		name    string
		made    agentworkspace.Made
		project string
		want    []string
	}{
		{
			name: "no host, no project",
			made: base,
			want: []string{OfferPath, "execute", "--root", "/home/me/app", "--kind", "container", "--ref", "sha256:abc", "--instance", "c1", "--place-json", string(placeJSON), "--observe"},
		},
		{
			name:    "a project",
			made:    base,
			project: "app",
			want:    []string{OfferPath, "execute", "--root", "/home/me/app", "--kind", "container", "--ref", "sha256:abc", "--instance", "c1", "--project", "app", "--place-json", string(placeJSON), "--observe"},
		},
		{
			name:    "a host and a project",
			made:    withHost,
			project: "app",
			want:    []string{OfferPath, "execute", "--root", "/home/me/app", "--kind", "container", "--ref", "sha256:abc", "--instance", "c1", "--host", "box.example", "--project", "app", "--place-json", string(placeJSON), "--observe"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := offerArgs(tc.made, tc.project)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("offerArgs =\n%q\nwant\n%q", got, tc.want)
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
