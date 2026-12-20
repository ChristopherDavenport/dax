package boxplace

import (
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
