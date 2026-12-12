package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentturn"
	childagent "github.com/ChristopherDavenport/agentturn/tools/agent"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
)

// ForkTool is the name of the fork tool.
const ForkTool = "fork"

// forkTurns bounds a fork's run, as a task's is.
const forkTurns = taskTurns

// forkDescription is what the main agent is told of the fork tool. The
// cost is said here because it is not the first request's: a fork
// sends the conversation with every request it makes. Where the
// conversation ends for a fork is said too: before the response that
// makes the call, so what the model writes beside the call, a decision
// it has just come to, is not the fork's unless input holds it. A live
// run showed a model deciding and forking in one response, and the
// fork doing the work without the decision.
const forkDescription = "Continue this conversation on a side branch for one piece of work: the fork is you, with " +
	"this conversation so far, your instructions, tools and model, and it takes input as its next message. It has " +
	"the conversation up to the end of your last turn and nothing you write in this one beside the call, so put " +
	"anything you have just decided in input. It works " +
	"under the same policy and returns a report; what it read and tried stays out of this conversation. Use it only " +
	"when the work depends on what was said and decided here and a brief would leave that out: a fork sends this " +
	"whole conversation with every request it makes, at this model's price, so a task with a complete " +
	"brief is usually the better call. Several fork calls in one turn run in parallel from the same point."

// forkArgs are the fork tool's arguments. A fork names no model and no
// context: both are its parent's.
type forkArgs struct {
	Input string `json:"input" desc:"The work for the fork. It has this conversation up to the end of your last turn, so say what to do and what to report, not what was already said; what you decided in this turn it has not seen, so say that here"`
}

// forkDirective opens a fork's first message of its own, after its
// parent's conversation, and before the work. A fork's instructions are
// the main agent's and stay true of it, so what it is told of itself is
// here; refused are the tools it is sent and may not call
// (extension.Env.ForkRefused).
func forkDirective(refused []string) string {
	s := "You are now a fork of this conversation: the same agent, continued on a side branch for one piece of work, " +
		"given below. Everything above is yours to use as context; it ends before the turn that started you, so what " +
		"was decided in that turn is in the work below or is yours to decide. Do not go on with the conversation's other work, and " +
		"do not ask the person what the work means: decide and say what you decided. The main conversation goes on " +
		"from where you left it and sees only your last message, so end with a short report it can act on: what you " +
		"changed or found (files and lines), what you ran and its result, and anything left undone or uncertain."
	if len(refused) > 0 {
		s += " These tools are the main conversation's alone and are refused here: " + strings.Join(refused, ", ") + "."
	}
	return s + " The work, and only it:"
}

// fork is the fork tool: the main agent continued on a branch of its
// conversation (agentkit.WithForkAgent). Where task is an agent of
// dax-agents' own making, with its own instructions, tools and model,
// a fork has none of its own: it runs under the session's
// assembled configuration as it stands at the call, its session begins
// from its parent's before the response that made the call, and its
// first request is its parent's request and one message more, so the
// provider's cache serves it what its parent wrote
// (docs/plans/proposals/subagent-sessions.md).
//
// forkCall is what each call changes of that configuration, none of it
// what a request begins with: the model in force now, which /model may
// have changed since the session was built, and a child's hooks in
// place of the main agent's, the session's policy as a child is held to
// it with the tools that are the main conversation's refused, the
// extensions' result hooks, and a turn limit with its last-turn note.
// The BeforeModelCall, the compaction and the tool provider stay the
// main agent's.
func (o Options) fork(env extension.Env) agentkit.Option {
	return agentkit.WithForkAgent(ForkTool, forkDescription, o.forkCall(env),
		agentkit.ChildAgentOptions(childagent.WithAskParent()))
}

func (o Options) forkCall(env extension.Env) func(context.Context, forkArgs, agentturn.Config) (agentturn.Config, openresponses.Items, error) {
	return func(ctx context.Context, a forkArgs, cfg agentturn.Config) (agentturn.Config, openresponses.Items, error) {
		if strings.TrimSpace(a.Input) == "" {
			return cfg, nil, errors.New("input is required: the work for the fork")
		}
		main, think := env.Live()
		cfg = call(ctx, env, cfg, main, think)
		refused := env.ForkRefused()
		cfg.MaxTurns = forkTurns
		cfg.BeforeToolCall = notAForks(refused, env.ChildPolicy(ForkTool))
		cfg.AfterToolCall = env.ChildAfterToolCall()
		// The kit's turn hooks are kept (ForkConfig's chain: the held
		// instructions' memory note, skill messages, nested AGENTS.md
		// among them), with the last-turn note after them; the nested
		// AGENTS.md hook is already in that chain, so it is not added
		// again.
		cfg.BeforeTurn = lastTurn(forkTurns, cfg.BeforeTurn)
		return cfg, openresponses.Items{openresponses.UserText(forkDirective(refused) + "\n\n" + a.Input)}, nil
	}
}

// notAForks is a fork's BeforeToolCall: a call of a tool in refused is
// blocked, and any other is next's to decide, the session's policy
// (nil without one). The refusal comes first, so no rule of the user's
// allows a fork what is the main conversation's.
func notAForks(refused []string, next func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error)) func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
	return func(ctx context.Context, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
		if slices.Contains(refused, info.Call.Name) {
			return &agentturn.ToolDecision{
				Action: agentturn.Block,
				Reason: info.Call.Name + " is the main conversation's tool and is refused in a fork; go on without it, and say in your report what it was wanted for",
				By:     agentpolicy.ByPolicy,
			}, nil
		}
		if next == nil {
			return nil, nil
		}
		return next(ctx, info)
	}
}

// depthKey carries how many sub-agent calls a context is inside: 0, or
// absent, in the main agent's own run.
type depthKey struct{}

// deeper returns ctx as the context of a child one level further in,
// or an error when the call would nest past max levels below the ones
// the main agent starts (extension.Env.SubagentDepth). The dispatch
// wrapper applies it to every dax-agents call, so one limit counts
// forks and sub-agents alike.
func deeper(ctx context.Context, name string, max int) (context.Context, error) {
	level, _ := ctx.Value(depthKey{}).(int)
	if level > max {
		return ctx, fmt.Errorf("%s: sub-agents nest at most %d deep below the ones the main agent starts (max_subagent_depth); do this part yourself", name, max)
	}
	return context.WithValue(ctx, depthKey{}, level+1), nil
}
