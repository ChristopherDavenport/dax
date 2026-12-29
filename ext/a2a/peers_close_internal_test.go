package a2a

// What the end of a peer waits for, asked of the peer.

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	"github.com/ChristopherDavenport/openresponses/echo"

	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
)

// barePeer is a peer of c's called name, served by nothing.
func barePeer(c *peerSet, name string) *peer {
	p := &peer{c: c, name: name, holder: &extension.Holder{}, unopened: map[string]string{}, cursors: map[string]*agentturn.MemoryCursors{}}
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

// Runs that go on after the peer's tasks were cancelled are cut and waited for, and one
// that does not end in the bound leaves the peer able to run again.
//
// Serial: it sets closeStopWait.
func TestTheEndOfAPeerWaitsForItsRuns(t *testing.T) {
	_, p := closeSet(t)
	p.live.Add(1)
	go func() {
		<-p.stopCtx().Done()
		time.Sleep(100 * time.Millisecond)
		p.live.Add(-1)
	}()
	if err := p.halt(t.Context()); err != nil || p.live.Load() != 0 {
		t.Fatalf("a run that ends: %v, with %d going", err, p.live.Load())
	}
	p.goesOn()
	defer func(w time.Duration) { closeStopWait = w }(closeStopWait)
	closeStopWait = 100 * time.Millisecond
	p.live.Add(1)
	if err := p.halt(t.Context()); err == nil || p.stopCtx().Err() != nil {
		t.Errorf("a run that does not end: %v, and the peer's runs %v, want an error and a peer that goes on", err, p.stopCtx().Err())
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

// What ends an agent is said by who asked for it, not by what else is going on at it.
// Only agent_close brings back what the agent made and forgets the agent; the end of its
// loop does neither, with a message on its way too, since nothing on the record says that
// it is closed; and an agent whose making was given up leaves the one before it.
func TestTheEndOfAPeerIsWhoeverAskedForIt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		call *agentCall // that asks, nil for the end of the loop
		was  string     // the model of the definition before
		want string     // that of the definition after, "" for none
		back bool
	}{
		{name: "the loop's end", want: "now"},
		{name: "agent_close", call: &agentCall{name: "w", closing: true}, back: true},
		{name: "a create given up", call: &agentCall{name: "w"}},
		{name: "another in its place given up", call: &agentCall{name: "w"}, was: "before", want: "before"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, p := closeSet(t)
			cfg := agentturn.Config{Model: &echo.Adapter{}, ModelName: "echo"}
			p.exec = fronta2a.New(cfg)
			var err error
			if p.kit, err = agentkit.New(t.Context(), agentkit.WithModel(cfg.Model, "echo")); err != nil {
				t.Fatal(err)
			}
			back := false
			p.holder.Made(func(context.Context) (string, error) { back = true; return "", nil })
			c.defs["w"] = Definition{Name: "w", Model: "now"}
			if tc.was != "" {
				p.was = Definition{Name: "w", Model: tc.was}
			}
			_, sent := c.at(t.Context(), &agentCall{ctx: t.Context(), name: "w", message: true})
			defer sent()
			ctx := t.Context()
			if tc.call != nil {
				tc.call.ctx = ctx
				ctx = context.WithValue(ctx, callKey{}, tc.call)
			}
			if _, err := p.end(ctx); err != nil {
				t.Fatal(err)
			}
			if got := c.def("w").Model; got != tc.want || back != tc.back {
				t.Errorf("the definition left is of %q, and what it made was brought back %v; want %q and %v", got, back, tc.want, tc.back)
			}
		})
	}
}
