package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/extension"
)

// grant is def, what an agent has when the call that makes it names no tools,
// with those it names in their place, and the session's tools it is to be built
// from: every extension's and those named that no part of def brings.
//
// names is the call's tools argument: any of the caller's tools, by
// name. The main agent's are every tool the session has, dax's, an
// extension's or an MCP server's, one held back until tool_search
// loads it included, which is given without being loaded; a peer's
// conversation has what it was given (Holding), and the result is within that.
// Naming a tool gives
// the peer nothing the policy does not: each call it makes is decided by
// the session's policy (extension.Env.ChildPolicy), so a tool that asks
// in the main conversation asks in the peer. Refused are the tools that
// act on the main conversation (extension.Env.PeerRefused, which leaves
// out the peer tools: a peer a conversation creates is a loop of its
// own, and may create peers).
//
// An A2A caller's conversation is not the person's: its call may name
// only tools of def, so what a caller's peer has is the default or less,
// and never a tool the person keeps to themselves.
func (o Options) grant(ctx context.Context, env extension.Env, def agentkit.Definition, names []string) (agentkit.Definition, []agenttool.Tool, error) {
	maker, nested := ctx.Value(grantKey{}).(agentkit.Definition)
	out := env.Tools()
	if len(names) == 0 {
		if nested {
			// A peer with no tools could do nothing it is sent; a creator
			// holding none of the default tools names what it gives.
			if def = def.Within(maker); len(def.Tools) == 0 {
				return def, nil, fmt.Errorf("tools: you hold none of the default tools, so name the tools the agent is given (you can give: %s)%s", strings.Join(maker.Tools, ", "), orWorkspace(env, maker.Tools))
			}
		}
		return def, out, nil
	}
	refused := env.PeerRefused()
	_, caller := env.Caller(ctx)
	var given []string
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" || slices.Contains(given, n) {
			continue
		}
		given = append(given, n)
		if slices.Contains(refused, n) {
			return def, nil, fmt.Errorf("tools: %s is the main conversation's own and cannot be given to an agent you make", n)
		}
		if nested && !slices.Contains(maker.Tools, n) {
			return def, nil, fmt.Errorf("tools: %s is not one of your tools; you can give an agent only what you were given (%s)", n, strings.Join(maker.Tools, ", "))
		}
		if slices.Contains(def.Tools, n) {
			continue // an extension's, which its options bring if out does not
		}
		if caller {
			return def, nil, fmt.Errorf("tools: %s is not yours to give; an agent you make has its default tools, or fewer of them", n)
		}
		// A server started at its first use is started for it.
		t, err := env.StartTool(ctx, n)
		if err != nil {
			return def, nil, fmt.Errorf("tools: %w", err)
		}
		// One it holds that the session's tool filter keeps out: a tool of a
		// workspace a peer made.
		if t == nil && nested && slices.Contains(extension.HolderFrom(ctx).Tools(), n) {
			t, _ = env.Workspaces().Tool(n)
		}
		if t == nil {
			return def, nil, fmt.Errorf("tools: %s is not one of your tools", n)
		}
		if !slices.Contains(agentmemory.WriteTools(), n) {
			out = append(out, t)
		}
	}
	if len(given) == 0 {
		return def, nil, errors.New(NoToolsNamed)
	}
	def = Having(def, given)
	if nested {
		def = def.Within(maker)
	}
	return def, out, nil
}

// Having is d with the tools named in place of its own. One that writes memory
// has the scopes d reads to write.
func Having(d agentkit.Definition, tools []string) agentkit.Definition {
	d.Tools = tools
	if slices.ContainsFunc(tools, func(n string) bool { return slices.Contains(agentmemory.WriteTools(), n) }) {
		d.Memory, d.MemoryRead = append(slices.Clone(d.Memory), d.MemoryRead...), nil
	}
	return d
}

// orWorkspace says, to a creator that holds tools of a made workspace, that the peer may
// be given the workspace instead; "" to any other.
func orWorkspace(env extension.Env, held []string) string {
	for _, n := range held {
		rest, ok := strings.CutPrefix(n, "mcp__")
		if !ok {
			continue
		}
		name, _, _ := strings.Cut(rest, "__")
		if w, made := env.Workspaces().Find(name); made && slices.Contains(w.Tools, n) {
			return fmt.Sprintf(", or leave tools out and pass workspace %q", name)
		}
	}
	return ""
}

// NoToolsNamed is the refusal of a tools list that names no tool: leaving
// tools out is how a call asks for the default.
const NoToolsNamed = "tools: name at least one tool, or leave tools out for the default"
