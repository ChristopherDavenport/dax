package agents

import (
	"context"
	"testing"

	"github.com/ChristopherDavenport/agentturn"
)

// inMotion lists the running jobs in the order they started, and drops
// one as it ends, in any state.
func TestInMotionListsTheRunningJobs(t *testing.T) {
	b := &backgrounds{}
	if got := b.inMotion(); got != nil {
		t.Errorf("idle = %+v", got)
	}
	for _, c := range []struct{ name, call, task string }{{"explore", "c1", "find x"}, {"task", "c2", "fix y"}, {"explore", "c3", "find z"}} {
		if _, err := b.reserve(context.Background(), c.name, c.call, c.task); err != nil {
			t.Fatal(err)
		}
	}
	got := b.inMotion()
	if len(got) != 3 || got[0].id != "explore-1" || got[1].id != "task-2" || got[1].name != "task" || got[1].task != "fix y" || got[0].started.IsZero() {
		t.Fatalf("running = %+v", got)
	}
	if m := b.moving(); len(m) != 3 || m[1].Kind != "sub-agent" || m[1].ID != "task-2" || m[1].What != "task: fix y" || m[1].State != "running" || !m[1].Started.Equal(got[1].started) {
		t.Errorf("moving = %+v", m)
	}
	// Aborted ends are quiet: nothing is delivered.
	b.ended("c2", &agentturn.RunEnd{Reason: agentturn.ReasonAborted})
	if got := b.inMotion(); len(got) != 2 || got[0].id != "explore-1" || got[1].id != "explore-3" {
		t.Errorf("after one ended = %+v", got)
	}
	if m := (&backgrounds{}).moving(); m != nil {
		t.Errorf("idle moving = %+v", m)
	}
}
