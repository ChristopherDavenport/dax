package agents

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/extension"
)

// grantKey carries, on the context of a task call a sub-agent makes,
// the names of the tools that sub-agent was given: a sub-agent hands on
// no more than it has. A call with none on its context is the main
// agent's, or a fork's, whose tools are the main agent's.
type grantKey struct{}

// grant is the tools a call gives its sub-agent, and whether they
// differ from def, the tools the sub-agent has when the call names
// none.
//
// names is the call's tools argument: any of the caller's tools, by
// name. The main agent's are every tool the session has, dax's, an
// extension's or an MCP server's, one held back until tool_search
// loads it included, which is given without being loaded; a
// sub-agent's are the ones it was given. Naming a tool gives the
// sub-agent nothing the policy does not: each call it makes is decided
// by the session's policy (extension.Env.ChildPolicy), so a tool that
// asks in the main conversation asks in the sub-agent. Refused are the
// tools that act on the main conversation and outlive a child, the
// ones a fork is refused (extension.Env.ForkRefused), and fork, which
// is the main agent's own continuation.
//
// An A2A caller's conversation is not the person's: its call may name
// only tools of def, so what a caller's sub-agent has is the default or
// less, and never a tool the person keeps to themselves.
//
// With no names, a call of the main agent's has def as it is, and a
// sub-agent's has those of def it was itself given.
//
// A task among the tools carries the list on to the calls made of it
// (grantKey), and counts a level (deeper).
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
		return handing(ctx, out), true, nil
	}
	refused := env.ForkRefused()
	_, caller := env.Caller(ctx)
	var out []agenttool.Tool
	seen := map[string]bool{}
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		if n == ForkTool || slices.Contains(refused, n) {
			return nil, false, fmt.Errorf("tools: %s is the main conversation's own and cannot be given to a sub-agent", n)
		}
		if nested && !slices.Contains(held, n) {
			return nil, false, fmt.Errorf("tools: %s is not one of your tools; you can give a sub-agent only what you were given (%s)", n, strings.Join(held, ", "))
		}
		t := named(def, n)
		if t == nil && caller {
			return nil, false, fmt.Errorf("tools: %s is not yours to give; a sub-agent you start has its default tools, or fewer of them", n)
		}
		if t == nil {
			if k, ok := env.Tool(n); ok {
				t = k
			}
		}
		if t == nil {
			return nil, false, fmt.Errorf("tools: %s is not one of your tools", n)
		}
		out = append(out, t)
	}
	if len(out) == 0 {
		return nil, false, fmt.Errorf("tools: name at least one tool, or leave tools out for the default")
	}
	return handing(ctx, out), true, nil
}

// named is the tool of ts called name, or nil.
func named(ts []agenttool.Tool, name string) agenttool.Tool {
	for _, t := range ts {
		if t.Name() == name {
			return t
		}
	}
	return nil
}

// handing is ts with dax-agents' own tool among them, task, carrying
// the names of ts on the context of each call, so the sub-agent such a
// call starts is given no more than its caller has. It carries the
// level ctx, the context of the call the sub-agent is started by, is
// at as well (deeper), closed over as the names are: a sub-agent's run
// need not descend from its call's context (a peer's is served on a
// fresh one), and the nesting limit counts all the same.
func handing(ctx context.Context, ts []agenttool.Tool) []agenttool.Tool {
	names := make([]string, len(ts))
	for i, t := range ts {
		names[i] = t.Name()
	}
	level := ctx.Value(depthKey{})
	out := slices.Clone(ts)
	for i, t := range out {
		if t.Name() != "task" {
			continue
		}
		out[i] = agenttool.Wrap(t, func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
			if level != nil {
				ctx = context.WithValue(ctx, depthKey{}, level)
			}
			return t.Execute(context.WithValue(ctx, grantKey{}, names), call)
		})
	}
	return out
}
