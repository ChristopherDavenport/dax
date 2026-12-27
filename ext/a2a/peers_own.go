package a2a

// A created peer has task tools of its own. The background tool tells
// whoever starts a process to look at it with task_output and stop it
// with task_cancel, and a peer has background work of its own, so the three task tools come
// with being a peer: they are no part of its tools grant. They act on the
// peer's own tasks and, after them, on what other agents of the session
// left running with a tool the peer holds (extension.Env.SharedTasks):
// within its caller's work alone. dax-tasks' tools in the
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
// own, fed by the peer's calls, and with agent_send, which every peer has:
// one not given it reaches sender alone (senderOnly). A tool of the same
// name in the peer's grant, the session's, is replaced. holds are the names
// of the peer's tools.
//
// One registry a peer, where a conversation would be more exact: the
// peer's conversations are one agent's configuration and each message
// builds its agent from it (front/a2a), so two conversations of one
// peer list each other's tasks as the peer's own.
func withOwnTasks(cfg agentturn.Config, env extension.Env, holds []string) agentturn.Config {
	own, after := tasks.ForAgent(env, holds)
	if send, ok := env.Tool(AgentSendTool); ok && !slices.Contains(holds, AgentSendTool) {
		own = append(own, send)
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

// withMade is cfg with the tools of the workspaces the peer makes, from the turn after
// each is made: those holder notes that cfg's own lack.
func withMade(cfg agentturn.Config, env extension.Env, holder *extension.Holder) agentturn.Config {
	before := cfg
	cfg.ToolProvider = func(ctx context.Context) []agenttool.Tool {
		out := slices.Clone(before.ResolveTools(ctx))
		for _, n := range holder.Tools() {
			if slices.ContainsFunc(out, func(t agenttool.Tool) bool { return t.Name() == n }) {
				continue
			}
			if t, ok := env.Workspaces().Tool(n); ok {
				out = append(out, t)
			}
		}
		return out
	}
	return cfg
}
