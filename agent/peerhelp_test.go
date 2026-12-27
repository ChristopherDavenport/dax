package agent

import (
	"encoding/json"
	"slices"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
)

// askPeer are the two calls by which a scripted main agent has a created
// peer, worker, do input: agent_create, with more's members beside the
// name, and agent_send. It is what one call of task was until v0.0.80.
func askPeer(input string, more ...map[string]any) [][2]string {
	create := map[string]any{"name": "worker", "description": "does the work"}
	for _, m := range more {
		for k, v := range m {
			create[k] = v
		}
	}
	c, _ := json.Marshal(create)
	s, _ := json.Marshal(map[string]any{"agent": "worker", "input": input})
	return [][2]string{{daxa2a.CreateTool, string(c)}, {daxa2a.AgentSendTool, string(s)}}
}

// withPeerTools adds dax-a2a to o, so its main agent can create peers on
// the sub-agent model sub.
func withPeerTools(o Options, sub string) Options {
	o.Extensions = append(slices.Clone(o.Extensions), daxa2a.New(daxa2a.Options{Subagent: agents.Options{Model: sub}}))
	return o
}
