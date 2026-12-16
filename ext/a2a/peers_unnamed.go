package a2a

// Experimental, not for use (dax-agents' DAX_TASK_ENGINE=peer): a task
// call as an unnamed peer. The
// call's configuration, resolved by dax-agents as a task's is, is served
// by the engine a created peer is served by (created.serve), under no
// name and in no definition on the record; its one conversation is the
// subsession whose spawn ID is made of the call's ID; the input is sent
// through the tools/a2a tool peer_send sends through; and the peer ends
// when the call's work is over: the result returned with no task handed
// back, or the handed-back task ended.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	a2atool "github.com/ChristopherDavenport/agentturn/tools/a2a"

	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
)

func init() { agents.UnnamedPeer = unnamedPeer }

// TaskSpawnID is the spawn ID of the subsession a task call's unnamed
// peer is recorded in: task_ and the call's ID, with every byte a spawn
// ID does not take made an underscore.
func TaskSpawnID(callID string) string {
	return "task_" + strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			return r
		}
		return '_'
	}, callID)
}

// unnamedPeer is agents.UnnamedPeer: the engine for the task calls of
// the session env is. It keeps a set of created peers of its own, with
// no peer in it, for what ends with the session (the stop context, the
// count of runs, the mirrored tasks), so it needs no dax-a2a among the
// session's extensions.
func unnamedPeer(env extension.Env) func(context.Context, agentturn.Config, agenttool.Call, string) (agenttool.Result, error) {
	c := newCreated(env, agents.Options{})
	// DAX_TASK_ENGINE_TASKS=off: the unnamed peer has no tasks and no
	// task tools of its own, as a task's child has none today.
	c.bare = os.Getenv("DAX_TASK_ENGINE_TASKS") == "off"
	return c.unnamed
}

// unnamed runs cfg as an unnamed peer for one task call.
func (c *peerSet) unnamed(ctx context.Context, cfg agentturn.Config, call agenttool.Call, input string) (agenttool.Result, error) {
	kit := c.env.Kit()
	if kit == nil {
		return agenttool.Result{}, errors.New("the session is not built")
	}
	if err := c.ended(); err != nil {
		return agenttool.Result{}, err
	}
	p, err := c.serve(ctx, kit, cfg.Name, cfg)
	if err != nil {
		return agenttool.Result{}, err
	}
	stop, cancel := context.WithCancel(context.Background())
	p.stop = stop
	// end cuts the peer's runs and ends an agent it has parked for an
	// answer, which no later message can reach.
	end := func() {
		cancel()
		ctx, done := context.WithTimeout(context.Background(), closeWait)
		defer done()
		if err := p.exec.Close(ctx); err != nil {
			c.env.Log("peer %s: its parked agent had not ended: %v", p.name, err)
		}
	}
	spawn := TaskSpawnID(call.ID)
	send := p.build(cfg.Name, spawn)
	inner, err := json.Marshal(a2atool.Args{Input: input})
	if err != nil {
		end()
		return agenttool.Result{}, err
	}
	call.Args = inner
	res, err := send.Execute(ctx, call)
	if err != nil || res.Task == nil {
		end()
		return res, err
	}
	m := c.mirror(ctx, p, spawn, res.Task, false)
	go func() {
		<-res.Task.Done()
		c.forget(m, false)
		end()
	}()
	return res, nil
}
