package a2a_test

// What the session's close does with the work of an A2A caller's agent.

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentturn"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// The work an A2A caller's agent has going when the caller's runs are cut and the session
// closes is cancelled, and its end is on the caller's record once, beside the call that
// gave it. A host that ends it with the caller's task, as dax serve does, has the caller's
// agent write that, before the command the work runs is stopped: an agent told of that
// first would go on, and might end it as completed. For a host that leaves it, the close
// cancels it and writes the end.
func TestACallersWorkHasOneEndAsTheSessionCloses(t *testing.T) {
	t.Parallel()
	for name, endsWithTask := range map[string]bool{"ended with the caller's task": true, "left to the close": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			callersWorkHasOneEnd(t, endsWithTask)
		})
	}
}

func callersWorkHasOneEnd(t *testing.T, endsWithTask bool) {
	pidfile := filepath.Join(t.TempDir(), "pid")
	model := script(map[string][][2]string{
		"ALICE": {makesWith("helper", "A", "background"), sendAgent("helper", "go")},
		"A":     {startIn(serving(pidfile))},
	})
	woken := make(chan struct{}, 1)
	if !endsWithTask {
		// Once its command is stopped under it, the helper stays in its model call, so
		// that the close finds its work going.
		var asked atomic.Int32
		model.hook = func(ctx context.Context, role, _ string, outs []string) error {
			if role != "A" || len(outs) == 0 || asked.Add(1) == 1 {
				return nil
			}
			woken <- struct{}{}
			<-ctx.Done()
			return ctx.Err()
		}
	}
	s, o, _ := rolesSession(t, model, executing(t))
	var opts []fronta2a.Option
	if endsWithTask {
		opts = append(opts, fronta2a.WithEndedTasks(func(k agentturn.KeptTask) bool { return k.Tool == daxa2a.AgentSendTool }))
	}
	var mu sync.Mutex
	caller := ""
	// The callers' runs end as dax serve ends them (the root package's a2aPeers): cut by
	// a context of its own, and waited for, before the session closes.
	stop, endRuns := context.WithCancel(t.Context())
	defer endRuns()
	var going sync.WaitGroup
	exec := fronta2a.New(s.PeerConfig(), append(opts, fronta2a.WithRecorderFor(func(ctx context.Context, _ string, a *agentturn.Agent) (context.Context, func(), error) {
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
	}))...)
	callerSends(t, exec.RequestHandler(), false)
	pid := pidIn(t, pidfile)
	waitUntil(t, "the caller's agent to have handed the work over", func() bool { return len(model.of("ALICE").everRead) == 2 })
	endRuns()
	going.Wait()
	if !endsWithTask {
		select {
		case <-woken:
		case <-time.After(patience):
			t.Fatal("the helper was not told that its command ended")
		}
	}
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
