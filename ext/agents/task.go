package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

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
const taskTurns = 40

// taskArgs are the task tool's arguments. Model is
// a role, subagent or main, or a model id as the provider spells it:
// the schema is the same whatever the configuration names, and a call
// naming a model the user did not configure is asked about first
// (model.go).
type taskArgs struct {
	Input string `json:"input" desc:"The task, as a complete brief, since the sub-agent sees only this: the goal, the files involved, the conventions to follow and how to check the result"`
	Model string `json:"model,omitempty" desc:"subagent (default): the faster, cheaper sub-agent model. main: the model running this conversation, for work that needs it. Or a model id as the provider spells it, for work that wants another model, such as a review by one; an id the user has not allowed asks them first"`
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
// The instructions are fixed in the configuration, so the child
// session records what the child is told: the preamble and the main
// agent's prompt without dax-agents' delegation guide (the sub-agent
// has no sub-agents), as the child's own part, then the kit's memory
// block and AGENTS.md chain as their own parts (ChildParts in New).
// The skill catalogue is left out, since the skill tool is the main
// agent's; of memory the child has memory_search alone, the
// extensions' SubagentTools.
func (o Options) task(ctx context.Context, env extension.Env) agentturn.Config {
	parts := []string{"You are a sub-agent of " + env.Name() + ". " + taskPreamble + " " + onlyYourTools, env.SystemPrompt(Name)}
	model, think := o.now(env)
	main, _ := env.Live()
	return agentturn.Config{
		Name: "task",
		Description: "Start a sub-agent that carries out a coding task in this project: it reads, writes and edits " +
			"files and runs commands under the same policy, then reports what it did. It starts fresh, " +
			"seeing only input, and by default runs the sub-agent model, which suits a task you can brief completely. Several " +
			"task calls in one turn run in parallel; give parallel tasks separate files. Review what a task reports " +
			"before relying on it." + spelled(main, model),
		Model:           env.SubagentModel(),
		ModelName:       model,
		Instructions:    strings.Join(parts, "\n\n"),
		Tools:           append(env.Tools(), env.SubagentTools()...),
		Reasoning:       env.Reasoning(ctx, model, think),
		MaxTurns:        taskTurns,
		Retry:           agentturn.Retry{MaxAttempts: 3},
		BeforeToolCall:  env.ChildPolicy("task"),
		AfterToolCall:   env.ChildAfterToolCall(),
		BeforeTurn:      lastTurn(taskTurns, env.ChildBeforeTurn()),
		BeforeModelCall: env.ChildBeforeModelCall(),
	}
}

// taskCall is one task call's configuration and opening items, read
// against what /think and /model have set by now.
func (o Options) taskCall(env extension.Env) func(context.Context, taskArgs, agentturn.Transcript, agentturn.Config) (agentturn.Config, openresponses.Items, error) {
	return func(ctx context.Context, a taskArgs, _ agentturn.Transcript, cfg agentturn.Config) (agentturn.Config, openresponses.Items, error) {
		if strings.TrimSpace(a.Input) == "" {
			return cfg, nil, errors.New("input is required: the task for the sub-agent")
		}
		cfg, err := o.pick(ctx, env, cfg, a.Model)
		if err != nil {
			return cfg, nil, err
		}
		return cfg, openresponses.Items{openresponses.UserText(a.Input)}, nil
	}
}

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
