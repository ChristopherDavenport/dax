package agent

// This file is the session's side of A2A as a callee: a host that serves
// the session (dax serve --a2a) runs each A2A caller's conversation on
// an agent of its own under the session's configuration, and records
// it in a session of its own. One session is one conversation, so a
// caller's conversation is never written into the served one.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	"github.com/ChristopherDavenport/agentturn/session"
	"github.com/ChristopherDavenport/openresponses"
)

// PeerConfig is the configuration an A2A caller's conversation runs
// under when the session's host serves A2A beside it (agentturn's
// front/a2a): the session's agent's, so the same model and reasoning,
// extensions, policy and workspace, read when it is called; its tools
// are the kit's, so an MCP server added or removed later is added or
// removed for the conversations too. A call the policy asks about, a
// sub-agent's asked call, or a tool's question, goes to the views
// attached to the session (Viewing), naming the caller's conversation
// (PeerRecord.Attach). With none attached it is not asked, and when the
// last one goes while it waits it is given up: the policy's question
// becomes a refusal, never an allow. Its ToolRecorder and RedeliverLate
// are nil;
// PeerRecord.Attach routes a run's records, and a late result queued
// for a next run, to the conversation's
// session. Each run's model and reasoning are PeerRecord.Attach's
// (callerModel): with Options.CacheLifetime, a new conversation, or one
// whose prompt cache has gone cold, runs the session's model as the
// person last set it, and a warm one stays on the model it ran; without
// it, every conversation runs the model PeerConfig first named. Each
// folds under the compaction budget of the model it runs, which
// PeerRecord.Attach gives the conversation as its own at each run: a
// switch of the person's (SetModel) sizes the person's budget alone.
//
// Its calls, and its sub-agents', are decided by the session's engine
// held to the stricter of the default permission mode and the person's
// (peerFloor, dontAskRefusal): the person's mode, at start or switched
// to since, never loosens them, and dontAsk refuses what would ask.
//
// The conversations share the workspace with the session, and with each
// other, as parallel sub-agents do.
func (s *Session) PeerConfig() agentturn.Config {
	s.servingCallers()
	cfg := s.ag.Config()
	cfg.ToolRecorder = nil
	// Nor is the session's record where a conversation's late result is
	// queued: PeerRecord.Attach names the conversation's own.
	cfg.RedeliverLate = nil
	// The person's memory is not a caller's: dax-memory has the kit keep
	// it from a caller's context (extension.Env.Caller), so each of its
	// requests carries none, and the text a run starts with, which its
	// record keeps and which the kit does not filter, holds none either.
	cfg.Instructions = s.callerPrompt(agentsession.JoinInstructions(s.callerMD.parts(withoutMemory(s.Kit.Parts()))))
	// Nor the tools the person keeps to themselves: a caller is not
	// offered them, and the agent card does not name them.
	cfg.Tools = s.offeredToCallers(cfg.Tools)
	if p := cfg.ToolProvider; p != nil {
		cfg.ToolProvider = func(ctx context.Context) []agenttool.Tool { return withoutHeld(ctx, s.offeredToCallers(p(ctx))) }
	}
	// The person's mode switches are told to the session's model, not
	// a caller's (modeTurn).
	cfg.BeforeTurn = s.Kit.Config().BeforeTurn
	// A caller's approval is held to the rules in force when it comes.
	if eng := s.Kit.Engine(); eng != nil {
		cfg.BeforeRelease = beforeRelease(eng, s.set, func(ctx context.Context) context.Context {
			return agentpolicy.ContextWithGrantScope(ctx, s.Kit.GrantScope(ctx))
		})
	}
	return cfg
}

