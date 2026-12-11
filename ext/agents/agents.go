// Package agents is dax-agents, the extension that offers the main
// agent two sub-agents as tools: explore, a read-only investigator, and
// task, a coding agent of its own for a piece of work. Each runs on a
// fresh transcript, recorded as a child session, under the parent's
// policy, and its final answer comes back as the tool's output. It
// also offers fork, which is no sub-agent: the main agent itself,
// continued on a branch of its conversation (fork.go).
//
// It is built only from what package extension offers any extension:
// the sub-agents' tools are every extension's (env.Tools, and the
// read-only ones, env.ReadOnlyTools, for explore), so a tool another
// extension adds reaches them too, whichever order the extensions come
// in.
//
// Each also takes background: true, which runs the call as a task whose
// late result the harness delivers (background.go); the task tools
// (ext/tasks) list and cancel those.
package agents

import (
	"context"
	"strings"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentsmd"
	"github.com/ChristopherDavenport/agentturn"
	childagent "github.com/ChristopherDavenport/agentturn/tools/agent"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/taskguide"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/toolrender"
)

// Name is the extension's name, and so its rules' source:
// extension:dax-agents.
const Name = "dax-agents"

// Options configure dax-agents.
type Options struct {
	// Model is the model name the sub-agents' requests carry when the
	// session names no sub-agent model of its own
	// (agent.Options.SubagentModel, /model subagent, a resumed
	// session's record: extension.Env's SubagentLive), which wins; with
	// neither, it is the main agent's model in force at each call,
	// which /model changes.
	Model string
}

// delegation is the main agent's guide to its sub-agents: when to hand
// work to explore or task, when to keep it, and what to do with what
// comes back. The tools' own descriptions say how each one works; this
// says how to divide the work between them and the main agent, whose
// context holds everything it reads to the end of the session. A
// front shows the user only the start of a sub-agent's report, so the
// main agent's reply is where its findings reach the user.
const delegation = "Your context lasts the whole session; spend it on decisions, and let sub-agents do the reading and the routine work.\n" +
	"- explore: a question whose answer means reading or searching many files, such as where something is used or how a feature works. " +
	"Ask one focused question and ask for the conclusion with paths and lines, not file contents. Split a broad sweep into several explores.\n" +
	"- task: a change you can brief completely, giving the goal, the files, the conventions and how to check it. " +
	"A task sees only your brief. Its tools argument gives it any of your tools it needs beyond the coding ones, or holds it to fewer.\n" +
	"- fork: work that depends on what was said and decided here, where a brief would leave that out. " +
	"It is you, continued on a side branch, and it costs this whole conversation with every request it makes: prefer a task or an explore whenever a brief can be complete.\n" +
	"- Calls in one turn run in parallel; give parallel tasks separate files.\n" +
	"- background: true on explore, task or fork returns at once and delivers the answer later, as a message that wakes you; use it for work that is not on the path of your next step, never to wait. " +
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
		Owns:   []string{"explore", "task", ForkTool, ModelCall},
		Policy: policy.Rules{Allow: []string{"explore", "task", ForkTool}, Ask: []string{ModelCall}},
		// A fork has its parent's tools, these among them: it may start
		// sub-agents and forks of its own, to the session's depth.
		ForkTools: []string{"explore", "task", ForkTool, ModelCall},
		Matchers:  extension.FixedMatchers(modelMatchers()),
		// A user's allow of a model by name is how the ask is lifted:
		// task_model(claude-opus-*).
		Lifts:        []string{ModelCall},
		Instructions: delegation,
		Kit: func(env extension.Env) ([]agentkit.Option, error) {
			ctx := context.Background()
			bg := newBackgrounds()
			bg.facts = o.facts(env)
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
			return []agentkit.Option{
				child(o.explore(ctx, env), childagent.WithCallConfig(o.exploreCall(env)), agentkit.PartMemory),
				child(o.task(ctx, env), childagent.WithCallConfig(o.taskCall(env)), agentkit.PartMemory, agentsmd.PartID),
				o.fork(env),
			}, nil
		},
		Renderers: func(string) toolview.Renderers { return toolrender.SubAgents() },
		Origins:   extension.Harness("explore", "task", ForkTool),
	}
}

