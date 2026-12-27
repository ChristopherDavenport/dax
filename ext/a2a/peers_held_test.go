package a2a_test

// What a loop may hand on is the loop's, not the call's: a nested agent built
// again, by a message after a resume or after its creator's task was cancelled, is
// given what its creator holds and is at the level it was.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentsession"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// readers are a session in which ay, holding read and what makes and reaches
// agents, makes bee with the default tools and cee with read, and sends each a
// message; each of the two then tries to send to the other. ay does not answer
// "hang" until its run is cancelled.
func readers() *roles {
	m := script(map[string][][2]string{
		"main": {makesWith("ay", "A", append(reachTools, "read")...), sendAgent("ay", "go")},
		"A":    {made("bee", "B", ""), makesWith("cee", "C", "read"), sendAgent("bee", "go"), sendAgent("cee", "go")},
		"B":    {sendAgent("cee", "over")},
		"C":    {sendAgent("bee", "over")},
	})
	m.hook = hangs
	return m
}

// hangs is a hook that leaves a role's message "hang" unanswered until its run is
// cancelled.
func hangs(ctx context.Context, _, last string, _ []string) error {
	if last == "hang" {
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}

// onlyRead checks what bee and cee were offered: read, nothing that writes, runs
// or makes agents, as before, and an agent_send that reaches their sender alone.
func onlyRead(t *testing.T, m *roles, requests int, before map[string][]string) map[string][]string {
	t.Helper()
	offered := map[string][]string{}
	for _, role := range []string{"B", "C"} {
		saw := m.of(role)
		offered[role] = saw.tools
		if saw.requests != requests {
			t.Errorf("%s was asked %d times, want %d", role, saw.requests, requests)
		}
		if !slices.Contains(saw.tools, "read") {
			t.Errorf("%s is offered %v, want read", role, saw.tools)
		}
		if !strings.Contains(saw.read, "you may send to sender alone") {
			t.Errorf("%s sending to an agent was told %q, want it refused", role, saw.read)
		}
		for _, name := range []string{"write", "edit", "bash", daxa2a.CreateTool, daxa2a.CloseTool, daxa2a.AgentsTool} {
			if slices.Contains(saw.tools, name) {
				t.Errorf("%s is offered %s, which its creator does not hand it: %v", role, name, saw.tools)
			}
		}
		if before != nil && !slices.Equal(saw.tools, before[role]) {
			t.Errorf("%s is offered %v, before it was %v", role, saw.tools, before[role])
		}
	}
	return offered
}

// again is a second round: ay goes on, and goes on with bee and cee.
func again() map[string][][2]string {
	return map[string][][2]string{"main": {goOn("ay", "again")}, "A": {goOn("bee", "again"), goOn("cee", "again")}}
}

func TestANestedPeerBuiltAgainAfterAResumeIsGivenWhatItsCreatorHolds(t *testing.T) {
	t.Parallel()
	model := readers()
	s, o, _ := rolesSession(t, model)
	answered(t, s, agent.Rules{})
	before := onlyRead(t, model, 2, nil)
	model.then(again())
	answered(t, reopened(t, s, o, model), agent.Rules{})
	onlyRead(t, model, 4, before)
}

func TestANestedPeerBuiltAgainAfterACancelIsGivenWhatItsCreatorHolds(t *testing.T) {
	t.Parallel()
	model := readers()
	s, _, w := rolesSession(t, model)
	out := answered(t, s, agent.Rules{})
	before := onlyRead(t, model, 2, nil)

	// ay's loop ends with its cancelled task.
	key := contextOf(t, out[1])
	if !slices.Contains(w.Loops(), key) {
		t.Fatalf("the loops are %q, want ay's, %s", w.Loops(), key)
	}
	model.then(map[string][][2]string{"main": {goOn("ay", "hang")}})
	begun(t, s)
	eventually(t, "ay to be asked", func() bool { return slices.Contains(model.of("A").everUsers, "hang") })
	model.then(map[string][][2]string{"main": {{daxa2a.AgentCancelTool, `{"agent":"ay","task":"$TASK"}`}}})
	answered(t, s, agent.Rules{})
	eventually(t, "ay's loop to end", func() bool { return !slices.Contains(w.Loops(), key) })

	model.then(again())
	answered(t, s, agent.Rules{})
	onlyRead(t, model, 4, before)
}

// A definition on the record that names a tool its creator does not hold is
// refused when the agent is built, and its conversations are kept.
func TestANestedPeersDefinitionNamingWhatItsCreatorDoesNotHoldIsRefused(t *testing.T) {
	t.Parallel()
	model := readers()
	s, o, _ := rolesSession(t, model)
	out := answered(t, s, agent.Rules{})
	aID := agentsession.SpawnedSessionID(s.ID(), contextOf(t, out[1]))
	asked := model.of("B").requests
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(daxa2a.Definition{Name: "bee", Description: "d", Instructions: "You are ROLE-B.", Tools: []string{"bash"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.Store.Append(t.Context(), aID, &agentsession.CustomEntry{NS: daxa2a.PeerNS, Data: data}); err != nil {
		t.Fatal(err)
	}
	for _, message := range [][2]string{sendAgent("bee", "again"), goOn("bee", "again")} {
		model.then(map[string][][2]string{"main": {goOn("ay", "again")}, "A": {message}})
		s = reopened(t, s, o, model)
		answered(t, s, agent.Rules{})
		for _, want := range []string{"bash is not one of your tools", "conversations are kept"} {
			if got := model.of("A").read; !strings.Contains(got, want) {
				t.Errorf("sending %s gave %q, want %q", message[1], got, want)
			}
		}
	}
	if n := model.of("B").requests - asked; n != 0 {
		t.Errorf("bee ran %d times", n)
	}
}

// A level past max_subagent_depth is refused after a resume as before it.
func TestANestedPeerBuiltAgainIsAtTheLevelItWas(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{
		"main": {makesWith("ay", "A", reachTools...), sendAgent("ay", "go")},
		"A":    {makesWith("dee", "D", reachTools...), sendAgent("dee", "go")},
		"D":    {makesWith("eee", "E", reachTools...)},
	})
	s, o, _ := rolesSession(t, model, depth(1))
	answered(t, s, agent.Rules{})
	refused := func(when string) {
		t.Helper()
		if got := model.of("D").read; !strings.Contains(got, "sub-agents nest at most 1 deep") {
			t.Errorf("%s: %q, want it refused", when, got)
		}
	}
	refused("before the resume")
	model.then(map[string][][2]string{"main": {goOn("ay", "again")}, "A": {goOn("dee", "again")}, "D": {makesWith("eff", "E", reachTools...)}})
	n := model.of("D").requests
	answered(t, reopened(t, s, o, model), agent.Rules{})
	if model.of("D").requests == n {
		t.Fatal("dee was not asked after the resume")
	}
	refused("after the resume")
}

// The context of the call that sent to a conversation is kept while the
// conversation can still run, and no longer.
func TestACallsContextIsKeptOnlyWhileItsConversationMayRun(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{
		"main": {makesWith("ay", "A", append(reachTools, "read")...), sendAgent("ay", "go")},
		"A":    {makesWith("bee", "B", "read"), sendAgent("bee", "go")},
	})
	model.hook = hangs
	s, _, w := rolesSession(t, model)
	answered(t, s, agent.Rules{})
	eventually(t, "the calls' contexts to go once the messages are answered", func() bool { return w.Origins() == 0 })
	model.then(map[string][][2]string{"main": {goOn("ay", "hang")}})
	begun(t, s)
	if n := w.Origins(); n != 1 {
		t.Errorf("%d calls' contexts are kept while a message runs, want one", n)
	}
	for _, task := range s.Agent().Tasks() {
		toolOf(t, s, "task_cancel", fmt.Sprintf(`{"id":%q}`, task.ID()))
	}
	rest(t, s)
	eventually(t, "the call's context to go once the message is cancelled", func() bool { return w.Origins() == 0 })
}
