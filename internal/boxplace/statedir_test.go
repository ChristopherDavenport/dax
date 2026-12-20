package boxplace

import (
	"os"
	"path/filepath"
	"testing"

	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
)

// The box server is given the maker's state directory, where it keeps a persistent
// parent's derived places: without it a resumed session in a new process finds none.
func TestTheBoxServerKeepsItsRecordsInThePlaceStateDir(t *testing.T) {
	for name, set := range map[string]string{"set": t.TempDir(), "default": ""} {
		o := Options{StateDir: set}
		got := serverOptions(fakeServerMaker{}, agentworkspace.MakeRequest{Location: "/home/me/app"}, o, ServerSettings{Name: "dax", Version: "v1"})
		if want := placeStateDir(o); got.StateDir != want || want == "" {
			t.Errorf("%s: box StateDir = %q, want %q", name, got.StateDir, want)
		}
	}
}

// The box server asks whether the maker still has a place: its directory in the state
// directory. A place with none is gone; a doubt, or an id that is no plain name, counts
// as present, so no record is pruned on one.
func TestThePlaceExistsAsTheMakersDirectoryDoes(t *testing.T) {
	state := t.TempDir()
	if err := os.Mkdir(filepath.Join(state, "p-live"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "p-file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if placeDirExists("") != nil {
		t.Error("no state directory: want nil")
	}
	exists := placeDirExists(state)
	for id, want := range map[string]bool{
		"p-live": true, "p-file": true, "p-gone": false,
		"": true, ".": true, "..": true, "../p-gone": true, "a/b": true, "p-gone/x": true,
	} {
		if got := exists(id); got != want {
			t.Errorf("exists(%q) = %v, want %v", id, got, want)
		}
	}
	// A state directory that cannot be searched is a doubt, not an absence.
	if os.Getuid() != 0 {
		blocked := filepath.Join(state, "blocked")
		if err := os.MkdirAll(filepath.Join(blocked, "x"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(blocked, 0); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(blocked, 0o700)
		if !placeDirExists(blocked)("x") {
			t.Error("an unreadable state directory: the place must count as present")
		}
	}
	o := Options{StateDir: state}
	got := serverOptions(fakeServerMaker{}, agentworkspace.MakeRequest{Location: "/home/me/app"}, o, ServerSettings{Name: "dax", Version: "v1"})
	if got.PlaceExists == nil || got.PlaceExists("p-gone") || !got.PlaceExists("p-live") {
		t.Error("the box options do not carry the place check")
	}
}
