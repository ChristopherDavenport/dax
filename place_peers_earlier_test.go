package dax

// The places a clone peer had before its present one: a peer given a fresh copy keeps the
// old place, which may hold its work and a slot, until peer_close drops it under the same
// drop_work rule as the present one.

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	workspace "github.com/ChristopherDavenport/agentworkspace"

	"github.com/ChristopherDavenport/dax/agent"
)

var (
	sendMore  = [2]string{"peer_send", `{"peer":"worker","input":"carry on"}`}
	closePeer = [2]string{"peer_close", `{"name":"worker"}`}
	dropPeer  = [2]string{"peer_close", `{"name":"worker","drop_work":true}`}
	listPeers = [2]string{"peers", `{}`}
)

func setState(rig *peerRig, id string, state workspace.DerivedState) {
	rig.m.mu.Lock()
	defer rig.m.mu.Unlock()
	rig.m.places[id].state = state
}

// resumedRig is restingRig's session resumed with steps as the main agent's model.
func resumedRig(t *testing.T, rig *peerRig, id string, steps *scriptedCalls) (*agent.Session, []string) {
	t.Helper()
	rig.opts.Streamer = &duo{peer: &messageModel{}, parent: steps}
	return rig.resume(t, id, "go on")
}

// movedOn is a resumed session whose peer was given the fresh place p2 because p1 was
// held, with p1 left in state after that.
func movedOn(t *testing.T, state workspace.DerivedState) (*peerRig, *agent.Session, *scriptedCalls) {
	t.Helper()
	rig, id := restingRig(t)
	first := placeIDs(rig.m)[1]
	setState(rig, first, workspace.StateHeld)
	steps := &scriptedCalls{calls: [][2]string{sendMore}}
	s, outs := resumedRig(t, rig, id, steps)
	if len(outs) != 1 || !strings.Contains(outs[0], "place "+p2+" (working)") {
		t.Fatalf("the send: %q", outs)
	}
	setState(rig, first, state)
	return rig, s, steps
}

func callAll(t *testing.T, s *agent.Session, steps *scriptedCalls, calls ...[2]string) []string {
	t.Helper()
	steps.calls = calls
	outs := drive(t, s, "next")
	if len(outs) != len(calls) {
		t.Fatalf("%d outputs, want %d: %q", len(outs), len(calls), outs)
	}
	return outs
}

func holdsAll(t *testing.T, what, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("%s: %q lacks %q", what, got, w)
		}
	}
}

// What an earlier place's state makes of a close: whatever may hold work blocks one
// without drop_work and is named, and drop_work drops it.
func TestAnEarlierPlaceThatMayHoldWorkNeedsDropWork(t *testing.T) {
	for _, tc := range []struct {
		state workspace.DerivedState
		how   string
	}{
		{workspace.StateHeld, p1 + " is held (`bring " + p1 + "` brings it)"},
		{workspace.StateResting, p1 + " is resting (it cannot be brought, and only drop_work: true ends it)"},
		{"a-new-word", p1 + " is a-new-word (it cannot be brought"},
	} {
		t.Run(string(tc.state), func(t *testing.T) {
			rig, s, steps := movedOn(t, tc.state)
			first, second := placeIDs(rig.m)[1], placeIDs(rig.m)[2]
			outs := callAll(t, s, steps, closePeer, listPeers)
			holdsAll(t, "the refusal", outs[0], "work that is not brought", tc.how, p2+" is working (`bring "+p2+"` brings it)", "drop_work: true closes it")
			holdsAll(t, "peers", outs[1], "worker", "; earlier places "+p1)
			if a, b := stateOf(rig, first), stateOf(rig, second); a != tc.state || b != workspace.StateWorking {
				t.Fatalf("a refused close left the places %s and %s", a, b)
			}
			outs = callAll(t, s, steps, dropPeer)
			holdsAll(t, "the close", outs[0], "Closed the peer worker. The work in "+p2+" (working) was dropped.", "Dropped its earlier places: "+p1+" ("+string(tc.state)+").")
			if a, b := stateOf(rig, first), stateOf(rig, second); a != workspace.StateGone || b != workspace.StateGone {
				t.Errorf("the places are %s and %s after the close, want gone", a, b)
			}
		})
	}
}

