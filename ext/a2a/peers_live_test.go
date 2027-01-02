package a2a_test

// A made agent's run that did not end with its session, in a dax that moves on to
// another session and back.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/cas"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
)

// The resume that closes what a dead dax left passes over a run this dax is still
// writing, which ends on the record as the run itself ends it. The agent's model
// does not heed its cancel, so the run outlasts the close.
func TestAResumeLeavesARunStillGoingHere(t *testing.T) {
	t.Parallel()
	const (
		reply   = "in its reply"
		command = "with a command running"
		call    = "with a call in its reply"
	)
	for _, name := range []string{reply, command, call} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			started, release := make(chan struct{}), make(chan struct{})
			free := sync.OnceFunc(func() { close(release) })
			begin := sync.OnceFunc(func() { close(started) })
			calls := map[string][][2]string{"main": {made("builder", "B", ""), sendAgent("builder", "one")}}
			switch name {
			case command:
				calls["main"][0] = makesWith("builder", "B", "background")
				calls["B"] = [][2]string{startIn("sleep 300")}
			case call:
				calls["main"][0] = makesWith("builder", "B", "bash")
			}
			model := script(calls)
			model.hook = func(_ context.Context, role, _ string, outs []string) error {
				if name != call && role == "B" && len(outs) == len(calls["B"]) {
					begin()
					<-release
				}
				return nil
			}
			store, err := cas.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			var over openresponses.Streamer = model
			if name == call {
				over = &midReply{next: model, hold: func() { begin(); <-release }}
			}
			log := &logged{}
			first, _, _ := rolesSession(t, over, func(o *agent.Options) {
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

			// A message to the agent is refused while its run goes on, and
			// nothing of it is recorded.
			held := len(readSession(t, store, child).Entries())
			model.then(map[string][][2]string{"main": {goOn("builder", "two")}})
			out := begun(t, back)
			if len(out) != 1 || !strings.Contains(out[0], "the agent builder is still finishing earlier work") {
				t.Errorf("the message to the agent still working returned %q", out)
			}
			if n := len(readSession(t, store, child).Entries()); n != held {
				t.Errorf("the refused message wrote %d entries to the agent's session", n-held)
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
			// A run that left a call is followed by the one that answers it.
			want := 1
			if name == call {
				want = 2
			}
			if len(ends) != want || ends[0] == "error" {
				t.Errorf("the agent's runs end %q, want %d, each ended by the dax running it", ends, want)
			}

			// After it ended, the next message is taken, after all the run
			// said and without the refused one.
			model.then(map[string][][2]string{"main": {goOn("builder", "three")}, "B": nil})
			begun(t, back)
			rest(t, back)
			if users := model.of("B").users; !slices.Equal(users, []string{"one", "three"}) {
				t.Errorf("the agent's model last read the messages %q, want one and three", users)
			}
			// A response whose request is not what the record holds, as one from
			// a conversation read while it was still being written, has no hash.
			verifies(t, "the agent", readSession(t, store, child), store)
		})
	}
}

// midReply is next, but for the first request of the role B: its reply makes a
// call, and then hold, which does not heed a cancel, and fails.
type midReply struct {
	next openresponses.Streamer
	hold func()
	once sync.Once
}

func (m *midReply) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	first := false
	if r := roleMark.FindStringSubmatch(req.Instructions); r != nil && r[1] == "B" {
		m.once.Do(func() { first = true })
	}
	if !first {
		return m.next.CreateStream(ctx, req, sink)
	}
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	call, err := em.FunctionCall("", "bash")
	if err != nil {
		return err
	}
	if err := call.Arguments(`{"command":"true"}`); err != nil {
		return err
	}
	if err := call.Close(); err != nil {
		return err
	}
	m.hold()
	return errors.New("the reply stopped part way")
}