// withoutMemory is parts without the memory block's (agentkit's
// PartMemory group: its parts and the usage paragraph).
func withoutMemory(parts []agentkit.Part) []agentkit.Part {
	var out []agentkit.Part
	for _, p := range parts {
		switch {
		case p.ID == agentkit.PartMemory, p.ID == agentkit.PartMemoryUsage,
			strings.HasPrefix(p.ID, agentkit.PartMemory+"/"), strings.HasPrefix(p.ID, agentkit.PartMemory+":"):
			continue
		}
		out = append(out, p)
	}
	return out
}

// PeerRecord is the record of one A2A caller's conversation: a dax
// session of its own in the session's store, listed and resumed as any
// other.
type PeerRecord struct {
	s   *Session
	rec *session.Recorder
	// sess is the conversation's session as it was opened, read for the
	// model and the time of its last response (callerModel).
	sess *agentsession.Session
}

// OpenPeer starts the session that records an A2A caller's conversation,
// or with id resumes the one that does. The session names the harness
// and the workspace's root as the served session does, so dax sessions list in
// the project shows it.
func (s *Session) OpenPeer(ctx context.Context, id string) (*PeerRecord, error) {
	if !s.recorded {
		return nil, errors.New("a conversation is recorded in the session's store, and this session keeps none")
	}
	opts := append(s.recorderOptions(), session.WithInstructionsParts(s.Kit.PartsFor))
	var (
		rec  *session.Recorder
		sess *agentsession.Session
		err  error
	)
	if id != "" {
		rec, sess, err = session.Resume(ctx, s.store, id, opts...)
	} else {
		// Marked as a caller's, so /resume leaves it out (Sessions).
		h := s.header()
		h.Extra[headerOrigin], _ = json.Marshal(originPeer)
		rec, sess, err = session.Start(ctx, s.store, h, opts...)
	}
	if err != nil {
		return nil, err
	}
	return &PeerRecord{s: s, rec: rec, sess: sess}, nil
}

// ID is the session's ID.
func (p *PeerRecord) ID() string { return p.rec.SessionID() }

// Attach records a's runs in the conversation's session: the tools'
// records, the run's events, and on the context it returns the
// recorder the session's hooks write their verdicts with, the session
// for the model calls and memory, and who the questions of the run come
// from, which a front is told with each (who: the caller, say). detach
// undoes it once the run is over, and revokes the skill grants the run
// made, as the session's own end at its next message, so the kit keeps
// nothing for a conversation between its tasks but its compaction. detach
// is for when the host lets go of a and its tasks, which it closes first
// (agentturn's CloseTasksFunc, ending the work a gave agents dax made), as
// dax serve has front/a2a do (WithEndedTasks): it cancels what a left
// running in a workspace, and, when the caller's task is over and not
// waiting on an answer (callerTaskOver), what the caller's other agents left
// too (shared.go). It can hold the caller's final status up to
// callerStopWait. The
// run's model and reasoning are set on a first (callerModel), and the
// conversation folds under that model's budget (pinCaller); the kit
// keeps the fold it made, for its next task, among its last 1024
// conversations given a budget.
func (p *PeerRecord) Attach(ctx context.Context, a *agentturn.Agent, who string) (context.Context, func(), error) {
	cfg := a.Config()
	cfg.ModelName, cfg.Reasoning = p.s.callerModel(p.sess, cfg, p.rec.SessionID())
	cfg.ToolRecorder = p.rec.RecordFunc()
	cfg.RedeliverLate = p.rec.Redeliver
	if err := a.SetConfig(cfg); err != nil {
		return nil, nil, err
	}
	unsubscribe := p.rec.Attach(a)
	id := p.rec.SessionID()
	run, caller := ctx, who+" (session "+id+")"
	ctx = agentkit.ContextWithRecorder(ctx, p.rec)
	ctx = session.ContextWithSessionID(ctx, id)
	// A message into a working task is written before a holds it, and one that
	// no turn took when dax last stopped is handed back, for this run to take.
	ctx = fronta2a.ContextWithRedeliverer(ctx, p.rec)
	p.rec.Requeue(ctx, a)
	ctx = agentmemory.WithSession(ctx, id)
	ctx = context.WithValue(ctx, peerKey{}, caller)
	p.s.pinCaller(ctx, cfg.ModelName)
	// The tools of its record it goes on without (callermoved.go), and the
	// servers its other loaded tools are on, which run before its run: New
	// starts only the person's (agentkit's WithDeferredMCP).
	held, from := p.heldBack(ctx)
	ctx = context.WithValue(ctx, heldToolsKey{}, heldRun{p: p, held: held, from: from})
	p.startLoaded(ctx, held)
	grants := context.WithoutCancel(ctx)
	p.s.shared.attach(caller)
	return ctx, func() {
		// Before the record lets go, so it takes what the cancel writes.
		p.s.shared.detach(grants, caller, callerTaskOver(run, a))
		unsubscribe()
		n, err := p.s.Kit.RevokeSkillGrants(grants)
		if n > 0 {
			p.s.opts.log("[A2A conversation in session %s: its task's skill grants ended (%d rules)]", id, n)
		}
		if err != nil {
			// The engine revoked them all the same; the record lost the
			// verdict, which is the conversation's to know.
			p.s.opts.log("[A2A conversation in session %s: a revocation was not recorded: %v]", id, err)
		}
	}, nil
}

