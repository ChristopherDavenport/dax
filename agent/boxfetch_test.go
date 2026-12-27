package agent

import (
	"context"
	"slices"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"

	"github.com/ChristopherDavenport/dax/ext/boxfetch"
	"github.com/ChristopherDavenport/dax/extension"
)

// fetchSet is the box's fetch set as the box serves it: one tool, fetch,
// which answers "fetch ran".
func fetchSet(toolset.Env) (toolset.Set, error) {
	return toolset.Set{ID: box.FetchSetID, Version: box.FetchSetVersion, Tools: []agenttool.Tool{fn("fetch", nil)}}, nil
}

// A box's fetch is dax-box's tool under its own name: the session offers it
// as fetch, not prefixed, and the default policy asks the person before it
// runs. Allowed, it runs and its answer is the call's output.
func TestTheBoxsFetchIsDaxBoxsToolUnprefixedAndAsked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	model := &scripted{calls: [][2]string{{"fetch", `{}`}}}
	o := offeredOptions(t, model, offerOver(t, fetchSet))
	o.Extensions = []extension.Extension{boxfetch.New()}
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if names := toolNames(s); !slices.Contains(names, "fetch") {
		t.Fatalf("the session does not offer fetch: %v", names)
	}
	var asked []string
	if _, err := promptOn(ctx, s, "fetch the packages", func(c *openresponses.FunctionCall, _ string) bool {
		asked = append(asked, c.Name)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(asked, []string{"fetch"}) {
		t.Errorf("asked about %v, want fetch asked once", asked)
	}
	if outs := outputs(s); len(outs) != 1 || outs[0] != "fetch ran" {
		t.Errorf("outputs %q, want fetch ran", outs)
	}
}