// now is the sub-agent model and the reasoning setting in force: the
// session's sub-agent model, else the configured one, else the main
// agent's.
func (o Options) now(env extension.Env) (model string, think bool) {
	main, think := env.Live()
	if sub := env.SubagentLive(); sub != "" {
		return sub, think
	}
	if o.Model != "" {
		return o.Model, think
	}
	return main, think
}

// call is cfg for one sub-agent call on model, with the effort /think
// sets now fitted to it.
func call(ctx context.Context, env extension.Env, cfg agentturn.Config, model string, think bool) agentturn.Config {
	cfg.ModelName = model
	cfg.Reasoning = env.Reasoning(ctx, model, think)
	return cfg
}

// explore is the read-only investigator: the extensions' read-only
// tools and their sub-agent tools (memory_search), governed by the parent's policy (env.ChildPolicy): the user's
// denies, the extensions' asks, the path rules. A call the policy asks
// about is put to the user from inside the child's run.
func (o Options) explore(ctx context.Context, env extension.Env) agentturn.Config {
	tools := append(env.ReadOnlyTools(), env.SubagentTools()...)
	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.Name()
	}
	model, think := o.now(env)
	main, _ := env.Live()
	return agentturn.Config{
		Name: "explore",
		Description: "Delegate a read-only investigation of the project to a sub-agent. " +
			"Give it one clear question; it reads files and runs read-only commands and returns a written answer. " +
			"Use it for broad searches so their output stays out of this conversation." + spelled(main, model),
		Model:     env.SubagentModel(),
		ModelName: model,
		Instructions: "You are a read-only explorer working in " + env.ToolEnv().Workspace.Root() + ". Answer the question using the " + list(names) + " tools; " +
			"never modify files. End with a concise written answer that stands on its own. " + onlyYourTools,
		Tools:           tools,
		Reasoning:       env.Reasoning(ctx, model, think),
		MaxTurns:        exploreTurns,
		Retry:           agentturn.Retry{MaxAttempts: 3},
		BeforeToolCall:  env.ChildPolicy("explore"),
		AfterToolCall:   env.ChildAfterToolCall(),
		BeforeTurn:      lastTurn(exploreTurns, env.ChildBeforeTurn()),
		BeforeModelCall: env.ChildBeforeModelCall(),
	}
}

// exploreArgs are the explore tool's arguments. Model's description is
// taskArgs' (a struct tag is a literal; a test holds the two equal).
type exploreArgs struct {
	Input string `json:"input" desc:"The task or question for the agent"`
	Model string `json:"model,omitempty" desc:"subagent (default): the faster, cheaper sub-agent model. main: the model running this conversation, for work that needs it. Or a model id as the provider spells it, for work that wants another model, such as a review by one; an id the user has not allowed asks them first"`
}

// exploreCall is one explore call: the model it names, the sub-agent
// model when it names none, with the effort in force now, and the
// question.
func (o Options) exploreCall(env extension.Env) func(context.Context, exploreArgs, agentturn.Transcript, agentturn.Config) (agentturn.Config, openresponses.Items, error) {
	return func(ctx context.Context, in exploreArgs, _ agentturn.Transcript, cfg agentturn.Config) (agentturn.Config, openresponses.Items, error) {
		cfg, err := o.pick(ctx, env, cfg, in.Model)
		if err != nil {
			return cfg, nil, err
		}
		// An explore a sub-agent starts has, of explore's tools, those
		// its caller was given (grant.go).
		tools, changed, err := o.grant(ctx, env, cfg.Tools, nil)
		if err != nil {
			return cfg, nil, err
		}
		if changed {
			cfg.Tools, cfg.ToolProvider = tools, nil
		}
		return cfg, openresponses.Items{openresponses.UserText(in.Input)}, nil
	}
}

// onlyYourTools ends each sub-agent's own prompt: the parts it is
// shown after it, the memory block's usage paragraph say, are the main
// agent's and may name tools it was not given.
const onlyYourTools = "Use only the tools you were given; the text below may name others, which are the main agent's."

// list joins names as prose: "read, glob and ls".
func list(names []string) string {
	switch len(names) {
	case 0:
		return "available"
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}