// An earlier held place blocks a close until it is brought, which ends it and leaves
// the present place alone.
func TestAnEarlierHeldPlaceIsBroughtAndNoLongerBlocksAClose(t *testing.T) {
	const closed = "Closed the peer worker; its place " + p2 + " is over, or is not one of this session's any more."
	t.Run("the earlier one first", func(t *testing.T) {
		_, s, steps := movedOn(t, workspace.StateHeld)
		outs := callAll(t, s, steps, [2]string{"bring", `{"handle":"` + p1 + `"}`}, closePeer, [2]string{"bring", `{"handle":"` + p2 + `"}`}, closePeer)
		holdsAll(t, "bring "+p1, outs[0], "refs/heads/brought/"+p1+"/")
		if strings.Contains(outs[0], "was idle") {
			t.Errorf("bring "+p1+" handed over the present place: %q", outs[0])
		}
		// Only the present place is unbrought: the sentence is the one for it.
		holdsAll(t, "the refusal", outs[1], "the peer worker's place "+p2+" is working, and its work is not brought: `bring "+p2+"` first")
		holdsAll(t, "the close", outs[3], closed)
	})
	t.Run("the present one first", func(t *testing.T) {
		_, s, steps := movedOn(t, workspace.StateHeld)
		outs := callAll(t, s, steps, [2]string{"bring", `{"handle":"` + p2 + `"}`}, closePeer, [2]string{"bring", `{"handle":"` + p1 + `"}`}, closePeer)
		holdsAll(t, "the refusal", outs[1], p1+" is held (`bring "+p1+"` brings it)")
		if strings.Contains(outs[1], p2+" is") {
			t.Errorf("the refusal names a brought place: %q", outs[1])
		}
		holdsAll(t, "the close", outs[3], closed)
	})
}

// An earlier place open in another session is never dropped, and does not block a close.
func TestAnEarlierPlaceOpenElsewhereIsLeft(t *testing.T) {
	rig, s, steps := movedOn(t, workspace.StateWorking)
	first := placeIDs(rig.m)[1]
	outs := callAll(t, s, steps, closePeer, dropPeer)
	holdsAll(t, "the refusal", outs[0], "place "+p2+" is working, and its work is not brought")
	if strings.Contains(outs[0], p1) {
		t.Errorf("a place open elsewhere blocks the close: %q", outs[0])
	}
	holdsAll(t, "the close", outs[1], "The work in "+p2+" (working) was dropped.", "Its earlier place "+p1+" (working) was left: it is still open, in another session or in one that ended without closing it, and `derived` lists it.")
	if st := stateOf(rig, first); st != workspace.StateWorking {
		t.Errorf("the place open elsewhere is %s", st)
	}
}

// An earlier place that is gone is forgotten: the close says what it says without one.
func TestAnEarlierPlaceThatIsGoneIsForgotten(t *testing.T) {
	_, s, steps := movedOn(t, workspace.StateGone)
	outs := callAll(t, s, steps, [2]string{"bring", `{"handle":"` + p2 + `"}`}, closePeer)
	if want := "Closed the peer worker; its place " + p2 + " is over, or is not one of this session's any more."; outs[1] != want {
		t.Errorf("the close: %q, want %q", outs[1], want)
	}
}

