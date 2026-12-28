package agent

// The agents the session makes (dax-a2a's agent_create), each built as the main
// agent is, by agentkit.New: from what the session has, and a definition that
// says what of it the agent has.

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentsmd"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/extension"
)

// agentMaxTurns bounds an agent's run, its answer to a message: a coding task
// takes many turns.
const agentMaxTurns = 100

// forAgents collects what the extensions give an agent the session makes.
func (e *sessionEnv) forAgents(exts []extension.Extension) error {
	for _, x := range exts {
		if x.Agent == nil {
			continue
		}
		opts, own, err := x.Agent(e)
		if err != nil {
			return fmt.Errorf("extension %s: %w", x.Name, err)
		}
		for _, n := range own.Tools {
			if !slices.Contains(x.Owns, n) {
				return fmt.Errorf("extension %s: agent tool %q is not one of the names it owns", x.Name, n)
			}
		}
		e.agentOpts = append(e.agentOpts, opts...)
		e.agentOwn.Tools = append(e.agentOwn.Tools, own.Tools...)
		e.agentOwn.MemoryRead = append(e.agentOwn.MemoryRead, own.MemoryRead...)
	}
	return nil
}

// AgentDefault implements extension.Env. An A2A caller's agent has of it what is
// not the person's own.
func (e *sessionEnv) AgentDefault(ctx context.Context) agentkit.Definition {
	d := agentkit.Definition{MemoryRead: e.agentOwn.MemoryRead, MaxTurns: agentMaxTurns}
	if e.s.opts.AgentsMD {
		d.Parts = append(d.Parts, agentsmd.PartID)
		if e.s.opts.ownAgentsMD() != "" {
			d.Parts = append(d.Parts, agentkit.PartAgentsMDPerson)
		}
	}
	for _, t := range e.a.tools {
		d.Tools = append(d.Tools, t.Name())
	}
	d.Tools = append(d.Tools, e.agentOwn.Tools...)
	if _, caller := callerOf(ctx); caller {
		return d.Within(agentkit.Definition{Parts: []string{agentsmd.PartID}, Tools: slices.DeleteFunc(slices.Clone(d.Tools), e.s.personsAlone)})
	}
	return d
}

// NewAgent implements extension.Env. The servers are the main agent's
// connections, lent: the kit starts none and closes none.
func (e *sessionEnv) NewAgent(ctx context.Context, d agentkit.Definition, tools []agenttool.Tool, opts ...agentkit.Option) (*agentkit.Kit, error) {
	s := e.s
	o, model := s.liveOptions(), e.SubagentModel()
	host := []agentkit.Option{
		agentkit.WithModel(model, d.Model),
		agentkit.WithRetry(agentturn.Retry{MaxAttempts: 3}),
		agentkit.WithInstructionRefresh(o.InstructionRefresh),
		agentkit.WithTasks(), agentkit.WithLateResultFrame(frameLateResult),
		agentkit.WithEvents(), agentkit.WithEventFrame(s.frameEvent),
		agentkit.WithBeforeModelCall(s.beforeModelCall),
		agentkit.WithAfterToolCall(e.ChildAfterToolCall()),
		agentkit.WithToolWrap(func(source string, t agenttool.Tool) agenttool.Tool {
			if strings.HasPrefix(source, "mcp:") {
				return s.wrapTool(t)
			}
			return t
		}),
	}
	if rec := s.Kit.Recorder(); rec != nil {
		host = append(host, agentkit.WithRecorder(rec))
	}
	if o.AgentsMD {
		host = append(append(host, s.agentsMD...), agentkit.WithBeforeTurn(s.nestedMD))
	}
	if budget, folds := s.budgetFor(ctx, d.Model); folds {
		fold, _ := o.folding(model, budget, "agent "+d.Name+": ")
		host = append(host, fold...)
	}
	for _, sv := range s.Kit.MCPServers() {
		prefix := sv.Remote.Name("")
		of := func(t agenttool.Tool) bool { return strings.HasPrefix(t.Name(), prefix) }
		if name, ok := strings.CutPrefix(prefix, "mcp__"); ok && slices.ContainsFunc(tools, of) {
			host = append(host, agentkit.WithMCPRemote(strings.TrimSuffix(name, "__"), sv.Remote))
			tools = slices.DeleteFunc(slices.Clone(tools), of)
		}
	}
	host = append(append(host, agentkit.WithTools(tools...)), e.agentOpts...)
	return agentkit.New(ctx, append(append(host, opts...), agentkit.WithDefinition(d))...)
}
