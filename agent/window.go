package agent

// The context a session's requests are shaped under follows its model
// (#207): every switch (/model, plan mode's plan_model and act_model,
// an attached view's control, all SetModel) asks for the new model's
// context window, and a compaction budget sized from the window is
// sized again from the new one, while a budget the person set
// (--compact) stays. The header records the context the session started
// with; each change after, and a resume under other settings, is a
// custom entry holding the new value under the same member name
// (agentsession RFC 0001, Header). Each fold records the budget and
// the model it was made under itself (agentturn's fold member), so
// nothing here records those.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn/compact"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/internal/modelinfo"
)

// contextNS is the namespace of the custom entry that records a
// change of the session's context: the header's "dax.context" slug.
const contextNS = "dax"

// sizes is the part of the session's context that follows its model:
// the compaction budget and where it came from, and the window and
// where that came from, as Options names them.
type sizes struct {
	Compact     int
	CompactFrom string
	Window      int64
	WindowFrom  string
}

// sizing is the context in force, which SetModel changes.
type sizing struct {
	// switching is held through a switch's whole re-size (resize), mu
	// while a field is read or written.
	switching sync.Mutex
	mu        sync.Mutex
	now       sizes
	// callers is the model the session ran when PeerConfig first
	// handed the A2A callers' configuration out, and the budget it
	// needed then: the conversations' start without
	// Options.CacheLifetime (callerModel). nil while no caller is
	// served.
	callers *callerStart
	// clock is the time a caller's conversation is judged warm or cold
	// at (callerModel); nil is time.Now. Tests set it.
	clock func() time.Time
	// noEndpoint is set when --compact-server found no compaction
	// endpoint, so no budget is sized; said once a switch finds a
	// window (noCompaction).
	noEndpoint, said bool
}

// noCompaction notes that the session's compaction, sized by the
// window, could not be built (--compact-server on a provider without
// the endpoint): its budget stays 0, recorded as off.
func (s *Session) noCompaction() {
	s.sizing.mu.Lock()
	defer s.sizing.mu.Unlock()
	s.sizing.noEndpoint = true
	s.sizing.now.CompactFrom = ""
	s.opts.CompactFrom = ""
}

// callerStart is the A2A callers' start: the model the session ran
// when their configuration was first handed out, and its budget.
type callerStart struct {
	model  string
	budget int
}

// servingCallers notes that A2A callers run on the session's model and
// budget as they are now, which a later switch of the person's leaves
// in force for a conversation that stays on it, and returns them: a
// conversation on that model is pinned to that budget (pinCaller), and
// the kit-wide budget is the person's alone (resize).
func (s *Session) servingCallers() callerStart {
	model := s.ag.Config().ModelName
	s.sizing.mu.Lock()
	defer s.sizing.mu.Unlock()
	if s.sizing.callers == nil {
		s.sizing.callers = &callerStart{model: model, budget: s.sizing.now.Compact}
	}
	return *s.sizing.callers
}

// servesCallers says A2A callers have been given their configuration.
func (s *Session) servesCallers() bool {
	s.sizing.mu.Lock()
	defer s.sizing.mu.Unlock()
	return s.sizing.callers != nil
}

// clockNow is the time by the session's clock.
func (s *Session) clockNow() time.Time {
	s.sizing.mu.Lock()
	clock := s.sizing.clock
	s.sizing.mu.Unlock()
	if clock == nil {
		return time.Now()
	}
	return clock()
}

// callerBudget is the compaction budget of an A2A caller's conversation
// that runs model: the callers' start budget on the start's model, else
// one sized from model's window (Options.WindowOf) as resize sizes the
// person's, when the budget is the window's; a budget the person set
// (--compact) is every model's.
func (s *Session) callerBudget(ctx context.Context, model string) int {
	start := s.servingCallers()
	if model == start.model {
		return start.budget
	}
	budget, _ := s.budgetFor(ctx, model)
	return budget
}

// budgetFor is the compaction budget of a conversation on model that is not the
// person's: one sized from model's window where theirs is, and theirs where
// they set it. folds says whether such a conversation compacts at all: a budget
// of 0, for a window not known, still folds when the provider refuses the length.
func (s *Session) budgetFor(ctx context.Context, model string) (budget int, folds bool) {
	z := s.sizes()
	if z.CompactFrom != "window" || s.opts.WindowOf == nil {
		return z.Compact, z.Compact > 0
	}
	window, _ := s.opts.WindowOf(ctx, model)
	return modelinfo.Info{ContextWindow: window}.CompactBudget(), true
}

