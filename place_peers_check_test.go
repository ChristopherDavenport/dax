package dax

// A clone peer's checks: the peer's own session of the box has the checks its parent's
// has (derived from the project's ecosystem), and runs them over the peer's own place,
// not its parent's.

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAClonePeerRunsTheDerivedChecksOverItsOwnPlace(t *testing.T) {
	peer := &messageModel{perMessage: [][][2]string{{
		{"check_status", `{}`},
		{"check", `{"name":"go-test"}`},
	}}}
	rig := newPeerRigEco(t, &duo{peer: peer, parent: &scriptedCalls{calls: [][2]string{
		{"peer_create", `{"name":"worker","description":"works","place":"clone"}`},
		{"peer_send", `{"peer":"worker","input":"check the project"}`},
		{"check", `{"name":"go-test"}`},
	}}}, true)
	s, outs := rig.run(t, "go")
	defer s.Close()
	// The three calls' results, and, when the parent's check finished before its turn
	// ended, that check's late result as one more output: its arrival is timing.
	if len(outs) < 3 {
		t.Fatalf("%d outputs, want at least 3: %q", len(outs), outs)
	}
	if !strings.Contains(outs[2], "check is running as task") {
		t.Errorf("the parent's check result: %s", outs[2])
	}
	got := peer.outputs()
	// the status, the check's start, and, when the peer's turn had not ended, the late result.
	if len(got) < 2 {
		t.Fatalf("the peer saw %d results: %q", len(got), got)
	}
	if !strings.Contains(got[0], `"go-test"`) || !strings.Contains(got[0], `"go-vet"`) {
		t.Errorf("the peer's check_status lacks the parent's derived checks: %s", got[0])
	}
	if !strings.Contains(got[1], "check is running as task") {
		t.Errorf("the peer's check result: %s", got[1])
	}
	ids := placeIDs(rig.m)
	if len(ids) != 2 {
		t.Fatalf("places %v", ids)
	}
	for _, late := range got[2:] {
		if !strings.Contains(late, "tree-"+ids[1]) {
			t.Errorf("the peer's late result names another place's tree: %s", late)
		}
	}
	// a check is a task: its plan runs after the call returned.
	var ran []string
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ran = rig.m.ranOver(); len(ran) >= 2 {
			break
		}
	}
	// the peer's run first, over the peer's place, then the parent's own, over its own.
	if !slices.Equal(ran, []string{ids[1], ids[0]}) {
		t.Errorf("plans ran over %v, want the peer's place %s then the parent's %s", ran, ids[1], ids[0])
	}
}
