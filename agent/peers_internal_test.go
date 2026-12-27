package agent

import (
	"context"
	"errors"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/openresponses/echo"

	"github.com/ChristopherDavenport/dax/policy"
)

// A reply that came before the last view went stands; only a question
// given up for want of a view is nobody's to answer.
func TestAReplyBeforeTheLastViewWentStands(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errNoOne)
	accept := agenttool.Answer{Action: agenttool.ActionAccept}
	if ans, err := orNoOne(ctx)(accept, nil); err != nil || ans.Action != agenttool.ActionAccept {
		t.Errorf("a reply that won the race: %+v, %v; want it to stand", ans, err)
	}
	if _, err := orNoOne(ctx)(agenttool.Answer{}, ctx.Err()); !errors.Is(err, errNoOne) {
		t.Errorf("a question given up: %v, want nobody to answer", err)
	}
	if _, err := orNoOne(context.Background())(agenttool.Answer{}, context.Canceled); !errors.Is(err, context.Canceled) {
		t.Errorf("a question cut off otherwise: %v, want its own error", err)
	}
}

// A late result a conversation's agent queues for its next run (a task
// an abort cancelled) is written to the conversation's session, never
// the served one: the session's agent queues its own through the
// session's recorder, and a caller's configuration, a copy of the
// session's, must not carry that.
func TestACallersLateResultIsQueuedInItsOwnSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &echo.Adapter{})
	o.Policy = &policy.Settings{Builtin: true, Fallback: "allow"}
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.ag.Config().RedeliverLate == nil {
		t.Fatal("the session's agent queues late results through no recorder; the test has nothing to tell apart")
	}
	cfg := s.PeerConfig()
	if cfg.RedeliverLate != nil {
		t.Fatal("a caller's configuration queues late results through the served session's recorder")
	}
	p, err := s.OpenPeer(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	a := agentturn.New(cfg)
	rctx, detach, err := p.Attach(ctx, a, "A2A caller")
	if err != nil {
		t.Fatal(err)
	}
	defer detach()
	entries := func(id string) int {
		sess, err := s.store.Open(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return len(sess.Entries())
	}
	served, own := entries(s.ID()), entries(p.ID())
	redeliver := a.Config().RedeliverLate
	if redeliver == nil {
		t.Fatal("an attached conversation queues late results through no recorder")
	}
	if err := redeliver(rctx, a, openresponses.UserText("a late result")); err != nil {
		t.Fatal(err)
	}
	if got := entries(s.ID()); got != served {
		t.Errorf("the served session grew from %d to %d entries: a caller's late result was written into it", served, got)
	}
	if got := entries(p.ID()); got <= own {
		t.Errorf("the conversation's session holds %d entries, as before: its late result is on no record", got)
	}
	if a.State().Steering != 1 {
		t.Errorf("the conversation's agent holds %d queued inputs, want the late result", a.State().Steering)
	}
}
