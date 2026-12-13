package box

import (
	"strings"
	"testing"
)

// TestGrantProject is the files grant rule: each unit declaration against
// the session's ask, under each lifetime.
func TestGrantProject(t *testing.T) {
	for _, tc := range []struct {
		name     string
		declared string // the workspace unit's files.project, "" when none
		asked    string // the session's files
		lifetime string // the box's lifetime, already decided
		want     string // the granted project, when no error
		err      string // what the refusal names, "" for none
	}{
		{name: "no project declared, no ask, process", lifetime: LifetimeProcess, want: FilesClone},
		{name: "no project declared, no ask, kept: the default clone is rw", lifetime: LifetimeKept, want: FilesRW},
		{name: "no project declared, clone asked, process", asked: FilesClone, lifetime: LifetimeProcess, want: FilesClone},
		{name: "no project declared, clone asked, kept", asked: FilesClone, lifetime: LifetimeKept, err: `files "clone": a kept box edits the project in place; clones need lifetime process`},
		{name: "no project declared, rw asked, process", asked: FilesRW, lifetime: LifetimeProcess, want: FilesRW},
		{name: "no project declared, rw asked, kept", asked: FilesRW, lifetime: LifetimeKept, want: FilesRW},
		{name: "no project declared, a bad ask", asked: "all", lifetime: LifetimeProcess, err: `files "all": want clone or rw`},
		{name: "rw declared, no ask, process", declared: FilesRW, lifetime: LifetimeProcess, want: FilesRW},
		{name: "rw declared, no ask, kept", declared: FilesRW, lifetime: LifetimeKept, want: FilesRW},
		{name: "rw declared, clone asked, process: narrowed", declared: FilesRW, asked: FilesClone, lifetime: LifetimeProcess, want: FilesClone},
		{name: "rw declared, clone asked, kept", declared: FilesRW, asked: FilesClone, lifetime: LifetimeKept, err: `files "clone": a kept box edits the project in place`},
		{name: "rw declared, rw asked, kept", declared: FilesRW, asked: FilesRW, lifetime: LifetimeKept, want: FilesRW},
		{name: "rw declared, a bad ask", declared: FilesRW, asked: "ro", lifetime: LifetimeProcess, err: `files "ro": want clone or rw`},
		{name: "clone declared, no ask, process", declared: FilesClone, lifetime: LifetimeProcess, want: FilesClone},
		{name: "clone declared, no ask, kept", declared: FilesClone, lifetime: LifetimeKept, err: `files "clone": a kept box edits the project in place`},
		{name: "clone declared, clone asked, process", declared: FilesClone, asked: FilesClone, lifetime: LifetimeProcess, want: FilesClone},
		{name: "clone declared, rw asked, process", declared: FilesClone, asked: FilesRW, lifetime: LifetimeProcess, err: `files "rw": profile default's workspace unit ws edits clones only`},
		{name: "clone declared, rw asked, kept", declared: FilesClone, asked: FilesRW, lifetime: LifetimeKept, err: `files "rw": profile default's workspace unit ws edits clones only`},
		{name: "ro declared", declared: FilesRO, lifetime: LifetimeProcess, err: "a workspace unit has rw or clone"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := grantProject("default", "ws", tc.declared, tc.asked, tc.lifetime)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("grantProject error = %v, want one naming %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("grantProject: %v", err)
			}
			if got != tc.want {
				t.Errorf("grantProject = %s, want %s", got, tc.want)
			}
		})
	}
}

// TestResolveFiles is the grant through Resolve: the workspace box's project
// as Resolved records it, for the config and the ask.
func TestResolveFiles(t *testing.T) {
	for _, tc := range []struct {
		name string
		h    HostConfig
		r    Request
		want string // Resolved.Workspace.Files.Project, when no error
		err  string
	}{
		{name: "the built-in unit, no ask, is a clone under process", want: FilesClone},
		{name: "the built-in unit, kept, is rw", r: Request{Lifetime: LifetimeKept}, want: FilesRW},
		{name: "the built-in unit, rw asked", r: Request{Files: FilesRW}, want: FilesRW},
		{name: "the built-in unit, clone asked under kept", r: Request{Files: FilesClone, Lifetime: LifetimeKept}, err: `files "clone": a kept box edits the project in place`},
		{name: "a bad ask", r: Request{Files: "all"}, err: `files "all": want clone or rw`},
		{
			name: "a unit that declares rw, clone asked",
			h:    HostConfig{Units: map[string]Unit{"ws": {Files: &Files{Project: FilesRW}}}, DefaultProfile: "default", Profiles: map[string]Profile{"default": {Workspace: "ws"}}},
			r:    Request{Files: FilesClone},
			want: FilesClone,
		},
		{
			name: "a unit that declares clone, rw asked",
			h:    HostConfig{Units: map[string]Unit{"ws": {Files: &Files{Project: FilesClone}}}, DefaultProfile: "default", Profiles: map[string]Profile{"default": {Workspace: "ws"}}},
			r:    Request{Files: FilesRW},
			err:  `files "rw": profile default's workspace unit ws edits clones only`,
		},
		{
			name: "a unit that declares no project, kept, is rw",
			h:    HostConfig{Units: map[string]Unit{"ws": {Lifetime: LifetimeKept, Files: &Files{State: FilesRW}}}, DefaultProfile: "default", Profiles: map[string]Profile{"default": {Workspace: "ws"}}},
			want: FilesRW,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.h.Resolve(tc.r)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("Resolve error = %v, want one naming %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			if got.Workspace.Files.Project != tc.want {
				t.Errorf("the workspace's project = %s, want %s", got.Workspace.Files.Project, tc.want)
			}
		})
	}
}

// TestCheckUnitClone is clone in a unit's files: accepted for a workspace
// unit, refused for an MCP unit, and counted as rw by the internet rule.
func TestCheckUnitClone(t *testing.T) {
	project := func(mode string) *Files { return &Files{Project: mode} }
	for _, tc := range []struct {
		name string
		unit string
		u    Unit
		err  string
	}{
		{name: "a workspace clone", unit: "workspace", u: Unit{Files: project(FilesClone)}},
		{name: "a workspace clone with state", unit: "workspace", u: Unit{Files: &Files{Project: FilesClone, State: FilesRW}}},
		{name: "a workspace with no files", unit: "workspace", u: Unit{}},
		{name: "a workspace clone and the internet, accepted", unit: "workspace", u: Unit{Allow: []string{"proxy.golang.org"}, Files: project(FilesClone), Exfiltration: ExfiltrationAccepted}},
		{name: "a workspace clone and the internet", unit: "workspace", u: Unit{Allow: []string{"proxy.golang.org"}, Files: project(FilesClone)}, err: "(rule 2)"},
		{name: "an MCP clone", unit: "x", u: Unit{Image: "node:24", Command: []string{"x"}, Files: project(FilesClone)}, err: "an MCP unit's project is ro or rw"},
		{name: "a workspace read-only", unit: "workspace", u: Unit{Files: project(FilesRO)}, err: "a workspace unit has the project rw or clone"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := HostConfig{Units: map[string]Unit{tc.unit: tc.u}}.Check()
			if tc.err == "" {
				if err != nil {
					t.Fatalf("Check: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("Check error = %v, want one naming %q", err, tc.err)
			}
		})
	}
}
