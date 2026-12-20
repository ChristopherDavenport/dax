package agent

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentkit"
)

// A configured or offered MCP server is a lane of the session: one that
// cannot start is skipped with a note and the session goes on without it,
// wherever it was to run (this machine, the workspace, a box, ssh) and
// whoever named it. What is refused before anything starts, a policy,
// secret or trust decision or a configuration error, still fails the
// session: those are decided by dialOf and mcpPrefix, not here.

// dialError is an MCP server's transport that could not be made when the
// session started it, as opposed to a refusal: its server is skipped.
type dialError struct{ error }

func (e dialError) Unwrap() error { return e.error }

// mcpLane is an MCP server the session starts at New, as often as New is
// tried again without the lanes that failed.
type mcpLane struct {
	m      MCPServer
	dial   mcpDial
	events bool
}

// lane is m as the session starts it: its refusals returned, nothing
// started, and its info as Info.MCP lists it.
func (s *Session) lane(m MCPServer) (mcpLane, MCPServerInfo, error) {
	dial, info, err := s.mcpDialOf(m)
	if err != nil {
		return mcpLane{}, info, err
	}
	if _, err := mcpPrefix(m.Name); err != nil {
		return mcpLane{}, info, err
	}
	return mcpLane{m: m, dial: dial, events: m.Events != nil && s.opts.Events}, info, nil
}

// skipMCP says server name did not start and forgets what the session
// kept of it as listed, so nothing offers it: not Info.MCP, and its name
// is free for /mcp add.
func (s *Session) skipMCP(name string, cause error) {
	fmt.Fprintf(mcpWarnings(name), "did not start: %s; the session goes on without it\n", view.CleanLine(cause.Error()))
	s.serversMu.Lock()
	s.servers = slices.DeleteFunc(s.servers, func(i MCPServerInfo) bool { return i.Name == name })
	s.serversMu.Unlock()
	s.mcpNames = slices.DeleteFunc(s.mcpNames, func(n string) bool { return n == name })
}

// connectFailed matches the kit's error for the server it could not
// connect to, which numbers it by its place among those it was given.
var connectFailed = regexp.MustCompile(`connecting to MCP server #(\d+) `)

// newKit is agentkit.New with the lanes' servers, each skipped when it
// cannot start. The kit dials its servers in order and, when one fails,
// closes those it opened and starts nothing else (no session is opened
// before the dials end), so New is tried again without the one it names;
// a transport connects once, so each try makes its own.
func (s *Session) newKit(ctx context.Context, kopts []agentkit.Option, lanes []mcpLane) (*agentkit.Kit, error) {
	for {
		opts := slices.Clone(kopts)
		var at []int // lanes[at[i]] is the kit's server i+1
		for i := 0; i < len(lanes); {
			t, mopts, err := s.mcpConnect(ctx, lanes[i].m.Name, lanes[i].dial, lanes[i].events)
			var de dialError
			if err != nil {
				if ctx.Err() != nil || !errors.As(err, &de) {
					return nil, fmt.Errorf("mcp %s: %w", lanes[i].m.Name, err)
				}
				s.skipMCP(lanes[i].m.Name, de.error)
				lanes = slices.Delete(slices.Clone(lanes), i, i+1)
				continue
			}
			opts = append(opts, agentkit.WithMCPTransport(t, mopts...))
			at = append(at, i)
			i++
		}
		kit, err := agentkit.New(ctx, opts...)
		if err == nil {
			return kit, nil
		}
		match := connectFailed.FindStringSubmatch(err.Error())
		if ctx.Err() != nil || match == nil {
			return nil, err
		}
		n, _ := strconv.Atoi(match[1])
		if n < 1 || n > len(at) {
			return nil, err
		}
		failed := at[n-1]
		s.skipMCP(lanes[failed].m.Name, err)
		lanes = slices.Delete(slices.Clone(lanes), failed, failed+1)
	}
}
