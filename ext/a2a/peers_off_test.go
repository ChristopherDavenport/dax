//go:build oldroute

package a2a_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
)

// With sub-agents off, the agents setting false or no sub-agent default,
// a created peer the record holds is not run: a message to it is refused
// with why and which setting does it, and peers lists it as such. A
// configured agent is sent to as before.
func TestACreatedPeerIsNotRunWithSubagentsOff(t *testing.T) {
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
			up := serve(t, echoing{})
			store := agentsession.NewMemoryStore()
			dir, userDir := t.TempDir(), t.TempDir()
			options := func(model openresponses.Streamer, o daxa2a.Options) agent.Options {
				out := peerOptions(model, store, dir, userDir)
				out.Policy.User.Allow = append(out.Policy.User.Allow, "peer(staging)")
				o.Remotes, o.CardTimeout = []daxa2a.Remote{{Name: "staging", URL: up.URL}}, 2*time.Second
				out.Extensions = []extension.Extension{coding.New(0), daxa2a.New(o)}
				return out
			}
			ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
			defer cancel()
			drive := func(s *agent.Session) []string {
				t.Helper()
				end, err := driven(t, ctx, s, agent.Rules{}, openresponses.UserText("go"))
				if err != nil || end.Reason != agentturn.ReasonDone {
					t.Fatalf("the run: %+v, %v", end, err)
				}
				return outputs(end)
			}
			first, err := agent.New(t.Context(), options(conversing(), daxa2a.Options{Subagent: scriptedSub}))
			if err != nil {
				t.Fatal(err)
			}
			if out := drive(first); len(out) != 4 || !strings.Contains(out[1], "peer saw 1 user messages: [one]") {
				t.Fatalf("the first session's outputs = %q", out)
			}
			id := first.ID()
			if err := first.Close(); err != nil {
				t.Fatal(err)
			}

			// The script counts every output of the transcript, the first
			// session's among them, so its calls follow that session's.
			model := &peerScript{calls: append(conversing().calls, [][2]string{
				{daxa2a.ListTool, `{}`},
				{daxa2a.ListTool, `{"name":"reviewer"}`},
				{daxa2a.SendTool, `{"peer":"reviewer","input":"two"}`},
				{daxa2a.AgentSendTool, `{"agent":"staging","input":"hi"}`},
				{daxa2a.ListTool, `{}`},
			}...)}
			resumed, err := agent.Resume(t.Context(), options(model, tc.off), id)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { resumed.Close() })
			out := drive(resumed)
			if len(out) != 5 {
				t.Fatalf("outputs = %q", out)
			}
			for i, listed := range []string{out[0], out[1], out[4]} {
				if !strings.Contains(listed, "reviewer: created, in this session") ||
					!strings.Contains(listed, "not run, and a message to it is refused: "+tc.why) ||
					strings.Contains(listed, "a message to it builds it") || strings.Contains(listed, "peer_create") {
					t.Errorf("list %d = %q, want the reviewer listed as not run", i, listed)
				}
			}
			if strings.Contains(out[0], "staging") {
				t.Errorf("the list of peers holds the configured agent: %q", out[0])
			}
			if want := "the peer reviewer is not run: " + tc.why; !strings.Contains(out[2], want) {
				t.Errorf("peer_send to the recorded peer = %q, want %q", out[2], want)
			}
			if !strings.Contains(out[3], "echo: hi") {
				t.Errorf("agent_send to the configured agent = %q, want its answer", out[3])
			}
			model.mu.Lock()
			defer model.mu.Unlock()
			if n := len(model.peerInstr); n != 0 {
				t.Errorf("the recorded peer's model was asked %d times", n)
			}
		})
	}
}