// Withdraw takes back what a, attached here, was sent and has not read, on the
// record too, so that no later run is handed it: for a task that is over, and not
// for one cut by the host's own end, whose message is still owed.
func (p *PeerRecord) Withdraw(ctx context.Context, a *agentturn.Agent) error {
	_, err := p.rec.Control(a).DropQueued(ctx)
	return err
}

// callerModel is the model, and its reasoning, the next run of an A2A
// caller's conversation runs on, recorded in sess (session id) and
// started under cfg, the callers' configuration. Without
// Options.CacheLifetime it is cfg's, the model PeerConfig first named.
// With it, a conversation whose last response is within the cache
// lifetime of the model that response was asked of is warm, and stays
// on that model and reasoning, so its cached prefix is read again; a
// new one, or a cold one, has nothing cached to lose and takes the
// session's model and reasoning as the person last set them (SetModel).
func (s *Session) callerModel(sess *agentsession.Session, cfg agentturn.Config, id string) (string, openresponses.ReasoningConfig) {
	lifetime := s.opts.CacheLifetime
	if lifetime == nil {
		return cfg.ModelName, cfg.Reasoning
	}
	live := s.ag.Config()
	ran, at, ok := lastRun(sess)
	if !ok {
		return live.ModelName, live.Reasoning
	}
	if s.clockNow().Sub(at) <= lifetime(ran.Model) {
		return ran.Model, ran.Reasoning
	}
	if ran.Model != live.ModelName {
		s.opts.log("[A2A conversation in session %s: its prompt cache on %s has gone cold, so it goes on with %s]", id, ran.Model, live.ModelName)
	}
	return live.ModelName, live.Reasoning
}

// lastRun is what sess's path last ran under: the settings in force at
// its leaf, whose model and reasoning its last response was asked
// with, and when that response was written; false for a conversation
// with no response yet, or a path whose settings cannot be read.
func lastRun(sess *agentsession.Session) (agentsession.Settings, time.Time, bool) {
	if sess == nil {
		return agentsession.Settings{}, time.Time{}, false
	}
	var at time.Time
	for _, e := range sess.Path(sess.Leaf()) {
		if r, ok := e.(*agentsession.ResponseEntry); ok {
			at = r.Timestamp
		}
	}
	if at.IsZero() {
		return agentsession.Settings{}, time.Time{}, false
	}
	c, err := sess.Context()
	if err != nil || c.Settings.Model == "" {
		return agentsession.Settings{}, time.Time{}, false
	}
	return c.Settings, at, true
}

type peerKey struct{}

