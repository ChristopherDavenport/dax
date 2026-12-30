package memory

// The background pass (#160): after a run, agentkit's memorypass keeps the
// person's memory current, in a subsession of the conversation. When it runs,
// what it may write unasked and who is asked are decided here. Under auto it
// writes unasked, through its own policy source, the entries passes
// wrote and new ones alone; under propose every write is asked.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/ChristopherDavenport/agentkit/memorypass"
	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agentmemory/filestore"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/private"
	"github.com/ChristopherDavenport/dax/policy"
)

// The background pass's settings (memory.background).
const (
	// BackgroundOff runs no pass: the default, since a pass spends the
	// person's tokens after every run.
	BackgroundOff = "off"
	// BackgroundPropose runs the pass when the person is back, at their
	// next prompt, and asks about each write.
	BackgroundPropose = "propose"
	// BackgroundAuto runs the pass after the run and writes unasked:
	// the person consented in advance. A run that reached an open world
	// (an MCP server's tool, a remote agent) gets propose instead, since
	// what it read may be an injection meant to become a memory.
	BackgroundAuto = "auto"
)

// Background is dax-memory's background pass, the person's own setting:
// a project's config cannot set it.
type Background struct {
	// Mode is BackgroundOff, BackgroundPropose or BackgroundAuto; ""
	// is off.
	Mode string
	// Every is the runs between passes; 0 is 1. A trivial run (no tool
	// call, fewer than TrivialTokens output tokens) does not count.
	Every int
	// MaxTokens caps a pass's tokens, input and output together, across
	// its requests; 0 is memorypass.DefaultMaxTokens.
	MaxTokens int
	// TrivialTokens: a run with no tool call and fewer output tokens than
	// this starts no pass; 0 is 500.
	TrivialTokens int
	// Headless says the session is not the person's own interactive
	// one (-p, dax serve): no pass runs at all, auto or propose, since
	// memory is updated in the background only from the person's own
	// sessions, and the person is told once.
	Headless bool
	// Model is the pass's model; "" is the main model in force.
	Model string
}

// PassSpawnID is the spawn ID of every pass of a conversation: the first
// starts the child, each later one continues it, after a restart too. It
// is exported for a client that names the session's children.
const PassSpawnID = "dax-memory-pass"

// passSource is the pass's own policy source, granted under its grant
// scope: the memory writers allowed where nothing else asks.
const passSource = "dax:memory-pass"

// passName is the pass as the questions about its writes name it.
const passName = "memory pass"

// passer is the background pass of one session.
type passer struct {
	dir string
	env extension.Env
	b   Background

	mu sync.Mutex
	// items are the conversation since the last pass, bounded.
	items openresponses.Items
	// runs counts the runs that were not trivial since the last pass.
	runs int
	// openWorld says a run since the last pass reached an open world.
	openWorld bool
	running   bool
	noted     bool
	// due says a pass that proposes waits for the person's next prompt.
	due bool
}

// maxPassItems bounds the conversation kept for the next pass.
const maxPassItems = 400

func (b Background) every() int { return max(b.Every, 1) }

func (b Background) trivial() int {
	if b.TrivialTokens > 0 {
		return b.TrivialTokens
	}
	return 500
}

// after is the AfterRun hook: it keeps the run, and when a pass is due
// runs it now (auto), or leaves it for the person's next prompt
// (propose); headless, it runs none.
func (p *passer) after(ctx context.Context, run extension.Run) {
	p.mu.Lock()
	if p.b.Headless {
		// Neither auto nor propose: memory is updated in the background
		// only from the person's own interactive sessions. The note is
		// for a run that would have started one.
		if !p.noted && (len(run.Calls) > 0 || run.OutputTokens >= p.b.trivial()) {
			p.noted = true
			p.env.Log("memory: no background pass under -p or dax serve; it runs only in your own interactive sessions")
		}
		p.mu.Unlock()
		return
	}
	if run.End != nil {
		p.items = append(p.items, run.End.Items...)
		if n := len(p.items); n > maxPassItems {
			p.items = slices.Clone(p.items[n-maxPassItems:])
		}
	}
	if run.OpenWorld {
		p.openWorld = true
	}
	if len(run.Calls) == 0 && run.OutputTokens < p.b.trivial() {
		p.mu.Unlock()
		return
	}
	p.runs++
	if p.runs < p.b.every() || p.running {
		p.mu.Unlock()
		return
	}
	mode := p.b.Mode
	if mode == BackgroundAuto && p.openWorld {
		mode = BackgroundPropose
	}
	if mode != BackgroundAuto {
		// It runs when the person is back, at their next prompt.
		p.due = true
		p.mu.Unlock()
		return
	}
	items := p.take()
	p.running = true
	p.mu.Unlock()
	defer p.done()
	if err := p.pass(ctx, items, true); err != nil && ctx.Err() == nil {
		p.env.Log("memory pass: %v", err)
	}
}

