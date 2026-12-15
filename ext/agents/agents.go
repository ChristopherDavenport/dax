// Package agents is dax-agents, the extension that offers the main
// agent a sub-agent as a tool: task, an agent of its own for a piece of
// work, a change or an investigation. It runs on a fresh transcript,
// recorded as a child session, under the parent's policy, with the
// tools its call names or the coding tools, and its final answer comes
// back as the tool's output.
//
// Until v0.0.69 there was a second, explore, a read-only investigator
// with a paragraph of instructions and half the turns. It was removed
// on measurement: of 72 explores on record under its first limit, 36
// stopped at it and told the main agent nothing; replayed beside a task
// given the same tools, the task's answers were the better ones, since
// it has the project's instructions; and a main agent offered task
// alone delegated its investigations to it, with the read-only tools,
// and answered as well. It
// also offers fork, which is no sub-agent: the main agent itself,
// continued on a branch of its conversation (fork.go).
//
// It is built only from what package extension offers any extension:
// the sub-agent's tools are every extension's (env.Tools; the ones
// that only look, env.ReadOnlyTools, are named to the main agent for an
// investigation), so a tool another extension adds reaches it too,
// whichever order the extensions come in.
//
// Each also takes background: true, which runs the call as a task whose
// late result the harness delivers (background.go); the task tools
// (ext/tasks) list and cancel those.
package agents

import (
	"context"
	"slices"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentturn"
	childagent "github.com/ChristopherDavenport/agentturn/tools/agent"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/toolrender"
	"github.com/ChristopherDavenport/workspace-mcp/tools/taskguide"
)

// Name is the extension's name, and so its rules' source:
// extension:dax-agents.
const Name = "dax-agents"

// Options configure dax-agents.
type Options struct {
	// Model is the sub-agent model with no catalogue: the model name a
	// task call naming none runs when the session names no sub-agent
	// model of its own (agent.Options.SubagentModel, /model subagent, a
	// resumed session's record: extension.Env's SubagentLive), which
	// wins. With neither, and no Models, there is no sub-agent default
	// and task is not offered; fork still is.
	Model string
	// Models is the user's model catalogue (config models): the entries
	// a call names by name, each running without a question, and the
	// one marked Default, which a call naming no model runs. Given, it
	// is the sub-agent default in place of Model.
	Models []ModelEntry
}

// ModelEntry is one entry of the user's model catalogue as dax-agents
// offers it to a task call: exported so that a program assembling
// dax-agents itself can pass its own catalogue.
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

// delegation is the main agent's guide to its sub-agents: when to hand
// work to a task, when to keep it, and what to do with what
// comes back. The tools' own descriptions say how each one works; this
// says how to divide the work between them and the main agent, whose
// context holds everything it reads to the end of the session. A
// front shows the user only the start of a sub-agent's report, so the
// main agent's reply is where its findings reach the user.
const delegation = "Your context lasts the whole session; spend it on decisions, and let sub-agents do the reading and the routine work.\n" +
	"- task: a sub-agent of its own, which sees only your brief. Use it for a change you can brief completely, giving the goal, the files, the conventions and how to check it; " +
	"and for a question whose answer means reading or searching many files, such as where something is used or how a feature works: " +
	"ask one focused question, ask for the conclusion with paths and lines, not file contents, give it only the tools that look, which its description lists, so it changes nothing, and split a broad sweep into several tasks. " +
	"Its tools argument also gives it any of your tools it needs beyond the coding ones.\n" +
	"- fork: work that depends on what was said and decided here, where a brief would leave that out. " +
	"It is you, continued on a side branch, and it costs this whole conversation with every request it makes: prefer a task whenever a brief can be complete.\n" +
	"- Calls in one turn run in parallel; give parallel tasks separate files.\n" +
	"- background: true on task or fork returns at once and delivers the answer later, as a message that wakes you; use it for work that is not on the path of your next step. When all that is left is its answer, end your turn: that is how you wait, and no tool waits for you. " +
	"At most 4 run at once; " + taskguide.ListTool + " lists them and " + taskguide.CancelTool + " stops one. A background sub-agent asks the user as a foreground one does; if nobody answers, a call the policy asks about stops it.\n" +
	"- Work directly when you know the file or symbol, when the change is small, or when you need to see the code to decide.\n" +
	"- Do not repeat a search you delegated. Before you build on a sub-agent's report, read the lines it depends on.\n" +
	"- In your reply, pass on what a sub-agent found, since the user sees only the start of its report; " +
	"do not repeat file contents or command output."

