package a2a_test

import (
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
)

// With sub-agents off, the agents setting false or no sub-agent default,
// a created peer the record holds is not run: a message to it is refused
// with why and which setting does it, and agents lists it as such. A
// configured agent is sent to as before.
func TestACreatedPeerIsNotRunWithSubagentsOff(t *testing.T) {
	t.Parallel()
	const noModel = "sub-agents are off in this session: no model is set for them (subagent_model, or with a models catalogue subagent_default)"
	noDefault := agents.Options{Models: []agents.ModelEntry{{Name: "deep", Model: "scripted", Use: "hard work"}}}
	for _, tc := range []struct {
		name string
		off  daxa2a.Options
		why  string
	}{
		{name: "agents off", off: daxa2a.Options{Subagent: scriptedSub, NoCreate: true},
			why: `sub-agents are off in this session: the agents setting is false (config "agents", --agents)`},
		{name: "no sub-agent model", off: daxa2a.Options{}, why: noModel},
		{name: "a catalogue with no default", off: daxa2a.Options{Subagent: noDefault}, why: noModel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			up := serve(t, echoing{})
			store := agentsession.NewMemoryStore()
			dir, userDir := t.TempDir(), t.TempDir()
			options := func(model openresponses.Streamer, o daxa2a.Options) agent.Options {
				out := peerOptions(model, store, dir, userDir)
				out.Policy.User.Allow = append(out.Policy.User.Allow, "peer(staging)")
				o.Remotes, o.CardTimeout = []daxa2a.Remote{{Name: "staging", URL: up.URL}}, patience
				out.Extensions = []extension.Extension{coding.New(0), daxa2a.New(o)}
				return out
			}
			first, err := agent.New(t.Context(), options(&told{}, daxa2a.Options{Subagent: scriptedSub}))
			if err != nil {
				t.Fatal(err)
			}
			beginMain(t, first, daxa2a.CreateTool, makes("reviewer", "R", ""))
			_, one := tellMain(t, first, daxa2a.AgentSendTool, agentCall("reviewer", "one", ""))
			if !strings.Contains(one, `R heard ["one"]`) {
				t.Fatalf("the first session's answer = %q", one)
			}
			id := first.ID()
			if err := first.Close(); err != nil {
				t.Fatal(err)
			}

			model := &told{}
			resumed, err := agent.Resume(t.Context(), options(model, tc.off), id)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { resumed.Close() })
			// The listing is the same before and after it was sent to.
			for i := range 2 {
				listed := beginMain(t, resumed, daxa2a.AgentsTool, `{}`)
				if !strings.Contains(listed, "reviewer: created, in this session") ||
					!strings.Contains(listed, "not run, and a message to it is refused: "+tc.why) ||
					strings.Contains(listed, "a message to it builds it") || strings.Contains(listed, "agent_create") ||
					!strings.Contains(listed, `agent "staging"`) {
					t.Errorf("list %d = %q, want the reviewer listed as not run beside the configured agent", i, listed)
				}
				for _, more := range []string{"", `,"context":"` + contextOf(t, one) + `"`} {
					if out := beginMain(t, resumed, daxa2a.AgentSendTool, agentCall("reviewer", "two", more)); !strings.Contains(out, "the agent reviewer is not run: "+tc.why) {
						t.Errorf("a message to the recorded peer = %q", out)
					}
				}
			}
			if _, out := tellMain(t, resumed, daxa2a.AgentSendTool, agentCall("staging", "hi", "")); !strings.Contains(out, "echo: hi") {
				t.Errorf("agent_send to the configured agent = %q, want its answer", out)
			}
			if n := model.requests("R"); n != 0 {
				t.Errorf("the recorded peer's model was asked %d times", n)
			}
		})
	}
}
