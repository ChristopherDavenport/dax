package dax

// A created peer in a place of its own across a resume: the session that made it ends
// without bringing its work, the box keeps the place resting, and a session resumed
// from the record finds the peer and opens its place again by the recorded handle.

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

// keepPlaces says the rig's places may be kept: the place's handle goes on the record.
func (r *peerRig) keepPlaces(keep bool) { r.places.keep = keep }

// resume runs prompt in a session resumed from the record of id, and closes it at the
// end of the test.
func (r *peerRig) resume(t *testing.T, id, prompt string) (*agent.Session, []string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s, err := agent.Resume(ctx, r.opts, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	end, err := agent.Drive(ctx, s, agent.Rules{}, openresponses.UserText(prompt))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the resumed run: %+v, %v", end, err)
	}
	var outs []string
	for _, it := range end.Items {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			outs = append(outs, o.Output.Text)
		}
	}
	return s, outs
}

// firstSession makes a clone peer that writes and commits peer.txt, then ends the session
// without bringing: the place is left resting. It gives the session's id.
func firstSession(t *testing.T, rig *peerRig) string {
	t.Helper()
	s, outs := rig.run(t, "go")
	if len(outs) != 2 || !strings.Contains(outs[1], "place "+p1+" (working)") {
		s.Close()
		t.Fatalf("the first session: %q", outs)
	}
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	awaitResting(t, rig, p1)
	return id
}

// awaitResting waits until the box says the place is resting. Closing a peer's session
// does not wait for the box to put its place to rest: the box does that once it sees the
// connection end, and only the box server's own close waits for it.
func awaitResting(t *testing.T, rig *peerRig, handle string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for {
		st, err := rig.places.State(ctx, handle)
		if err != nil {
			t.Fatalf("the state of %s: %v", handle, err)
		}
		if st == string(workspace.StateResting) {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("the peer's place is %s after the session, want resting", st)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

var firstCalls = [][2]string{
	{"peer_create", `{"name":"worker","description":"works","place":"clone"}`},
	{"peer_send", `{"peer":"worker","input":"write peer.txt"}`},
}

func firstModel() *duo {
	peer := &messageModel{perMessage: [][][2]string{
		{{"write", `{"path":"peer.txt","content":"from the peer\n"}`}, {"bash", `{"command":"` + commitPeer + `"}`}},
	}}
	return &duo{peer: peer, parent: &scriptedCalls{calls: firstCalls}}
}

// A place kept across the end of the session is opened again by the first message of the
// resumed one: the peer is listed, told it is back where it was, finds its file, and its
// work is brought.
func TestAClonePeerResumesInItsPlace(t *testing.T) {
	rig := newPeerRig(t, firstModel())
	rig.keepPlaces(true)
	id := firstSession(t, rig)

	peer := &messageModel{perMessage: [][][2]string{nil, {{"bash", `{"command":"cat peer.txt"}`}}}}
	rig.opts.Streamer = &duo{peer: peer, parent: &scriptedCalls{calls: [][2]string{
		{"peers", `{}`},
		{"peer_send", `{"peer":"worker","input":"read it back"}`},
		{"derived", `{}`},
		{"bring", `{"handle":"` + p1 + `"}`},
		{"bash", `{"command":"git show refs/heads/brought/` + p1 + `/main:peer.txt"}`},
	}}}
	_, outs := rig.resume(t, id, "go on")
	if len(outs) != 5 {
		t.Fatalf("%d outputs, want 5: %q", len(outs), outs)
	}
	if !strings.Contains(outs[0], "worker") {
		t.Errorf("peers: %q", outs[0])
	}
	if !strings.Contains(outs[1], "place "+p1+" (working)") {
		t.Errorf("the send's result: %q", outs[1])
	}
	texts := peer.sent()
	if len(texts) == 0 || !strings.Contains(texts[0], "You are back in your place, "+p1) {
		t.Errorf("the peer was told %q", texts)
	}
	if got := peer.outputs(); len(got) == 0 || !strings.Contains(got[len(got)-1], "from the peer") {
		t.Errorf("the peer read back %q", got)
	}
	if !strings.Contains(outs[3], "refs/heads/brought/"+p1+"/") {
		t.Errorf("bring: %q", outs[3])
	}
	if !strings.Contains(outs[4], "from the peer") {
		t.Errorf("the brought file: %q", outs[4])
	}
}

// A place that is gone cannot be opened: the peer is given a fresh copy, and the peer
// and the main agent are told it is gone.
func TestAClonePeerWhoseKeptPlaceIsGone(t *testing.T) {
	rig := newPeerRig(t, firstModel())
	rig.keepPlaces(true)
	id := firstSession(t, rig)
	gone := rig.m.place(placeIDs(rig.m)[1])
	rig.m.mu.Lock()
	gone.state = workspace.StateGone
	rig.m.mu.Unlock()

	peer := &messageModel{perMessage: [][][2]string{{{"write", `{"path":"fresh.txt","content":"new\n"}`}}}}
	rig.opts.Streamer = &duo{peer: peer, parent: &scriptedCalls{calls: [][2]string{
		{"peer_send", `{"peer":"worker","input":"read it back"}`},
		{"peers", `{}`},
	}}}
	_, outs := rig.resume(t, id, "go on")
	if len(outs) != 2 {
		t.Fatalf("%d outputs, want 2: %q", len(outs), outs)
	}
	if !strings.Contains(outs[0], "its earlier place "+p1+" is not one of this session's any more") || !strings.Contains(outs[0], "place "+p2+" (working)") {
		t.Errorf("the send: %q", outs[0])
	}
	if strings.Contains(outs[1], "not available") {
		t.Errorf("peers lists the peer as lost: %q", outs[1])
	}
	texts := peer.sent()
	if len(texts) == 0 || !strings.Contains(texts[0], "Your place from the earlier session ("+p1+") is not one of this session's any more") {
		t.Errorf("the peer was told %q", texts)
	}
}

// With places not kept nothing but the definition is recorded: the resumed session's
// message to the peer derives a fresh copy, and says the record names no earlier place,
// whose work a later run lands.
func TestAClonePeerWithoutAKeptPlaceStartsFreshOnResume(t *testing.T) {
	rig := newPeerRig(t, firstModel())
	id := firstSession(t, rig)

	peer := &messageModel{perMessage: [][][2]string{nil, {{"write", `{"path":"fresh.txt","content":"new\n"}`}}}}
	rig.opts.Streamer = &duo{peer: peer, parent: &scriptedCalls{calls: [][2]string{
		{"peer_send", `{"peer":"worker","input":"carry on"}`},
	}}}
	_, outs := rig.resume(t, id, "go on")
	if len(outs) != 1 {
		t.Fatalf("%d outputs: %q", len(outs), outs)
	}
	if !strings.Contains(outs[0], "the record names no place of an earlier session for it") || !strings.Contains(outs[0], "is landed as a branch") || strings.Contains(outs[0], "gone") {
		t.Errorf("the send does not say what became of an earlier place: %q", outs[0])
	}
	texts := peer.sent()
	if len(texts) == 0 || strings.Contains(texts[0], "You are back in your place") || !strings.Contains(texts[0], "a later `dax --box` run lands the work in it") || strings.Contains(texts[0], "gone") {
		t.Errorf("the peer was told %q", texts)
	}
}
