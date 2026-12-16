package agents

// What dax-a2a's created peers need of dax-agents, so a peer's
// instructions, model and tools are resolved by the code a task's are
// (task, pick, grant) and not by a copy of it.

import (
	"context"
	"encoding/json"

	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/extension"
)

// PeerSpec is what the main agent says of a peer it creates
// (dax-a2a's peer_create): its name, what it is for, and the three
// things a task call may also say.
type PeerSpec struct {
	// Name is the peer's name, which its policy questions name.
	Name string
	// Description says what the peer is for.
	Description string
	// Instructions, when given, are the peer's own prompt, in place of
	// task's sub-agent preamble and dax's prompt, as task's
	// instructions argument is: the line that holds it to its own
	// tools still follows.
	Instructions string
	// Model and Tools are task's model and tools arguments, and mean
	// what they mean there.
	Model string
	Tools []string
}

// PeerConfig is the configuration of a created peer: a task's (task),
// under the peer's name and description, on the model the spec names
// (pick) with the tools it names (grant), each of its calls decided as
// a sub-agent's of that name (extension.Env.ChildPolicy). Instructions
// the spec gives are its own prompt by task's rule (ownInstructions);
// the caller adds the
// kit's parts (the memory block, the AGENTS.md chain) as a task's are
// added. ctx is the context of the call that creates the peer, which
// says whose call it is (grant).
//
// A model id that is not one of the session's two is taken as task
// takes one: the tool that creates the peer claims it (ModelCall, read
// with ModelOf and Configured), and it is priced here.
func (o Options) PeerConfig(ctx context.Context, env extension.Env, p PeerSpec) (agentturn.Config, error) {
	return o.peerConfig(ctx, env, p)
}

// Configured reports whether id names one of the session's two models,
// a role or the name either is spelled with now: a call naming any
// other claims a ModelCall of it.
func (o Options) Configured(env extension.Env, id string) bool { return o.configured(env, id) }

// ModelOf is the model a call's arguments name in their model field, ""
// for none, as task's claim and run read it: a key that is model in
// another case is refused.
func ModelOf(args json.RawMessage) (string, error) { return modelOf(args) }

// Nested reports whether ctx is inside a call of dax-agents': a
// sub-agent's run or a fork's, at any depth. A tool that is the main
// conversation's alone, and that a sub-agent may be given by name,
// refuses there.
func Nested(ctx context.Context) bool {
	level, _ := ctx.Value(depthKey{}).(int)
	return level > 0
}

// peerConfig is PeerConfig.
func (o Options) peerConfig(ctx context.Context, env extension.Env, p PeerSpec) (agentturn.Config, error) {
	cfg := o.task(ctx, env)
	cfg.Name, cfg.Description = p.Name, p.Description
	cfg.Instructions = ownInstructions(env, p.Instructions)
	// Any other model id is the caller's to have claimed first
	// (ModelCall, as task claims it: dax-a2a's peer_create does); pick
	// refuses one with no price under a cost limit, as it does task's.
	cfg, err := o.pick(ctx, env, cfg, p.Model)
	if err != nil {
		return cfg, err
	}
	tools, changed, err := o.grant(ctx, env, cfg.Tools, p.Tools, true)
	if err != nil {
		return cfg, err
	}
	if changed {
		cfg.Tools, cfg.ToolProvider = tools, nil
	}
	cfg.BeforeToolCall = env.ChildPolicy(p.Name)
	return cfg, nil
}

// Deeper refuses, with the words a sub-agent past max_subagent_depth
// gets, a call of name made at a level that may start none: the check a
// peer_create makes, which counts levels with task and fork.
func Deeper(ctx context.Context, name string, max int) error {
	_, err := deeper(ctx, name, max)
	return err
}
