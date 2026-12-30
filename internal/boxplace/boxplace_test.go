package boxplace

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/dax/internal/boxconfig"
	"github.com/ChristopherDavenport/workspace-mcp/command"
)

const testDax = "/usr/local/bin/dax"

// options is a session over a fresh directory, under the built-in box host,
// for a test to vary.
func options(t *testing.T) Options {
	return Options{Mode: agentworkspace.ModeClone, Location: t.TempDir(), Dax: testDax}
}

// configOf is the box server's config of a session under h.
func configOf(t *testing.T, h boxconfig.HostConfig) command.BoxConfig {
	t.Helper()
	o := options(t)
	o.Host = h
	b, _, err := serverOptions(o, ServerSettings{Name: "dax", Version: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	return b.Config
}

// The box host config and the session's request are the box server's options.
func TestServerOptions(t *testing.T) {
	// withWorkspace is a host config whose profile's workspace unit is u.
	withWorkspace := func(u boxconfig.Unit) boxconfig.HostConfig {
		return boxconfig.HostConfig{Units: map[string]boxconfig.Unit{"workspace": u}}
	}
	allowHosts := []string{"proxy.golang.org", "*.githubusercontent.com"}
	// limits are a config's, in the maker's type.
	limits := func(c command.BoxConfig) agentworkspace.MakeLimits {
		return agentworkspace.MakeLimits{CPUs: c.Limits.CPUs, MemoryBytes: c.Limits.MemoryBytes, PIDs: c.Limits.PIDs}
	}
	network := func(internet string, hosts ...string) func(*testing.T, command.BoxServerOptions) {
		return func(t *testing.T, b command.BoxServerOptions) {
			if n := b.Config.Network; n.Internet != internet || !slices.Equal(n.Allow, hosts) {
				t.Errorf("Network = %+v, want %s %q", n, internet, hosts)
			}
		}
	}
	for _, tc := range []struct {
		name  string
		host  boxconfig.HostConfig
		req   boxconfig.Request
		edit  func(*Options)
		err   string
		check func(t *testing.T, b command.BoxServerOptions)
	}{
		{
			name: "the built-in unit",
			check: func(t *testing.T, b command.BoxServerOptions) {
				c := b.Config
				if c.Image != boxconfig.DefaultImage || c.Runtime != boxconfig.DefaultRuntime {
					t.Errorf("image %q runtime %q, want the built-in %q and %q", c.Image, c.Runtime, boxconfig.DefaultImage, boxconfig.DefaultRuntime)
				}
				if want := (agentworkspace.MakeLimits{CPUs: 2, MemoryBytes: 4 << 30, PIDs: 512}); limits(c) != want {
					t.Errorf("Limits = %+v, want %+v", c.Limits, want)
				}
				if b.MaxLimits != (agentworkspace.MakeLimits{}) || b.MaxPlaces != 64 || b.Self != testDax || c.Allow.RW || c.Allow.Persistent || c.Allow.Groups || c.FetchAllow != nil || c.StateDir != placeStateDir(Options{}) {
					t.Errorf("options %+v", b)
				}
				network(boxconfig.InternetOff)(t, b)
			},
		},
		{name: "internet allow", host: withWorkspace(boxconfig.Unit{Allow: allowHosts, Exfiltration: boxconfig.ExfiltrationAccepted}), check: network("allow", allowHosts...)},
		{name: "internet on", host: withWorkspace(boxconfig.Unit{Internet: boxconfig.InternetOn, Exfiltration: boxconfig.ExfiltrationAccepted}), check: network("on")},
		{
			name: "a tightening to off", host: withWorkspace(boxconfig.Unit{Allow: allowHosts, Exfiltration: boxconfig.ExfiltrationAccepted}),
			req: boxconfig.Request{Tighten: boxconfig.Tighten{Internet: boxconfig.InternetOff}}, check: network("off"),
		},
		{
			name: "a tightening to fewer hosts", host: withWorkspace(boxconfig.Unit{Allow: allowHosts, Exfiltration: boxconfig.ExfiltrationAccepted}),
			req: boxconfig.Request{Tighten: boxconfig.Tighten{Allow: allowHosts[1:]}}, check: network("allow", allowHosts[1:]...),
		},
		{
			name: "limits converted, the host's as the ceilings",
			host: boxconfig.HostConfig{
				Limits: boxconfig.Limits{Memory: "8g", CPUs: 4, Pids: 1024},
				Units:  map[string]boxconfig.Unit{"workspace": {Memory: "2g", CPUs: 1, Pids: 64}},
			},
			check: func(t *testing.T, b command.BoxServerOptions) {
				if want := (agentworkspace.MakeLimits{CPUs: 1, MemoryBytes: 2 << 30, PIDs: 64}); limits(b.Config) != want {
					t.Errorf("Limits = %+v, want %+v", b.Config.Limits, want)
				}
				if want := (agentworkspace.MakeLimits{CPUs: 4, MemoryBytes: 8 << 30, PIDs: 1024}); b.MaxLimits != want {
					t.Errorf("MaxLimits = %+v, want %+v", b.MaxLimits, want)
				}
			},
		},
		{
			name: "tightened limits carried through",
			req:  boxconfig.Request{Tighten: boxconfig.Tighten{Memory: "512m", CPUs: 1, Pids: 64}},
			check: func(t *testing.T, b command.BoxServerOptions) {
				if want := (agentworkspace.MakeLimits{CPUs: 1, MemoryBytes: 512 << 20, PIDs: 64}); limits(b.Config) != want {
					t.Errorf("Limits = %+v, want %+v", b.Config.Limits, want)
				}
			},
		},
		{name: "a tightening that widens memory is refused", req: boxconfig.Request{Tighten: boxconfig.Tighten{Memory: "8g"}}, err: "tighten.memory 8g is more than profile"},
		{name: "a unit's bad memory", host: withWorkspace(boxconfig.Unit{Memory: "lots"}), err: `memory "lots"`},
		{name: "the host's bad memory", host: boxconfig.HostConfig{Limits: boxconfig.Limits{Memory: "1t"}}, err: `memory "1t"`},
		{
			name: "runtime from the unit", host: withWorkspace(boxconfig.Unit{Runtime: "io.containerd.kata.v2"}),
			check: func(t *testing.T, b command.BoxServerOptions) {
				if b.Config.Runtime != "io.containerd.kata.v2" {
					t.Errorf("Runtime = %q, want the unit's", b.Config.Runtime)
				}
			},
		},
		{
			name: "runtime from the host", host: boxconfig.HostConfig{Runtime: "kata"},
			check: func(t *testing.T, b command.BoxServerOptions) {
				if b.Config.Runtime != "kata" {
					t.Errorf("Runtime = %q, want the host's", b.Config.Runtime)
				}
			},
		},
		{
			name: "what a make may choose, where it starts, and its bounds",
			host: boxconfig.HostConfig{Groups: true, FetchAllow: map[string][]string{"go": {"storage.example.com"}}, CheckKeptRuns: 3, CheckClipBytes: 1024, PeersMax: 5},
			edit: func(o *Options) { o.Mode, o.Persistent, o.Workdir = agentworkspace.ModeRW, true, "src" },
			check: func(t *testing.T, b command.BoxServerOptions) {
				c := b.Config
				if !c.Allow.RW || !c.Allow.Persistent || !c.Allow.Groups || b.Workdir != "src" || b.MaxRead != 4096 {
					t.Errorf("Allow %+v, Workdir %q, MaxRead %d", c.Allow, b.Workdir, b.MaxRead)
				}
				if c.CheckKeptRuns != 3 || c.CheckClipBytes != 1024 || c.PeersMax != 5 || !reflect.DeepEqual(c.FetchAllow, map[string][]string{"go": {"storage.example.com"}}) {
					t.Errorf("config %+v", c)
				}
			},
		},
		{
			// The box derives checks only for a place that starts at its location.
			name: "a workdir of dot is none", edit: func(o *Options) { o.Workdir = "." },
			check: func(t *testing.T, b command.BoxServerOptions) {
				if b.Workdir != "" {
					t.Errorf("Workdir = %q", b.Workdir)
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
		{name: "a workspace's secrets are refused", host: withWorkspace(boxconfig.Unit{Kind: boxconfig.KindWorkspace, Secrets: map[string]string{"T": "env:T"}}), err: "units.workspace.secrets: a place is given no secrets"},
		{name: "a workspace's command is refused", host: withWorkspace(boxconfig.Unit{Kind: boxconfig.KindWorkspace, Command: []string{"x"}}), err: "units.workspace.command: a workspace unit runs"},
		{
			name: "a build's tag is the image", host: withWorkspace(boxconfig.Unit{Build: &boxconfig.Build{Base: boxconfig.DefaultImage, Run: []string{"go version"}}}),
			check: func(t *testing.T, b command.BoxServerOptions) {
				build := boxconfig.Build{Base: boxconfig.DefaultImage, Run: []string{"go version"}}
				if b.Config.Image != build.Tag("workspace") {
					t.Errorf("image %q, want the build's tag %q", b.Config.Image, build.Tag("workspace"))
				}
			},
		},
		{name: "a state directory is refused", host: withWorkspace(boxconfig.Unit{Files: &boxconfig.Files{Project: boxconfig.FilesRW, State: boxconfig.FilesRW}}), err: "units.workspace.files.state: a place has no state directory"},
		{name: "a read-only project is refused", host: withWorkspace(boxconfig.Unit{Files: &boxconfig.Files{Project: boxconfig.FilesRO}}), err: `units.workspace.files.project "ro": a place mounts`},
		{name: "no such profile", req: boxconfig.Request{Profile: "big"}, err: `profile "big"`},
		{name: "a language with no server", host: boxconfig.HostConfig{LanguageServers: []string{"cobol"}}, err: `profile "default": language_servers: `},
		{name: "an ecosystem with no checks", host: boxconfig.HostConfig{EcosystemChecks: boxconfig.NewEcosystemChecks("cobol")}, err: `profile "default": ecosystem_checks: `},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := options(t)
			o.Host, o.Request = tc.host, tc.req
			if tc.edit != nil {
				tc.edit(&o)
			}
			b, _, err := serverOptions(o, ServerSettings{Name: "dax", Version: "v1", MaxReadBytes: 4096})
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("error = %v, want one naming %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			tc.check(t, b)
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
