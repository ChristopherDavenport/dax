package a2a_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"

	"github.com/ChristopherDavenport/dax/agent"
)

// Closing an agent ends what each of its conversations was granted at the
// session's engine, and nothing of another agent's.
func TestClosingAnAgentEndsWhatItWasGranted(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{"main": {
		makesWith("one", "A"), makesWith("two", "B"), sendAgent("one", "go"), sendAgent("two", "go"),
	}})
	s, _, _ := rolesSession(t, model)
	answered(t, s, agent.Rules{})
	eng := s.Kit.Engine()
	rules, err := agentpolicy.ParseRules("read")
	if err != nil {
		t.Fatal(err)
	}
	scoped := func(spawn string) context.Context {
		return agentpolicy.ContextWithGrantScope(t.Context(), s.Kit.GrantScope(t.Context())+"/"+agentsession.SpawnedSessionID(s.ID(), spawn))
	}
	granted := func(spawn string) int { return len(eng.GrantsFor(scoped(spawn))) }
	of := map[string]string{}
	for _, id := range spawnIDsOf(t, s) {
		of[strings.Split(id, "_")[1]] = id
		eng.GrantSet(scoped(id), agentpolicy.RuleSet{Source: agentpolicy.Source{Name: "test", Trusted: true}, Allow: rules})
	}
	if granted(of["one"]) != 1 || granted(of["two"]) != 1 {
		t.Fatalf("not granted: %v", of)
	}
	model.then(map[string][][2]string{"main": {closeCall("one")}})
	answered(t, s, agent.Rules{})
	if one, two := granted(of["one"]), granted(of["two"]); one != 0 || two != 1 {
		t.Errorf("after the close, %d grants of the closed agent's and %d of the other's, want 0 and 1", one, two)
	}
}

// Two conversations with one agent are two to its kit, so that neither folds the
// other's transcript, also where the session records nothing.
func TestAnAgentsConversationsAreApart(t *testing.T) {
	t.Parallel()
	for _, recorded := range []bool{true, false} {
		model := script(map[string][][2]string{"main": {makesWith("one", "A"), sendAgent("one", "go"), sendAgent("one", "go too")}})
		s, _, w := rolesSession(t, model, func(o *agent.Options) {
			if !recorded {
				o.Store = nil
			}
		})
		answered(t, s, agent.Rules{})
		if s.Info().Recorded != recorded {
			t.Fatalf("recorded %v, want %v", s.Info().Recorded, recorded)
		}
		if got := w.Scopes("one"); len(got) != 2 || got[0] == got[1] || slices.Contains(got, s.Kit.GrantScope(t.Context())) {
			t.Errorf("recorded %v: the conversations' scopes are %q", recorded, got)
		}
	}
}
