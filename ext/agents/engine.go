package agents

// Experimental, not for use: task as one unnamed unit of a peer
// (docs/plans/proposals/peer-conversations.md, section 10), which a
// later release makes task's only path. Under DAX_TASK_ENGINE=peer, read when the extension builds its kit
// options, the task tool the model is offered keeps its name,
// description and schema, and each call is run by the peer engine
// (dax-a2a's created peers: front/a2a served in process, reached
// through tools/a2a) in place of agentkit's child agent. Unset, nothing
// here runs.
//
// dax-a2a imports this package, so the engine is reached through a
// hook it sets (UnnamedPeer).

import (
	"context"
	"os"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/extension"
)

// EngineEnv is the environment variable that selects the engine a task
// call runs on: "peer" for the peer engine, anything else for the child
// agent.
const EngineEnv = "DAX_TASK_ENGINE"

// UnnamedPeer, set by dax-a2a, is the peer engine for one task call: it
// is called once for a session, as the extension builds its kit
// options, and the function it returns runs cfg, the call's resolved
// configuration, as a peer with no name that is sent input and ends
// when the call's work is over. Nil, the switch does nothing.
var UnnamedPeer func(env extension.Env) func(ctx context.Context, cfg agentturn.Config, call agenttool.Call, input string) (agenttool.Result, error)

// onEngine is the task tool on the peer engine, when the switch is set
// and the engine is linked in. The arguments are checked and the
// call's configuration resolved as the child agent's are (contextGone,
// taskCall: pick and grant over task's configuration).
func (o Options) onEngine(ctx context.Context, env extension.Env) (agentkit.Option, bool, error) {
	if os.Getenv(EngineEnv) != "peer" || UnnamedPeer == nil {
		return nil, false, nil
	}
	schema, err := agenttool.SchemaFor[taskArgs]()
	if err != nil {
		return nil, false, err
	}
	base := o.task(ctx, env)
	// The engine adds the kit's parts itself (dax-a2a's serve).
	resolve := o.resolveTask(env, false)
	run := UnnamedPeer(env)
	task := agenttool.NewFunc(base.Name, base.Description, schema, func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
		if err := contextGone(call.Args); err != nil {
			return agenttool.Result{}, err
		}
		a, err := agenttool.Decode[taskArgs](call.Args)
		if err != nil {
			return agenttool.Result{}, err
		}
		cfg, _, err := resolve(ctx, a, nil, base)
		if err != nil {
			return agenttool.Result{}, err
		}
		return run(ctx, cfg, call, a.Input)
	})
	return agentkit.WithTools(task), true, nil
}
