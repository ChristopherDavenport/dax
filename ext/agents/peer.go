package agents

// What dax-a2a's created peers need of this package: a peer's
// instructions, model and tools are resolved here (base, pick, grant).

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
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
	// and relative to its root, "" for the session's own. It is focus and
	// not isolation: the peer shares the workspace and the policy.
	Workdir string
}

// PeerConfig is the configuration of a created peer: base, under the
// peer's name and description, on the model the spec names (pick) with
// the tools it names (grant), each of its calls decided as a sub-agent's
// of that name (extension.Env.ChildPolicy). Instructions the spec gives
// are its own prompt (ownInstructions); the caller adds the kit's parts
// (the memory block, the AGENTS.md chain). ctx is the context of the
// call that creates the peer, which says whose call it is (grant).
//
// A model id the user did not choose is run as named: the tool that
// creates the peer claims it (dax-a2a's peer_model, read with ModelOf and
// Configured), and it is priced here.
func (o Options) PeerConfig(ctx context.Context, env extension.Env, p PeerSpec) (agentturn.Config, error) {
	return o.peerConfig(ctx, env, p)
}

// Configured reports whether id names a model the user chose, "" among
// them for the default: a call naming any other claims it to the policy.
func (o Options) Configured(env extension.Env, id string) bool { return o.configured(env, id) }

// ModelOf is the model a call's arguments name in their model field, ""
// for none, as agent_create's claim and run read it: a key that is model
// in another case is refused.
func ModelOf(args json.RawMessage) (string, error) { return modelOf(args) }

// peerConfig is PeerConfig.
func (o Options) peerConfig(ctx context.Context, env extension.Env, p PeerSpec) (agentturn.Config, error) {
	cfg := o.base(env)
	cfg.Name, cfg.Description = p.Name, p.Description
	cfg.Instructions = ownInstructions(env, p.Instructions)
	// A model id the user did not choose is the caller's to have claimed
	// first; pick refuses one with no price under a cost limit.
	cfg, err := o.pick(ctx, env, cfg, p.Model)
	if err != nil {
		return cfg, err
	}
	names, told, err := inWorkspace(ctx, env, p)
	if err != nil {
		return cfg, err
	}
	cfg.Instructions += told
	tools, changed, err := o.grant(ctx, env, cfg.Tools, names)
	if err != nil {
		return cfg, err
	}
	if changed {
		cfg.Tools, cfg.ToolProvider = tools, nil
	}
	cfg.BeforeToolCall = env.ChildPolicy(p.Name)
	// Where the peer's own tools act, which is not where its creator's do
	// when it has fewer.
	names = make([]string, len(cfg.Tools))
	for i, t := range cfg.Tools {
		names[i] = t.Name()
	}
	cfg.Instructions = env.WithWorkspaces(cfg.Instructions, names)
	// Before the working directory is put on the tools, so that each reads a path
	// from where the policy decided on it. grant has left no ToolProvider.
	for _, n := range p.Beside {
		if slices.Contains(names, n) {
			continue
		}
		t, ok := env.Tool(n)
		if !ok {
			return cfg, fmt.Errorf("the session has no %s to give the agent", n)
		}
		cfg.Tools = append(slices.Clip(cfg.Tools), t)
	}
	dir := p.Workdir
	if dir == "." {
		dir = ""
	}
	if dir != "" {
		cfg = inWorkdir(cfg, dir)
	}
	return cfg, nil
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
	_, nested := ctx.Value(grantKey{}).([]string)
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

// inWorkdir is cfg for a peer that works from dir (in the workspace, relative to its
// root): its prompt says so, and every call it makes and every decision about one is
// made with dir on the context (extension.WithWorkdir), where the session carries them
// out from dir and its tools run so. It is the session's own policy and extensions, as
// the main agent's: a workdir is focus.
func inWorkdir(cfg agentturn.Config, dir string) agentturn.Config {
	cfg.Instructions = strings.TrimSpace(cfg.Instructions) + "\n\nYour working directory is " + dir + ", inside the shared workspace: " +
		"relative paths and the commands you run start there. The rest of the workspace is the same files the main agent sees, under the same policy."
	with := func(ctx context.Context) context.Context { return extension.WithWorkdir(ctx, dir) }
	if hook := cfg.BeforeToolCall; hook != nil {
		cfg.BeforeToolCall = func(ctx context.Context, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
			return hook(with(ctx), info)
		}
	}
	if turn := cfg.BeforeTurn; turn != nil {
		cfg.BeforeTurn = func(ctx context.Context, info agentturn.TurnStartInfo) (openresponses.Items, error) {
			return turn(with(ctx), info)
		}
	}
	root := func(tools []agenttool.Tool) []agenttool.Tool {
		out := make([]agenttool.Tool, len(tools))
		for i, t := range tools {
			t := t
			out[i] = agenttool.Wrap(t, func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
				return t.Execute(with(ctx), call)
			})
		}
		return out
	}
	cfg.Tools = root(cfg.Tools)
	if p := cfg.ToolProvider; p != nil {
		cfg.ToolProvider = func(ctx context.Context) []agenttool.Tool { return root(p(ctx)) }
	}
	return cfg
}
