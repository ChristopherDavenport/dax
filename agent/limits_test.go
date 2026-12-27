package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/compact"
	"github.com/ChristopherDavenport/openresponses"
)

// thrashing reads go.mod on every call and never finishes, each
// response reporting perCall input tokens; a sub-agent's requests
// (dax's sub-agent prompt) are counted apart.
type thrashing struct {
	perCall     int
	calls, kids atomic.Int64
	// peer, when set, has the main agent's first two calls create a peer
	// and send it work.
	peer bool
}

func (m *thrashing) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	child := strings.Contains(req.Instructions, "You are a sub-agent of dax")
	if child {
		m.kids.Add(1)
	}
	n := m.calls.Add(1)
	resp := openresponses.NewResponse(req)
	resp.Usage = &openresponses.Usage{InputTokens: m.perCall, OutputTokens: 1, TotalTokens: m.perCall + 1}
	em := openresponses.NewEmitter(sink, resp)
	name, args := "read", `{"path":"go.mod"}`
	if m.peer && !child && n <= 2 {
		c := askPeer("read go.mod until told to stop")[n-1]
		name, args = c[0], c[1]
	}
	call, err := em.FunctionCall("", name)
	if err != nil {
		return err
	}
	if err := call.Arguments(args); err != nil {
		return err
	}
	if err := call.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// Each limit stops a run that would otherwise thrash, on dax's terms:
// stopped, with its cause on the record (#139).
func TestLimitsStopAThrashingRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		set   func(*Options)
		cause agentturn.StopCause
		calls int64
		err   string
	}{
		{name: "max turns", set: func(o *Options) { o.MaxTurns = 3 }, cause: agentturn.StopMaxTurns, calls: 3},
		{name: "max tokens", set: func(o *Options) { o.MaxTokens = 2500 }, cause: agentturn.StopGuard, calls: 3, err: "token limit"},
		{name: "max cost", set: func(o *Options) {
			o.MaxCost = 2.5
			o.Price = func(model string, u openresponses.Usage) (float64, bool) {
				return float64(u.InputTokens) / 1000, model == "echo"
			}
		}, cause: agentturn.StopGuard, calls: 3, err: "cost limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &thrashing{perCall: 1000}
			o := options(t, m)
			tc.set(&o)
			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			end, err := promptOn(ctx, s, "go", nil)
			if err != nil {
				t.Fatal(err)
			}
			if end.Reason != agentturn.ReasonStopped || end.Cause != tc.cause {
				t.Fatalf("ended %s (%s): %v, want stopped by %s", end.Reason, end.Cause, end.Err, tc.cause)
			}
			if !errors.Is(end.Err, agentturn.ErrGuard) && tc.cause == agentturn.StopGuard || tc.err != "" && !strings.Contains(end.Err.Error(), tc.err) {
				t.Errorf("stopped with %v, want the guard's %q", end.Err, tc.err)
			}
			if got := m.calls.Load(); got != tc.calls {
				t.Errorf("%d model calls, want %d", got, tc.calls)
			}
		})
	}
}

// A sub-agent's spend is the run's: its calls count toward the limit,
// and once the limit is reached it makes none either.
func TestASubagentsCallsCountTowardTheLimit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	m := &thrashing{perCall: 1000, peer: true}
	// The main agent ends its turn once the message is sent, so that the
	// peer alone spends until its answer is in.
	o := withAgents(options(t, waiting{m}), "")
	o.MaxTokens = 4500
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var mu sync.Mutex
	var last agentturn.RunEnd
	defer s.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		if e, ok := ev.(*agentturn.RunEnd); ok {
			mu.Lock()
			last = *e
			mu.Unlock()
		}
		return nil
	})()
	if _, err := promptOn(ctx, s, "go", nil); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	// The run the answer woke, or the first if the peer was that quick.
	if last.Reason != agentturn.ReasonStopped || last.Cause != agentturn.StopGuard {
		t.Fatalf("ended %s (%s): %v, want stopped by the guard", last.Reason, last.Cause, last.Err)
	}
	// The main agent's two calls, agent_create and agent_send (a task was
	// one), then the peer's three reach 5000: its fourth is refused, and
	// the main agent's next turn stops.
	if kids, all := m.kids.Load(), m.calls.Load(); kids != 3 || all != 5 {
		t.Errorf("%d model calls, %d of them the peer's; want 5 and 3", all, kids)
	}
}

// Under a cost limit a model without a price refuses to start: it would
// run unbounded.
func TestACostLimitNeedsAPrice(t *testing.T) {
	t.Parallel()
	o := options(t, &thrashing{})
	o.MaxCost = 1
	o.Price = func(string, openresponses.Usage) (float64, bool) { return 0, false }
	if _, err := New(context.Background(), o); err == nil || !strings.Contains(err.Error(), "no price") {
		t.Errorf("New: %v, want a refusal for the unpriced model", err)
	}
	o.Price = nil
	if _, err := New(context.Background(), o); err == nil || !strings.Contains(err.Error(), "no price") {
		t.Errorf("New with no prices: %v, want a refusal", err)
	}
}

// Under a cost limit every model the session calls must be priced at
// start: an unpriced sub-agent model is refused before it spends (#139).
func TestACostLimitPricesTheSubagentModelAtStart(t *testing.T) {
	t.Parallel()
	o := options(t, &thrashing{})
	o.MaxCost = 1
	o.Price = func(model string, _ openresponses.Usage) (float64, bool) { return 0, model == "echo" }
	o.PricedModels = []string{"cheap-sub"}
	if _, err := New(context.Background(), o); err == nil || !strings.Contains(err.Error(), "cheap-sub") {
		t.Errorf("New: %v, want a refusal naming the unpriced sub-agent model", err)
	}
}

