package agents

// PROTOTYPE (peer-proto, step two): the one export dax-a2a's created
// peers need of dax-agents, so a peer's model and tools are resolved by
// the code a task's are (task, pick, grant) and not by a copy of it.

import (
	"context"
	"fmt"
	"strings"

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
	// task's sub-agent preamble and dax's prompt.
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
// the spec gives replace the task's own prompt; the caller adds the
// kit's parts (the memory block, the AGENTS.md chain) as a task's are
// added. ctx is the context of the call that creates the peer, which
// says whose call it is (grant).
//
// A model id that is not one of the session's two is refused: a task
// call naming one is asked about through the task_model claim, and the
// prototype's peer_create makes no such claim.
func (o Options) PeerConfig(ctx context.Context, env extension.Env, p PeerSpec) (agentturn.Config, error) {
	cfg := o.task(ctx, env)
	cfg.Name, cfg.Description = p.Name, p.Description
	if strings.TrimSpace(p.Instructions) != "" {
		cfg.Instructions = p.Instructions
	}
	if !o.configured(env, p.Model) {
		return cfg, fmt.Errorf("model %q: a peer takes subagent, main or one of the session's two model ids (prototype: no question is asked about another)", p.Model)
	}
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
	return cfg, nil
}
