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
	"github.com/ChristopherDavenport/agentworkspace/mcpworkspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/render"
)

// notStarted is the state of a server offered to a session and not started
// yet (MCPServerInfo.State), stateConnected that of one that has, and
// stateChanged that of one whose start was refused (errRedeclared).
const (
	notStarted     = "not started"
	stateConnected = "connected"
	stateChanged   = "changed"
)

// errRedeclared is a start refused since the workspace no longer lists the
// server as it did when the session opened, which loading it again does not
// mend: a new start of dax reads the list and asks for its trust.
var errRedeclared = errors.New("restart dax, and trust the list again")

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
// did when the session opened. Its diagnostics are cleaned here, by a cleaner
// of each start's own, so a character one start's output ends inside never
// joins the next's.
func offeredDial(m MCPServer) mcpDial {
	return func(ctx context.Context) (mcp.Transport, error) {
		if err := stillDeclared(ctx, m); err != nil {
			return nil, err
		}
		return mcpworkspace.ServerTransport(m.offeredBy, m.declared, render.CleanWriter(mcpWarnings(m.Name))), nil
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
		return fmt.Errorf("its workspace offers it no longer; %w", errRedeclared)
	case list[i].Description != m.Description || list[i].Secrets != m.offeredSecrets:
		return fmt.Errorf("its declaration changed since this session opened; %w", errRedeclared)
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
	state, again := notStarted, "; loading it again tries again"
	if errors.Is(err, errRedeclared) {
		state, again = stateChanged, ""
	}
	s.serversMu.Lock()
	for i := range s.servers {
		if s.servers[i].Name != name {
			continue
		}
		if err != nil {
			s.servers[i].State, s.servers[i].Failure = state, view.CleanLine(err.Error())
		} else {
			s.servers[i].State, s.servers[i].Failure = stateConnected, ""
		}
	}
	s.serversMu.Unlock()
	if err != nil {
		fmt.Fprintf(warnings{}, "dax: MCP server %s did not start: %s%s\n", name, view.CleanLine(err.Error()), again)
		return
	}
	s.holdStarted()
}

// holdStarted has the kit list its tools once more, under no run, so that
// those of a server just started are held (deferMCP) as every run's are,
// without waiting for the next request, and so that Kit.LookupTool, which
// reads such a list alone, has them.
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

// serverOfTool is the server a tool's name is under, mcp__<server>__<tool>,
// false for a name of no server's.
func serverOfTool(name string) (string, bool) {
	rest, ok := strings.CutPrefix(name, "mcp__")
	if !ok {
		return "", false
	}
	server, _, ok := strings.Cut(rest, "__")
	return server, ok
}

// noteResumed keeps of a resumed record before what missingTools reads: the
// loaded tools of servers offered to the record or to this session, and the
// names of those left out untrusted.
func (s *Session) noteResumed(before resumedRecord, left []workspaceServers) {
	offered := map[string]bool{}
	for _, name := range before.names {
		offered[name] = true
	}
	if before.names == nil {
		for _, b := range before.was {
			for _, name := range b.Servers {
				offered[name] = true
			}
		}
	}
	for _, n := range s.serverNames {
		offered[n.final] = true
	}
	s.untrusted, s.unmapped = map[string]bool{}, before.names == nil
	for _, l := range left {
		for _, m := range l.servers {
			name, ok := before.names[offeredKey{l.from, m.declared}]
			if !ok {
				name = m.declared
			}
			s.untrusted[name], offered[name] = true, true
		}
	}
	s.wasLoaded = nil
	for _, tool := range before.loaded {
		if server, ok := serverOfTool(tool); ok && offered[server] && !slices.Contains(s.wasLoaded, tool) {
			s.wasLoaded = append(s.wasLoaded, tool)
		}
	}
}

// offeredNow says whether the session is offered a server it knows by name.
func (s *Session) offeredNow(name string) bool {
	return slices.ContainsFunc(s.serverNames, func(n offeredName) bool { return n.final == name })
}

// missingTool is a tool a resumed record had loaded that the session does
// not have, and why.
type missingTool struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// missingTools says, once, which tools of offered servers the record had
// loaded that the session does not have now, and records them: a dax entry
// of kind servers. The kit goes on without them, and its list of the loaded
// tools leaves them out, so this reads the record's own names.
func (s *Session) missingTools(ctx context.Context) {
	var missing []missingTool
	env := &sessionEnv{s: s}
	for _, name := range s.wasLoaded {
		if _, ok := env.Tool(name); ok {
			continue
		}
		server, _ := serverOfTool(name)
		s.serversMu.Lock()
		listed := slices.ContainsFunc(s.servers, func(m MCPServerInfo) bool { return m.Name == server })
		s.serversMu.Unlock()
		_, runs := s.Kit.MCP("mcp:" + server)
		reason := "its server has no such tool now"
		switch {
		case slices.Contains(s.moved, server) && s.unmapped && s.offeredNow(server):
			reason = "the record does not say which server it was; load it again"
		case slices.Contains(s.moved, server):
			reason = "its server's name is another server's now"
		case s.untrusted[server]:
			reason = "its server is not trusted"
		case !listed:
			reason = "its server is not offered"
		case s.startedLater(server) && !runs:
			reason = "its server did not start"
		}
		missing = append(missing, missingTool{Name: view.CleanLine(name), Reason: reason})
	}
	if len(missing) == 0 {
		return
	}
	said := make([]string, len(missing))
	for i, m := range missing {
		said[i] = m.Name + " (" + m.Reason + ")"
	}
	s.noteMissing(missing)
	fmt.Fprintf(warnings{}, "dax: the session had loaded tools it goes on without: %s\n", strings.Join(said, ", "))
	if rec := s.Kit.Recorder(); rec != nil {
		if _, err := rec.Annotate(context.WithoutCancel(ctx), contextNS, map[string]any{"kind": "servers", "tools": missing}); err != nil {
			fmt.Fprintf(warnings{}, "dax: recording the tools the session goes on without: %v\n", err)
		}
	}
}