// A resumed session's limit counts what the record says it spent
// already, its sub-agents' sessions included: --resume does not start
// the meter again at 0 (#139).
func TestAResumedSessionCountsWhatItSpent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	m := &thrashing{perCall: 1000}
	o := options(t, m)
	o.MaxTokens = 2500
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := promptOn(ctx, s, "go", nil); err != nil {
		t.Fatal(err)
	}
	id := s.ID()
	s.Close()
	calls := m.calls.Load()
	if calls != 3 {
		t.Fatalf("%d calls before the stop, want 3", calls)
	}
	r, err := Resume(ctx, o, id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	end, err := promptOn(ctx, r, "again", nil)
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason != agentturn.ReasonStopped || m.calls.Load() != calls {
		t.Errorf("the resumed session ended %s after %d more call(s), want stopped before any", end.Reason, m.calls.Load()-calls)
	}
}

// A server compaction's usage counts toward the limit (#139).
func TestAServerCompactionIsMetered(t *testing.T) {
	t.Parallel()
	mt := &meter{maxTokens: 100}
	c := mt.wrap(&compactingEcho{}).(compact.Compactor)
	if _, err := c.Compact(context.Background(), openresponses.CompactRequest{Model: "echo"}); err != nil {
		t.Fatal(err)
	}
	if mt.reached() == nil {
		t.Error("a server compaction's 150 tokens were not counted")
	}
}

// compactingEcho is a streamer with a compaction endpoint that reports
// 150 tokens.
type compactingEcho struct{ thrashing }

func (*compactingEcho) Compact(context.Context, openresponses.CompactRequest) (*openresponses.CompactResponse, error) {
	return &openresponses.CompactResponse{Usage: &openresponses.Usage{InputTokens: 140, OutputTokens: 10}}, nil
}

// sessionsByID is a reader over sessions held in memory.
type sessionsByID map[string]*agentsession.Session

func (m sessionsByID) Read(_ context.Context, id string) (*agentsession.Session, error) {
	s, ok := m[id]
	if !ok {
		return nil, agentsession.ErrNoSession
	}
	return s, nil
}

// A resumed session's limits go on from what its record spent, its
// children's included, and a fork is counted for what it wrote: its
// session opens with its parent's entries, which were counted in the
// parent, and counting them again would stop a session at its limit
// for work it did once.
func TestTheMetersSeedCountsAForksPrefixOnce(t *testing.T) {
	t.Parallel()
	usage := func(n int) *openresponses.Usage { return &openresponses.Usage{InputTokens: n} }
	parent := agentsession.New(agentsession.Header{ID: "p"})
	base, err := parent.Append(&agentsession.ResponseEntry{Model: "m", Usage: usage(100)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parent.Append(agentsession.NewSubsessionLink("p/c1", "c1")); err != nil {
		t.Fatal(err)
	}
	if _, err := parent.Append(agentsession.NewSubsessionLink("p/c2", "c2")); err != nil {
		t.Fatal(err)
	}
	// A fork, which opens with the parent's first response, and a
	// sub-agent, which opens with nothing.
	fork, err := agentsession.Fork(parent, base, agentsession.Header{ID: "p/c1", ParentSession: "p", SpawnedBy: "c1"})
	if err != nil {
		t.Fatal(err)
	}
	if fork.Header().Base == "" {
		t.Fatal("the fork has no base: the test needs one")
	}
	if _, err := fork.Append(&agentsession.ResponseEntry{Model: "m", Usage: usage(10)}); err != nil {
		t.Fatal(err)
	}
	fresh := agentsession.New(agentsession.Header{ID: "p/c2", ParentSession: "p", SpawnedBy: "c2"})
	if _, err := fresh.Append(&agentsession.ResponseEntry{Model: "m", Usage: usage(1)}); err != nil {
		t.Fatal(err)
	}

	m := &meter{maxTokens: 1000}
	m.seed(context.Background(), sessionsByID{"p": parent, "p/c1": fork, "p/c2": fresh}, "p", "m")
	if m.tokens != 111 {
		t.Errorf("the seed counted %d tokens, want 111: the parent's 100, the fork's own 10 and the sub-agent's 1", m.tokens)
	}
	// The fork resumed as a session of its own is counted whole.
	own := &meter{maxTokens: 1000}
	own.seed(context.Background(), sessionsByID{"p/c1": fork}, "p/c1", "m")
	if own.tokens != 110 {
		t.Errorf("the fork's own seed counted %d tokens, want 110", own.tokens)
	}
}

// A fold's summary is priced with the model in force at the fold, which
// its settings checkpoint names, not the model the resume starts on; a
// fold that names none falls back to it.
func TestTheMetersSeedPricesAFoldWithItsOwnModel(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, folded string
		want         float64
	}{
		{"the fold's model", "dear", 10},
		{"a fold naming none", "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sess := agentsession.New(agentsession.Header{ID: "p"})
			fold := &agentsession.CompactionEntry{Summary: openresponses.UserMessage(&openresponses.InputText{Text: "the summary"}), Config: agentsession.Settings{Model: tc.folded}, Usage: &openresponses.Usage{InputTokens: 1}}
			if _, err := sess.Append(fold); err != nil {
				t.Fatal(err)
			}
			perToken := map[string]float64{"dear": 10, "cheap": 1}
			m := &meter{maxCost: 100, price: func(model string, u openresponses.Usage) (float64, bool) {
				p, ok := perToken[model]
				return p * float64(u.InputTokens), ok
			}}
			m.seed(context.Background(), sessionsByID{"p": sess}, "p", "cheap")
			if m.cost != tc.want || m.unpriced != "" {
				t.Errorf("the seed cost %v (unpriced %q), want %v", m.cost, m.unpriced, tc.want)
			}
		})
	}
}
