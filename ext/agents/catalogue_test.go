package agents_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/policy"
)

// lastTools are the tools of the main agent's last request.
func (m *picking) lastTools() []openresponses.Tool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.tools)
}

// fnNames are the names of the function tools among ts.
func fnNames(ts []openresponses.Tool) []string {
	var out []string
	for _, rt := range ts {
		if tl, ok := rt.(*openresponses.FunctionTool); ok {
			out = append(out, tl.Name)
		}
	}
	return out
}

// modelArgDesc is the description of the named tool's model argument.
func modelArgDesc(t *testing.T, ts []openresponses.Tool, name string) string {
	t.Helper()
	for _, rt := range ts {
		tl, ok := rt.(*openresponses.FunctionTool)
		if !ok || tl.Name != name {
			continue
		}
		var schema struct {
			Properties map[string]struct {
				Description string `json:"description"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(tl.Parameters, &schema); err != nil {
			t.Fatal(err)
		}
		return schema.Properties["model"].Description
	}
	t.Fatalf("no tool %s among %q", name, fnNames(ts))
	return ""
}

// catalogue is two entries, fast the default, listed out of order.
func catalogue(withDefault bool) []agents.ModelEntry {
	yes := true
	return []agents.ModelEntry{
		{Name: "fast", Provider: "p", Model: "x-1", Use: "quick work", Effort: "high", Think: &yes, Default: withDefault},
		{Name: "big", Provider: "q", Model: "x-9", Use: "hard work"},
	}
}

// A peer_create names an entry of the catalogue by name, which runs its
// model id at its effort, unasked; an entry's id is unasked too; any
// other id, the primary's among them, asks; the roles are refused,
// naming the entries; naming none runs the default entry.
func TestAPeerNamesACatalogueEntry(t *testing.T) {
	for _, tc := range []struct {
		name, model string
		asks        int
		ran         string
		effort      string
		output      string
	}{
		{name: "no model runs the default entry", ran: "x-1", effort: "high"},
		{name: "an entry by name runs its id and effort", model: "fast", ran: "x-1", effort: "high"},
		{name: "another entry by name", model: "big", ran: "x-9"},
		{name: "an entry's id is not asked about", model: "x-9", ran: "x-9"},
		{name: "a raw id asks", model: "opus-9", asks: 1, ran: "opus-9"},
		{name: "the primary's id asks, being unlisted", model: "pro", asks: 1, ran: "pro"},
		{name: "main is refused naming the entries", model: "main", output: "name one of the entries big, fast"},
		{name: "subagent is refused naming the entries", model: "subagent", output: "name one of the entries big, fast"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := &picking{parent: scripted{calls: onModel(tc.model, nil, false)}}
			o := withPeers(t, model, &agents.Options{Models: catalogue(true)})
			o.Model = "pro"
			o.Policy = &policy.Settings{Builtin: true, Fallback: "allow"}
			s, err := agent.New(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			asks := 0
			if _, err := prompt(context.Background(), s, "go", func(c *openresponses.FunctionCall, reason string) bool {
				asks++
				return true
			}); err != nil {
				t.Fatal(err)
			}
			if asks != tc.asks {
				t.Errorf("asked %d times, want %d", asks, tc.asks)
			}
			ran := model.models()
			switch {
			case tc.ran == "" && len(ran) != 0:
				t.Errorf("a peer ran on %q, want none", ran)
			case tc.ran != "" && (len(ran) == 0 || ran[0] != tc.ran):
				t.Errorf("the peer ran on %q, want %q", ran, tc.ran)
			case tc.ran != "" && model.efforts[0] != tc.effort && tc.effort != "":
				t.Errorf("the peer ran at effort %q, want %q", model.efforts[0], tc.effort)
			}
			if tc.output != "" {
				if out := outputs(s); len(out) == 0 || !strings.Contains(out[0], tc.output) {
					t.Errorf("the main agent read %q, want %q", out, tc.output)
				}
			}
		})
	}
}

// fork is offered with or without a sub-agent default, and its guide
// speaks of preferring a peer only with one; peer_create is offered with
// one, its model argument listing the entries sorted by name, the default
// marked.
func TestForkIsOfferedWithOrWithoutASubagentDefault(t *testing.T) {
	const listed = "The model the sub-agent runs, by the name of one of these entries: big (q): hard work; fast (p): quick work (default). Or a model id as the provider spells it, which asks the user first"
	for _, tc := range []struct {
		name   string
		sub    agents.Options
		create bool
		listed string
	}{
		{name: "a catalogue with a default", sub: agents.Options{Models: catalogue(true)}, create: true, listed: listed},
		{name: "a catalogue with no default", sub: agents.Options{Models: catalogue(false)}},
		{name: "no catalogue and no sub-agent model", sub: agents.Options{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := &picking{}
			o := options(t, model, nil)
			o.Extensions = append(o.Extensions, agents.New(tc.sub), daxa2a.New(daxa2a.Options{Subagent: tc.sub}))
			s, err := agent.New(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if _, err := prompt(context.Background(), s, "go", nil); err != nil {
				t.Fatal(err)
			}
			names := fnNames(model.lastTools())
			if slices.Contains(names, daxa2a.CreateTool) != tc.create || !slices.Contains(names, agents.ForkTool) || slices.Contains(names, "task") {
				t.Errorf("tools %q: want peer_create %v, fork and no task", names, tc.create)
			}
			instr := s.Agent().Config().Instructions
			if !strings.Contains(instr, "fork: work that depends") || strings.Contains(instr, "prefer a peer") != tc.create {
				t.Errorf("the guide to fork, want the peer clause %v:\n%s", tc.create, instr)
			}
			if tc.listed != "" {
				if got := modelArgDesc(t, model.lastTools(), daxa2a.CreateTool); got != tc.listed {
					t.Errorf("peer_create's model argument says %q, want %q", got, tc.listed)
				}
			}
		})
	}
}
