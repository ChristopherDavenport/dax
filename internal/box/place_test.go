package box

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	workspace "github.com/ChristopherDavenport/agentworkspace"
)

// TestSettingsPlace is each unit's made place statement: every member
// made, valid by Validate, and no secret's value or reference in it.
func TestSettingsPlace(t *testing.T) {
	const made = workspace.SourceMade
	const dir = "/home/me/src/app"
	where := Where{Dir: dir, UID: 1000, GID: 1000}
	tmp := workspace.Mount{Path: "/tmp", Access: workspace.AccessRW, Role: workspace.RoleTmp}
	home := workspace.Mount{Path: Home, Access: workspace.AccessRW, Role: workspace.RoleTmp}
	project := workspace.Mount{Path: dir, Access: workspace.AccessRW, Role: workspace.RoleProject}
	h := HostConfig{}
	ws := h.filled(DefaultUnit, Unit{})
	mcp := h.filled("gh", Unit{Image: "node:24", Command: []string{"gh"}, Allow: []string{"api.github.com"}, Secrets: map[string]string{"GITHUB_TOKEN": "env:GH_SECRET_SOURCE"}})
	wsCPUs := &workspace.Limits{Source: made, CPUs: 2, MemoryBytes: 4 << 30, PIDs: 512}
	noNetwork := &workspace.Network{Source: made, Mode: workspace.NetworkNone}
	runsc := &workspace.Isolation{Source: made, Runtime: workspace.RuntimeRunsc, User: "1000:1000"}

	for _, tc := range []struct {
		name string
		s    Settings
		w    Where
		want workspace.Place
		err  string
	}{
		{
			name: "the workspace unit: the project rw, tmp, no internet",
			s:    ws, w: where,
			want: workspace.Place{
				Isolation: runsc,
				Network:   noNetwork,
				Files:     &workspace.Files{Source: made, Mounts: []workspace.Mount{project, tmp, home}},
				Limits:    wsCPUs,
			},
		},
		{
			name: "the guard's mounts, read-only, over the project",
			s:    ws,
			w:    Where{Dir: dir, UID: 1000, GID: 1000, Guard: []string{dir + "/.git", dir + "/.husky"}},
			want: workspace.Place{
				Isolation: runsc,
				Network:   noNetwork,
				Files: &workspace.Files{Source: made, Mounts: []workspace.Mount{
					project,
					{Path: dir + "/.git", Access: workspace.AccessRO, Role: workspace.RoleProject},
					{Path: dir + "/.husky", Access: workspace.AccessRO, Role: workspace.RoleProject},
					tmp, home,
				}},
				Limits: wsCPUs,
			},
		},
		{
			name: "a state directory, rw, at /state",
			s:    func() Settings { s := ws; s.Files.State = FilesRW; return s }(),
			w:    where,
			want: workspace.Place{
				Isolation: runsc,
				Network:   noNetwork,
				Files: &workspace.Files{Source: made, Mounts: []workspace.Mount{
					project,
					{Path: StatePath, Access: workspace.AccessRW, Role: workspace.RoleState},
					tmp, home,
				}},
				Limits: wsCPUs,
			},
		},
		{
			name: "a read-only project",
			s:    func() Settings { s := ws; s.Files.Project = FilesRO; return s }(),
			w:    where,
			want: workspace.Place{
				Isolation: runsc,
				Network:   noNetwork,
				Files: &workspace.Files{Source: made, Mounts: []workspace.Mount{
					{Path: dir, Access: workspace.AccessRO, Role: workspace.RoleProject},
					tmp, home,
				}},
				Limits: wsCPUs,
			},
		},
		{
			name: "an MCP unit: allow its hosts, no project, its secret named and its limits",
			s:    mcp,
			w:    where,
			want: workspace.Place{
				Isolation: runsc,
				Network:   &workspace.Network{Source: made, Mode: workspace.NetworkAllow, Hosts: []string{"api.github.com"}},
				Files:     &workspace.Files{Source: made, Mounts: []workspace.Mount{tmp, home}},
				Secrets:   &workspace.Secrets{Source: made, Names: []string{"GITHUB_TOKEN"}},
				Limits:    &workspace.Limits{Source: made, CPUs: 1, MemoryBytes: 1 << 30, PIDs: 256},
			},
		},
		{
			name: "internet on: any public host, and the note saying how far",
			s:    func() Settings { s := ws; s.Rules = Rules{Internet: InternetOn}; return s }(),
			w:    where,
			want: workspace.Place{
				Isolation: runsc,
				Network:   &workspace.Network{Source: made, Mode: workspace.NetworkAllow, Hosts: []string{"*"}},
				Notes:     []workspace.Note{{Source: made, Text: internetOnNote}},
				Files:     &workspace.Files{Source: made, Mounts: []workspace.Mount{project, tmp, home}},
				Limits:    wsCPUs,
			},
		},
		{
			name: "an unmapped runtime says nothing of isolation",
			s:    func() Settings { s := ws; s.Runtime = "nvidia"; return s }(),
			w:    where,
			want: workspace.Place{
				Network: noNetwork,
				Files:   &workspace.Files{Source: made, Mounts: []workspace.Mount{project, tmp, home}},
				Limits:  wsCPUs,
			},
		},
		{
			name: "a memory the statement cannot count",
			s:    func() Settings { s := ws; s.Memory = "lots"; return s }(),
			w:    where,
			err:  "memory",
		},
		{
			name: "a project directory that is not clean",
			s:    ws,
			w:    Where{Dir: "/home/me/../me/app", UID: 1000, GID: 1000},
			err:  "not absolute and clean",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := tc.s.Place(tc.w)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("Place error = %v, want one naming %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Place: %v", err)
			}
			if err := p.Validate(); err != nil {
				t.Fatalf("Validate: %v", err)
			}
			if !reflect.DeepEqual(p, tc.want) {
				t.Errorf("Place =\n%+v\nwant\n%+v", p, tc.want)
			}
			data, _ := json.Marshal(p)
			if strings.Contains(string(data), "GH_SECRET_SOURCE") || strings.Contains(string(data), "env:") {
				t.Errorf("the place statement holds a secret's reference or value: %s", data)
			}
		})
	}
}

// TestPlaceRuntime is the isolation runtime of each docker runtime name;
// a name with none in the statement's vocabulary is not ok.
func TestPlaceRuntime(t *testing.T) {
	for _, tc := range []struct {
		docker string
		want   workspace.Runtime
		ok     bool
	}{
		{"", workspace.RuntimeRunc, true},
		{"runc", workspace.RuntimeRunc, true},
		{"io.containerd.runc.v2", workspace.RuntimeRunc, true},
		{"runsc", workspace.RuntimeRunsc, true},
		{"runsc-kvm", workspace.RuntimeRunsc, true},
		{"kata", workspace.RuntimeKata, true},
		{"io.containerd.kata.v2", workspace.RuntimeKata, true},
		{"nvidia", "", false},
	} {
		got, ok := placeRuntime(tc.docker)
		if got != tc.want || ok != tc.ok {
			t.Errorf("placeRuntime(%q) = %q, %v; want %q, %v", tc.docker, got, ok, tc.want, tc.ok)
		}
	}
}
