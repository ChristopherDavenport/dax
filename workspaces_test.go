package dax

import (
	"testing"

	"github.com/ChristopherDavenport/dax/agent"
)

// /mcp says where a server runs by the workspace's name when the session has
// more than one, and as it did when it has one.
func TestMCPListingNamesTheWorkspace(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		m    agent.MCPServerInfo
		want string
	}{
		{agent.MCPServerInfo{Placement: agent.PlacedHost}, "on this machine"},
		{agent.MCPServerInfo{Placement: agent.PlacedWorkspace, Where: "container app:/work"}, "in the workspace container app:/work"},
		{agent.MCPServerInfo{Placement: agent.PlacedHost, Workspace: "laptop"}, "on laptop"},
		{agent.MCPServerInfo{Placement: agent.PlacedWorkspace, Where: "container app:/work", Workspace: "dax-app-1"}, "in dax-app-1"},
		{agent.MCPServerInfo{Placement: agent.PlacedOffered, Where: "container app:/work", Workspace: "dax-app-1"}, "offered by dax-app-1"},
		{agent.MCPServerInfo{Placement: agent.PlacedURL, Where: "https://mcp.example", Workspace: "laptop"}, "at https://mcp.example, reached from laptop"},
		{agent.MCPServerInfo{Placement: agent.PlacedServersWorkspace, Where: "remote https://s.example:/w", Workspace: "s.example"}, "offered by the servers workspace s.example"},
		{agent.MCPServerInfo{Placement: agent.PlacedOffered, Where: "container app:/work", Workspace: "gh", OwnContainer: true}, "in a container of its own (gh)"},
	} {
		if got := placedText(c.m); got != c.want {
			t.Errorf("%+v: %q, want %q", c.m, got, c.want)
		}
	}
}
