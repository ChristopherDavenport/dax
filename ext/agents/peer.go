package agents

// What dax-a2a's created peers need of dax-agents: a peer's
// instructions, model and tools are resolved here (base, pick, grant),
// beside what fork shares of them.

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/extension"
)

// PeerSpec is what the main agent says of a peer it creates
// (dax-a2a's peer_create): its name, what it is for, and how it is to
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
// for none, as peer_create's claim and run read it: a key that is model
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
	tools, changed, err := o.grant(ctx, env, cfg.Tools, p.Tools)
	if err != nil {
		return cfg, err
	}
	if changed {
		cfg.Tools, cfg.ToolProvider = tools, nil
	}
	cfg.BeforeToolCall = env.ChildPolicy(p.Name)
	if p.Workdir != "" && p.Workdir != "." {
		cfg = inWorkdir(cfg, p.Workdir)
	}
	return cfg, nil
}

// Deeper refuses, with the words a call past max_subagent_depth gets, a
// call of name made at a level that may start none: the check a
// peer_create makes, which counts levels with fork.
func Deeper(ctx context.Context, name string, max int) error {
	_, err := deeper(ctx, name, max)
	return err
}

// inWorkdir is cfg for a peer that works from dir: its prompt says so, every
// call it makes and every decision about one is made with dir on the context
// (extension.WithWorkdir), where the session carries them out from dir, and
// its tools run so. It is the session's own workspace and policy, as the main
// agent's: the peer can still name any path.
func inWorkdir(cfg agentturn.Config, dir string) agentturn.Config {
	cfg.Instructions = strings.TrimSpace(cfg.Instructions) + "\n\nYour working directory is " + dir + ", inside the shared workspace: " +
		"relative paths and the commands you run start there. The rest of the workspace is the same files the main agent sees, under the same policy."
	if hook := cfg.BeforeToolCall; hook != nil {
		cfg.BeforeToolCall = func(ctx context.Context, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
			return hook(extension.WithWorkdir(ctx, dir), info)
		}
	}
	root := func(tools []agenttool.Tool) []agenttool.Tool {
		out := make([]agenttool.Tool, len(tools))
		for i, t := range tools {
			t := t
			out[i] = agenttool.Wrap(t, func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
				return t.Execute(extension.WithWorkdir(ctx, dir), call)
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