// A drop that fails after an earlier place went puts the peer back without that one,
// with its open place, and closing again finishes.
func TestACloseRefusedHalfWayCanBeMadeAgain(t *testing.T) {
	rig, s, steps := movedOn(t, workspace.StateHeld)
	rig.m.mu.Lock()
	rig.m.failAbandon = 1
	rig.m.mu.Unlock()
	outs := callAll(t, s, steps, dropPeer, listPeers, dropPeer)
	holdsAll(t, "the refusal", outs[0], "dropping the place "+p2+" of the peer worker: ", "the container would not stop", "the peer stays; already dropped: "+p1+" (held)")
	holdsAll(t, "peers", outs[1], "worker")
	if strings.Contains(outs[1], "earlier places") {
		t.Errorf("peers still lists the dropped place: %q", outs[1])
	}
	holdsAll(t, "the second close", outs[2], "Closed the peer worker. The work in "+p2+" (working) was dropped.")
	if st := stateOf(rig, p2); st != workspace.StateGone {
		t.Errorf("the present place is %s, want gone", st)
	}
}

// The server drops no place a session holds: the close is refused, the peer stays
// with its places, and closes once the place is let go.
func TestADropTheServerRefusesLeavesThePeerAndItsPlaces(t *testing.T) {
	rig, s, steps := movedOn(t, workspace.StateResting)
	ctx := context.Background()
	other, err := rig.places.Reopen(ctx, p1)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	// The maker is made to say resting, so that only the server knows it is held.
	setState(rig, p1, workspace.StateResting)
	outs := callAll(t, s, steps, dropPeer, listPeers)
	holdsAll(t, "the refusal", outs[0], "dropping the place "+p1+" of the peer worker: ", "a session holds the place "+p1, "the peer stays")
	holdsAll(t, "peers", outs[1], "worker", "; earlier places "+p1)
	if st := stateOf(rig, p2); st != workspace.StateWorking {
		t.Fatalf("the present place is %s after the refused close", st)
	}
	if err := other.Return(ctx); err != nil {
		t.Fatal(err)
	}
	outs = callAll(t, s, steps, dropPeer)
	holdsAll(t, "the close", outs[0], "The work in "+p2+" (working) was dropped.", "Dropped its earlier places: "+p1+" (held).")
}

// movedOnAt is a resumed session whose peer's place p1 was open elsewhere and rests
// now, the maker's cap being limit when the fresh place was asked for.
func movedOnAt(t *testing.T, limit int) (*peerRig, string, *agent.Session, *scriptedCalls, []string) {
	t.Helper()
	rig, id := restingRig(t)
	rig.m.limit = limit
	setState(rig, p1, workspace.StateWorking)
	steps := &scriptedCalls{calls: [][2]string{sendMore}}
	s, outs := resumedRig(t, rig, id, steps)
	if len(outs) != 1 {
		t.Fatalf("%d outputs: %q", len(outs), outs)
	}
	setState(rig, p1, workspace.StateResting)
	return rig, id, s, steps, outs
}

// The earlier place is still remembered when the cap refuses the fresh one, and
// drop_work frees its slot.
func TestAnEarlierPlaceIsRememberedWhenTheFreshOneIsRefused(t *testing.T) {
	rig, _, s, steps, sent := movedOnAt(t, 1)
	if strings.Contains(sent[0], "(working)") || !strings.Contains(sent[0], "no place for this peer") {
		t.Fatalf("a fresh place past the cap: %q", sent[0])
	}
	first := placeIDs(rig.m)[1]
	outs := callAll(t, s, steps, listPeers, closePeer)
	holdsAll(t, "peers", outs[0], "; earlier places "+p1)
	holdsAll(t, "the refusal", outs[1], p1+" is resting (it cannot be brought, and only drop_work: true ends it)")
	if st := stateOf(rig, first); st != workspace.StateResting {
		t.Fatalf("a refused close left the place %s", st)
	}
	outs = callAll(t, s, steps, dropPeer, createWorker, sendWorker)
	holdsAll(t, "the close", outs[0], "Closed the peer worker. Dropped its earlier places: "+p1+" (resting).")
	holdsAll(t, "a new peer's send", outs[2], "(working)")
	if st := stateOf(rig, first); st != workspace.StateGone {
		t.Errorf("the place is %s after the close, want gone", st)
	}
}

