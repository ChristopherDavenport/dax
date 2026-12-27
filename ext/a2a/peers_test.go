package a2a_test

// What the record keeps of a created peer's contexts.

import (
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
)

// Each context of a made agent is one subsession of the main session: one link
// for the context, however many messages it has, and one child session holding
// its runs in order.
func TestAMadeAgentsContextsAreSubsessions(t *testing.T) {
	t.Parallel()
	sess, o, _ := rolesSession(t, script(map[string][][2]string{"main": {
		made("reviewer", "R", ""), sendAgent("reviewer", "one"), goOn("reviewer", "two"), sendAgent("reviewer", "three"),
	}}))
	out := answered(t, sess, agent.Rules{})
	if len(out) != 4 {
		t.Fatalf("outputs %q", out)
	}
	first, other := contextOf(t, out[1]), contextOf(t, out[3])
	if contextOf(t, out[2]) != first || other == first {
		t.Fatalf("the contexts are %s, %s and %s", first, contextOf(t, out[2]), other)
	}
	links := spawnIDsOf(t, sess)
	verifies(t, "main", opened(t, o.Store, sess.ID()), o.Store)
	for at, want := range map[string][]string{first: {"one", "two"}, other: {"three"}} {
		if n := len(slices.DeleteFunc(slices.Clone(links), func(id string) bool { return id != at })); n != 1 {
			t.Errorf("the main session links %s %d times, want once", at, n)
		}
		child := childOf(t, o.Store, sess.ID(), at)
		if h := child.Header(); h.ParentSession != sess.ID() || h.SpawnedBy != at {
			t.Errorf("%s: header parent_session=%q spawned_by=%q", at, h.ParentSession, h.SpawnedBy)
		}
		if n := len(child.Roots()); n != 1 {
			t.Errorf("%s: %d roots, want 1", at, n)
		}
		users := func(entries []agentsession.Entry) (said []string) {
			for _, e := range entries {
				if it, ok := e.(*agentsession.ItemEntry); ok {
					if m, ok := it.Item.(*openresponses.Message); ok && m.Role == openresponses.RoleUser {
						said = append(said, m.Text())
					}
				}
			}
			return said
		}
		if got := users(child.Path(child.Leaf())); !slices.Equal(got, want) || len(users(child.Entries())) != len(want) {
			t.Errorf("%s: user messages %q, want %q, each once", at, strings.Join(got, ","), want)
		}
		verifies(t, "child "+at, child, o.Store)
	}
}

// opened is the session called id.
func opened(t *testing.T, store agentsession.Store, id string) *agentsession.Session {
	t.Helper()
	s, err := store.Open(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
