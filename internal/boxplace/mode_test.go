package boxplace

import (
	"os"
	"path/filepath"
	"testing"

	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/checkout"
)

// A place's mode is what its maker's record says, and one that cannot be read,
// or says another, is not known.
func TestPlaceMode(t *testing.T) {
	dir := t.TempDir()
	record := func(id string, m checkout.Manifest) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, id), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := checkout.WriteManifest(filepath.Join(dir, id), m); err != nil {
			t.Fatal(err)
		}
	}
	record("clone", checkout.Manifest{ID: "clone"})
	record("rw", checkout.Manifest{ID: "rw", Mode: "rw"})
	record("other", checkout.Manifest{ID: "other", Mode: "overlay"})
	record("plan", checkout.Manifest{ID: "plan", RW: &checkout.RWPlan{}})
	record("moved", checkout.Manifest{ID: "clone"})
	for _, tc := range []struct {
		name, dir, id string
		want          agentworkspace.MakeMode
	}{
		{name: "a clone's record names no mode", dir: dir, id: "clone", want: agentworkspace.ModeClone},
		{name: "rw", dir: dir, id: "rw", want: agentworkspace.ModeRW},
		{name: "no mode and an rw plan", dir: dir, id: "plan", want: agentworkspace.ModeRW},
		{name: "a mode there is not", dir: dir, id: "other"},
		{name: "another place's record", dir: dir, id: "moved"},
		{name: "no record", dir: dir, id: "gone"},
		{name: "a path", dir: dir, id: "../" + filepath.Base(dir) + "/clone"},
		{name: "no state directory", id: "clone"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := (&Server{stateDir: tc.dir}).PlaceMode(tc.id); got != tc.want {
				t.Errorf("PlaceMode(%q) = %q, want %q", tc.id, got, tc.want)
			}
		})
	}
}

// The records are looked for where the maker keeps them.
func TestPlaceStateDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, tc := range []struct{ name, set, xdg, want string }{
		{name: "the one set", set: "/srv/places", xdg: "/srv/state", want: "/srv/places"},
		{name: "XDG_STATE_HOME", xdg: "/srv/state", want: "/srv/state/agentworkspace/checkout"},
		{name: "a relative XDG_STATE_HOME is not used", xdg: "state", want: filepath.Join(home, ".local/state/agentworkspace/checkout")},
		{name: "the home directory", want: filepath.Join(home, ".local/state/agentworkspace/checkout")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_STATE_HOME", tc.xdg)
			if got := placeStateDir(Options{StateDir: tc.set}); got != tc.want {
				t.Errorf("placeStateDir = %q, want %q", got, tc.want)
			}
		})
	}
}
