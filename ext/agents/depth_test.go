package agents_test

// The nesting limit counts peers that create peers.

import (
	"context"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/policy"
)

// A peer the main agent creates may create its own to max_subagent_depth
// levels below it, and an agent_create past that is refused with the
// setting's name.
func TestPeersNestToTheSessionsDepth(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		depth *int
		limit int
		want  int
	}{
		{"none nested", new(0), 0, 1},
		{"one level", new(1), 1, 2},
		{"two levels", new(2), 2, 3},
		{"the default, three", nil, 3, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Every peer creates another, handing the peer tools on, until
			// one is refused.
			again := peerCalls("again", "again", map[string]any{"tools": []string{"read", daxa2a.CreateTool, daxa2a.AgentSendTool}})
			model := &sideModels{parent: scripted{calls: again}, child: scripted{calls: again}}
			o := withPeers(t, model, &agents.Options{})
			o.MaxSubagentDepth = tc.depth
			o.Policy = &policy.Settings{Builtin: true, Fallback: "allow"}
			s, err := agent.New(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { s.Close() })
			if _, err := prompt(context.Background(), s, "go", nil); err != nil {
				t.Fatal(err)
			}
			model.mu.Lock()
			defer model.mu.Unlock()
			started, refused := 0, ""
			for _, req := range model.childReqs {
				out := itemsOutputs(req.Input)
				if out == "" {
					started++
				}
				if strings.Contains(out, "max_subagent_depth") {
					refused = out
				}
			}
			if started != tc.want {
				t.Errorf("%d peers ran, want %d", started, tc.want)
			}
			want := "agent_create: sub-agents nest at most " + string(rune('0'+tc.limit)) + " deep below the ones the main agent starts (max_subagent_depth); do this part yourself"
			if !strings.Contains(refused, want) {
				t.Errorf("the creation past the limit read %q, want %q", refused, want)
			}
		})
	}
}