// folding are the options with which a kit under o on model folds its
// conversations at budget: the main agent's, or that of an agent the session
// makes, who names it in what the person is told. ok is false where
// --compact-server finds no compaction endpoint, and nothing folds.
func (o Options) folding(model openresponses.Streamer, budget int, who string, with ...compact.Option) (opts []agentkit.Option, ok bool) {
	opts = []agentkit.Option{agentkit.WithFoldObserver(func(_ context.Context, f compact.Fold) {
		switch {
		case errors.Is(f.Err, compact.ErrSummaryTooLarge), errors.Is(f.Err, compact.ErrSummaryIncomplete), errors.Is(f.Err, compact.ErrSummaryNoText):
			// The fold is given up and the transcript sent whole;
			// compaction does not ask about this prefix again until
			// it has grown.
			o.log("[%snot compacted: %v; %d tokens sent unfolded]", who, f.Err, f.TokensBefore)
		case f.Err != nil:
			o.log("[%scompaction failed after %d call(s): %v]", who, f.Attempts, f.Err)
		case f.Summary != nil && f.Forced:
			o.log("[%scompacted on request: %d item(s) folded, %d tokens before]", who, f.Split, f.TokensBefore)
		case f.Summary != nil:
			o.log("[%scompacted: %d item(s) folded, %d tokens before]", who, f.Split, f.TokensBefore)
		}
	})}
	if o.CompactServer {
		c, ok := model.(compact.Compactor)
		if !ok {
			return nil, false
		}
		asked := compact.WithCompactRequest(func(r *openresponses.CompactRequest) {
			r.Input = foldInput(o.TakesImages, r.Model, r.Input)
		})
		return append(opts, agentkit.WithCompactor(c, budget, append(with, asked)...)), true
	}
	// The kit asks the summary under the agent's reasoning, which
	// under --think is effort low. qwen3.5 then spends most of
	// the summary's output cap reasoning: of three folds of one
	// transcript, two were asked twice, the summaries were 106
	// to 649 bytes against 858 to 1,313 at effort none, and they
	// took 3.4 times as long. So the summary stays at none.
	// Fitted to the model the summary is asked of, which may be
	// one that always reasons.
	asked := compact.WithRequest(func(r *openresponses.Request) {
		r.Input = foldInput(o.TakesImages, r.Model, r.Input)
		r.Reasoning = o.fit(context.Background(), r.Model, openresponses.ReasoningConfig{Effort: openresponses.ReasoningEffortNone})
	})
	return append(opts, agentkit.WithCompaction(budget, append(with, asked)...)), true
}

// pinCaller gives the A2A caller's conversation ctx runs in, by its
// grant scope, the budget of the model it runs this run
// (callerBudget) as its own (agentkit's SetCompactionBudgetFor), so a
// switch of the person's model, which sets the kit-wide budget, does
// not fold it earlier or later than its own model needs. A budget of
// 0, a model whose window is not known, is no budget, as agentkit has
// it: the conversation folds only when asked or when the provider
// refuses its length. It is called at each run, not only the first,
// so a conversation the kit let go of, past its last 1024 given one,
// is pinned again before it runs, and one that moved to another model
// (callerModel) folds under that model's; setting the same budget
// again keeps the fold the conversation's transform remembers.
// Nothing is pinned when the session does not compact.
func (s *Session) pinCaller(ctx context.Context, model string) {
	budget := s.callerBudget(ctx, model)
	switch err := s.Kit.SetCompactionBudgetFor(s.Kit.GrantScope(ctx), budget); {
	case err == nil, errors.Is(err, agentkit.ErrNoCompaction):
	default:
		fmt.Fprintf(warnings{}, "dax: compaction budget for an A2A caller's conversation: %v\n", err)
	}
}

// sizesOf is the context o opens a session with.
func sizesOf(o Options) sizes {
	return sizes{Compact: o.Compact, CompactFrom: o.CompactFrom, Window: o.Window, WindowFrom: o.WindowFrom}
}

// withSizes is o under the context z.
func withSizes(o Options, z sizes) Options {
	o.Compact, o.CompactFrom, o.Window, o.WindowFrom = z.Compact, z.CompactFrom, z.Window, z.WindowFrom
	return o
}

// sizes is the context in force.
func (s *Session) sizes() sizes {
	s.sizing.mu.Lock()
	defer s.sizing.mu.Unlock()
	return s.sizing.now
}

// ContextWindow is the context window, in tokens, the session believes
// the model it now runs has (Model), as the start or the last switch of
// model resolved it; 0 unknown. A status line divides by it.
func (s *Session) ContextWindow() int64 { return s.sizes().Window }

// budgetFrom is where the budget of a session under o came from, as
// dax:context_from records it: "off" when nothing compacts, else
// CompactFrom, "window" with a budget of 0 for a window not known, when
// compaction folds only on request until a switch sizes it.
func budgetFrom(o Options) string {
	if o.Compact <= 0 && !compactsByWindow(o) {
		return "off"
	}
	return o.CompactFrom
}

