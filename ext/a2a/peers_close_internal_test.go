package a2a

// agent_close's own rules, asked of the peer and its set: the check that the peer is idle
// and its leaving the send path are one step, and what a close waits for.

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses/echo"

	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
)

// barePeer is a peer of c's called name, served by nothing.
func barePeer(c *peerSet, name string) *peer {
	p := &peer{c: c, name: name, holder: &extension.Holder{}, tasks: map[string]string{}, unopened: map[string]string{}, cursors: map[string]*agentturn.MemoryCursors{}}
	p.entry = &entry{name: name, mine: p}
	p.stop, p.endRuns = context.WithCancel(context.Background())
	return p
}

func closeSet(t *testing.T) (*peerSet, *peer) {
	t.Helper()
	h := newHub(loopEnv{}, agents.Options{})
	h.main()
	c := inLoop(t, h, t.Context())
	c.mu.Lock()
	defer c.mu.Unlock()
	p := barePeer(c, "w")
	c.peers["w"] = p
	return c, p
}

// A send that counts itself under the peer and a close that finds it idle are never both
// satisfied: whichever comes second is refused.
func TestASendAndACloseNeverBothSucceed(t *testing.T) {
	t.Parallel()
	_, p0 := closeSet(t)
	for i := range 500 {
		p := barePeer(p0.c, "w")
		var wg sync.WaitGroup
		var sendErr, closeErr error
		var w work
		wg.Add(2)
		go func() {
			defer wg.Done()
			args := json.RawMessage(`{"agent":"w","input":"go"}`)
			w, sendErr = p.entry.work(t.Context(), &args)
		}()
		go func() {
			defer wg.Done()
			_, closeErr = p.beginClose(false)
		}()
		wg.Wait()
		if sendErr == nil && closeErr == nil {
			t.Fatalf("round %d: the send was let through and the close of the idle peer began", i)
		}
		if sendErr != nil && closeErr != nil {
			t.Fatalf("round %d: both refused: %v, %v", i, sendErr, closeErr)
		}
		w.over(nil)
	}
}

// A peer whose runs do not end in the bound is not closed: cancelWork says so and the
// peer goes back to the set able to run again; one whose run ends is waited for.
//
// Serial: it sets closeStopWait.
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

// A tool an agent was named and its kit does not have is told to whoever made it.
func TestAToolThatIsNotThereIsMissing(t *testing.T) {
	t.Parallel()
	read := agenttool.New("read", "a tool", func(context.Context, agenttool.NoArgs) (string, error) { return "", nil })
	kit, err := agentkit.New(t.Context(), agentkit.WithModel(&echo.Adapter{}, "echo"), agentkit.WithTools(read),
		agentkit.WithDefinition(agentkit.Definition{Tools: []string{"read", "mcp__docs__gone"}}))
	if err != nil {
		t.Fatal(err)
	}
	if got := (&peer{kit: kit}).missing([]string{"read", "mcp__docs__gone"}); !slices.Equal(got, []string{"mcp__docs__gone"}) {
		t.Errorf("missing %q", got)
	}
}
