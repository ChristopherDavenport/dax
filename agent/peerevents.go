package agent

// The session's MCP Events for an agent of an extension's own
// (extension.Env's EventTypes, WatchEvents and PersonPrompts): dax-a2a's
// watching peers, which the same events wake as wake the session's agent,
// since it watches what the config names.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agenttool/mcpclient"
	"github.com/ChristopherDavenport/agentturn"
)

// EventTypes implements extension.Env.
func (e *sessionEnv) EventTypes() []string {
	s := e.s
	if !s.opts.Events {
		return nil
	}
	var out []string
	for _, m := range s.configured {
		if m.Events == nil || m.Project {
			continue
		}
		for _, t := range m.Events.Types {
			out = append(out, m.Name+"/"+t.Name)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// WatchEvents implements extension.Env.
func (e *sessionEnv) WatchEvents(ctx context.Context, a *agentturn.Agent, types []string, cursors agentturn.CursorStore) error {
	s := e.s
	remotes := map[string]*mcpclient.Remote{}
	for _, m := range s.Kit.MCPServers() {
		remotes[m.Remote.Name("")] = m.Remote
	}
	held := e.EventTypes()
	// What is returned is said to a model, so it is in dax's words: a
	// server's or a library's error is in the log (watchServer).
	var not []error
	for _, name := range types {
		// A server's name holds no "/" (config.CheckMCPName).
		server, typ, _ := strings.Cut(name, "/")
		r := remotes["mcp__"+server+"__"]
		why := ""
		switch {
		case !slices.Contains(held, name):
			why = "could not be watched"
		case r == nil:
			why = "the server " + server + " is not connected"
		case !r.EventsOffered():
			why = "the server " + server + " offers no events"
		}
		if why != "" {
			not = append(not, fmt.Errorf("%s: %s", name, why))
			continue
		}
		for _, m := range s.configured {
			if m.Name != server || m.Events == nil {
				continue
			}
			for _, t := range m.Events.Types {
				if t.Name != typ {
					continue
				}
				if err := s.watchServer(ctx, a, server, r, []MCPEventType{t}, cursors, nil); err != nil {
					not = append(not, fmt.Errorf("%s: could not be watched", name))
				}
			}
		}
	}
	return errors.Join(not...)
}

// PersonPrompts implements extension.Env.
func (e *sessionEnv) PersonPrompts() uint64 { return e.s.prompts.Load() }

// heard counts what the person sends the conversation (PersonPrompts):
// what is under the person's trigger. What claims nobody is not taken for
// a person's.
func (s *Session) heard(ctx context.Context) {
	if agentturn.TriggerFromContext(ctx).Kind == agentturn.TriggerHuman {
		s.prompts.Add(1)
	}
}