// callerOf names the A2A caller's conversation ctx is, its own or one
// of its sub-agents' (peerKey rides into a sub-agent's run), with ok
// false for the person's.
func callerOf(ctx context.Context) (string, bool) {
	who, ok := ctx.Value(peerKey{}).(string)
	return who, ok
}

// forPeer puts the conversation a question comes from ahead of it,
// when it comes from an A2A caller's: the fronts answering are the
// served session's, and the call is not that session's.
func forPeer(ctx context.Context, msg string) string {
	if who, ok := ctx.Value(peerKey{}).(string); ok && who != "" {
		return "[" + who + "] " + msg
	}
	return msg
}

// views counts the views attached to a session; gone is closed when the
// last one goes.
type views struct {
	mu   sync.Mutex
	n    int
	gone chan struct{}
}

// DefaultViewGrace is how long an A2A conversation's question waits for
// a view to come back once the last one has gone, when
// Options.ViewGrace is zero.
const DefaultViewGrace = 5 * time.Second

// Viewing says a view is attached to the session, one that sees its
// events and can answer its questions, until the returned func is
// called. A host serving the session counts each follower of its
// events (SubscribeView). Answering says questions may wait for a view;
// Viewing says one is there, which an A2A caller's conversation needs:
// its questions are put only to a view attached when they are asked.
func (s *Session) Viewing() (done func()) {
	v := &s.views
	v.mu.Lock()
	if v.n == 0 {
		v.gone = make(chan struct{})
	}
	v.n++
	v.mu.Unlock()
	s.wakeQuestions()
	var once sync.Once
	return func() {
		once.Do(func() {
			v.mu.Lock()
			defer v.mu.Unlock()
			if v.n--; v.n == 0 {
				close(v.gone)
			}
		})
	}
}

// SubscribeView subscribes fn as a view attached (Viewing) until the
// returned func is called. The agent sends a new subscriber the
// questions still waiting first, so a view that reconnects, or attaches
// while an A2A conversation's question waits, is shown it.
func (s *Session) SubscribeView(fn func(context.Context, agentturn.Event) error) (unsubscribe func()) {
	done := s.Viewing()
	unsub := s.Subscribe(fn)
	return func() {
		unsub()
		done()
	}
}

// peerAsk is the context a question is asked under: for an A2A caller's
// conversation, one that ends when no view has been attached for the
// grace (Options.ViewGrace), so a view that reconnects keeps it, and ok
// false when no view is attached when it is asked; for any other, ctx.
// done ends it.
func (s *Session) peerAsk(ctx context.Context) (_ context.Context, done func(), ok bool) {
	if _, peer := ctx.Value(peerKey{}).(string); !peer {
		return ctx, func() {}, true
	}
	s.views.mu.Lock()
	n, gone := s.views.n, s.views.gone
	s.views.mu.Unlock()
	if n == 0 {
		return ctx, nil, false
	}
	grace := s.opts.ViewGrace
	if grace <= 0 {
		grace = DefaultViewGrace
	}
	ctx, cancel := context.WithCancelCause(ctx)
	go func() {
		for {
			select {
			case <-gone:
			case <-ctx.Done():
				return
			}
			select {
			case <-time.After(grace):
			case <-ctx.Done():
				return
			}
			s.views.mu.Lock()
			n, gone = s.views.n, s.views.gone
			s.views.mu.Unlock()
			if n == 0 {
				cancel(errNoOne)
				return
			}
		}
	}()
	return ctx, func() { cancel(nil) }, true
}

// orNoOne is an answer as asked under ctx: errNoOne when the question
// was given up because no view was left, and the answer itself when a
// view's reply came first, which stands.
func orNoOne(ctx context.Context) func(agenttool.Answer, error) (agenttool.Answer, error) {
	return func(ans agenttool.Answer, err error) (agenttool.Answer, error) {
		if err != nil && errors.Is(context.Cause(ctx), errNoOne) {
			return agenttool.Answer{}, errNoOne
		}
		return ans, err
	}
}
