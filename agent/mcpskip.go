package agent

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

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
func (s *Session) skipMCP(m MCPServer, cause error) {
	name := m.Name
	fmt.Fprintf(mcpWarnings(name), "did not start: %s; the session goes on without it\n", view.CleanLine(withoutURLSecrets(m.URL, cause.Error())))
	s.serversMu.Lock()
	s.servers = slices.DeleteFunc(s.servers, func(i MCPServerInfo) bool { return i.Name == name })
	s.serversMu.Unlock()
	s.mcpNames = slices.DeleteFunc(s.mcpNames, func(n string) bool { return n == name })
}

// withoutURLSecrets is text with the server's URL cut to its origin
// (urlPlace), and its query and user info taken out wherever they appear
// alone: an HTTP client's error quotes the whole URL, and a token is put
// in its query.
func withoutURLSecrets(raw, text string) string {
	if raw == "" {
		return text
	}
	place := urlPlace(raw)
	if place == "" {
		place = "the server's URL"
	}
	u, err := url.Parse(raw)
	if err != nil {
		return strings.ReplaceAll(text, raw, place)
	}
	forms := []string{raw, u.String(), u.Redacted()}
	if u.RawQuery != "" {
		forms = append(forms, u.RawQuery)
	}
	if u.User != nil {
		forms = append(forms, u.User.String())
	}
	for _, f := range forms {
		if f != "" {
			text = strings.ReplaceAll(text, f, place)
		}
	}
	return text
}

// connectFailed matches the kit's error for the server it could not
// connect to, which numbers it by its place among those it was given.
//
// INTERIM: this reads the kit's error text. agentkit is getting a typed
// connect error (or a skip hook) to replace it. Where the text does not
// match, or names a server that is not one of the lanes (an extension's
// own), the error stays the session's, which is the safe side.
var connectFailed = regexp.MustCompile(`connecting to MCP server #(\d+) `)

// newKit is agentkit.New with the lanes' servers, each skipped when it
// cannot start. The kit dials its servers in order and, when one fails,
// closes those it opened and starts nothing else (no session is opened
// before the dials end), so New is tried again without the one it names;
// a transport connects once, so each try makes its own.
func (s *Session) newKit(ctx context.Context, kopts []agentkit.Option, lanes []mcpLane) (*agentkit.Kit, error) {
	for {
		// The lanes' options come first: the kit numbers its servers in
		// option order, and an extension's Kit options (an MCP server of
		// its own) must not shift the numbers, so the lanes are #1..#k.
		// An MCP option only appends to the kit's list, so where the
		// others stand among the kit's options changes nothing else.
		var opts []agentkit.Option
		var at []int // lanes[at[i]] is the kit's server i+1
		for i := 0; i < len(lanes); {
			t, mopts, err := s.mcpConnect(ctx, lanes[i].m.Name, lanes[i].dial, lanes[i].events)
			var de dialError
			if err != nil {
				if ctx.Err() != nil || !errors.As(err, &de) {
					return nil, fmt.Errorf("mcp %s: %w", lanes[i].m.Name, err)
				}
				if errors.Is(de.error, errRedeclared) {
					// A changed declaration is a trust refusal.
					return nil, fmt.Errorf("mcp %s: %w", lanes[i].m.Name, err)
				}
				s.skipMCP(lanes[i].m, de.error)
				lanes = slices.Delete(slices.Clone(lanes), i, i+1)
				continue
			}
			opts = append(opts, agentkit.WithMCPTransport(t, mopts...))
			at = append(at, i)
			i++
		}
		kit, err := agentkit.New(ctx, append(opts, kopts...)...)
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
		s.skipMCP(lanes[failed].m, err)
		lanes = slices.Delete(slices.Clone(lanes), failed, failed+1)
	}
}
