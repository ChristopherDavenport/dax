package a2a

// peer_close's own rules, asked of the peer and its set: the check that the peer is idle
// and its leaving the send path are one step, and what a close waits for.

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
)

func closeSet(t *testing.T) (*peerSet, *peer) {
	t.Helper()
	h := newHub(loopEnv{}, agents.Options{})
	h.main()
	c := inLoop(t, h, t.Context())
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.peers == nil {
		c.peers = map[string]*peer{}
	}
	p := c.newPeer("w")
	c.peers["w"] = p
	return c, p
}

// A send that takes the peer's turn and a close that finds it idle are never both
// satisfied: whichever comes second is refused.
func TestASendAndACloseNeverBothSucceed(t *testing.T) {
	_, p0 := closeSet(t)
	for i := range 500 {
		p := p0.c.newPeer("w")
		var wg sync.WaitGroup
		var turnErr, closeErr error
		var done func()
		wg.Add(2)
		go func() {
			defer wg.Done()
			done, _, turnErr = p.turn(t.Context(), "main")
		}()
		go func() {
			defer wg.Done()
			_, closeErr = p.beginClose(false)
		}()
		wg.Wait()
		if turnErr == nil && closeErr == nil {
			t.Fatalf("round %d: the send took its turn and the close of the idle peer began", i)
		}
		if turnErr != nil && closeErr != nil {
			t.Fatalf("round %d: both refused: %v, %v", i, turnErr, closeErr)
		}
		if done != nil {
			done()
		}
	}
}

// countedPlaces is a session's places that counts the places asked of it.
type countedPlaces struct {
	extension.Places
	opened int
}

func (p *countedPlaces) Open(context.Context, *extension.PlaceCell) (extension.Place, error) {
	p.opened++
	return nil, errors.New("a place was asked for")
}

type placesEnv struct {
	loopEnv
	places extension.Places
}

func (e placesEnv) Places() extension.Places { return e.places }

// A send that looked before a close began and opens the peer's place after it derives
// none: the close may have read the peer's handle already, and nobody would know the new
// one. openClone is asked as that send asks it, past the send's own earlier look.
func TestNoPlaceIsDerivedForAPeerBeingClosed(t *testing.T) {
	places := &countedPlaces{}
	h := newHub(placesEnv{places: places}, agents.Options{})
	h.main()
	c := inLoop(t, h, t.Context())
	p := c.newPeer("w")
	p.clone = newClone(p, &extension.PlaceCell{})
	if _, err := p.beginClose(false); err != nil {
		t.Fatal(err)
	}
	_, err := c.openClone(t.Context(), p)
	if err == nil || err.Error() != p.errClosing().Error() || places.opened != 0 {
		t.Errorf("openClone of a closing peer: %v, %d places asked for", err, places.opened)
	}
}

// returnedPlace is a place whose hand-over succeeds.
type returnedPlace struct{ extension.Place }

func (returnedPlace) Return(context.Context) error { return nil }

// movingPlaces hands the peer's place over after the box read its state, as a bring in
// the same batch as the close may.
type movingPlaces struct {
	extension.Places
	k *cloneState
}

func (p *movingPlaces) State(ctx context.Context, _ string) (string, error) {
	return extension.PlaceStateWorking, p.k.Handover(ctx)
}

// A place handed over while a close asks for its state is not taken for one that another
// session has open, which the close would leave and call closed.
func TestAPlaceHandedOverDuringACloseIsNotOpenElsewhere(t *testing.T) {
	places := &movingPlaces{}
	h := newHub(placesEnv{places: places}, agents.Options{})
	h.main()
	c := inLoop(t, h, t.Context())
	p := c.newPeer("w")
	p.clone = newClone(p, &extension.PlaceCell{})
	p.clone.place, p.clone.handle = returnedPlace{}, "p1"
	places.k = p.clone
	handle, state, open, err := c.cloneStateOf(t.Context(), p)
	if err != nil || handle != "p1" || state != extension.PlaceStateWorking || !open {
		t.Errorf("cloneStateOf = %q, %q, open %v, %v; want p1 working and open", handle, state, open, err)
	}
	if p.clone.HasPlace() {
		t.Error("the place was not handed over")
	}
}

// A peer whose runs do not end in the bound is not closed: cancelWork says so and the
// peer goes back to the set able to run again; one whose run ends is waited for.
func TestCloseWaitsForARunToEndAndPutsAPeerBack(t *testing.T) {
	c, p := closeSet(t)
	p.live.Add(1)
	go func() {
		<-p.stopCtx().Done()
		time.Sleep(100 * time.Millisecond)
		p.live.Add(-1)
	}()
	if !c.cancelWork(t.Context(), p) {
		t.Fatal("a run that ended was not waited for")
	}
	if n := p.live.Load(); n != 0 {
		t.Fatalf("cancelWork returned with %d runs going", n)
	}

	defer func(w time.Duration) { closeStopWait = w }(closeStopWait)
	closeStopWait = 100 * time.Millisecond
	p.live.Add(1)
	if _, err := p.beginClose(true); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	delete(c.peers, "w")
	c.closingNames = map[string]bool{"w": true}
	c.mu.Unlock()
	if c.cancelWork(t.Context(), p) {
		t.Fatal("a run that did not end was reported as ended")
	}
	c.putBack(p)
	c.mu.Lock()
	back, being := c.peers["w"] == p, c.closingNames["w"]
	c.mu.Unlock()
	if !back || being || p.closing.Load() || p.stopCtx().Err() != nil {
		t.Errorf("put back: in the set %v, closing name %v, closing %v, stop %v", back, being, p.closing.Load(), p.stopCtx().Err())
	}
}
