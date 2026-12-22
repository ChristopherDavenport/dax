package agent

// A held task's permission with nobody to answer it waits in the
// session's elicitor until somebody can (plane.go, elicit).

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/internal/heldtask"
)

type answered struct {
	ans agenttool.Answer
	err error
}

// waitingSession is a session with nobody answering, and the questions it
// puts to whoever subscribes.
func waitingSession(t *testing.T) (*Session, chan agentturn.Question, chan string) {
	t.Helper()
	o := options(t, &scripted{})
	o.ViewGrace = 50 * time.Millisecond
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, make(chan agentturn.Question, 16), make(chan string, 16)
}

// follow sends what a subscriber is told of questions to asked and closed.
func follow(asked chan agentturn.Question, closed chan string) func(context.Context, agentturn.Event) error {
	return func(_ context.Context, ev agentturn.Event) error {
		switch e := ev.(type) {
		case *agentturn.Question:
			asked <- *e
		case *agentturn.QuestionClosed:
			closed <- e.ID
		}
		return nil
	}
}

// elicitHeld asks a held task's permission, as agentturn and a created
// peer do, and returns where its answer arrives.
func elicitHeld(ctx context.Context, s *Session) chan answered {
	ctx = agentturn.ContextWithAskedCall(heldtask.With(ctx), agentturn.AskedCall{CallID: "c1", Name: "bash", Args: json.RawMessage(`{}`)})
	got := make(chan answered, 1)
	go func() {
		ans, err := s.elicit(ctx, agenttool.Elicitation{Message: "allow bash?"})
		got <- answered{ans, err}
	}()
	return got
}

func stillWaits(t *testing.T, got chan answered, asked chan agentturn.Question, when string) {
	t.Helper()
	select {
	case a := <-got:
		t.Fatalf("%s: the question ended: %+v, %v", when, a.ans, a.err)
	case q := <-asked:
		t.Fatalf("%s: the question was asked: %q", when, q.Elicitation.Message)
	case <-time.After(200 * time.Millisecond):
	}
}

func shown(t *testing.T, asked chan agentturn.Question, when string) agentturn.Question {
	t.Helper()
	select {
	case q := <-asked:
		return q
	case <-time.After(2 * time.Second):
		t.Fatalf("%s: the question was not asked", when)
		return agentturn.Question{}
	}
}

func ended(t *testing.T, got chan answered) answered {
	t.Helper()
	select {
	case a := <-got:
		return a
	case <-time.After(2 * time.Second):
		t.Fatal("the question did not end")
		return answered{}
	}
}

func TestAHeldPermissionIsAskedWhenAFrontStartsAnswering(t *testing.T) {
	s, asked, closed := waitingSession(t)
	defer s.Subscribe(follow(asked, closed))()
	got := elicitHeld(t.Context(), s)
	stillWaits(t, got, asked, "with nobody answering")

	// A call's own permission is not held up behind it: nobody can
	// answer it, so it is cancelled at once.
	inCall := agentturn.ContextWithAskedCall(t.Context(), agentturn.AskedCall{CallID: "c2", Name: "bash"})
	if ans, err := s.elicit(inCall, agenttool.Elicitation{Message: "allow?"}); err != nil || ans.Action != agenttool.ActionCancel {
		t.Fatalf("a call's permission beside it: %+v, %v", ans, err)
	}

	defer s.Answering()()
	q := shown(t, asked, "once a front answers")
	if err := s.Reply(t.Context(), q.ID, agenttool.Answer{Action: agenttool.ActionAccept}); err != nil {
		t.Fatal(err)
	}
	if a := ended(t, got); a.err != nil || a.ans.Action != agenttool.ActionAccept {
		t.Errorf("answer %+v, %v", a.ans, a.err)
	}
	if n := len(asked); n != 0 {
		t.Errorf("asked %d more times", n)
	}
}

func TestAWithdrawnHeldPermissionStopsWaiting(t *testing.T) {
	s, asked, closed := waitingSession(t)
	defer s.Subscribe(follow(asked, closed))()
	ctx, withdraw := context.WithCancel(t.Context())
	got := elicitHeld(ctx, s)
	stillWaits(t, got, asked, "with nobody answering")
	withdraw()
	if a := ended(t, got); !errors.Is(a.err, context.Canceled) {
		t.Errorf("answer %+v, %v, want the context's error", a.ans, a.err)
	}
}

// An A2A caller's question waits for a view, which a front answering is
// not, and when the last view goes while it is shown it waits for the
// next.
func TestAnA2ACallersHeldPermissionWaitsForAView(t *testing.T) {
	s, asked, closed := waitingSession(t)
	// As dax serve holds it, for as long as the session is served.
	defer s.Answering()()
	got := elicitHeld(context.WithValue(t.Context(), peerKey{}, "caller (session x)"), s)
	stillWaits(t, got, asked, "with no view")
	// A front answering is not a view: nothing changes for it.
	defer s.Answering()()
	stillWaits(t, got, asked, "with another front answering")

	leave := s.SubscribeView(follow(asked, closed))
	first := shown(t, asked, "when a view attaches")
	if !strings.Contains(first.Elicitation.Message, "caller (session x)") {
		t.Errorf("the question %q does not name the caller", first.Elicitation.Message)
	}
	// The view goes without answering, and past the grace the question is
	// closed, which a subscriber that is no view is told.
	gone := make(chan string, 16)
	defer s.Subscribe(follow(make(chan agentturn.Question, 16), gone))()
	leave()
	select {
	case id := <-gone:
		if id != first.ID {
			t.Fatalf("closed %q, want %q", id, first.ID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the question was not closed once the view had gone")
	}
	stillWaits(t, got, asked, "once the view has gone")

	next := make(chan agentturn.Question, 16)
	defer s.SubscribeView(follow(next, make(chan string, 16)))()
	q := shown(t, next, "when the next view attaches")
	if err := s.Reply(t.Context(), q.ID, agenttool.Answer{Action: agenttool.ActionAccept}); err != nil {
		t.Fatal(err)
	}
	if a := ended(t, got); a.err != nil || a.ans.Action != agenttool.ActionAccept {
		t.Errorf("answer %+v, %v", a.ans, a.err)
	}
	if n := len(next); n != 0 {
		t.Errorf("the next view was asked %d more times", n)
	}
}
