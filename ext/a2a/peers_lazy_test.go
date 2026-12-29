package a2a_test

// A resumed session's agents are built when they are sent to.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentsession"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// A session resumed with several agents on its record builds the one that is sent
// to alone: agents lists the others as not built, and one that cannot be built is
// reported lost at the message, and then in the listing.
func TestAResumedSessionBuildsOnlyThePeersSentTo(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{})
	s, o, _ := rolesSession(t, model)
	answered(t, s, agent.Rules{})
	defs := []daxa2a.Definition{{Name: "gone", Description: "needs a tool that is gone", Tools: []string{"no_such_tool"}, ResolvedModel: "scripted"}}
	for i := range 5 {
		defs = append(defs, daxa2a.Definition{Name: fmt.Sprintf("p%d", i), Description: "works", Instructions: "You are ROLE-P.", ResolvedModel: "scripted"})
	}
	for _, d := range defs {
		if _, err := s.Recorder().Annotate(t.Context(), daxa2a.PeerNS, d); err != nil {
			t.Fatal(err)
		}
	}
	list := [2]string{daxa2a.AgentsTool, `{}`}
	model.then(map[string][][2]string{"main": {sendAgent("p3", "one"), list, sendAgent("gone", "two"), list}})
	out := answered(t, reopened(t, s, o, model), agent.Rules{})
	if len(out) != 4 {
		t.Fatalf("outputs %q", out)
	}
	if !strings.Contains(out[0], "P says:") {
		t.Errorf("the message to p3 = %q, want its answer", out[0])
	}
	if !strings.Contains(out[1], `agent "p3"`) || !strings.Contains(out[1], "idle; contexts \""+contextOf(t, out[0])+"\"") {
		t.Errorf("agents = %q, want p3 and its context", out[1])
	}
	if n := strings.Count(out[1], "not started; a message to it does that"); n != 5 {
		t.Errorf("agents lists %d as not built, want the 5 others: %q", n, out[1])
	}
	const lost = "the agent gone could not be made again: "
	if !strings.Contains(out[2], lost) {
		t.Errorf("the message to gone = %q, want it lost", out[2])
	}
	if !strings.Contains(out[3], "it could not be made again (") || strings.Count(out[3], "not started; a message to it does that") != 4 {
		t.Errorf("agents after = %q, want gone lost and 4 others not built", out[3])
	}
}

// agents says which events wake a made agent, the same whether this process has built
// it or not.
func TestAgentsSaysWhichEventsWakeAnAgent(t *testing.T) {
	t.Parallel()
	es := newDeployServer(t)
	store, dir, userDir := agentsession.NewMemoryStore(), t.TempDir(), t.TempDir()
	opts := func() agent.Options { return watchOptions(t, &waking{}, es, store, dir, userDir) }
	s, err := agent.New(t.Context(), opts())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	beginMain(t, s, daxa2a.CreateTool, makes("w", "A", watchingW))
	beginMain(t, s, daxa2a.CreateTool, makes("plain", "B", ""))
	built := beginMain(t, s, daxa2a.AgentsTool, `{}`)
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := agent.Resume(t.Context(), opts(), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { again.Close() })
	for at, list := range map[string]string{"built": built, "not built": beginMain(t, again, daxa2a.AgentsTool, `{}`)} {
		if n := strings.Count(list, "; woken while a task of it is open by ci/deploy"); n != 1 {
			t.Errorf("%s: agents says it of %d agents, want w alone: %q", at, n, list)
		}
	}
}
