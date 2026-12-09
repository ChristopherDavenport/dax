package dax

import (
	"context"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/openresponses/echo"
)

// bareControl is an agent as the Control a front drives.
type bareControl struct {
	agentturn.Control
	ag *agentturn.Agent
}

func (c bareControl) Agent() *agentturn.Agent { return c.ag }

// A one-shot run does not wait forever on input queued with nothing to
// take it: a delivery starts no run, so awaitTasks returns once it has
// stayed queued, leaving it on the record for a resume.
func TestAwaitTasksReturnsOnInputNoRunWillTake(t *testing.T) {
	a := agentturn.New(agentturn.Config{Model: &echo.Adapter{}})
	if err := a.Redeliver(context.Background(), openresponses.UserText("a process exited")); err != nil {
		t.Fatal(err)
	}
	if st := a.State(); st.Steering == 0 || st.Running {
		t.Fatalf("state = %+v, want a queued steer and no run", st)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	if _, err := awaitTasks(ctx, bareControl{a, a}, agent.Rules{}, nil); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != nil {
		t.Fatal("awaitTasks waited until the timeout")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("awaitTasks took %v", d)
	}
}
