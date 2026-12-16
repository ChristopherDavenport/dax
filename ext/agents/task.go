package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentsmd"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
)

// taskPreamble is what a task sub-agent is told on top of the main
// agent's prompt and the project's AGENTS.md, after "You are a
// sub-agent of <program>.".
const taskPreamble = "The main agent gave you one task, in the last message. Carry it out " +
	"with the tools, then end with a short report the main agent can act on: what you changed (files and what in " +
	"them), what you ran and its result, and anything left undone or uncertain. Other sub-agents may be working in " +
	"the same project at the same time; change only the files your task is about."

// taskTurns bounds a task's run; a coding task takes more turns than
// an exploration.
const taskTurns = 100

// taskArgs are the task tool's arguments. Model is an entry of the
// user's catalogue by name or a model id as the provider spells it; its
// description here is replaced at assembly by one that lists the
// entries (Options.modelDesc, set by the dispatch wrapper), and a call
// naming a model the user did not configure is asked about first
// (model.go).
type taskArgs struct {
	Input        string   `json:"input" desc:"The task, as a complete brief, since the sub-agent sees only this: the goal, the files involved, the conventions to follow and how to check the result"`
	Tools        []string `json:"tools,omitempty" desc:"The tools the sub-agent is given, by name. Leave out for the default set the description lists. Name tools to change it: fewer, to hold it to less (the tools that look, which the description lists, for an investigation that must change nothing); any other tool of yours the work needs, such as an MCP server's, which may be one listed as loaded on request and need not be loaded first; task, so it can delegate in turn. It gets exactly the tools you name, and each call it makes is decided by the same policy as yours"`
	Model        string   `json:"model,omitempty" desc:"The model the sub-agent runs; leave out for the default. Or a model id as the provider spells it, which asks the user first"`
	Instructions string   `json:"instructions,omitempty" desc:"The sub-agent's instructions, written by you: who it is and how it works, such as a reviewer's standards or a role to keep. Given, they stand in place of its default preamble and the coding agent's prompt; the project's instructions and memory still reach it. Leave out for the default"`
}

// task is the task sub-agent: a coding agent of its own, with every
// extension's tools under the parent's policy, started by the main
// agent's model for a piece of work. Each call is a fresh run, recorded
// as a child session; several calls in one batch run at once.
//
// taskCall decides each call from its arguments: the model, sub-agent
// or main, with the reasoning effort fitted to it, and the opening
// item, the brief. A task always starts fresh: the context argument it
// once took, whose fork copied the main agent's conversation into the
// child under the task's own instructions and tools, is refused with a
// word for the fork tool, which continues the conversation itself
// (contextGone).
//
// Its tools are the session's coding tools and the extensions'
// sub-agent tools unless the call names others (tools, grant.go): the
// caller may give it any of its own. The description names the
// default's tools that are the extensions' own, env.Tools, and not the
// sub-agent tools, which may be the person's (memory_search) and must
// not be named to an A2A caller, whose agent card carries this text.
//
// The instructions are fixed in the configuration, or by a call that
// gives its own (ownInstructions), so the child session records what
// the child is told: the preamble and the main
// agent's prompt without dax-agents' delegation guide (the sub-agent
// has no sub-agents), as the child's own part, then the kit's memory
// block and AGENTS.md chain as their own parts (ChildParts in New).
// The skill catalogue is left out, since the skill tool is the main
// agent's; of memory the child has memory_search alone, the
// extensions' SubagentTools.
func (o Options) task(ctx context.Context, env extension.Env) agentturn.Config {
	tools := append(env.Tools(), env.SubagentTools()...)
	cfg := agentturn.Config{
		Name: "task",
		Description: "Start a sub-agent that carries out a piece of work in this project, a change or an investigation: it reads, writes and edits " +
			"files and runs commands under the same policy, then reports what it did or found. It starts fresh, " +
			"seeing only input, and by default runs the sub-agent model, which suits a task you can brief completely. Several " +
			"task calls in one turn run in parallel; give parallel tasks separate files. Review what a task reports " +
			"before relying on it. Its tools, unless you name others in tools: " + strings.Join(names(env.Tools()), ", ") + ". " +
			"For a question, an investigation that should change nothing, give it only the tools that look: tools: " + quoted(names(env.ReadOnlyTools())) + ".",
		Model:           env.SubagentModel(),
		Instructions:    ownInstructions(env, ""),
		Tools:           tools,
		MaxTurns:        taskTurns,
		Retry:           agentturn.Retry{MaxAttempts: 3},
		BeforeToolCall:  env.ChildPolicy("task"),
		AfterToolCall:   env.ChildAfterToolCall(),
		BeforeTurn:      lastTurn(taskTurns, env.ChildBeforeTurn()),
		BeforeModelCall: env.ChildBeforeModelCall(),
	}
	// The sub-agent default, as a call naming no model runs it; with
	// none, task is not offered, and a peer names its model.
	if picked, err := o.pick(ctx, env, cfg, ""); err == nil {
		cfg = picked
	}
	return cfg
}

