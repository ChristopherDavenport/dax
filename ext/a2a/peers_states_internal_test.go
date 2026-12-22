package a2a

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	workspace "github.com/ChristopherDavenport/agentworkspace"

	"github.com/ChristopherDavenport/dax/extension"
)

// The state words the box tells of a derived place are the ones Reopen and lostPlace know:
// each is described as itself, and a word nobody here knows is said as it is, never
// described as gone.
func TestTheStateWordsOfAPlaceArePinned(t *testing.T) {
	known := map[string]string{
		extension.PlaceStateOffered: "rests",
		extension.PlaceStateResting: "rests",
		extension.PlaceStateWorking: "still open in another session",
		extension.PlaceStateHeld:    "waits to be brought",
		extension.PlaceStateBrought: "already brought",
		extension.PlaceStateGone:    "is gone",
	}
	// agentworkspace's own constants for the states a maker reports.
	for _, s := range []workspace.DerivedState{workspace.StateWorking, workspace.StateResting, workspace.StateHeld, workspace.StateBrought, workspace.StateGone} {
		if _, ok := known[string(s)]; !ok {
			t.Errorf("agentworkspace state %q is not one extension.Places knows", s)
		}
	}
	for state, want := range known {
		peer, note := lostPlace{handle: "p1", state: state}.words("bee", "T")
		if !strings.Contains(peer, want) && !strings.Contains(note, want) {
			t.Errorf("state %q is described as %q / %q, want it to say %q", state, peer, note, want)
		}
		if state != extension.PlaceStateGone && strings.Contains(peer+note, "gone") {
			t.Errorf("state %q is described as gone: %q / %q", state, peer, note)
		}
		// A place left resting is one the main agent is told it can drop.
		rests := state == extension.PlaceStateResting || state == extension.PlaceStateOffered
		if got := strings.Contains(note, "closing the peer (`peer_close bee` with drop_work: true) drops it, and the present place too, so `bring` that one first"); got != rests {
			t.Errorf("state %q: the note %q says how to drop the place: %v, want %v", state, note, got, rests)
		}
	}
	peer, note := lostPlace{handle: "p1", state: "mystery"}.words("bee", "T")
	if !strings.Contains(peer, `"mystery"`) || !strings.Contains(note, `"mystery"`) || strings.Contains(peer+note, "gone") {
		t.Errorf("an unknown state: %q / %q", peer, note)
	}
	// workspace-mcp's own list: the states of its constant block, from the module this
	// build uses. A new word there fails here until it is told.
	cmd := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/ChristopherDavenport/workspace-mcp")
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod")
	dir, err := cmd.Output()
	if err != nil {
		t.Skipf("workspace-mcp's source is not at hand: %v", err)
	}
	src, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(dir)), "box", "peers.go"))
	if err != nil {
		t.Skipf("workspace-mcp's box/peers.go: %v", err)
	}
	var theirs []string
	for _, m := range regexp.MustCompile(`(?m)^\s+peer[A-Z]\w*\s+= "(\w+)"$`).FindAllStringSubmatch(string(src), -1) {
		theirs = append(theirs, m[1])
	}
	var ours []string
	for w := range known {
		ours = append(ours, w)
	}
	slices.Sort(theirs)
	slices.Sort(ours)
	if !slices.Equal(theirs, ours) {
		t.Errorf("workspace-mcp's states are %v, the ones told here %v", theirs, ours)
	}
}