// beforePrompt is the BeforePrompt hook: a pass that proposes, due
// since a run ended, runs now, the person being here, each write asked
// through the session's elicitor on ctx; the prompt waits for it.
func (p *passer) beforePrompt(ctx context.Context) {
	p.mu.Lock()
	if !p.due || p.running {
		p.mu.Unlock()
		return
	}
	p.due = false
	items := p.take()
	p.running = true
	p.mu.Unlock()
	defer p.done()
	if err := p.pass(ctx, items, false); err != nil && ctx.Err() == nil {
		p.env.Log("memory pass: %v", err)
	}
}

// take is the conversation for a pass, which then starts afresh. The
// caller holds mu.
func (p *passer) take() openresponses.Items {
	items := p.items
	p.items, p.runs, p.openWorld = nil, 0, false
	return items
}

func (p *passer) done() {
	p.mu.Lock()
	p.running = false
	p.mu.Unlock()
}

// pass runs one pass over items, the conversation since the last:
// unasked under auto, asking about every write otherwise.
func (p *passer) pass(ctx context.Context, items openresponses.Items, auto bool) error {
	kit := p.env.Kit()
	if kit == nil {
		return errors.New("the session is not built")
	}
	mem, scopes, err := open(p.dir, p.env)
	if err != nil {
		return err
	}
	model, think := p.env.Live()
	if p.b.Model != "" {
		model = p.b.Model
	}
	// The session's question path (AfterRun's context carries it): a
	// write asked about goes to the fronts answering.
	el, _ := agenttool.ElicitorFrom(ctx)
	res, err := memorypass.Pass{
		Store: mem, Scopes: scopes, Archives: archives(scopes),
		ToolOptions: []agentmemory.ToolOption{agentmemory.WithRead()},
		Key:         string(scopes[1]), SpawnID: PassSpawnID,
		MaxTokens: p.b.MaxTokens,
		Config: agentturn.Config{
			Model: p.env.SubagentModel(), ModelName: model,
			Reasoning:     p.env.Reasoning(ctx, model, think),
			Retry:         agentturn.Retry{MaxAttempts: 2},
			BeforeRelease: p.env.ChildRelease(),
			AfterToolCall: p.env.ChildAfterToolCall(),
		},
		Context: func(ctx context.Context) (context.Context, error) { return p.granted(ctx, auto) },
		Decide:  decide(el, auto, p.env.ChildPolicy(passName)),
	}.Run(ctx, kit, items)
	if len(res.Changes) > 0 {
		p.env.Log("memory updated: %s (/memory undo reverts it)", describe(res.Changes, "saved"))
	}
	for _, entry := range res.Left {
		p.env.Log("memory pass: %s changed since the pass read it; it was left as it is", entry)
	}
	return err
}

// granted is the pass's context: the person's "yes, always" to a write is the
// pass's alone, kept under its grant scope for the session and never the main
// agent's, and under auto the pass's own source stands there, the memory
// writers allowed where nothing else asks or denies.
func (p *passer) granted(ctx context.Context, auto bool) (context.Context, error) {
	ctx = extension.WithOwnGrants(ctx)
	eng := p.env.Kit().Engine()
	if eng == nil || agentpolicy.GrantScopeFromContext(ctx) == "" {
		return ctx, nil
	}
	if !auto {
		eng.Revoke(ctx, passSource)
		return ctx, nil
	}
	rules, err := agentpolicy.ParseRules(strings.Join(agentmemory.WriteTools(), " "))
	if err != nil {
		return nil, err
	}
	eng.GrantSet(ctx, agentpolicy.RuleSet{
		Source: agentpolicy.Source{Name: passSource, Trusted: true, Rank: policy.RankGrant},
		Allow:  rules,
	})
	return ctx, nil
}

