// Package agents is dax-agents, the extension that offers the main agent
// fork: the main agent itself, continued on a branch of its conversation
// (fork.go). A fork takes background: true, which runs the call as a task
// whose late result the harness delivers (background.go); the task tools
// (ext/tasks) list and cancel those.
//
// It also holds what a created peer, dax-a2a's peer_create, is built
// from: the sub-agent model and the user's catalogue (model.go), the
// tools a creator hands on (grant.go) and the peer's prompt and
// configuration (base.go, peer.go).
//
// Until v0.0.80 it offered task too, a sub-agent run on a fresh
// transcript for one piece of work, and until v0.0.69 explore, a
// read-only one. Work of that kind is a created peer's now. A record
// holding calls of either still draws (toolrender.SubAgents).
package agents

import (
	"context"
	"slices"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/toolrender"
)

// Name is the extension's name, and so its rules' source:
// extension:dax-agents.
const Name = "dax-agents"

// Options configure dax-agents.
type Options struct {
	// Model is the sub-agent model with no catalogue: the model name a
	// created peer naming none runs when the session names no sub-agent
	// model of its own (agent.Options.SubagentModel, /model subagent, a
	// resumed session's record: extension.Env's SubagentLive), which
	// wins. With neither, and no Models, there is no sub-agent default
	// and no peer is created; fork still is offered.
	Model string
	// Models is the user's model catalogue (config models): the entries
	// a call names by name, each running without a question, and the
	// one marked Default, which a call naming no model runs. Given, it
	// is the sub-agent default in place of Model.
	Models []ModelEntry
}

// ModelEntry is one entry of the user's model catalogue as a peer_create
// call is offered it: exported so that a program assembling dax-agents
// and dax-a2a itself can pass its own catalogue.
type ModelEntry struct {
	// Name is what a call's model argument names the entry by.
	Name string
	// Provider is the entry's provider, shown beside its name in the
	// model argument's description.
	Provider string
	// Model is the model id the entry's requests carry; the session's
	// streamer routes them by it.
	Model string
	// Use says when to use the entry, in the user's words, in the model
	// argument's description.
	Use string
	// Effort is the reasoning effort the entry runs at, "" for the one
	// the session's /think fits to the model.
	Effort string
	// Think, when set, turns reasoning on or off for the entry in place
	// of the session's /think.
	Think *bool
	// Default marks the sub-agent default: the entry a call naming no
	// model runs. At most one entry is the default.
	Default bool
}

// The guide to fork, in three parts: the middle one is left out when
// there is no sub-agent default, since there are then no peers to prefer.
// It is the main agent's; dax-a2a's guide says when to use a peer.
const (
	forkWhen = "fork: work that depends on what was said and decided here, where a brief would leave that out. " +
		"It is you, continued on a side branch, and it costs this whole conversation with every request it makes"
	preferPeer     = ": prefer a peer whenever a brief can be complete"
	forkBackground = ". background: true returns at once and delivers the answer later, as the call's late result, which wakes you."
)

// New is dax-agents. Its rules allow starting a fork, since starting one
// does nothing of itself: every call the fork makes is decided by the
// session's policy, so its writes and commands ask as the main agent's
// do.
func New(o Options) extension.Extension {
	return extension.Extension{
		Name:   Name,
		Owns:   []string{ForkTool},
		Policy: policy.Rules{Allow: []string{ForkTool}},
		// A fork has its parent's tools, this one among them: it may
		// fork in turn, to the session's depth.
		ForkTools:    []string{ForkTool},
		Instructions: o.guide(),
		TaskWords:    taskWords,
		Kit: func(env extension.Env) ([]agentkit.Option, error) {
			bg := newBackgrounds()
			bg.depth = env.SubagentDepth
			env.WrapOwned(bg.wrap)
			// A call the session's policy asks about inside a fork is put
			// to whoever answers the fork call's questions, and with
			// nobody to ask the call fails input-required (agentturn RFC
			// 0001 Composition).
			return []agentkit.Option{o.fork(env)}, nil
		},
		Renderers: func(string) toolview.Renderers { return toolrender.SubAgents() },
		// task and explore, sub-agents until v0.0.80 and v0.0.69, are
		// still the harness's in the records that hold their calls.
		Origins: extension.Harness("explore", "task", ForkTool),
	}
}

// now is the sub-agent default in force and the reasoning setting:
// with a catalogue, the entry the session's sub-agent model names (by
// name or model id), else the Default entry; with none, the session's
// sub-agent model, else Options.Model. "" is no default: side units do
// not follow the main agent's model.
func (o Options) now(env extension.Env) (model string, think bool) {
	_, think = env.Live()
	live := env.SubagentLive()
	if len(o.Models) == 0 {
		if live != "" {
			return live, think
		}
		return o.Model, think
	}
	if live != "" {
		for _, e := range o.sorted() {
			if live == e.Name || live == e.Model {
				return e.Name, think
			}
		}
		return live, think
	}
	return o.fallback(env), think
}

// HasDefault reports whether o names a sub-agent default: the
// catalogue's Default entry or, with no catalogue, Model. It is what is
// known as an extension is made, before there is a session: dax-agents'
// guide is worded by it, and dax-a2a offers peer_create, and the guide to
// it, by it. A model the session alone names (extension.Env's
// SubagentLive) does not count.
func (o Options) HasDefault() bool {
	if len(o.Models) > 0 {
		return slices.ContainsFunc(o.Models, func(e ModelEntry) bool { return e.Default })
	}
	return o.Model != ""
}

// guide is the guide to fork.
func (o Options) guide() string {
	if o.HasDefault() {
		return forkWhen + preferPeer + forkBackground
	}
	return forkWhen + forkBackground
}

// call is cfg for one side unit's call on model, with the effort /think
// sets now fitted to it.
func call(ctx context.Context, env extension.Env, cfg agentturn.Config, model string, think bool) agentturn.Config {
	cfg.ModelName = model
	cfg.Reasoning = env.Reasoning(ctx, model, think)
	return cfg
}

// onlyYourTools ends each peer's own prompt: the parts it is shown after
// it, the memory block's usage paragraph say, are the main agent's and
// may name tools it was not given.
const onlyYourTools = "Use only the tools you were given; the text below may name others, which are the main agent's."
