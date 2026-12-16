package agent

// Offered servers are started at their first use (agentkit's
// WithDeferredMCP), when the session has tool_search: until then a server is
// one line of the listing of tools loaded on request, and loading its name,
// or a tool under it, starts it, as a resumed session's loaded tools do, and
// a sub-agent given one of its tools. Without tool_search nothing could load
// it, and it is connected when the session opens, as the config's are.
//
// Only a server the user has trusted is ever given to the kit
// (admitOffered), so no load, grant or resume starts another. A start is
// refused when the workspace no longer lists the server as it did when the
// session opened: a served workspace says no digest of what it runs, so this
// compares what it does say, the name, description and whether it has
// secrets, and a command changed under them goes unseen.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agenttool/mcpclient"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/extension"
)

// notStarted is the state of a server offered to a session and not started
// yet (MCPServerInfo.State), and stateConnected that of one that has.
const (
	notStarted     = "not started"
	stateConnected = "connected"
)

// errMoved is a start the session makes of itself, on a resume, of a server
// whose name meant another one when its tools were loaded (movedNames).
var errMoved = errors.New("the server under this name is not the one its tools were loaded from")

// startsAtFirstUse says whether a session under o starts offered servers at
// their first use: an extension gives it tool_search, which loads and so
// starts them.
func (o Options) startsAtFirstUse() bool {
	return slices.ContainsFunc(o.Extensions, func(e extension.Extension) bool {
		return e.Kit != nil && slices.Contains(e.Owns, agentkit.ToolSearchTool)
	})
}

// offeredDial is the dial of the offered server m, each start of it, its
// first and every restart: refused unless its workspace still lists it as it
// did when the session opened.
func offeredDial(m MCPServer) mcpDial {
	dial := mcpOffered(m.offeredBy, m.declared)
	return func(ctx context.Context) (mcp.Transport, error) {
		if err := stillDeclared(ctx, m); err != nil {
			return nil, err
		}
		return dial(ctx)
	}
}

// stillDeclared says why the workspace's list, as it is now, is not the one
// the offered server m was trusted in; nil when it lists m as it did.
func stillDeclared(ctx context.Context, m MCPServer) error {
	list, err := m.offeredBy.Servers(ctx)
	if err != nil {
		return fmt.Errorf("listing the workspace's servers: %w", err)
	}
	i := slices.IndexFunc(list, func(u workspace.Server) bool { return u.Name == m.declared })
	switch {
	case i < 0:
		return errors.New("its workspace offers it no longer")
	case list[i].Description != m.Description || list[i].Secrets != m.offeredSecrets:
		return errors.New("its declaration changed since this session opened; start dax again to see what it is now")
	}
	return nil
}

// atFirstUse is the offered server m as the kit starts it at its first use,
// and as Info.MCP lists it until then.
func (s *Session) atFirstUse(m MCPServer) (agentkit.DeferredMCP, MCPServerInfo, error) {
	dial, info, err := s.mcpDialOf(m)
	if err != nil {
		return agentkit.DeferredMCP{}, info, err
	}
	prefix, err := mcpPrefix(m.Name)
	if err != nil {
		return agentkit.DeferredMCP{}, info, err
	}
	info.State = notStarted
	// The line the listing shows until it starts: whose it is, then what
	// that workspace says of it, labelled untrusted as the kit labels it.
	by := "offered by the workspace"
	if m.offeredAs == PlacedServersWorkspace {
		by = "offered by a servers workspace"
	}
	if m.Description != "" {
		by += ": " + m.Description
	}
	s.serversMu.Lock()
	if s.firstUse == nil {
		s.firstUse = map[string]bool{}
	}
	s.firstUse[m.Name] = true
	s.serversMu.Unlock()
	return agentkit.DeferredMCP{
		Name:        m.Name,
		Prefix:      prefix,
		Description: by,
		Transport: func(ctx context.Context) (mcp.Transport, error) {
			// Until the session is open a start is its own, of what a
			// resumed record loaded.
			if !s.isReady() && slices.Contains(s.moved, m.Name) {
				return nil, errMoved
			}
			return dial(ctx)
		},
		Options: s.mcpOptions(m.Name, dial),
		OnStart: func(_ context.Context, _ *mcpclient.Remote, err error) { s.firstStarted(m.Name, err) },
	}, info, nil
}