// taskParts are the kit's parts a task's child is shown after its own
// prompt: the memory block and the AGENTS.md chain.
var taskParts = []string{agentkit.PartMemory, agentsmd.PartID}

// taskCall is one task call's configuration and opening items, read
// against what /think and /model have set by now, for agentkit's child
// agent, whose configuration the kit composed with its parts when it
// was built.
func (o Options) taskCall(env extension.Env) func(context.Context, taskArgs, agentturn.Transcript, agentturn.Config) (agentturn.Config, openresponses.Items, error) {
	return o.resolveTask(env, true)
}

// resolveTask is taskCall. A call that gives instructions starts from
// task's configuration again with them as the child's own prompt
// (ownInstructions); composed, as the child agent's configuration is,
// the kit's parts are added to it here, where the peer engine
// (engine.go) adds them itself.
func (o Options) resolveTask(env extension.Env, composed bool) func(context.Context, taskArgs, agentturn.Transcript, agentturn.Config) (agentturn.Config, openresponses.Items, error) {
	return func(ctx context.Context, a taskArgs, _ agentturn.Transcript, cfg agentturn.Config) (agentturn.Config, openresponses.Items, error) {
		if strings.TrimSpace(a.Input) == "" {
			return cfg, nil, errors.New("input is required: the task for the sub-agent")
		}
		if strings.TrimSpace(a.Instructions) != "" {
			own := o.task(ctx, env)
			own.Instructions = ownInstructions(env, a.Instructions)
			if composed {
				kit := env.Kit()
				if kit == nil {
					return cfg, nil, errors.New("the session is not built")
				}
				var err error
				if own, err = kit.ChildConfig(own, taskParts...); err != nil {
					return cfg, nil, err
				}
			}
			cfg = own
		}
		cfg, err := o.pick(ctx, env, cfg, a.Model)
		if err != nil {
			return cfg, nil, err
		}
		tools, changed, err := o.grant(ctx, env, cfg.Tools, a.Tools, false)
		if err != nil {
			return cfg, nil, err
		}
		if changed {
			cfg.Tools, cfg.ToolProvider = tools, nil
		}
		return cfg, openresponses.Items{openresponses.UserText(a.Input)}, nil
	}
}

// ownInstructions is a child's own prompt, a task's or a created
// peer's, by one rule: the instructions the main agent gives, then the
// line that holds the child to its own tools, which is not the main
// agent's to drop; none given, the sub-agent preamble, that line and
// dax's prompt (without dax-agents' delegation guide: the child has no
// sub-agents). The kit's parts, the memory block and the AGENTS.md
// chain, are added after it in both cases (ChildParts in New, the
// caller's for a peer).
func ownInstructions(env extension.Env, given string) string {
	if strings.TrimSpace(given) != "" {
		return strings.TrimSpace(given) + "\n\n" + onlyYourTools
	}
	return "You are a sub-agent of " + env.Name() + ". " + taskPreamble + " " + onlyYourTools + "\n\n" + env.SystemPrompt(mainGuides...)
}

// mainGuides are the extensions whose instructions guide the main agent
// in dividing its work, left out of a child's prompt: dax-agents' guide
// to its sub-agents and dax-a2a's to its peers. A child is given the
// tools of either only by name, with their descriptions; the guides
// speak to the agent that converses with the person.
var mainGuides = []string{Name, "dax-a2a"}

// contextField is the argument task took until v0.0.68, fresh or fork.
const contextField = "context"

// contextGone refuses a task call that still gives context, in any
// case, with what to do in its place. The claim makes the check and so
// does the run, since the tool's decoder would otherwise drop the key
// and start a fresh task where the caller meant a fork.
func contextGone(args json.RawMessage) error {
	var m map[string]json.RawMessage
	if json.Unmarshal(args, &m) != nil {
		return nil // not an object: the tool's decoder refuses it
	}
	for k := range m {
		if strings.EqualFold(k, contextField) {
			return fmt.Errorf("task takes no %s argument: a task always starts fresh, seeing only input. To continue this conversation on a branch, call %s", k, ForkTool)
		}
	}
	return nil
}

// names are the names of ts, in order.
func names(ts []agenttool.Tool) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = t.Name()
	}
	return out
}

// quoted is names as the JSON array a call's tools argument takes.
func quoted(names []string) string {
	b, err := json.Marshal(names)
	if err != nil {
		return "[]"
	}
	return string(b)
}
