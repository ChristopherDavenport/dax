package dax

import (
	"context"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/internal/herdr"
)

// shortRetry makes the retry waits milliseconds for the test.
func shortRetry(t *testing.T) {
	t.Helper()
	first, most := herdrRetryFirst, herdrRetryMax
	herdrRetryFirst, herdrRetryMax = time.Millisecond, 4*time.Millisecond
	t.Cleanup(func() { herdrRetryFirst, herdrRetryMax = first, most })
}

// waitUntil waits until ok holds.
func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(patience)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("never %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// A report herdr refuses is sent again with no new event, and the
// retry is the one that lands.
// Serial: it sets herdrRetryFirst and herdrRetryMax.
func TestHerdrSendsAFailedReportAgain(t *testing.T) {
	shortRetry(t)
	sock := newFakeHerdrSocket(t)
	sock.failNext("pane.report_agent", 1)
	c := herdr.New("w1:p1", sock.path, "dax", nil)
	h := startHerdr(c, nil, &fakeHerdrSession{id: "s1"})

	idle := func(r herdrRequest) bool { return reportOf("pane.report_agent", "idle", "s1")(r) }
	waitUntil(t, "the idle report sent twice", func() bool { return sock.count(idle) >= 2 })
	h.Close()
	if n := sock.count(idle); n != 2 {
		t.Errorf("idle reported %d times, want the refused one and its retry", n)
	}
}

// Close stops the retries: a report that keeps failing is not sent
// again once the host is closed.
// Serial: it sets herdrRetryFirst and herdrRetryMax.
func TestHerdrCloseStopsTheRetries(t *testing.T) {
	shortRetry(t)
	sock := newFakeHerdrSocket(t)
	sock.failNext("pane.report_agent", 1000)
	c := herdr.New("w1:p1", sock.path, "dax", nil)
	h := startHerdr(c, nil, &fakeHerdrSession{id: "s1"})

	reports := func(r herdrRequest) bool { return r.Method == "pane.report_agent" }
	waitUntil(t, "several refused reports", func() bool { return sock.count(reports) >= 3 })
	h.Close()
	after := sock.count(reports)
	time.Sleep(20 * time.Millisecond)
	if n := sock.count(reports); n != after {
		t.Errorf("reports went from %d to %d after Close", after, n)
	}
}

// A session the front has moved off can still deliver an event it had
// begun before the move; it must not change the state of the session
// the front is on.
func TestHerdrMoveIgnoresTheOldSessionsLateEvents(t *testing.T) {
	t.Parallel()
	sock := newFakeHerdrSocket(t)
	c := herdr.New("w1:p1", sock.path, "dax", nil)
	s1 := &fakeHerdrSession{id: "s1"}
	h := startHerdr(c, nil, s1)
	defer h.Close()

	// The subscription the host made on s1, kept as a delivery begun
	// before the move would hold it.
	var late func(context.Context, agentturn.Event) error
	s1.mu.Lock()
	for _, fn := range s1.subs {
		late = fn
	}
	s1.mu.Unlock()
	if late == nil {
		t.Fatal("the host did not subscribe to s1")
	}

	h.Move(&fakeHerdrSession{id: "s2"})
	for _, ev := range []agentturn.Event{
		&agentturn.RunStart{},
		&agentturn.Question{},
		&agentturn.RunEnd{Reason: agentturn.ReasonInputRequired},
	} {
		if err := late(context.Background(), ev); err != nil {
			t.Fatal(err)
		}
		h.mu.Lock()
		st, sess := h.state, h.sess.ID()
		h.mu.Unlock()
		if st != herdr.Idle || sess != "s2" {
			t.Errorf("after a late %T from s1: state %q on %s, want idle on s2", ev, st, sess)
		}
	}
}
