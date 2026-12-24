package dax

// peer_close over a created peer in a place of its own, in a box session over the fake
// maker: a place whose work is not brought is not dropped without drop_work, a closed
// peer's slot is free for another, and a resumed session does not bring a closed peer back.

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentturn"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
)

// drive runs prompt in s and gives the texts of the call outputs.
func drive(t *testing.T, s *agent.Session, prompt string) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	end, err := agent.Drive(ctx, s, agent.Rules{}, openresponses.UserText(prompt))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	var outs []string
	for _, it := range end.Items {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			outs = append(outs, o.Output.Text)
		}
	}
	return outs
}

var createWorker = [2]string{"peer_create", `{"name":"worker","description":"works","place":"clone"}`}
var sendWorker = [2]string{"peer_send", `{"peer":"worker","input":"write peer.txt"}`}

func workerModel() *messageModel {
	return &messageModel{perMessage: [][][2]string{{{"write", `{"path":"peer.txt","content":"from the peer\n"}`}, {"bash", `{"command":"` + commitPeer + `"}`}}}}
}

func stateOf(rig *peerRig, id string) workspace.DerivedState {
	rig.m.mu.Lock()
	defer rig.m.mu.Unlock()
	return rig.m.places[id].state
}

// A clone peer whose place is working: refused, naming the handle and its state and the
// two ways out; with drop_work the open place is dropped and the work said lost, the
// slot is free (the box holds one derived place at once here) and the name too.
func TestClosingAClonePeerWithWorkDropsItOnlyWithDropWork(t *testing.T) {
	steps := &scriptedCalls{calls: [][2]string{createWorker, sendWorker, {"peer_close", `{"name":"worker"}`}}}
	m := newPeerFakeMaker(t)
	m.slots = 1
	rig := newPeerRigOn(t, &duo{peer: workerModel(), parent: steps}, m, "")
	s, outs := rig.run(t, "go")
	defer s.Close()
	if len(outs) != 3 {
		t.Fatalf("%d outputs, want 3: %q", len(outs), outs)
	}
	if !strings.Contains(outs[1], "place "+p1+" (working)") {
		t.Fatalf("the send: %q", outs[1])
	}
	for _, want := range []string{p1, "working", "bring " + p1, "drop_work: true"} {
		if !strings.Contains(outs[2], want) {
			t.Errorf("the refusal %q lacks %q", outs[2], want)
		}
	}
	first := placeIDs(rig.m)[1]
	if st := stateOf(rig, first); st != workspace.StateWorking {
		t.Fatalf("a refused close left the place %s", st)
	}

	// With the slot taken a second clone peer cannot have a place.
	steps.calls = [][2]string{{"peer_create", `{"name":"other","description":"works","place":"clone"}`}, {"peer_send", `{"peer":"other","input":"x"}`}}
	if outs = drive(t, s, "second"); len(outs) != 2 || strings.Contains(outs[1], "(working)") {
		t.Fatalf("a second clone peer with the slot taken: %q", outs)
	}

	steps.calls = [][2]string{{"peer_close", `{"name":"worker","drop_work":true}`}, {"peer_close", `{"name":"other"}`}, createWorker, sendWorker, {"peers", `{}`}}
	outs = drive(t, s, "close")
	if len(outs) != 5 {
		t.Fatalf("%d outputs, want 5: %q", len(outs), outs)
	}
	if !strings.Contains(outs[0], "Closed the peer worker. The work in "+p1+" (working) was dropped.") {
		t.Errorf("the close with drop_work: %q", outs[0])
	}
	if st := stateOf(rig, first); st != workspace.StateGone {
		t.Errorf("the place is %s after the close, want gone", st)
	}
	if !strings.Contains(outs[1], "Closed the peer other.") {
		t.Errorf("closing the peer that never got a place: %q", outs[1])
	}
	if !strings.Contains(outs[2], "Created the peer worker") || !strings.Contains(outs[3], "(working)") {
		t.Errorf("the name and the slot were not free: %q %q", outs[2], outs[3])
	}
}

