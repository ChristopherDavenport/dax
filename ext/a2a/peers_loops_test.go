package a2a

// The hub's own rules for its loops (peers_loops.go), asked of the hub
// itself.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
)

// callerIn is the caller a loopEnv says ctx is.
type callerIn struct{}

// loopEnv is an Env with a kit that records nothing, whose caller is
// what the context says.
type loopEnv struct{ extension.Env }

func (loopEnv) Kit() *agentkit.Kit                            { return &agentkit.Kit{} }
func (loopEnv) OnClose(func())                                {}
func (loopEnv) EndsWithSession(func(agentturn.KeptTask) bool) {}
func (loopEnv) Log(string, ...any)                            {}
func (loopEnv) Caller(ctx context.Context) (string, bool) {
	who, ok := ctx.Value(callerIn{}).(string)
	return who, ok
}

// A created peer's conversation the hub has no note of is refused by the
// tools: it is never taken for the main conversation.
func TestAPeersConversationWithNoNoteIsRefused(t *testing.T) {
	t.Parallel()
	h := newHub(loopEnv{}, agents.Options{})
	h.main()
	ctx := extension.WithOwner(t.Context(), "peer_nobody_main")
	_, err := h.in((*peerSet).list)(ctx, agenttool.Call{ID: "1", Args: []byte(`{}`)})
	if err == nil || !strings.Contains(err.Error(), "no note of what this conversation was given") {
		t.Errorf("agents in a conversation with no note: %v, want it refused", err)
	}
}

// callerCtx is a call of the caller's conversation who.
func callerCtx(t *testing.T, who string) context.Context {
	return context.WithValue(t.Context(), callerIn{}, who)
}

// inLoop makes a call on ctx and gives the loop's set, the call over.
func inLoop(t *testing.T, h *hub, ctx context.Context) *peerSet {
	t.Helper()
	c, done, err := h.of(ctx)
	if err != nil {
		t.Fatal(err)
	}
	done()
	return c
}

// running is the task of a message of the loop key.
func running(h *hub, key string) *mirror {
	m := &mirror{loop: key}
	h.endMu.Lock()
	defer h.endMu.Unlock()
	if h.mirrors == nil {
		h.mirrors = map[*mirror]struct{}{}
	}
	h.mirrors[m] = struct{}{}
	return m
}

// mostEnv is a loopEnv with max_subagents set.
type mostEnv struct {
	loopEnv
	most int
}

func (e mostEnv) MaxSubagents() int { return e.most }

// A loop has max_subagents messages being worked on, and a class of loops, the
// person's or the A2A callers', four times that: neither class uses up the
// other's.
func TestACallersMessagesAreNotThePersons(t *testing.T) {
	t.Parallel()
	const full = " messages to agents are being worked on, the most there may be (max_subagents)"
	people := []string{"", "peer_a_main", "peer_b_main", "peer_c_main"}
	callers := []string{"caller:a", "caller:b", "caller:c", "caller:d"}
	for _, tc := range []struct {
		name string
		most int
		full []string
		each int
		ask  string
		want string
	}{
		{"callers full, the person asks", 8, callers, 8, "", ""},
		{"the person full, a caller asks", 8, people, 8, "caller:e", ""},
		{"callers full, a caller asks", 8, callers, 8, "caller:e", "32" + full},
		{"the person full, a peer asks", 8, people, 8, "peer_d_main", "32" + full},
		{"one short of one conversation's", 8, []string{""}, 7, "", ""},
		{"one conversation's", 8, []string{""}, 8, "", "8" + full},
		{"a set value, the total", 2, people, 2, "peer_d_main", "8" + full},
		{"a very large one", math.MaxInt, []string{"caller:a"}, 16, "caller:e", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHub(mostEnv{most: tc.most}, agents.Options{})
			for _, key := range tc.full {
				for range tc.each {
					running(h, key)
				}
			}
			err := (&peerSet{hub: h, key: tc.ask}).room()
			switch {
			case tc.want == "" && err != nil:
				t.Errorf("room = %v, want some", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Errorf("room = %v, want %q", err, tc.want)
			}
		})
	}
}

// A message counts from before it is sent, until it comes to no task or its
// task takes over its place.
func TestAMessageBeingSentHasItsPlace(t *testing.T) {
	t.Parallel()
	h := newHub(mostEnv{most: 2}, agents.Options{})
	c := h.main()
	take := func() error { return c.room() }
	if err := errors.Join(take(), take()); err != nil {
		t.Fatal(err)
	}
	if take() == nil {
		t.Fatal("a third message found room")
	}
	c.unsent() // one of them came to no task
	if err := take(); err != nil {
		t.Fatalf("after one gave its place up: %v", err)
	}
	m := &mirror{loop: c.key}
	c.track(m, true) // one has its task
	if take() == nil {
		t.Fatal("the task and the message being sent leave no room")
	}
	c.forget(m)
	if err := take(); err != nil {
		t.Fatalf("after the task ended: %v", err)
	}
}

