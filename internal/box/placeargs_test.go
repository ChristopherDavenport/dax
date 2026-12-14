package box

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	workspace "github.com/ChristopherDavenport/agentworkspace"
)

// argMount is one mount docker's arguments make: where it is in the
// container, and how it may be used.
type argMount struct {
	Path   string
	Access workspace.MountAccess
}

// argMounts are the mounts in docker's arguments: each -v's target, read-only
// with a :ro suffix and read-write otherwise, and each --tmpfs's target,
// which is read-write. The harness binary (Binary) is not a mount the place
// lists, so it is left out here and checkMounts asserts the place does not
// list it. The place describes what the box's files, state and tmpfs are;
// dax, mounted read-only for the box host to run `dax execute`, is the
// harness that runs the box, not something the box's tools act on.
func argMounts(args []string) ([]argMount, error) {
	var ms []argMount
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-v":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("-v with no value")
			}
			parts := strings.Split(args[i+1], ":")
			if len(parts) < 2 || len(parts) > 3 || (len(parts) == 3 && parts[2] != "ro") {
				return nil, fmt.Errorf("-v %q: want src:dst or src:dst:ro", args[i+1])
			}
			if parts[1] == Binary {
				continue
			}
			access := workspace.AccessRW
			if len(parts) == 3 {
				access = workspace.AccessRO
			}
			ms = append(ms, argMount{Path: parts[1], Access: access})
		case "--tmpfs":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--tmpfs with no value")
			}
			dst, _, _ := strings.Cut(args[i+1], ":")
			ms = append(ms, argMount{Path: dst, Access: workspace.AccessRW})
		}
	}
	return ms, nil
}

// checkMounts is an error unless the place and the arguments mount the
// same targets with the same access, each to the other: every mount in
// the arguments is in the place, every mount in the place is in the
// arguments, and the place does not list the harness binary.
func checkMounts(args []string, p workspace.Place) error {
	ms, err := argMounts(args)
	if err != nil {
		return err
	}
	var placed []argMount
	if p.Files != nil {
		for _, m := range p.Files.Mounts {
			placed = append(placed, argMount{Path: m.Path, Access: m.Access})
		}
	}
	find := func(list []argMount, path string) (argMount, bool) {
		for _, m := range list {
			if m.Path == path {
				return m, true
			}
		}
		return argMount{}, false
	}
	if _, ok := find(placed, Binary); ok {
		return fmt.Errorf("the place lists the harness binary %s, which is not a place mount", Binary)
	}
	for _, m := range ms {
		pm, ok := find(placed, m.Path)
		if !ok {
			return fmt.Errorf("the arguments mount %s (%s), which the place does not list", m.Path, m.Access)
		}
		if pm.Access != m.Access {
			return fmt.Errorf("%s: the arguments mount it %s, the place says %s", m.Path, m.Access, pm.Access)
		}
	}
	for _, m := range placed {
		if _, ok := find(ms, m.Path); !ok {
			return fmt.Errorf("the place lists %s (%s), which the arguments do not mount", m.Path, m.Access)
		}
	}
	return nil
}

// TestPlaceArgsMounts ties a unit's place statement to the arguments that
// make its container: the mounts docker is given are the mounts the place
// states, with the same access, for the workspace (RunArgs) and for an MCP
// unit (UnitRunArgs).
func TestPlaceArgsMounts(t *testing.T) {
	const dir = "/home/me/src/app"
	h := HostConfig{}
	guard := []string{dir + "/.git", dir + "/.husky"}
	for _, tc := range []struct {
		name  string
		s     Settings
		guard []string
		unit  bool // an MCP unit, made by UnitRunArgs
	}{
		{
			name:  "the workspace: project rw, state rw, the git guard over the project",
			s:     h.filled(DefaultUnit, Unit{Files: &Files{Project: FilesRW, State: FilesRW}}),
			guard: guard,
		},
		{
			name: "the workspace: project rw, no state, no guard",
			s:    h.filled(DefaultUnit, Unit{}),
		},
		{
			name: "an MCP unit: project ro and state rw",
			s:    h.filled("gh", Unit{Image: "node:24", Command: []string{"gh"}, Files: &Files{Project: FilesRO, State: FilesRW}}),
			unit: true,
		},
		{
			name: "an MCP unit: project rw",
			s:    h.filled("gh", Unit{Image: "node:24", Command: []string{"gh"}, Files: &Files{Project: FilesRW}}),
			unit: true,
		},
		{
			name: "an MCP unit: no files",
			s:    h.filled("gh", Unit{Image: "node:24", Command: []string{"gh"}}),
			unit: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The Spec the box host makes from these settings: the same
			// values, the same project directory and the same user.
			spec := testSpec(t)
			spec.Dir = dir
			spec.Image, spec.Unit, spec.Rules, spec.Files, spec.Secrets = tc.s.Image, tc.s.Unit, tc.s.Rules, tc.s.Files, tc.s.Secrets
			spec.Runtime, spec.Memory, spec.CPUs, spec.Pids = tc.s.Runtime, tc.s.Memory, tc.s.CPUs, tc.s.Pids
			spec.Guard, spec.GuardMounts = len(tc.guard) > 0, tc.guard
			stateDir := ""
			if tc.s.Files.State != "" {
				stateDir = "/data/dax-app-12345678/state"
			}

			var args []string
			if tc.unit {
				spec.Of = spec.Name
				spec.Name = UnitName(spec.Of, spec.Unit)
				args = UnitRunArgs(spec, "172.31.0.2", stateDir)
				if strings.Contains(strings.Join(args, " "), Binary) {
					t.Errorf("an MCP unit's arguments mount dax at %s; it has none", Binary)
				}
			} else {
				args = RunArgs(spec, "bin-label", "172.30.0.2", stateDir)
				if !slices.Contains(args, spec.Binary+":"+Binary+":ro") {
					t.Errorf("the workspace's arguments lack the harness mount %s:%s:ro", spec.Binary, Binary)
				}
			}

			p, err := tc.s.Place(Where{Dir: dir, UID: spec.UID, GID: spec.GID, Guard: tc.guard})
			if err != nil {
				t.Fatalf("Place: %v", err)
			}
			if err := checkMounts(args, p); err != nil {
				t.Errorf("place and arguments disagree: %v\narguments: %q\nplace mounts: %+v", err, args, p.Files)
			}
		})
	}
}