// decide decides a pass's call: the session's policy for the pass
// (Env.ChildPolicy), its denies holding; an entry no pass wrote asked
// about even under auto, whose grant is not for it: where the mode asks
// nothing, plan and dontAsk, it is refused; and a call that asks put to
// the fronts answering through el, the question path a sub-agent's asked
// call takes, with nobody to ask left deferred, so the pass ends without
// it. A yes is held to the rules of its moment (agentturn.Ask, by the
// pass's BeforeRelease).
func decide(el agenttool.Elicitor, auto bool, pol func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error)) func(context.Context, memorypass.Call) (*agentturn.ToolDecision, error) {
	return func(ctx context.Context, call memorypass.Call) (*agentturn.ToolDecision, error) {
		var d *agentturn.ToolDecision
		if pol != nil {
			// Alone, not beside the calls of its response: the pass puts each
			// question here, before any of them runs, so none is held for it.
			alone := call.ToolCallInfo
			alone.Batch = nil
			pctx := ctx
			if auto && call.Foreign {
				pctx = agentpolicy.ContextWithGrantScope(ctx, "")
			}
			var err error
			if d, err = pol(pctx, alone); err != nil {
				return nil, err
			}
		}
		if d == nil {
			d = &agentturn.ToolDecision{Action: agentturn.Allow}
			if call.Writes && !auto {
				d = &agentturn.ToolDecision{Action: agentturn.Defer, Reason: asks("a write to the person's memory")}
			}
		}
		if call.Foreign && (d.Action == agentturn.Allow || auto && d.Action == agentturn.Defer) {
			d = &agentturn.ToolDecision{Action: agentturn.Defer, Reason: asks(string(call.Scope) + "/" + call.Name + " was not written by a memory pass")}
		}
		if d.Action != agentturn.Defer || el == nil {
			return d, nil
		}
		if decided, ok := agentturn.Ask(agenttool.ContextWithElicitor(ctx, el), agentturn.AskedCall{CallID: call.Call.CallID, Name: call.Call.Name, Args: json.RawMessage(call.Call.Arguments), Decision: d}); ok {
			return decided, nil
		}
		return d, nil
	}
}

// asks is a question about one of the pass's calls, in the words a
// sub-agent's asked call takes, so every front shows it as one.
func asks(why string) string { return "the " + passName + " sub-agent asks: " + why }

// Undo reverts the latest background pass of project (WorkspaceScope) that
// still has something to revert, in the store in dir: each entry it changed
// goes back to what it held before the pass, unless something wrote it since or
// what it held cannot be read, which is left and named. It returns what it did,
// in a line; a second Undo reverts the pass before. The undo is the person's,
// attributed to no session in the journal.
func Undo(ctx context.Context, dir string, project agentmemory.Scope) (string, error) {
	if err := private.SecureDir(dir); err != nil {
		return "", fmt.Errorf("memory: %w", err)
	}
	mem, err := filestore.Open(dir)
	if err != nil {
		return "", fmt.Errorf("memory: %w", err)
	}
	undone, err := memorypass.Undo(ctx, mem, string(project))
	out := "no memory pass of this project's is left to undo"
	if len(undone.Changes) > 0 {
		out = "undid the latest memory pass: " + describe(undone.Changes, "restored")
	} else if err != nil {
		return "", fmt.Errorf("memory: %w", err)
	}
	if len(undone.Left) > 0 {
		out += "; not put back: " + strings.Join(undone.Left, ", ") + " (written since, or the text before is not in the journal)"
	}
	if ledger := filepath.Join(dir, ".dax-passes.jsonl"); undone.Batch == "" {
		if _, err := os.Stat(ledger); err == nil {
			out += "; the passes an older dax made cannot be undone, and its list of them, " + ledger + ", is read no more"
		}
	}
	if err != nil {
		// What was done is said, and what was not or could not be read.
		out += "; " + err.Error()
	}
	return out, nil
}

// describe is changes in a line: what was put, as verb says, and what forgotten.
func describe(changes []agentmemory.Change, verb string) string {
	var parts []string
	for _, c := range changes {
		did := verb
		if c.Entry.Deleted {
			did = "forgot"
		}
		parts = append(parts, fmt.Sprintf("%s %s/%s", did, c.Entry.Scope, c.Entry.Name))
	}
	return strings.Join(parts, ", ")
}
