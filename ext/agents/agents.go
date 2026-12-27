// Package agents is what a created peer, dax-a2a's agent_create, is built
// from: the sub-agent model and the user's catalogue (model.go), the
// tools a creator hands on (grant.go), how deep side units nest
// (depth.go) and the peer's prompt and configuration (base.go, peer.go);
// and the result a call's work ends in when it ran as a task (late.go).
// It is no extension: a program offers peers with dax-a2a, given these
// Options.
//
// It was the extension dax-agents, which offered sub-agents of its own:
// explore until v0.0.69, task until v0.0.80 and fork after them. Work of
// that kind is a created peer's now. A record holding calls of any of
// them still draws, through dax-a2a's renderers.
package agents

import (
	"context"
	"slices"

	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/extension"
)

// Name is the name of the extension this package was until it lost its
// last tool, fork. dax.WithoutExtension still takes it, and leaves
// nothing out, so that a program that names it starts.
const Name = "dax-agents"

// Options say which models a created peer may run (dax-a2a's
// Options.Subagent).
type Options struct {
	// Model is the sub-agent model with no catalogue: the model name a
	// created peer naming none runs when the session names no sub-agent
	// model of its own (agent.Options.SubagentModel, /model subagent, a
	// resumed session's record: extension.Env's SubagentLive), which
	// wins. With neither, and no Models, there is no sub-agent default
	// and no peer is created.
	Model string
	// Models is the user's model catalogue (config models): the entries
	// a call names by name, each running without a question, and the
	// one marked Default, which a call naming no model runs. Given, it
	// is the sub-agent default in place of Model.
	Models []ModelEntry
}

// ModelEntry is one entry of the user's model catalogue as an agent_create
// call is offered it: exported so that a program assembling dax-a2a
// itself can pass its own catalogue.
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
// known as an extension is made, before there is a session: dax-a2a
// offers agent_create, and the guide to it, by it. A model the session
// alone names (extension.Env's SubagentLive) does not count.
func (o Options) HasDefault() bool {
	if len(o.Models) > 0 {
		return slices.ContainsFunc(o.Models, func(e ModelEntry) bool { return e.Default })
	}
	return o.Model != ""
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
