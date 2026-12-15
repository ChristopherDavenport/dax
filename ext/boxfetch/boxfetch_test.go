package boxfetch

import (
	"slices"
	"testing"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/workspace-mcp/box"

	"github.com/ChristopherDavenport/dax/extension"
)

// New claims the box's fetch set under the tool's own name: it builds no tool
// of its own, owns no kit tool, and keeps the fetch to the person. Each field
// is checked as a table row, the name the extension is recorded under first.
func TestNewClaimsTheBoxsFetchSet(t *testing.T) {
	e := New()
	for _, tc := range []struct {
		name string
		ok   bool
	}{
		{"the extension's name", e.Name == "dax-box"},
		{"the box's fetch set and its version", e.Set == extension.ToolSet{ID: box.FetchSetID, Version: box.FetchSetVersion}},
		{"the tool kept to the person", slices.Equal(e.PersonOnly, []string{"fetch"})},
		{"no Tools builder: the tool comes from the set", e.Tools == nil},
		{"no Kit: the extension adds no tool of its own", e.Kit == nil},
		{"no Owns: the set's tool is not one of its kit's", len(e.Owns) == 0},
		{"the fetch says where it acts: the workspace", e.Origins["fetch"] == toolview.Workspace},
	} {
		if !tc.ok {
			t.Errorf("%s: New() = %+v", tc.name, e)
		}
	}
}
