package a2a_test

// A made agent ends with the session.

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/dax/agent"
)

// A session closed while an agent's task is held for a background command: the close
// returns in seconds, the command is stopped, the agent's model gets no request after
// the close, the message's task is ended on the record, which verifies, and the
// resumed session is told so.
//
// Serial: the close and the resume have five seconds, which load could use up.
func TestACreatedPeerEndsWithItsSession(t *testing.T) {
	pidfile := filepath.Join(t.TempDir(), "pid")
	model := script(map[string][][2]string{
		"main": {makesWith("builder", "A", "background"), sendAgent("builder", "go")},
		"A":    {startIn(serving(pidfile))},
	})
	s, o, _ := rolesSession(t, model)
	stop := replying(t.Context(), s, accepting(t).Reply)
	at := contextOf(t, begun(t, s)[1])
	pid := pidIn(t, pidfile)
	waitUntil(t, "the agent to end its turn", func() bool { return model.told("main", `[Event from the agent "builder"`, "A says:") })
	if n := len(s.Agent().Tasks()); n != 1 {
		t.Fatalf("the main agent holds %d tasks, want the message's", n)
	}
	stop()
	asked := model.of("A").requests
	model.then(map[string][][2]string{"main": {}})
	start := time.Now()
	resumed := reopened(t, s, o, model)
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("the close and the resume took %v, want under 5s", took)
	}
	waitUntil(t, "the agent's command to be stopped", func() bool { return !runs(pid) })
	if n := len(resumed.Agent().Tasks()); n != 0 {
		t.Errorf("the resumed main agent holds %d tasks", n)
	}
	answered(t, resumed, agent.Rules{})
	if n := model.of("A").requests - asked; n != 0 {
		t.Errorf("the agent's model had %d requests after the close", n)
	}
	if !model.told("main", "The task of the agent builder in the context", at, "ended when the session closed") {
		t.Errorf("the resumed session was told %q", model.of("main").users)
	}
	main, err := o.Store.Open(t.Context(), resumed.ID())
	if err != nil {
		t.Fatal(err)
	}
	verifies(t, "main", main, o.Store)
	verifies(t, "child", childOf(t, o.Store, resumed.ID(), at), o.Store)
	if !strings.Contains(entriesOf(t, main), "cancelled: session closed") {
		t.Error("the record does not say how the message's task ended")
	}
}
