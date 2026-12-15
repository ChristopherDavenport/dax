package agent

import (
	"strings"
	"testing"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/dax/internal/config"
)

// A unit whose strings name a sandboxed runtime its place does not map (a
// sysbox runtime, with no isolation in the place) asks as without it, and
// the session says so once.
func TestBoxConfineWarnsOnceForAnUnmappedRuntime(t *testing.T) {
	box := editFiles(strings.Replace(filesHead, `"runtime":"runsc"`, `"runtime":"sysbox-runc"`, 1))
	box = strings.Replace(box,
		`"place":{"isolation":{"source":"made","runtime":"runsc"},"network":{"source":"made","mode":"none"},"files":{"source":"made","mounts":[{"path":"/project"`,
		`"place":{"network":{"source":"made","mode":"none"},"files":{"source":"made","mounts":[{"path":"/project"`, 1)
	var got syncBuffer
	restore := CaptureWarnings(&got)
	s := confineSession(t, box, config.ConfineUnits, nil)
	restore()
	if v := would(t, s, "", "mcp__files__read_file", `{}`); v != ask {
		t.Errorf("files is %v, want ask as without box.confine", v)
	}
	const warning = "dax: box.confine: unit files runs under sysbox-runc, which its place statement does not name as runsc or kata, so its tools ask as without it\n"
	if n := strings.Count(got.String(), warning); n != 1 {
		t.Errorf("warned %d times, want once: %q", n, got.String())
	}
}

// A tmp mount keeps a unit contained only apart from the project and the
// read-write mounts: not "/", not the project's path, under it or above it,
// and not above a read-write mount. With no project mount, the rest applies.
func TestContainedTmpMounts(t *testing.T) {
	project := workspace.Mount{Path: "/src", Access: workspace.AccessRO, Role: workspace.RoleProject}
	state := workspace.Mount{Path: "/state", Access: workspace.AccessRW, Role: workspace.RoleState}
	tmp := func(p string) workspace.Mount {
		return workspace.Mount{Path: p, Access: workspace.AccessRW, Role: workspace.RoleTmp}
	}
	for _, tc := range []struct {
		name   string
		mounts []workspace.Mount
		want   bool
	}{
		{"apart from the project and the state", []workspace.Mount{project, state, tmp("/scratch")}, true},
		{"the project's path", []workspace.Mount{project, state, tmp("/src")}, false},
		{"under the project", []workspace.Mount{project, state, tmp("/src/cache")}, false},
		{"above the project", []workspace.Mount{project, state, tmp("/")}, false},
		{"above the project's parent", []workspace.Mount{{Path: "/src/app", Access: workspace.AccessRO, Role: workspace.RoleProject}, tmp("/src")}, false},
		{"at the state directory", []workspace.Mount{project, state, tmp("/state")}, false},
		{"above a read-write mount with no project", []workspace.Mount{state, tmp("/")}, false},
		{"above a read-write mount", []workspace.Mount{{Path: "/var/lib/dax", Access: workspace.AccessRW, Role: workspace.RoleState}, tmp("/var")}, false},
		{"no project, apart", []workspace.Mount{state, tmp("/scratch")}, true},
	} {
		e := boxEnvelope{Files: "project ro, state rw", Place: &workspace.Place{Files: &workspace.Files{Source: workspace.SourceMade, Mounts: tc.mounts}}}
		if got := e.contained(); got != tc.want {
			t.Errorf("%s: contained = %v, want %v", tc.name, got, tc.want)
		}
	}
}