// A place held and not brought is refused; once brought, or gone, closing the peer loses
// nothing and says the place is over.
func TestClosingAClonePeerWhosePlaceIsBroughtHeldOrGone(t *testing.T) {
	steps := &scriptedCalls{calls: [][2]string{createWorker, sendWorker}}
	rig := newPeerRig(t, &duo{peer: workerModel(), parent: steps})
	s, _ := rig.run(t, "go")
	defer s.Close()
	first := placeIDs(rig.m)[1]

	// Handed over, not brought.
	steps.calls = [][2]string{sendWorker}
	setState(rig, first, workspace.StateHeld)
	steps.calls = [][2]string{{"peer_close", `{"name":"worker"}`}, {"bring", `{"handle":"` + p1 + `"}`}, {"peer_close", `{"name":"worker"}`}, createWorker}
	outs := drive(t, s, "close")
	if len(outs) != 4 {
		t.Fatalf("%d outputs, want 4: %q", len(outs), outs)
	}
	if !strings.Contains(outs[0], p1+" is held") || !strings.Contains(outs[0], "bring "+p1) {
		t.Errorf("a held place: %q", outs[0])
	}
	if !strings.Contains(outs[1], "refs/heads/brought/"+p1+"/") {
		t.Errorf("bring: %q", outs[1])
	}
	if !strings.Contains(outs[2], "Closed the peer worker; its place "+p1+" is over, or is not one of this session's any more.") {
		t.Errorf("a brought place: %q", outs[2])
	}
	if !strings.Contains(outs[3], "Created the peer worker") {
		t.Errorf("the name was not free: %q", outs[3])
	}

	// Gone: the second peer's place ended by the box.
	steps.calls = [][2]string{sendWorker}
	if outs = drive(t, s, "again"); len(outs) != 1 || !strings.Contains(outs[0], "place "+p2) {
		t.Fatalf("the second peer's message: %q", outs)
	}
	setState(rig, placeIDs(rig.m)[2], workspace.StateGone)
	steps.calls = [][2]string{{"peer_close", `{"name":"worker"}`}}
	outs = drive(t, s, "gone")
	if len(outs) != 1 || !strings.Contains(outs[0], "Closed the peer worker; its place "+p2+" is over, or is not one of this session's any more.") {
		t.Errorf("a gone place: %q", outs)
	}
}

// A session resumed from a record that closed a clone peer does not bring it back: it is
// not listed, a message to it is refused and the name is free; its place is gone.
func TestAResumedSessionDoesNotReviveAClosedClonePeer(t *testing.T) {
	steps := &scriptedCalls{calls: [][2]string{createWorker, sendWorker, {"peer_close", `{"name":"worker","drop_work":true}`}}}
	rig := newPeerRig(t, &duo{peer: workerModel(), parent: steps})
	rig.keepPlaces(true)
	s, outs := rig.run(t, "go")
	if len(outs) != 3 || !strings.Contains(outs[2], "was dropped") {
		s.Close()
		t.Fatalf("the first session: %q", outs)
	}
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if st := stateOf(rig, placeIDs(rig.m)[1]); st != workspace.StateGone {
		t.Fatalf("the closed peer's place is %s", st)
	}

	rig.opts.Streamer = &duo{peer: workerModel(), parent: &scriptedCalls{calls: [][2]string{
		{"peers", `{}`},
		{"peer_send", `{"peer":"worker","input":"hello"}`},
		createWorker,
	}}}
	_, outs = rig.resume(t, id, "go on")
	if len(outs) != 3 {
		t.Fatalf("%d outputs, want 3: %q", len(outs), outs)
	}
	if strings.Contains(outs[0], "worker") {
		t.Errorf("peers lists the closed peer: %q", outs[0])
	}
	if !strings.Contains(outs[1], `no peer named "worker"`) {
		t.Errorf("a message to the closed peer: %q", outs[1])
	}
	if !strings.Contains(outs[2], "Created the peer worker") {
		t.Errorf("the name is not free: %q", outs[2])
	}
}

// A held place the peer no longer has open is dropped by its handle, with drop_work.
func TestClosingAClonePeerWithAHeldPlaceDropsItWithDropWork(t *testing.T) {
	rig, id := restingRig(t)
	setState(rig, p1, workspace.StateHeld)
	_, outs := resumedRig(t, rig, id, &scriptedCalls{calls: [][2]string{dropPeer}})
	if want := "Closed the peer worker. The work in " + p1 + " (held) was dropped."; len(outs) != 1 || outs[0] != want {
		t.Errorf("the close: %q, want %q", outs, want)
	}
	if st := stateOf(rig, p1); st != workspace.StateGone {
		t.Errorf("the place is %s after the close, want gone", st)
	}
}
