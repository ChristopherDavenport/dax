package a2a

// An MCP server's question, worded by dax with the server's name, keeps
// that wording up through a created peer to its caller (peers_loops.go,
// hub.asking): the person reads one prefix, not "a tool asks:" over it.

import (
	"context"
	"testing"

	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/extension"
)

func TestAPeersMCPQuestionKeepsItsMarkUpToTheCaller(t *testing.T) {
	for _, marked := range []bool{true, false} {
		var got string
		var gotMark bool
		origin := agenttool.ContextWithElicitor(context.Background(), func(ctx context.Context, q agenttool.Elicitation) (agenttool.Answer, error) {
			got, gotMark = q.Message, extension.MCPAsk(ctx)
			return agenttool.Answer{Action: agenttool.ActionAccept}, nil
		})
		c := &peerSet{hub: &hub{env: kitEnv{}}, key: "main"}
		owner := c.ownerOf(SpawnID("bee", "main"))
		c.origins = map[string]context.Context{owner: origin}

		ctx := extension.WithOwner(context.Background(), owner)
		if marked {
			ctx = extension.WithMCPAsk(ctx)
		}
		if _, err := c.hub.asking(ctx, agenttool.Elicitation{Message: `the MCP server "srv" asks: go?`}); err != nil {
			t.Fatal(err)
		}
		if want := `[the peer bee] the MCP server "srv" asks: go?`; got != want {
			t.Errorf("marked=%v: the caller was asked %q, want %q", marked, got, want)
		}
		if gotMark != marked {
			t.Errorf("marked=%v: the caller's context is marked %v", marked, gotMark)
		}
	}
}

// With no call waiting on the peer there is nobody to ask: an error the
// MCP side turns into a cancel (agent.mcpAsker).
func TestAPeersQuestionWithNoCallWaitingIsAnError(t *testing.T) {
	c := &peerSet{hub: &hub{env: kitEnv{}}, key: "main"}
	ctx := extension.WithOwner(extension.WithMCPAsk(context.Background()), c.ownerOf(SpawnID("bee", "main")))
	if _, err := c.hub.asking(ctx, agenttool.Elicitation{Message: "m"}); err == nil {
		t.Error("a question with no call waiting was asked")
	}
}
