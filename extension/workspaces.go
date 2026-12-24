package extension

import (
	"context"

	mcpclient "github.com/ChristopherDavenport/agenttool/mcpclient"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Workspaces joins to the session the places an extension makes (Env.Workspaces), each an
// MCP server of the session, its tools mcp__<name>__<tool>. No A2A caller has them, /mcp
// remove does not take one, and nothing says they act on this machine.
//
// Join and Leave have the session list its tools again, which runs the hooks that filter
// them: call neither while holding a lock such a hook takes. Leave comes only after Join
// has returned, and one at a time for a name.
type Workspaces interface {
	// Join connects w's server and has w.Make make the place over that connection. It is
	// for an isolated copy the person approved: every tool of it is granted for the
	// session by one rule, mcp__<name>__*, which is never kept for the project. A deny or
	// an ask of the person's still holds. A name /mcp add would refuse is refused, and a
	// failure leaves no server.
	Join(ctx context.Context, w NewWorkspace) error
	// Leave closes the connection of a workspace Join returned, which is what holds its
	// place: work to keep is brought back first.
	Leave(name string) error
}

// NewWorkspace is a workspace to join to the session.
type NewWorkspace struct {
	// Name is the workspace's and its server's: lowercase letters, digits and hyphens, a
	// letter first, at most 20.
	Name string
	// Transport is a new connection to the server that makes the place.
	Transport mcp.Transport
	// Options are the connection's own, applied before the session's, so a
	// mcpclient.WithClientOptions here keeps MCP Tasks. No mcpclient.WithReconnect: a
	// new session of the server holds no place.
	Options []mcpclient.Option
	// Make makes the place over the connection and returns the maker's id of it, which
	// a grant is bound to. A maker never gives one id twice.
	Make func(ctx context.Context, r *mcpclient.Remote) (placeID string, err error)
}