// compactsByWindow says whether a session under o builds its
// compaction although its budget is 0: the budget is the window's,
// which a switch to a model whose window is known sizes.
func compactsByWindow(o Options) bool { return o.CompactFrom == "window" && o.WindowOf != nil }

// resize sizes the context for model, which the session has just
// switched to: the window Options.WindowOf gives it, and a budget from
// the window sized from the new one, applied to the kit's compaction
// from the next request; a budget the person set is kept. It is the
// kit-wide budget, the person's conversation's: an A2A caller's
// conversation has its own (pinCaller). A change is said and recorded.
func (s *Session) resize(ctx context.Context, model string, record bool) {
	if s.opts.WindowOf == nil {
		return
	}
	// One switch at a time, from the window asked for to the entry
	// written, so two views switching at once leave the kit's budget,
	// the sizes in force and the record in the same order.
	s.sizing.switching.Lock()
	defer s.sizing.switching.Unlock()
	window, from := s.opts.WindowOf(ctx, model)
	s.sizing.mu.Lock()
	was := s.sizing.now
	tell := s.sizing.noEndpoint && window > 0 && !s.sizing.said
	s.sizing.said = s.sizing.said || tell
	s.sizing.mu.Unlock()
	if tell {
		s.opts.log("[--compact-server: this provider has no compaction endpoint, so no compaction budget is sized for %s's %d-token context window]", model, window)
	}
	now := was
	now.Window, now.WindowFrom = window, from
	if was.CompactFrom == "window" {
		now.Compact = modelinfo.Info{ContextWindow: window}.CompactBudget()
	}
	if now.Compact != was.Compact {
		switch err := s.Kit.SetCompactionBudget(now.Compact); {
		case errors.Is(err, agentkit.ErrNoCompaction):
			// Nothing compacts, so no budget is in force or recorded.
			now.Compact, now.CompactFrom = 0, ""
		case err != nil:
			fmt.Fprintf(warnings{}, "dax: compaction budget for %s: %v\n", model, err)
			now.Compact = was.Compact
		case now.Compact > 0:
			share := "three quarters of"
			if int64(now.Compact) < now.Window*3/4 {
				share = "the most dax sizes, below three quarters of"
			}
			s.opts.log("[compaction budget %d tokens from the next request: %s %s's %d-token context window]", now.Compact, share, model, now.Window)
		default:
			s.opts.log("[no compaction budget from the next request: %s's context window is unknown; /compact still folds]", model)
		}
	}
	s.sizing.mu.Lock()
	s.sizing.now = now
	s.sizing.mu.Unlock()
	// Where the window came from is not a setting: a switch that
	// changes only that records nothing.
	if record && contextOf(withSizes(s.opts, now)) != contextOf(withSizes(s.opts, was)) {
		s.recordContext(ctx, now)
	}
}

// contextData is the custom entry's data for the context z: the
// header's members of it under their own names.
func (s *Session) contextData(z sizes) map[string]any {
	o := withSizes(s.opts, z)
	return map[string]any{
		headerContext:     contextOf(o),
		headerContextFrom: recordedContextFrom{BudgetFrom: budgetFrom(o), WindowFrom: o.WindowFrom},
	}
}

// recordContext writes z, the context in force from now, into the
// session's record; nothing for a session not recorded.
func (s *Session) recordContext(ctx context.Context, z sizes) {
	rec := s.Kit.Recorder()
	if rec == nil {
		return
	}
	if _, err := rec.Annotate(context.WithoutCancel(ctx), contextNS, s.contextData(z)); err != nil {
		fmt.Fprintf(warnings{}, "dax: recording the context: %v\n", err)
	}
}

// lastContext is the context the path to sess's leaf last recorded:
// the header's, or the last custom entry's after it; false when
// neither holds one.
func lastContext(sess *agentsession.Session) (recordedContext, bool) {
	var c recordedContext
	raw, ok := member(sess.Header(), headerContext)
	if ok && json.Unmarshal(raw, &c) != nil {
		ok = false
	}
	for _, e := range sess.Path(sess.Leaf()) {
		ce, isCustom := e.(*agentsession.CustomEntry)
		if !isCustom || ce.NS != contextNS {
			continue
		}
		var data map[string]json.RawMessage
		if json.Unmarshal(ce.Data, &data) != nil {
			continue
		}
		var next recordedContext
		if raw, has := data[headerContext]; has && json.Unmarshal(raw, &next) == nil {
			c, ok = next, true
		}
	}
	return c, ok
}

// resumedContext records the context the resumed session goes on
// under when it is not the one its path last recorded.
func (s *Session) resumedContext(ctx context.Context) {
	sess := s.Kit.Session()
	if sess == nil {
		return
	}
	now := s.sizes()
	if was, ok := lastContext(sess); ok && was == contextOf(withSizes(s.opts, now)) {
		return
	}
	s.recordContext(ctx, now)
}
