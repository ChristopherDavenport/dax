package dax

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/agent"
)

// testClient is what the tests' sessions are to a workspace they open.
var testClient = agent.Client{Name: "dax", Version: "test"}

// openCommand opens the workspace the command argv serves.
func openCommand(ctx context.Context, argv []string) (*agent.Executor, error) {
	w, err := agent.CommandWorkspace(argv, agent.LaunchOptions{})
	if err != nil {
		return nil, err
	}
	return agent.OpenWorkspace(ctx, w, testClient)
}

// boxWorkspace is the entry of a box place served in process over t, as
// cli.go writes it, asking for the sets ask.
func boxWorkspace(t mcp.Transport, ask []string) agent.Workspace {
	return agent.Workspace{
		Dial: func(context.Context) (mcp.Transport, error) { return t, nil }, Once: true,
		Made: true, Ask: ask, Hide: boxHiddenSets,
	}
}