// The earlier places are on the record: a resumed session lists them and closes them.
func TestEarlierPlacesSurviveAResume(t *testing.T) {
	rig, id, s, _, sent := movedOnAt(t, 2)
	holdsAll(t, "the send", sent[0], "place "+p2+" (working)", "its earlier place "+p1+" is still open in another session")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	awaitResting(t, rig, p2)

	steps := &scriptedCalls{calls: [][2]string{listPeers, closePeer, listPeers}}
	s, outs := resumedRig(t, rig, id, steps)
	if len(outs) != 3 {
		t.Fatalf("%d outputs: %q", len(outs), outs)
	}
	// Not built yet, then built by the close.
	holdsAll(t, "peers before the close", outs[0], "; earlier places "+p1)
	// p1 is out of reach; p2 is opened again by a message.
	holdsAll(t, "the refusal", outs[1], p1+" is resting (it cannot be brought", p2+" is resting (send the peer a message to open it again, then `bring "+p2+"` brings it)")
	holdsAll(t, "peers after the close", outs[2], "; earlier places "+p1)

	// A present place that no message opens is not said to be opened by one.
	second := placeIDs(rig.m)[2]
	setState(rig, second, "a-new-word")
	outs = callAll(t, s, steps, closePeer)
	holdsAll(t, "the refusal of a place that is not resting", outs[0], p2+" is a-new-word (it cannot be brought, and only drop_work: true ends it)")
	outs = callAll(t, s, steps, dropPeer)
	holdsAll(t, "the close", outs[0], "The work in "+p2+" (a-new-word) was dropped.", "Dropped its earlier places: "+p1+" (resting).")
	for _, place := range placeIDs(rig.m)[1:] {
		if st := stateOf(rig, place); st != workspace.StateGone {
			t.Errorf("a place is %s after the close, want gone", st)
		}
	}
}

// unreadable is the rig's places, whose State fails while fail is set.
type unreadable struct {
	agent.PeerPlaces
	fail atomic.Bool
}

func (u *unreadable) State(ctx context.Context, handle string) (string, error) {
	if u.fail.Load() {
		return "", errors.New("the box does not answer")
	}
	return u.PeerPlaces.State(ctx, handle)
}

// A peer whose place was brought before it was sent another message has no earlier place:
// nothing is listed or recorded, and the close says what it always did. One still held
// when the peer moved on is remembered.
func TestOnlyAPlaceNotBroughtIsRememberedWhenAPeerMovesOn(t *testing.T) {
	for _, tc := range []struct {
		name   string
		after  workspace.DerivedState // p1's state when the next message is sent
		unread bool                   // the box cannot be asked for it then
		kept   bool
	}{
		{"gone", workspace.StateGone, false, false},
		{"held", workspace.StateHeld, false, true},
		{"its state not read", workspace.StateGone, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := &scriptedCalls{calls: [][2]string{createWorker, sendWorker, {"bring", `{"handle":"` + p1 + `"}`}}}
			rig := newPeerRig(t, &duo{peer: workerModel(), parent: steps})
			rig.keepPlaces(true)
			states := &unreadable{PeerPlaces: rig.places}
			rig.opts.PeerPlaces = states
			s, outs := rig.run(t, "go")
			defer s.Close()
			if len(outs) != 3 || !strings.Contains(outs[2], "refs/heads/brought/"+p1+"/") {
				t.Fatalf("the first run: %q", outs)
			}
			setState(rig, placeIDs(rig.m)[1], tc.after)

			states.fail.Store(tc.unread)
			outs = callAll(t, s, steps, sendMore, listPeers)
			states.fail.Store(false)
			holdsAll(t, "the send", outs[0], "place "+p2+" (working)")
			if got := strings.Contains(outs[1], "earlier places "+p1); got != tc.kept {
				t.Errorf("peers lists "+p1+": %v, want %v: %q", got, tc.kept, outs[1])
			}
			dir := t.TempDir()
			path, err := agent.Project(context.Background(), rig.opts.Root, s.ID(), dir)
			if err != nil {
				t.Fatal(err)
			}
			record, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(record), `"place_handle":"`+p2+`"`) {
				t.Fatalf("the record does not hold the fresh place: %s", record)
			}
			if got := strings.Contains(string(record), `"earlier_places":["`+p1+`"]`); got != tc.kept {
				t.Errorf("the record holds "+p1+" as earlier: %v, want %v", got, tc.kept)
			}
			if tc.kept {
				return
			}
			outs = callAll(t, s, steps, [2]string{"bring", `{"handle":"` + p2 + `"}`}, closePeer)
			if want := "Closed the peer worker; its place " + p2 + " is over, or is not one of this session's any more."; outs[1] != want {
				t.Errorf("the close: %q, want %q", outs[1], want)
			}
		})
	}
}

