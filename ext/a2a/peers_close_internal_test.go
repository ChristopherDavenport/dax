package a2a

// peer_close's own rules, asked of the peer and its set: the check that the peer is idle
// and its leaving the send path are one step, and what a close waits for.

import (
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/dax/ext/agents"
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
