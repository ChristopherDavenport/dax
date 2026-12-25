package extension

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/ChristopherDavenport/agenttool"
	mcpclient "github.com/ChristopherDavenport/agenttool/mcpclient"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/tool"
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
	// Find is what w.Make returned of the joined workspace that goes by name, none while
	// it is closing.
	Find(name string) (Joined, bool)
	// Tool is the tool called name of a joined workspace, as the session calls a
	// server's, one the session's tool filter keeps out included.
	Tool(name string) (agenttool.Tool, bool)
	// Files is the files of the workspace called name, read only, for paths relative to
	// its root (they have no root of their own, so no path is absolute). None for one
	// that is gone or closing.
	Files(name string) (*tool.Files, bool)
	// Occupy notes an agent made to work in name, by what it is called; working, which
	// takes no lock of the caller's, says whether it works now.
	Occupy(name, agent string, working func() bool)
	// Closing marks name as closing and then names the agents Occupy noted in it that
	// work now: an agent that takes its turn and then asks Find is named here or is
	// refused there. reopen takes the mark off, for a workspace that stays open.
	Closing(name string) (working []string, reopen func())
}

// Holder is what a created peer holds of the made workspaces, put on the context of its
// runs (WithHolder). The main agent has none: it holds the session's tools.
type Holder struct {
	// Session says the peer was given a tool of the session's own.
	Session bool
	above   *Holder
	mu      sync.Mutex
	tools   []string
	closers []func(context.Context) (string, error)
}

// Under is the holder of a peer made by h's, h being nil for the main agent.
func (h *Holder) Under() *Holder { return &Holder{above: h} }

// Add notes tools of made workspaces that the peer holds.
func (h *Holder) Add(tools ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.tools = append(h.tools, tools...)
}

// Tools are the names of the tools noted.
func (h *Holder) Tools() []string {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.tools)
}

// Made notes a workspace the peer made. close ends it, bringing its work back, and
// answers what became of it, "" for one already ended.
func (h *Holder) Made(close func(context.Context) (string, error)) {
	for ; h != nil; h = h.above {
		h.mu.Lock()
		h.closers = append(h.closers, close)
		h.mu.Unlock()
	}
}

// Close ends what h's peer and those under it made, oldest first, so a source closes
// before its copies, and stops at one that fails.
func (h *Holder) Close(ctx context.Context) (string, error) {
	h.mu.Lock()
	closers := slices.Clone(h.closers)
	h.mu.Unlock()
	var said []string
	for _, c := range closers {
		s, err := c(ctx)
		if s != "" {
			said = append(said, s)
		}
		if err != nil {
			return strings.Join(said, "\n"), err
		}
	}
	return strings.Join(said, "\n"), nil
}

type holderKey struct{}

// WithHolder marks ctx as a run of the created peer h is of.
func WithHolder(ctx context.Context, h *Holder) context.Context {
	return context.WithValue(ctx, holderKey{}, h)
}

// HolderFrom is the Holder WithHolder put on ctx, nil for the main agent.
func HolderFrom(ctx context.Context) *Holder {
	h, _ := ctx.Value(holderKey{}).(*Holder)
	return h
}

// Joined is a workspace as it was made.
type Joined struct {
	// ID is the maker's id of its place, which a grant is bound to. A maker never
	// gives one id twice.
	ID string
	// Tools are the names, as the session has them, of the tools an agent made to
	// work in it is given.
	Tools []string
	// Statement is what such an agent's prompt says of the place.
	Statement string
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
	// Make makes the place over the connection.
	Make func(ctx context.Context, r *mcpclient.Remote) (Joined, error)
}