// A place left resting by the session before is not open here: the refusal says how to
// bring its work, which then works.
func TestAClosedResumedPeersRestingPlaceIsToldHowToBeBrought(t *testing.T) {
	rig, id := restingRig(t)
	steps := &scriptedCalls{calls: [][2]string{closePeer}}
	s, outs := resumedRig(t, rig, id, steps)
	want := "the peer worker's place " + p1 + " is resting, and its work is not brought: send the peer a message to open it again and then `bring " + p1 + "`, or pass drop_work: true, which loses the work"
	if len(outs) != 1 || !strings.Contains(outs[0], want) {
		t.Fatalf("the refusal: %q, want it to hold %q", outs, want)
	}
	outs = callAll(t, s, steps, sendMore, [2]string{"bring", `{"handle":"` + p1 + `"}`}, closePeer)
	holdsAll(t, "the send", outs[0], "place "+p1+" (working)")
	holdsAll(t, "bring", outs[1], "refs/heads/brought/"+p1+"/")
	holdsAll(t, "the close", outs[2], "Closed the peer worker; its place "+p1+" is over, or is not one of this session's any more.")
}

// The present place is open in another session: it is left, with drop_work or without, and
// does not block the close.
func TestAPresentPlaceOpenElsewhereIsLeft(t *testing.T) {
	for _, tc := range []struct {
		name string
		call [2]string
	}{{"a plain close", closePeer}, {"with drop_work", dropPeer}} {
		t.Run(tc.name, func(t *testing.T) {
			rig, id := restingRig(t)
			first := placeIDs(rig.m)[1]
			setState(rig, first, workspace.StateWorking)
			_, outs := resumedRig(t, rig, id, &scriptedCalls{calls: [][2]string{tc.call}})
			want := "Closed the peer worker. Its place " + p1 + " (working) was left: it is still open, in another session or in one that ended without closing it, and `derived` lists it."
			if len(outs) != 1 || outs[0] != want {
				t.Errorf("the close: %q, want %q", outs, want)
			}
			if st := stateOf(rig, first); st != workspace.StateWorking {
				t.Errorf("the place open elsewhere is %s", st)
			}
		})
	}
}

// A present place that is not open here and that no message opens again is said to be one
// whose work cannot be brought.
func TestAPresentPlaceThatCannotBeBroughtIsSaidSo(t *testing.T) {
	for _, state := range []workspace.DerivedState{"a-new-word"} {
		t.Run(string(state), func(t *testing.T) {
			rig, id := restingRig(t)
			first := placeIDs(rig.m)[1]
			setState(rig, first, state)
			steps := &scriptedCalls{calls: [][2]string{closePeer}}
			s, outs := resumedRig(t, rig, id, steps)
			want := "the peer worker's place " + p1 + " is " + string(state) + ", and its work is not brought and cannot be: pass drop_work: true to close it, which loses the work"
			if len(outs) != 1 || !strings.Contains(outs[0], want) || strings.Contains(outs[0], "bring "+p1) {
				t.Fatalf("the refusal: %q, want it to hold %q", outs, want)
			}
			outs = callAll(t, s, steps, dropPeer)
			holdsAll(t, "the close", outs[0], "The work in "+p1+" ("+string(state)+") was dropped.")
			if st := stateOf(rig, first); st != workspace.StateGone {
				t.Errorf("the place is %s after the close, want gone", st)
			}
		})
	}
}
