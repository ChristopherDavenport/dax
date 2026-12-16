package box

// This file is a unit's place statement as the box host makes it: the
// made part of what the place is (agentworkspace RFC 0001 §13), from what
// the box host made the unit with. Nothing here is observed, so each member
// carries the source made, and a secret is named, never valued.

import (
	"fmt"
	"slices"
	"strings"

	workspace "github.com/ChristopherDavenport/agentworkspace"

	"github.com/ChristopherDavenport/dax/internal/boxconfig"
)

// Where is what a unit's place statement is made from on the box host's
// machine: the project's directory as the box mounts it, the user the
// box's processes run as, and, for the workspace unit under the git
// guard, the guard's read-only mounts over the project.
type Where struct {
	Dir      string
	UID, GID int
	Guard    []string
}

// internetOnNote is the note a unit with internet on carries: its reach,
// stated so a session sees what "on" means here.
const internetOnNote = "The internet is reachable only at public addresses on ports 80 and 443, through the box's proxy."

// Place is the made part of s's place statement, as the box host made s
// under w. It is validated, so a statement the box host would send is one
// dax execute accepts. An error names a unit whose settings do not make
// a valid statement.
func PlaceOf(s Settings, w Where) (workspace.Place, error) {
	made := workspace.SourceMade
	var p workspace.Place
	if r, ok := placeRuntime(s.Runtime); ok {
		p.Isolation = &workspace.Isolation{Source: made, Runtime: r, User: fmt.Sprintf("%d:%d", w.UID, w.GID)}
	}
	switch s.Rules.Internet {
	case InternetAllow:
		p.Network = &workspace.Network{Source: made, Mode: workspace.NetworkAllow, Hosts: slices.Clone(s.Rules.Allow)}
	case InternetOn:
		p.Network = &workspace.Network{Source: made, Mode: workspace.NetworkAllow, Hosts: []string{"*"}}
		p.Notes = append(p.Notes, workspace.Note{Source: made, Text: internetOnNote})
	default:
		p.Network = &workspace.Network{Source: made, Mode: workspace.NetworkNone}
	}

	// The mounts the container is made with, in the order docker makes
	// them: the project, the guard over it, the state directory, then the
	// tmpfs a container always has.
	files := &workspace.Files{Source: made}
	if s.Files.Project != "" {
		access := workspace.AccessRW
		if s.Files.Project == FilesRO {
			access = workspace.AccessRO
		}
		files.Mounts = append(files.Mounts, workspace.Mount{Path: w.Dir, Access: access, Role: workspace.RoleProject})
	}
	for _, g := range w.Guard {
		files.Mounts = append(files.Mounts, workspace.Mount{Path: g, Access: workspace.AccessRO, Role: workspace.RoleProject})
	}
	if s.Files.State != "" {
		files.Mounts = append(files.Mounts, workspace.Mount{Path: StatePath, Access: workspace.AccessRW, Role: workspace.RoleState})
	}
	files.Mounts = append(files.Mounts,
		workspace.Mount{Path: "/tmp", Access: workspace.AccessRW, Role: workspace.RoleTmp},
		workspace.Mount{Path: Home, Access: workspace.AccessRW, Role: workspace.RoleTmp},
	)
	p.Files = files

	if names := sortedNames(s.Secrets); len(names) > 0 {
		p.Secrets = &workspace.Secrets{Source: made, Names: names}
	}

	mem, err := boxconfig.ParseSize(s.Memory)
	if err != nil {
		return workspace.Place{}, fmt.Errorf("unit %s: its place statement: memory: %w", s.Unit, err)
	}
	p.Limits = &workspace.Limits{Source: made, CPUs: s.CPUs, MemoryBytes: mem, PIDs: int(s.Pids)}

	if err := p.Validate(); err != nil {
		return workspace.Place{}, fmt.Errorf("unit %s: its place statement: %w", s.Unit, err)
	}
	return p, nil
}

// placeRuntime is the place's isolation runtime for a docker runtime
// name: runsc (and runsc-*), kata (and io.containerd.kata.*), runc (also
// io.containerd.runc.v2, and the empty name docker runs by default). Any
// other name has no runtime in the statement's vocabulary, so the
// statement leaves its isolation out, which says nothing about it.
func placeRuntime(docker string) (workspace.Runtime, bool) {
	switch {
	case docker == "", docker == "runc", docker == "io.containerd.runc.v2":
		return workspace.RuntimeRunc, true
	case strings.HasPrefix(docker, "runsc"), strings.HasPrefix(docker, "io.containerd.runsc"):
		return workspace.RuntimeRunsc, true
	case strings.HasPrefix(docker, "kata"), strings.HasPrefix(docker, "io.containerd.kata"):
		return workspace.RuntimeKata, true
	}
	return "", false
}
