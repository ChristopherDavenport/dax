package a2a_test

// Each agent of a closed one's name is of the next generation: its conversations
// are its own, in a live session and in a resumed one, and none is the closed one's.

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// readsAll has a role answer with every message it has read that is no word of the
// session's.
func readsAll(role string, m *roles) {
	m.answers = map[string]func([]string) string{role: func([]string) string {
		return role + " read " + strings.Join(m.of(role).users, " | ") + "."
	}}
}

func TestAPeerMadeUnderAClosedNamesIsNotTheClosedOnes(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{"main": {
		reviewer, sendAgent("reviewer", "one"), closeCall("reviewer"),
		reviewer, sendAgent("reviewer", "two"), goOn("reviewer", "three"),
	}})
	readsAll("R", model)
	s, o, _ := rolesSession(t, model)
	out := answered(t, s, agent.Rules{})
	if len(out) != 6 {
		t.Fatalf("%d outputs, want 6: %q", len(out), out)
	}
	read := func(out, want string) string {
		t.Helper()
		if !strings.Contains(out, "R read "+want+".") {
			t.Errorf("the agent answered %q, want it to have read %s", out, want)
		}
		return contextOf(t, out)
	}
	first, second := read(out[1], "one"), read(out[4], "two")
	if at := read(out[5], "two | three"); at != second {
		t.Errorf("the conversation went on in %s, want %s", at, second)
	}
	// After a resume the second goes on in its own conversation, and a third made
	// after another close is the next generation.
	model.then(map[string][][2]string{"main": {goOn("reviewer", "four"), closeCall("reviewer"), reviewer, sendAgent("reviewer", "five")}})
	resumed := reopened(t, s, o, model)
	if out = answered(t, resumed, agent.Rules{}); len(out) != 4 {
		t.Fatalf("%d outputs after the resume, want 4: %q", len(out), out)
	}
	read(out[0], "two | three | four")
	third := read(out[3], "five")
	ids := spawnIDsOf(t, resumed)
	for id, form := range map[string]string{first: `^peer_reviewer_c[0-9a-f]+$`, second: `^peer_reviewerG1_c[0-9a-f]+$`, third: `^peer_reviewerG2_c[0-9a-f]+$`} {
		if !regexp.MustCompile(form).MatchString(id) {
			t.Errorf("the context %s is not of the form %s", id, form)
		}
		if n := len(slices.DeleteFunc(slices.Clone(ids), func(s string) bool { return s != id })); n != 1 {
			t.Errorf("the record links %s %d times, want once: %q", id, n, ids)
		}
	}
}

// An agent_close with drop_work while a message is being worked on cuts the agent's
// run, and the message comes to nothing the agent said.
func TestPeerCloseWithDropWorkCutsAMessageBeingWorkedOn(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{"main": {reviewer, sendAgent("reviewer", "hang")}})
	started, cut := make(chan struct{}, 1), make(chan struct{}, 1)
	model.hook = func(ctx context.Context, _, last string, _ []string) error {
		if last != "hang" {
			return nil
		}
		started <- struct{}{}
		<-ctx.Done()
		cut <- struct{}{}
		return ctx.Err()
	}
	s, _, _ := rolesSession(t, model, func(o *agent.Options) {
		// Dropping work asks the person by default; the test lets it through unasked.
		o.Policy.User.Allow = append(o.Policy.User.Allow, daxa2a.CloseTool+"(peer:drop:*)")
	})
	sent := begun(t, s)[1]
	next(t, started, "run of the agent's")
	model.then(map[string][][2]string{"main": {dropping("reviewer"), listThem}})
	out := answered(t, s, agent.Rules{})
	next(t, cut, "cut of the agent's run")
	if len(out) != 2 || !strings.Contains(out[0], "Closed the agent reviewer. Its running work was cancelled") || strings.Contains(out[1], "reviewer") {
		t.Errorf("the close and agents after it: %q", out)
	}
	if late := lateOf(s, sent); late == sent || !strings.Contains(late, " canceled; ") || strings.Contains(late, "R says") {
		t.Errorf("the message came to %q, want its cancel", late)
	}
}
