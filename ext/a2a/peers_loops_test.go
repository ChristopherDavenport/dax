package a2a

// The hub's own rules for its loops (peers_loops.go), asked of the hub
// itself.

import (
	"context"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
)

// callerIn is the caller a loopEnv says ctx is.
type callerIn struct{}

// loopEnv is an Env with a kit that records nothing, whose caller is
// what the context says.
type loopEnv struct{ extension.Env }

func (loopEnv) Kit() *agentkit.Kit                 { return &agentkit.Kit{} }
func (loopEnv) OnClose(func())                     {}
func (loopEnv) InMotion(func() []extension.Moving) {}
func (loopEnv) Log(string, ...any)                 {}
func (loopEnv) Caller(ctx context.Context) (string, bool) {
	who, ok := ctx.Value(callerIn{}).(string)
	return who, ok
}

// A created peer's conversation the hub has no note of is refused by the
// peer tools: it is never taken for the main conversation.
func TestAPeersConversationWithNoNoteIsRefused(t *testing.T) {
	h := newHub(loopEnv{}, agents.Options{})
	h.main()
	ctx := extension.WithOwner(t.Context(), "peer_nobody_main")
	_, err := h.listCall(ctx, agenttool.Call{ID: "1", Args: []byte(`{}`)})
	if err == nil || !strings.Contains(err.Error(), "no note of what this conversation was given") {
		t.Errorf("peers in a conversation with no note: %v, want it refused", err)
	}
}
