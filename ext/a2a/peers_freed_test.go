package a2a_test

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
)

// A closed agent is let go of: its kit, its executor and what dax holds of it are
// collected, whether it was sent anything or not, and closed by the very run that
// is given its last answer too. So it is when its calls were judged in shadow:
// the judges' runner holds the names of its session and calls alone.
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
		t.Run(tc.name, func(t *testing.T) { letGoOf(t, tc.calls, tc.answered, false) })
		t.Run(tc.name+", in shadow", func(t *testing.T) { letGoOf(t, tc.calls, tc.answered, true) })
	}
}

func letGoOf(t *testing.T, calls [][2]string, closedByAnswer, shadowed bool) {
	makes := makesWith("one", "A", "bash")
	model := script(map[string][][2]string{"A": {{"bash", `{"command":"touch made"}`}}})
	ready := make(chan struct{})
	var held func() []string
	if closedByAnswer {
		model.hook = blockRole("A", ready)
	}
	var saw judgeSaw
	edit := []func(*agent.Options){func(o *agent.Options) { o.Policy.User.Allow = append(o.Policy.User.Allow, "bash") }}
	if shadowed {
		edit = append(edit, inShadow(t, &saw))
	}
	s, _, w := rolesSession(t, model, edit...)
	// A judge is asked only where a person typed something.
	if _, err := agent.Drive(agentturn.ContextWithTrigger(t.Context(), agent.AtTerminal), s, agent.Rules{}, openresponses.UserText("hello")); err != nil {
		t.Fatal(err)
	}
	model.then(map[string][][2]string{"main": append([][2]string{makes}, calls...)})
	if closedByAnswer {
		begun(t, s)
		held = w.Holds("one")
		model.then(map[string][][2]string{"main": {makes, sendAgent("one", "go"), closeCall("one")}})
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
	if shadowed && len(calls) > 0 {
		eventually(t, "the agent's call to be judged", func() bool { return len(saw.all()) > 0 })
	}
	for deadline := time.Now().Add(patience); ; time.Sleep(25 * time.Millisecond) {
		runtime.GC()
		h := held()
		if len(h) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("of the closed agent %q are held", h)
		}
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
