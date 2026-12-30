package a2a

// The steps of the session's close that no session's record shows (hub.close).

import (
	"errors"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/ext/agents"
)

// deepEnv is a loopEnv whose agents may nest.
type deepEnv struct{ loopEnv }

func (deepEnv) SubagentDepth() int { return 2 }

// From the moment the session asks which tasks end with it, no agent is made and no
// message sent; a run may still start, since the cancel of a task may need one to settle
// the calls it left waiting. Once the close is over none does.
func TestNothingBeginsOnceTheSessionCloses(t *testing.T) {
	t.Parallel()
	h := newHub(deepEnv{}, agents.Options{Model: "scripted"})
	h.main()
	h.endsWithSession(agentturn.KeptTask{Tool: "bash"})
	for name, do := range map[string]loopTool{
		`{"name":"scout","description":"looks"}`: (*peerSet).create,
		`{"agent":"scout","input":"go"}`:         (*peerSet).send,
		`{"name":"scout","drop_work":true}`:      (*peerSet).closePeer,
	} {
		if _, err := h.in(do)(t.Context(), agenttool.Call{ID: "1", Args: []byte(name)}); !errors.Is(err, errClosed) {
			t.Errorf("%s as the session closes: %v, want %v", name, err, errClosed)
		}
	}
	release, err := h.run()
	if err != nil {
		t.Fatalf("a run that settles a task, before the runs are cut: %v", err)
	}
	release()
	h.close()
	if _, err := h.run(); !errors.Is(err, errClosed) {
		t.Errorf("a run after the close: %v, want %v", err, errClosed)
	}
}

// Every run is cut and waited for, and one that does not end holds the close no longer
// than closeWait.
func TestTheCloseWaitsForTheRunsAndNotForEver(t *testing.T) {
	t.Parallel()
	for _, ends := range []bool{true, false} {
		h := newHub(loopEnv{}, agents.Options{})
		c := h.main()
		release, err := h.run()
		if err != nil {
			t.Fatal(err)
		}
		over := make(chan struct{})
		if ends {
			go func() {
				<-c.loopCtx.Done()
				time.Sleep(100 * time.Millisecond)
				close(over)
				release()
			}()
		}
		start := time.Now()
		h.close()
		took := time.Since(start)
		if c.loopCtx.Err() == nil {
			t.Error("the close cut no run")
		}
		if !ends {
			release()
			if took < closeWait-time.Second || took > closeWait+30*time.Second {
				t.Errorf("the close took %v with a run that does not end, want %v", took, closeWait)
			}
			continue
		}
		select {
		case <-over:
		default:
			t.Errorf("the close returned after %v, before the run had ended", took)
		}
	}
}
