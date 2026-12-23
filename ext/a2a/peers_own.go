package a2a

// A created peer has task tools of its own. The background tool tells
// whoever starts a process to look at it with task_output and stop it
// with task_cancel, and a peer has background work of its own, so the three task tools come
// with being a peer: they are no part of its tools grant. They act on the
// peer's own tasks and, after them, on what other agents of the session
// left running with a tool the peer holds (extension.Env.SharedTasks):
// within its caller's work and its place alone. dax-tasks' tools in the
// session's kit are the main agent's, so a peer is never given those.

import (
	"context"
	"slices"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/extension"
)

// withOwnTasks is cfg with the task tools over a registry of the peer's
// own, fed by the peer's calls. A tool of the same name in the peer's
// grant, the session's, is replaced. holds are the names of the peer's
// tools, and cell the place it works in when that is not the session's own,
// which the task tools are run with, as its other tools are.
//
// One registry a peer, where a conversation would be more exact: the
// peer's conversations are one agent's configuration and each message
// builds its agent from it (front/a2a), so two conversations of one
// peer list each other's tasks as the peer's own.
func withOwnTasks(cfg agentturn.Config, env extension.Env, holds []string, cell *extension.PlaceCell) agentturn.Config {
	own, after := tasks.ForAgent(env, holds)
	if cell != nil {
		for i, t := range own {
			own[i] = agenttool.Wrap(t, func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
				return t.Execute(extension.WithPlaceCell(ctx, cell), call)
			})
		}
	}
	mine := func(given []agenttool.Tool) []agenttool.Tool {
		out := make([]agenttool.Tool, 0, len(given)+len(own))
		for _, t := range given {
			if !slices.ContainsFunc(own, func(o agenttool.Tool) bool { return o.Name() == t.Name() }) {
				out = append(out, t)
			}
		}
		return append(out, own...)
	}
	if provider := cfg.ToolProvider; provider != nil {
		cfg.ToolProvider = func(ctx context.Context) []agenttool.Tool { return mine(provider(ctx)) }
	} else {
		cfg.Tools = mine(cfg.Tools)
	}
	cfg.AfterToolCall = agentturn.ChainAfterToolCall(cfg.AfterToolCall, after)
	return cfg
}
