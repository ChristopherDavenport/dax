package a2a_test

// What the session's close does with the work of an A2A caller's agent.

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentturn"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
)

// The work an A2A caller's agent has going when the session closes is cancelled, its
// command stopped, and its end is on the caller's record once, beside the call that gave
// it: the caller's own agent has let go of it, so nobody else writes one.
func TestACallersWorkHasOneEndAsTheSessionCloses(t *testing.T) {
	t.Parallel()
	pidfile := filepath.Join(t.TempDir(), "pid")
	model := script(map[string][][2]string{
		"ALICE": {makesWith("helper", "A", "background"), sendAgent("helper", "go")},
		"A":     {startIn(serving(pidfile))},
	})
	s, o, _ := rolesSession(t, model, executing(t))
	var mu sync.Mutex
	caller := ""
	// The callers' runs end as dax serve ends them (the root package's a2aPeers): cut by
	// a context of its own, and waited for, before the session closes.
	stop, endRuns := context.WithCancel(t.Context())
	defer endRuns()
	var going sync.WaitGroup
	exec := fronta2a.New(s.PeerConfig(), fronta2a.WithRecorderFor(func(ctx context.Context, _ string, a *agentturn.Agent) (context.Context, func(), error) {
		p, err := s.OpenPeer(ctx, "")
		if err != nil {
			return nil, nil, err
		}
		mu.Lock()
		caller = p.ID()
		mu.Unlock()
		rctx, detach, err := p.Attach(ctx, a, "A2A caller")
		if err != nil {
			return nil, nil, err
		}
		going.Add(1)
		rctx, cancel := context.WithCancel(rctx)
		unhook := context.AfterFunc(stop, cancel)
		return rctx, func() {
			unhook()
			cancel()
			detach()
			going.Done()
		}, nil
	}))
	callerSends(t, exec.RequestHandler(), false)
	pid := pidIn(t, pidfile)
	waitUntil(t, "the caller's agent to have handed the work over", func() bool { return len(model.of("ALICE").everRead) == 2 })
	endRuns()
	going.Wait()
	if err := exec.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the command to be stopped", func() bool { return !runs(pid) })
	mu.Lock()
	defer mu.Unlock()
	record, err := o.Store.Open(t.Context(), caller)
	if err != nil {
		t.Fatal(err)
	}
	ended(t, "the caller", record, "cancelled: session closed")
}
