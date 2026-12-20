package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"

	"github.com/ChristopherDavenport/dax/ext/boxcheck"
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
			// The service set is served by none of these: no tool, no text.
			if strings.Contains(p, boxservice.Instructions) {
				t.Error("service instructions in the prompt of a session without services")
			}
		})
	}
}