// markReady lets what waits for the session go on: it is open, or closed.
func (s *Session) markReady() { s.readyOnce.Do(func() { close(s.ready) }) }

// isReady says whether the session is open, or closed.
func (s *Session) isReady() bool {
	select {
	case <-s.ready:
		return true
	default:
		return false
	}
}

// firstStarted is told how a start of the first-use server called name
// ended. The kit may tell it before New has returned, after Close, and out
// of order, so it waits for the session, and does nothing once it is closed.
func (s *Session) firstStarted(name string, err error) {
	<-s.ready
	if s.shut.Load() || errors.Is(err, errMoved) {
		return
	}
	s.serversMu.Lock()
	for i := range s.servers {
		if s.servers[i].Name != name {
			continue
		}
		if err != nil {
			s.servers[i].State, s.servers[i].Failure = notStarted, view.CleanLine(err.Error())
		} else {
			s.servers[i].State, s.servers[i].Failure = stateConnected, ""
		}
	}
	s.serversMu.Unlock()
	if err != nil {
		fmt.Fprintf(warnings{}, "dax: MCP server %s did not start: %s; loading it again tries again\n", name, view.CleanLine(err.Error()))
		return
	}
	s.holdStarted()
}

// holdStarted has the kit list its tools once more, under no run, so that
// those of a server just started are held (deferMCP) as every run's are,
// without waiting for the next request.
func (s *Session) holdStarted() {
	if p := s.Kit.Config().ToolProvider; p != nil {
		p(context.Background())
	}
}

// serverToStart is the first-use server whose tool name is, when the policy
// offers the conversation on ctx that server and that tool, as tool_search
// would (agentkit's offer filter over the server's prefix, "<prefix>__*" and
// the name): a bare deny keeps a sub-agent's grant from starting it.
func (s *Session) serverToStart(ctx context.Context, name string) (string, bool) {
	if s.Kit == nil {
		return "", false
	}
	s.serversMu.Lock()
	var server string
	for n := range s.firstUse {
		if strings.HasPrefix(name, "mcp__"+n+"__") {
			server = n
			break
		}
	}
	s.serversMu.Unlock()
	if server == "" {
		return "", false
	}
	eng := s.Kit.Engine()
	if eng == nil {
		return server, true
	}
	prefix := "mcp__" + server
	asked := []agenttool.Tool{namedOnly(prefix), namedOnly(prefix + "__*"), namedOnly(name)}
	offered := eng.ToolProvider(func(context.Context) []agenttool.Tool { return asked })(agentpolicy.ContextWithGrantScope(ctx, s.Kit.GrantScope(ctx)))
	return server, len(offered) == len(asked)
}

// startServer starts the first-use server called name, or finds it running,
// and holds its tools.
func (s *Session) startServer(ctx context.Context, name string) error {
	if err := s.Kit.StartMCP(ctx, "mcp:"+name); err != nil {
		return fmt.Errorf("the MCP server %s did not start: %s", name, view.CleanLine(err.Error()))
	}
	s.holdStarted()
	return nil
}

// namedOnly stands for a tool's name in what the policy's offer filter is
// asked, and runs nothing.
type namedOnly string

func (n namedOnly) Name() string              { return string(n) }
func (namedOnly) Description() string         { return "" }
func (namedOnly) Parameters() json.RawMessage { return nil }
func (n namedOnly) Execute(context.Context, agenttool.Call) (agenttool.Result, error) {
	return agenttool.Result{}, fmt.Errorf("%s stands for a tool's name and runs nothing", string(n))
}
