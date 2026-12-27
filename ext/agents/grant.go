package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/extension"
)

// grant is the tools an agent_create gives its peer, and whether they
// differ from def, the tools the peer has when the call names none.
//
// names is the call's tools argument: any of the caller's tools, by
// name. The main agent's are every tool the session has, dax's, an
// extension's or an MCP server's, one held back until tool_search
// loads it included, which is given without being loaded; a peer's
// conversation's are the ones it was given (Holding). Naming a tool gives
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
//
// With no names, a call of the main agent's has def as it is, and a
// peer's has those of def it was itself given.
func (o Options) grant(ctx context.Context, env extension.Env, def []agenttool.Tool, names []string) ([]agenttool.Tool, bool, error) {
	held, nested := ctx.Value(grantKey{}).([]string)
	if len(names) == 0 {
		if !nested {
			return def, false, nil
		}
		var out []agenttool.Tool
		for _, t := range def {
			if slices.Contains(held, t.Name()) {
				out = append(out, t)
			}
		}
		// A peer with no tools could do nothing it is sent; a creator
		// holding none of the default tools names what it gives.
		if len(out) == 0 {
			return nil, false, fmt.Errorf("tools: you hold none of the default tools, so name the tools the agent is given (you can give: %s)%s", strings.Join(held, ", "), orWorkspace(env, held))
		}
		return out, true, nil
	}
	refused := env.PeerRefused()
	_, caller := env.Caller(ctx)
	var out []agenttool.Tool
	seen := map[string]bool{}
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		if slices.Contains(refused, n) {
			return nil, false, fmt.Errorf("tools: %s is the main conversation's own and cannot be given to an agent you make", n)
		}
		if nested && !slices.Contains(held, n) {
			return nil, false, fmt.Errorf("tools: %s is not one of your tools; you can give an agent only what you were given (%s)", n, strings.Join(held, ", "))
		}
		t := named(def, n)
		if t == nil && caller {
			return nil, false, fmt.Errorf("tools: %s is not yours to give; an agent you make has its default tools, or fewer of them", n)
		}
		if t == nil {
			// A server started at its first use is started for it.
			k, err := env.StartTool(ctx, n)
			if err != nil {
				return nil, false, fmt.Errorf("tools: %w", err)
			}
			t = k
		}
		// One it holds that the session's tool filter keeps out: a tool of a
		// workspace a peer made.
		if t == nil && nested && slices.Contains(extension.HolderFrom(ctx).Tools(), n) {
			t, _ = env.Workspaces().Tool(n)
		}
		if t == nil {
			return nil, false, fmt.Errorf("tools: %s is not one of your tools", n)
		}
		out = append(out, t)
	}
	if len(out) == 0 {
		return nil, false, errors.New(NoToolsNamed)
	}
	return out, true, nil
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

// named is the tool of ts called name, or nil.
func named(ts []agenttool.Tool, name string) agenttool.Tool {
	for _, t := range ts {
		if t.Name() == name {
			return t
		}
	}
	return nil
}
