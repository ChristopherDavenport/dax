package a2a_test

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/ChristopherDavenport/dax/agent"
)

// A closed agent is let go of: its kit, its executor and what dax holds of it are
// collected, whether it was sent anything or not, and closed by the very run that
// is given its last answer too.
//
// Serial: what another test's agents hold is not this one's.
func TestAClosedAgentIsLetGoOf(t *testing.T) {
	for _, tc := range []struct {
		name  string
		calls [][2]string
		// answered closes the agent from the run that its late result starts.
		answered bool
	}{
		{name: "sent nothing"},
		{name: "sent a message", calls: [][2]string{sendAgent("one", "go")}},
		{name: "closed as its answer arrives", calls: [][2]string{sendAgent("one", "go")}, answered: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := script(map[string][][2]string{"main": append([][2]string{makesWith("one", "A")}, tc.calls...)})
			ready := make(chan struct{})
			var held func() []string
			if tc.answered {
				model.hook = blockRole("A", ready)
			}
			s, _, w := rolesSession(t, model)
			if tc.answered {
				begun(t, s)
				held = w.Holds("one")
				model.then(map[string][][2]string{"main": {makesWith("one", "A"), sendAgent("one", "go"), closeCall("one")}})
				close(ready)
				rest(t, s)
			} else {
				answered(t, s, agent.Rules{})
				held = w.Holds("one")
				model.then(map[string][][2]string{"main": {closeCall("one")}})
				answered(t, s, agent.Rules{})
			}
			if n := w.Made(); n != 0 {
				t.Fatalf("%d agents are left, want the one closed", n)
			}
			for range 40 {
				if runtime.GC(); len(held()) == 0 {
					break
				}
				time.Sleep(25 * time.Millisecond)
			}
			if h := held(); len(h) != 0 {
				t.Errorf("of the closed agent %q are held", h)
			}
		})
	}
}

// blockRole holds the requests of role until ready is closed.
func blockRole(role string, ready <-chan struct{}) func(context.Context, string, string, []string) error {
	return func(ctx context.Context, r, _ string, _ []string) error {
		if r != role {
			return nil
		}
		select {
		case <-ready:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
