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

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/extension"
)

// madeTools are the tools that come with being a peer that was given those
// named holds: the task tools over a registry of the peer's own, fed by its
// calls through the hook, and agent_send, which every peer has: one not given it
// reaches sender alone (senderOnly).
//
// One registry a peer, where a conversation would be more exact: the
// peer's conversations are one agent's configuration and each message
// builds its agent from it (front/a2a), so two conversations of one
// peer list each other's tasks as the peer's own.
func madeTools(env extension.Env, holds []string) ([]agenttool.Tool, agentkit.Option) {
	own, after := tasks.ForAgent(env, holds)
	if send, ok := env.Tool(AgentSendTool); ok && !slices.Contains(holds, AgentSendTool) {
		own = append(own, send)
	}
	return own, agentkit.WithAfterToolCall(after)
}

// withMade is cfg with the tools of the workspaces the peer makes, from the turn after
// each is made: those holder notes that cfg's own lack. Their names are not known
// when the peer's kit is built. A call of one whose workspace is gone is refused
// here: the policy, which cannot evaluate it, would ask about it.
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
	cfg.BeforeToolCall = agentturn.ChainBeforeToolCall(func(_ context.Context, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
		n := info.Call.Name
		if _, ok := env.Workspaces().Tool(n); ok || !slices.Contains(holder.Tools(), n) {
			return nil, nil
		}
		return &agentturn.ToolDecision{Action: agentturn.Block, Reason: n + " did not run: its workspace is closed, and its tools are gone with it"}, nil
	}, before.BeforeToolCall)
	return cfg
}