// At most 64 callers' conversations have their peers in memory: a new one
// drops the one used least recently with nothing in motion, and with all
// of them in motion it is refused.
func TestCallersLoopsAreBounded(t *testing.T) {
	t.Parallel()
	const most = 64
	name := func(i int) string { return fmt.Sprintf("c%d", i) }
	full := func(t *testing.T) *hub {
		h := newHub(loopEnv{}, agents.Options{})
		h.main()
		for i := range most {
			inLoop(t, h, callerCtx(t, name(i)))
		}
		return h
	}
	kept := func(h *hub, i int) bool {
		h.setsMu.Lock()
		defer h.setsMu.Unlock()
		return h.sets[callerKey(name(i))] != nil
	}
	count := func(h *hub) int {
		h.setsMu.Lock()
		defer h.setsMu.Unlock()
		return len(h.sets) - 1 // the main conversation's
	}

	t.Run("the least recently used goes", func(t *testing.T) {
		h := full(t)
		inLoop(t, h, callerCtx(t, name(0)))
		old := h.sets[callerKey(name(1))]
		inLoop(t, h, callerCtx(t, name(most)))
		if n := count(h); n != most {
			t.Errorf("%d callers' loops are kept, want %d", n, most)
		}
		if kept(h, 1) || !kept(h, 0) || !kept(h, most) {
			t.Errorf("kept 1 %v, 0 %v, new %v: want the second gone", kept(h, 1), kept(h, 0), kept(h, most))
		}
		if old.loopCtx.Err() == nil {
			t.Error("the dropped loop was not ended")
		}
	})

	t.Run("what is in motion stays", func(t *testing.T) {
		h := full(t)
		// The first has a call going, the second a run, the third a
		// message's task; the fourth is idle.
		_, done, err := h.of(callerCtx(t, name(0)))
		if err != nil {
			t.Fatal(err)
		}
		defer done()
		ran := h.sets[callerKey(name(1))].running()
		defer ran()
		running(h, callerKey(name(2)))
		// They are the most recently used no longer.
		h.setsMu.Lock()
		h.sets[callerKey(name(0))].used = 0
		h.setsMu.Unlock()
		inLoop(t, h, callerCtx(t, name(most)))
		for i := range 3 {
			if !kept(h, i) {
				t.Errorf("%s, at work, was dropped", name(i))
			}
		}
		if kept(h, 3) {
			t.Errorf("the idle one used least recently was kept")
		}
	})

	t.Run("all in motion", func(t *testing.T) {
		h := full(t)
		for i := range most {
			running(h, callerKey(name(i)))
		}
		_, _, err := h.of(callerCtx(t, name(most)))
		if err == nil || !strings.Contains(err.Error(), "try again later") {
			t.Errorf("one more caller = %v, want it refused for now", err)
		}
		// A caller that has a loop goes on, and so does the person.
		inLoop(t, h, callerCtx(t, name(5)))
		inLoop(t, h, t.Context())
	})
}

// A caller's peer with no call to carry the caller from does not run: it
// would run as the person's.
func TestACallersPeerWithNoOriginDoesNotRun(t *testing.T) {
	t.Parallel()
	h := newHub(loopEnv{}, agents.Options{})
	h.main()
	c := inLoop(t, h, callerCtx(t, "alice"))
	p := barePeer(c, "scout")
	_, release, err := p.record(t.Context(), SpawnIDGen("scout", 0, "main"), nil)
	if err == nil {
		release()
		t.Fatal("the run started")
	}
	if !strings.Contains(err.Error(), "no call to carry the caller from") {
		t.Errorf("record = %v", err)
	}
}

// A nested peer of the main conversation's tree with no call that sent
// its message does not run either.
func TestANestedPeerWithNoOriginDoesNotRun(t *testing.T) {
	t.Parallel()
	h := newHub(loopEnv{}, agents.Options{})
	h.main()
	h.setsMu.Lock()
	c := h.setLocked(SpawnIDGen("ay", 0, "main"), loopNote{})
	h.setsMu.Unlock()
	p := barePeer(c, "scout")
	_, release, err := p.record(t.Context(), SpawnIDGen("scout", 0, "main"), nil)
	if err == nil {
		release()
		t.Fatal("the run started")
	}
	if !strings.Contains(err.Error(), "no call to carry the caller from") {
		t.Errorf("record = %v", err)
	}
}
