package agent

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"

	"github.com/ChristopherDavenport/dax/ext/boxcheck"
	"github.com/ChristopherDavenport/dax/ext/boxpeer"
	"github.com/ChristopherDavenport/dax/ext/boxservice"
)

// claimedSet is a set of the ID and version a claim-only extension names, with
// one tool for each of its names.
func claimedSet(id, version string, names ...string) toolset.Builder {
	return func(toolset.Env) (toolset.Set, error) {
		var tools []agenttool.Tool
		for _, n := range names {
			tools = append(tools, agenttool.NewFunc(n, "A tool.", json.RawMessage(`{"type":"object"}`),
				func(context.Context, agenttool.Call) (agenttool.Result, error) { return agenttool.Text("ok"), nil }))
		}
		return toolset.Set{ID: id, Version: version, Tools: tools}, nil
	}
}

// A claim-only extension has its tools and its instructions exactly when the
// executor serves its set at the version it runs: a set not served, or served at
// another version, is a session without them, never a session that fails to start.
func TestAClaimOnlyExtensionFollowsWhatTheExecutorServes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		sets   []toolset.Builder
		bound  bool
		unbind bool // a version note is written
	}{
		{"served", []toolset.Builder{claimedSet(box.CheckSetID, box.CheckSetVersion, boxcheck.Tools...)}, true, false},
		{"not served", nil, false, false},
		{"another version", []toolset.Builder{claimedSet(box.CheckSetID, "99", boxcheck.Tools...)}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ex := offerOver(t, tc.sets...)
			o := offeredOptions(t, &scripted{}, ex)
			o.Extensions = append(o.Extensions, boxcheck.New(boxcheck.Options{}), boxservice.New(boxservice.Options{}))
			skip, notes := ex.unbound(o.Extensions)
			if (len(notes) > 0) != tc.unbind || (skip[box.CheckSetID]) != tc.unbind {
				t.Errorf("notes %q skip %v, want a note %v", notes, skip, tc.unbind)
			}
			if tc.unbind && !strings.HasSuffix(notes[0], "the session goes on without it") {
				t.Errorf("note %q", notes[0])
			}
			s, err := New(context.Background(), o)
			if err != nil {
				t.Fatalf("the session did not start: %v", err)
			}
			defer s.Close()
			names := toolNames(s)
			for _, n := range boxcheck.Tools {
				if got := slices.Contains(names, n); got != tc.bound {
					t.Errorf("tool %s offered %v, want %v", n, got, tc.bound)
				}
			}
			p := s.systemPrompt()
			if got := strings.Contains(p, boxcheck.Instructions); got != tc.bound {
				t.Errorf("check instructions in the prompt: %v, want %v", got, tc.bound)
			}
			// Env.SystemPrompt, which a sub-agent's prompt is built from, is this
			// (the real peer path is ext/agents TestAPeersPromptFollowsTheMainSessionsBoundChecks).
			if got := strings.Contains(s.systemPrompt("dax-coding"), boxcheck.Instructions); got != tc.bound {
				t.Errorf("check instructions in a sub-agent's prompt: %v, want %v", got, tc.bound)
			}
			// No tool of an unbound set under its plain or its prefixed name.
			if !tc.bound {
				for _, n := range names {
					if slices.Contains(boxcheck.Tools, n) || strings.HasPrefix(n, "workspace-mcp_check__") {
						t.Errorf("the session offers %s though the check set is not bound", n)
					}
				}
			}
			if tc.unbind {
				if again, notes := ex.unbound(o.Extensions); len(notes) != 0 || !again[box.CheckSetID] {
					t.Errorf("a second reading said %q again (skip %v): once for an executor", notes, again)
				}
			}
			// The service set is served by none of these: no tool, no text.
			if strings.Contains(p, boxservice.Instructions) {
				t.Error("service instructions in the prompt of a session without services")
			}
		})
	}
}

// servedTool is a tool of a set, named name, whose call claims the subjects, as
// the box's tools claim the place and their own subject.
func servedSet(id string, tools map[string][]string) toolset.Builder {
	return func(toolset.Env) (toolset.Set, error) {
		var out []agenttool.Tool
		for _, n := range slices.Sorted(maps.Keys(tools)) {
			var fc []agenttool.FactCall
			for _, subj := range tools[n] {
				a, _ := json.Marshal(map[string]string{"subject": subj})
				fc = append(fc, agenttool.FactCall{Args: a, Text: subj})
			}
			out = append(out, agenttool.NewFunc(n, "A tool.", json.RawMessage(`{"type":"object"}`),
				func(context.Context, agenttool.Call) (agenttool.Result, error) { return agenttool.Text("ran"), nil },
				agenttool.WithFacts(func(context.Context, json.RawMessage) (agenttool.Facts, error) {
					return agenttool.Facts{Calls: fc}, nil
				})))
		}
		return toolset.Set{ID: id, Version: "1", Tools: out}, nil
	}
}

// In an executor session that is no box whose executor serves the peer and service
// sets, dax-peer's and dax-service's tools are bound, the service paragraph is in the
// prompt, and the shipped rules allow the calls unasked as in a box. A tool of the
// same name from another set (under its prefixed name) is not theirs and asks.
func TestAServedPeerAndServiceSetAreBoundAndAllowedUnasked(t *testing.T) {
	sets := []toolset.Builder{
		servedSet(box.PeerSetID, map[string][]string{"bring": {"place:p1", "peer:bring:h1"}, "derived": {"place:p1", "peer:derived"}}),
		servedSet(box.ServiceSetID, map[string][]string{"services": {"place:p1", "service:status"}, "service_logs": {"place:p1", "service:logs:db"}, "service_restart": {"place:p1", "service:restart:db"}}),
	}
	// An offering may not list one name twice, so a same-named tool of another set is
	// served by an executor that does not serve the claimed set.
	other := []toolset.Builder{servedSet("acme/other", map[string][]string{"bring": {"acme:bring"}, "service_restart": {"acme:restart"}})}
	for _, tc := range []struct {
		call   string
		asks   bool
		served []toolset.Builder
	}{
		{"bring", false, sets}, {"derived", false, sets}, {"services", false, sets}, {"service_logs", false, sets}, {"service_restart", false, sets},
		{"acme_other__bring", true, other}, {"acme_other__service_restart", true, other},
	} {
		t.Run(tc.call, func(t *testing.T) {
			ctx := context.Background()
			o := offeredOptions(t, &scripted{calls: [][2]string{{tc.call, `{}`}}}, offerOver(t, tc.served...))
			o.Extensions = append(o.Extensions, boxpeer.New(nil), boxservice.New(boxservice.Options{}))
			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			names := toolNames(s)
			if !tc.asks {
				for _, n := range append(slices.Clone(boxpeer.Tools), boxservice.Tools...) {
					if !slices.Contains(names, n) {
						t.Errorf("tool %s is not bound: %v", n, names)
					}
				}
			}
			if got := strings.Contains(s.systemPrompt(), boxservice.Instructions); got == tc.asks {
				t.Errorf("the service paragraph in the prompt: %v, want %v", got, !tc.asks)
			}
			var asked []string
			if _, err := promptOn(ctx, s, "go", func(c *openresponses.FunctionCall, _ string) bool {
				asked = append(asked, c.Name)
				return true
			}); err != nil {
				t.Fatal(err)
			}
			if (len(asked) > 0) != tc.asks {
				t.Errorf("asked about %v, want asked %v", asked, tc.asks)
			}
			if outs := outputs(s); len(outs) != 1 || outs[0] != "ran" {
				t.Errorf("outputs %q", outs)
			}
		})
	}
}