// New is dax-agents. Its rules allow starting either sub-agent, since
// starting one does nothing of itself: every call the sub-agent makes
// is decided by the session's policy, so a task's writes and commands
// ask as the main agent's do. Starting one on a model that is not one
// of the session's two asks (ModelCall, model.go), since it can raise
// what the session spends.
func New(o Options) extension.Extension {
	return extension.Extension{
		Name:   Name,
		Owns:   []string{"task", ForkTool, ModelCall},
		Policy: policy.Rules{Allow: []string{"task", ForkTool}, Ask: []string{ModelCall}},
		// A fork has its parent's tools, these among them: it may start
		// sub-agents and forks of its own, to the session's depth.
		ForkTools: []string{"task", ForkTool, ModelCall},
		Matchers:  extension.FixedMatchers(modelMatchers()),
		// A user's allow of a model by name is how the ask is lifted:
		// task_model(claude-opus-*).
		Lifts:        []string{ModelCall},
		Instructions: o.guide(),
		Kit: func(env extension.Env) ([]agentkit.Option, error) {
			ctx := context.Background()
			bg := newBackgrounds()
			bg.facts = o.facts(env)
			bg.modelDesc = o.modelDesc(env)
			bg.depth = env.SubagentDepth
			env.WrapOwned(bg.wrap)
			env.InMotion(bg.moving)
			// A call the session's policy asks about inside a
			// sub-agent is put to whoever answers the task call's
			// questions, and with nobody to ask the call fails
			// input-required (agentturn RFC 0001 Composition).
			//
			// The memory block, and task's AGENTS.md, are the kit's
			// parts, rendered for each of the child's requests and
			// recorded in its session as parts with their source and
			// trust, not as text of the child's own prompt.
			//
			// Each takes background: true, which runs its call as a
			// task (background.go).
			child := func(cfg agentturn.Config, call childagent.Option, parts ...string) agentkit.Option {
				return agentkit.WithChildAgent(cfg, agentkit.ChildParts(parts...),
					agentkit.ChildAgentOptions(call, childagent.WithAskParent()))
			}
			// Experimental: under DAX_TASK_ENGINE=peer the task tool
			// runs each call as an unnamed peer (engine.go); unset, the
			// path below.
			// With no sub-agent default there is no task: the primary
			// runs a side unit only when the user names a model for one.
			if o.fallback(env) == "" {
				return []agentkit.Option{o.fork(env)}, nil
			}
			if task, ok, err := o.onEngine(ctx, env); err != nil {
				return nil, err
			} else if ok {
				return []agentkit.Option{task, o.fork(env)}, nil
			}
			return []agentkit.Option{
				child(o.task(ctx, env), childagent.WithCallConfig(o.taskCall(env)), taskParts...),
				o.fork(env),
			}, nil
		},
		Renderers: func(string) toolview.Renderers { return toolrender.SubAgents() },
		// explore, a sub-agent of its own until v0.0.69, is still the
		// harness's in the records that hold its calls.
		Origins: extension.Harness("explore", "task", ForkTool),
	}
}

// now is the sub-agent default in force and the reasoning setting:
// with a catalogue, the entry the session's sub-agent model names (by
// name or model id), else the Default entry; with none, the session's
// sub-agent model, else Options.Model. "" is no default: sub-agents no
// longer follow the main agent's model.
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

// guide is the delegation guide when task can be offered: with no
// sub-agent default configured, which leaves fork alone, it is left
// out.
func (o Options) guide() string {
	if len(o.Models) > 0 && !slices.ContainsFunc(o.Models, func(e ModelEntry) bool { return e.Default }) ||
		len(o.Models) == 0 && o.Model == "" {
		return ""
	}
	return delegation
}

// call is cfg for one sub-agent call on model, with the effort /think
// sets now fitted to it.
func call(ctx context.Context, env extension.Env, cfg agentturn.Config, model string, think bool) agentturn.Config {
	cfg.ModelName = model
	cfg.Reasoning = env.Reasoning(ctx, model, think)
	return cfg
}

// onlyYourTools ends each sub-agent's own prompt: the parts it is
// shown after it, the memory block's usage paragraph say, are the main
// agent's and may name tools it was not given.
const onlyYourTools = "Use only the tools you were given; the text below may name others, which are the main agent's."
