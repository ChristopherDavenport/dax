package dax

import (
	"slices"
	"testing"

	"github.com/ChristopherDavenport/dax/internal/box"
)

// A unit of a clone box mounts the box's mounts and starts in its workdir:
// an ro unit's copies are all read-only (the box's own are left as they
// were), an rw unit's are the box's as they are, and a unit with no project
// mounts nothing.
func TestUnitSpecMountsTheCloneBox(t *testing.T) {
	b := box.Box{
		Name: "dax-app-12345678", Dir: "/home/me/src/app",
		Mounts: []box.Mount{
			{Source: "/state/box/clones/0", Target: "/home/me/src/app"},
			{Volume: true, Source: "dax-app-12345678-ov-0", Target: "/home/me/src/app/node_modules"},
		},
		Workdir: "/home/me/src/app/sub",
	}
	for _, tc := range []struct {
		name   string
		files  string
		mounts bool // whether the unit mounts the box's mounts
		ro     bool // whether they are all read-only
	}{
		{name: "ro", files: box.FilesRO, mounts: true, ro: true},
		{name: "rw", files: box.FilesRW, mounts: true},
		{name: "none", files: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := box.Settings{Unit: "gh", Files: box.Files{Project: tc.files}}
			s, err := unitSpec(b, box.Resolved{}, u)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.mounts {
				if len(s.Mounts) != 0 || s.Workdir != "" {
					t.Errorf("a unit with no project has mounts %+v and workdir %q", s.Mounts, s.Workdir)
				}
				return
			}
			if s.Workdir != b.Workdir {
				t.Errorf("workdir = %q, want the box's %q", s.Workdir, b.Workdir)
			}
			if len(s.Mounts) != len(b.Mounts) {
				t.Fatalf("mounts = %+v, want the box's %+v", s.Mounts, b.Mounts)
			}
			for i, m := range s.Mounts {
				want := b.Mounts[i]
				want.ReadOnly = tc.ro
				if m != want {
					t.Errorf("mount %d = %+v, want %+v", i, m, want)
				}
			}
			if !tc.ro && !slices.Equal(s.Mounts, b.Mounts) {
				t.Errorf("an rw unit's mounts = %+v, want the box's %+v", s.Mounts, b.Mounts)
			}
		})
	}
	if b.Mounts[0].ReadOnly || b.Mounts[1].ReadOnly {
		t.Error("making an ro unit's mounts changed the box's own")
	}
}
