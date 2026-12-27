package a2a

import (
	"context"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/extension"
)

// A permission with no call waiting on the peer has nobody to ask; any
// other question is not passed up at all.
func TestAPeersQuestionWithNoCallWaiting(t *testing.T) {
	t.Parallel()
	c := &peerSet{hub: &hub{env: kitEnv{}}, key: "main"}
	ctx := extension.WithOwner(context.Background(), c.ownerOf(SpawnIDGen("bee", 0, "main")))
	ans, err := c.hub.asking(ctx, agenttool.Elicitation{Message: "m"})
	if err != nil || ans.Action != agenttool.ActionCancel || ans.By != agenttool.ByPolicy {
		t.Errorf("a question for information: %+v, %v; want a cancel by policy", ans, err)
	}
	ctx = agentturn.ContextWithAskedCall(ctx, agentturn.AskedCall{CallID: "c", Name: "bash"})
	if _, err := c.hub.asking(ctx, agenttool.Elicitation{Message: "m"}); err == nil {
		t.Error("a permission with no call waiting was asked")
	}
}
