package a2a

import (
	"strings"
	"testing"

	"github.com/ChristopherDavenport/dax/extension"
)

// A place that cannot be opened again is held, open in another session or gone, and
// each is described as itself. Gone is also said of a place that is there and is not
// this session's, so it says nothing of work lost or missing from the fresh copy.
func TestTheStateWordsOfAPlaceArePinned(t *testing.T) {
	for state, want := range map[string]string{
		extension.PlaceStateWorking: "still open in another session",
		extension.PlaceStateHeld:    "waits to be brought",
		extension.PlaceStateGone:    "is not one of this session's any more, so it cannot be opened or brought here (work in it that was not brought is landed as a branch by a later `dax --box` run, if it is still kept)",
	} {
		peer, note := lostPlace{handle: "p1", state: state}.words("T")
		if !strings.Contains(peer, want) || !strings.HasSuffix(note, "so it works in a fresh copy") {
			t.Errorf("state %q is described as %q / %q, want it to say %q", state, peer, note, want)
		}
		if got, want := strings.Contains(peer, "none of that work is in it"), state != extension.PlaceStateGone; got != want {
			t.Errorf("state %q: %q says the fresh copy lacks the work: %v, want %v", state, peer, got, want)
		}
		if strings.Contains(peer+note, "is gone") || strings.Contains(peer+note, "no longer exists") {
			t.Errorf("state %q says the work is gone: %q / %q", state, peer, note)
		}
	}
}
