package agents

// What dax-a2a's created peers need of this package: what a peer is and has
// is settled here (pick, grant), and its kit built.

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
)

// PeerSpec is what the main agent says of a peer it creates
// (dax-a2a's agent_create): its name, what it is for, and how it is to
// work, on which model and with which tools.
type PeerSpec struct {
	// Name is the peer's name, which its policy questions name.
	Name string
	// Description says what the peer is for.
	Description string
	// Instructions, when given, are the peer's own prompt, in place of
	// the sub-agent preamble and dax's prompt: the line that holds it to
	// its own tools still follows.
	Instructions string
	// Model is an entry of the user's catalogue by name or a model id as
	// the provider spells it, "" for the sub-agent default.
	Model string
	// Tools are the names of the tools the peer is given, any of the
	// creator's; none is the default set.
	Tools []string
	// Beside are the names of tools of the session's the peer has beside
	// those, whether its creator holds them or not. They work from Workdir
	// as the others do.
	Beside []string
	// Workspace is a made workspace for the peer to work in
	// (extension.Workspaces): it is given that workspace's tools and no default
	// one, Tools beside them.
	Workspace string
	// Workdir is the directory the peer works from, inside the workspace
	// and relative to its root, "" for the session's own. Its prompt says so;
	// its runs carry it (extension.WithWorkdir), where the session carries its
	// calls out from. It is focus and not isolation: the peer shares the
	// workspace and the policy.
	Workdir string
	// Note ends the peer's prompt.
	Note string
}

// Made is a created peer that is defined and not built.
type Made struct {
	// Definition is what the peer is and has: what it may hand on, but for
	// what Build is given.
	agentkit.Definition
	tools     []agenttool.Tool
	reasoning openresponses.ReasoningConfig
}

// Define is the peer p describes: what the session gives an agent by default
// (extension.Env.AgentDefault) under the peer's name and prompt, on the model p
// names (pick), with the tools it names (grant), and never more than whoever
// creates it has. ctx is the context of the call that creates the peer, which
// says whose call it is.
//
// A model id the user did not choose is run as named: the tool that
// creates the peer claims it (dax-a2a's peer_model, read with ModelOf and
// Configured), and it is priced here.
func (o Options) Define(ctx context.Context, env extension.Env, p PeerSpec) (Made, error) {
	m := Made{Definition: env.AgentDefault(ctx)}
	model, reasoning, err := o.pick(ctx, env, p.Model)
	if err != nil {
		return m, err
	}
	names, told, err := inWorkspace(ctx, env, p)
	if err != nil {
		return m, err
	}
	if m.Definition, m.tools, err = o.grant(ctx, env, m.Definition, names); err != nil {
		return m, err
	}
	m.Name, m.Description, m.Model, m.reasoning = p.Name, p.Description, model, reasoning
	// Where the peer's own tools act, which is not where its creator's do
	// when it has fewer.
	m.Instructions = env.WithWorkspaces(ownInstructions(env, p.Instructions)+told, m.Tools)
	if p.Workdir != "" {
		m.Instructions = strings.TrimSpace(m.Instructions) + "\n\nYour working directory is " + p.Workdir + ", inside the shared workspace: " +
			"relative paths and the commands you run start there. The rest of the workspace is the same files the main agent sees, under the same policy."
	}
	m.Instructions += p.Note
	for _, n := range p.Beside {
		if slices.Contains(m.Tools, n) {
			continue
		}
		t, ok := env.Tool(n)
		if !ok {
			return m, fmt.Errorf("the session has no %s to give the agent", n)
		}
		m.Tools, m.tools = append(slices.Clip(m.Tools), n), append(m.tools, t)
	}
	return m, nil
}

// Build is the kit of m, one for all its conversations, its calls decided as a
// sub-agent's of its name (extension.Env.ChildPolicy), with the tools own that
// come with being a peer.
func (m Made) Build(ctx context.Context, env extension.Env, own []agenttool.Tool, opts ...agentkit.Option) (*agentkit.Kit, error) {
	d := m.Definition
	d.Tools = slices.Clip(d.Tools)
	for _, t := range own {
		d.Tools = append(d.Tools, t.Name())
	}
	return env.NewAgent(ctx, d, append(slices.Clip(m.tools), own...), append(opts,
		agentkit.WithReasoning(m.reasoning),
		agentkit.WithBeforeTurn(lastTurn(m.MaxTurns)),
		agentkit.WithBeforeToolCall(env.ChildPolicy(m.Name)),
		// A memory tool it was not given is one its memory brings.
		agentkit.WithToolFilter(func(_ string, t agenttool.Tool) bool { return slices.Contains(d.Tools, t.Name()) }))...)
}

// workspaceNote is what a peer made to work in a workspace is told, before the
// workspace's own statement.
const workspaceNote = "\n\nYou work in the workspace %[1]s, a copy of files in a container of its own, which your mcp__%[1]s__* tools act in. " +
	"Commit your work on the current branch as you go: whoever made the workspace closes it, which brings your commits back, what you left uncommitted among them.\n\n%[2]s"

// inWorkspace is the tools p names, with those of its workspace before them, and what
// its instructions say of that. A workspace the creator holds no tool of, and any one
// for an A2A caller, is answered as one that does not exist.
func inWorkspace(ctx context.Context, env extension.Env, p PeerSpec) ([]string, string, error) {
	if p.Workspace == "" {
		return p.Tools, "", nil
	}
	w, ok := env.Workspaces().Find(p.Workspace)
	_, nested := ctx.Value(grantKey{}).(agentkit.Definition)
	// The creator's: a peer's those its holder notes, the main agent's the session's.
	names := slices.DeleteFunc(slices.Clone(w.Tools), func(n string) bool {
		if nested {
			return !slices.Contains(extension.HolderFrom(ctx).Tools(), n)
		}
		_, has := env.Tool(n)
		return !has
	})
	if _, caller := env.Caller(ctx); caller || !ok || len(names) == 0 {
		return nil, "", fmt.Errorf("no workspace %q: workspaces lists those there are", p.Workspace)
	}
	return append(names, p.Tools...), fmt.Sprintf(workspaceNote, p.Workspace, w.Statement), nil
}
