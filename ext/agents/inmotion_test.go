package agents

import (
	"context"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
)

// moving lists the running jobs in the order they started, and drops
// one as its task ends, in any state.
func TestMovingListsTheRunningJobs(t *testing.T) {
	b := &backgrounds{}
	if got := b.moving(); got != nil {
		t.Errorf("idle = %+v", got)
	}
	var lt agenttool.LocalTasks
	release := make(chan struct{})
	defer close(release)
	var jobs []*job
	for _, c := range []struct{ name, call, task string }{{"explore", "c1", "find x"}, {"task", "c2", "fix y"}, {"explore", "c3", "find z"}} {
		j, err := b.reserve(c.name, c.call, c.task)
		if err != nil {
			t.Fatal(err)
		}
		j.t, _ = lt.Start(context.Background(), func(ctx context.Context) (agenttool.Result, error) {
			select {
			case <-release:
			case <-ctx.Done():
			}
			return agenttool.Text("x"), nil
		})
		jobs = append(jobs, j)
	}
	m := b.moving()
	if len(m) != 3 || m[0].ID != "explore-1" || m[1].Kind != "sub-agent" || m[1].ID != "task-2" || m[1].What != "task: fix y" || m[1].State != "running" || m[1].Started.IsZero() {
		t.Fatalf("moving = %+v", m)
	}
	_ = jobs[1].t.Cancel(context.Background())
	<-jobs[1].t.Done()
	if got := b.moving(); len(got) != 2 || got[0].ID != "explore-1" || got[1].ID != "explore-3" {
		t.Errorf("after one ended = %+v", got)
	}
}
