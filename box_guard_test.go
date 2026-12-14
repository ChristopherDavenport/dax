package dax

import (
	"slices"
	"testing"

	"github.com/ChristopherDavenport/dax/internal/box"
)

// A box's read-write unit is held by the box's git guard, with the paths
// the box found: the same mounts, found once. A read-only unit, a unit with
// no project and an unguarded box give it nothing.
func TestUnitSpecHoldsAReadWriteUnitAsTheBoxIsHeld(t *testing.T) {
	const dir = "/home/me/src/app"
	guarded := box.Box{Name: "dax-app-12345678", Dir: dir, Guard: box.GuardOn, GuardMounts: []string{dir + "/.git", dir + "/sub/.git"}}
	rw := box.Settings{Unit: "gh", Files: box.Files{Project: box.FilesRW}}
	for _, tc := range []struct {
		name   string
		b      box.Box
		u      box.Settings
		guard  bool
		mounts []string
	}{
		{name: "a read-write unit of a guarded box", b: guarded, u: rw, guard: true, mounts: guarded.GuardMounts},
		{name: "a read-write unit of a guarded project that is no repository", b: box.Box{Name: guarded.Name, Dir: dir, Guard: box.GuardNotRepo}, u: rw, guard: true},
		{name: "a read-only unit", b: guarded, u: box.Settings{Unit: "lint", Files: box.Files{Project: box.FilesRO}}},
		{name: "a unit with no project", b: guarded, u: box.Settings{Unit: "net"}},
		{name: "a read-write unit of an unguarded box", b: box.Box{Name: guarded.Name, Dir: dir}, u: rw},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec, err := unitSpec(tc.b, box.Resolved{}, tc.u)
			if err != nil {
				t.Fatal(err)
			}
			if spec.Guard != tc.guard {
				t.Fatalf("unit's guard = %v, want %v", spec.Guard, tc.guard)
			}
			if !tc.guard {
				return
			}
			if spec.GuardState != tc.b.Guard || !slices.Equal(spec.GuardMounts, tc.mounts) {
				t.Errorf("unit's guard %q %q, want %q %q", spec.GuardState, spec.GuardMounts, tc.b.Guard, tc.mounts)
			}
		})
	}
}
