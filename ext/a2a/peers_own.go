package a2a

// PROTOTYPE (peer-proto, gap two): a created peer has task tools of its
// own. The background tool tells whoever starts a process to look at it
// with task_output and stop it with task_cancel, and a peer has
// background work of its own (step four), so the three task tools come
// with being a peer: they are no part of its tools grant, and they act
// on the peer's own tasks alone. dax-tasks' registry in the session's
// kit is fed by the main agent's calls, so its tools, were a peer given
// them by name, would list the main agent's tasks: a peer is never
// given those.

import (
	"context"
	"slices"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/ext/tasks"
)

// withOwnTasks is cfg with the task tools over a registry of the peer's
// own, fed by the peer's calls. A tool of the same name in the peer's
// grant, the session's, is replaced.
//
// One registry a peer, where a conversation would be more exact: the
// peer's conversations are one agent's configuration and each message
// builds its agent from it (front/a2a), so two conversations of one
// peer list each other's tasks, and never another peer's or the main
// agent's.
func withOwnTasks(cfg agentturn.Config) agentturn.Config {
	own, after := tasks.ForAgent()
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
