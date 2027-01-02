package a2a_test

// A made agent's run that did not end with its session, in a dax that moves on to
// another session and back.

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/cas"

	"github.com/ChristopherDavenport/dax/agent"
)

// The resume that closes what a dead dax left passes over a run this dax is still
// writing, which ends on the record as the run itself ends it. The agent's model
// does not heed its cancel, so the run outlasts the close.
func TestAResumeLeavesARunStillGoingHere(t *testing.T) {
	t.Parallel()
	for name, command := range map[string]bool{"in its reply": false, "with a command running": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			started, release := make(chan struct{}), make(chan struct{})
			free := sync.OnceFunc(func() { close(release) })
			calls := map[string][][2]string{"main": {made("builder", "B", ""), sendAgent("builder", "one")}}
			if command {
				calls["main"][0] = makesWith("builder", "B", "background")
				calls["B"] = [][2]string{startIn("sleep 300")}
			}
			model := script(calls)
			model.hook = func(_ context.Context, role, _ string, outs []string) error {
				if role == "B" && len(outs) == len(calls["B"]) {
					close(started)
					<-release
				}
				return nil
			}
			store, err := cas.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			log := &logged{}
			first, _, _ := rolesSession(t, model, func(o *agent.Options) {
				o.Store, o.Log = store, log.log
				o.Policy.User.Allow = append(o.Policy.User.Allow, "bash")
			})
			t.Cleanup(free)
			begun(t, first)
			next(t, started, "request of the agent's that does not end")
			id := first.ID()
			child := agentSessions(t, store, id)["builder"]

			other, err := first.Reopen(t.Context(), "")
			if err != nil {
				t.Fatal(err)
			}
			defer other.Close()
			closed := make(chan error, 1)
			go func() { closed <- first.Close() }()
			eventually(t, "the close to give up on the run", func() bool {
				return strings.Contains(log.String(), "runs still going")
			})
			back, err := other.Reopen(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			defer back.Close()
			if !unended(t, store, child) {
				t.Error("the resume ended a run that was still going")
			}
			if !strings.Contains(log.String(), "still has a run going here") {
				t.Errorf("the resume did not say it left the agent's session: %s", log)
			}

			free()
			<-closed
			eventually(t, "the run's end", func() bool { return !unended(t, store, child) })
			sess := readSession(t, store, child)
			var ends []string
			for _, e := range sess.Entries() {
				if r, ok := e.(*agentsession.RunEntry); ok && r.Phase == "end" {
					ends = append(ends, r.Reason)
				}
			}
			if len(ends) != 1 {
				t.Errorf("the agent's one run ends %q, want once", ends)
			}
			verifies(t, "the agent", sess, store)
		})
	}
}
