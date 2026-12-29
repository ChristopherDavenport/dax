package workspaces

import (
	"context"
	"slices"
	"testing"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	wsbox "github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/maker"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Every tool of the box server's that acts on a place rather than in it is in the list
// dax keeps out of every model's reach, so that a new one cannot appear unseen.
func TestEveryHarnessToolIsListed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// A box server that is only listed: no place is made of its maker.
	srv, err := wsbox.NewServer(wsbox.Options{
		Name: "dax", Version: "test", Maker: struct{ workspace.Maker }{},
		ExecArgv: func(context.Context, string, []string) ([]string, error) { return nil, nil },
		Offer:    func(workspace.Made) []string { return nil },
		Sets:     []toolset.Builder{toolset.Standard()},
		Request:  workspace.MakeRequest{Location: t.TempDir(), Image: "fake"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	st, ct := sdk.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, st); err != nil {
		t.Fatal(err)
	}
	remote, err := connect.Dial(ctx, func(context.Context) (sdk.Transport, error) { return ct, nil }, connect.ConnectOptions{
		Name: "dax", Version: "test", Sets: []string{wsbox.PlacesSetID, connect.MakerSetID},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	tools, err := remote.Tools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	listed := 0
	for _, tl := range tools {
		if tl.Set == wsbox.PlaceSetID || tl.Set == wsbox.PlacesSetID || tl.Set == connect.MakerSetID {
			listed++
			if !slices.Contains(harness, tl.Name()) {
				t.Errorf("%s of %s is not in harness", tl.Name(), tl.Set)
			}
		}
	}
	if listed < 12 {
		t.Errorf("only %d tools of the place and places sets", listed)
	}
	// The maker set's, which a box server does not serve.
	for _, n := range []string{maker.ToolMake, maker.ToolReturn, maker.ToolAbandon, maker.ToolStatus, maker.ToolDiscards, maker.ToolSweep} {
		if !slices.Contains(harness, n) {
			t.Errorf("maker's %s is not in harness", n)
		}
	}
}
