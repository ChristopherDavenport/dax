// Package shadow is dax-shadow, the extension that has two models judge the
// agent's calls beside the policy and changes nothing: agentmonitor's shadow,
// told of a dax session's calls. The calls run, ask or are refused as they
// would without it, and the agent never learns of it. What the judges said is
// in a store of its own (Root), which `dax sessions shadow` shows.
//
// It is told of the calls a mode that judged them in the person's place would
// send to a judge, by the verdict the policy gave (gate.go).
//
// It is built only from what package extension offers any extension.
package shadow

import (
	"context"
	"fmt"
	"sync"
	"time"

	monitor "github.com/ChristopherDavenport/agentmonitor/shadow"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/cas"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/private"
)

// Name is the extension's name: dax-shadow.
const Name = "dax-shadow"

// closeTimeout is how long the session's end waits for the calls still to be
// judged. What is left then is counted as not judged.
const closeTimeout = 5 * time.Second

// Options are dax-shadow's. All are required but Delegation and Extensions.
type Options struct {
	// Root is the judges' store, RootOf the sessions' own. It holds what the
	// sessions hold, and is made as private.
	Root string
	// Quick and Reason are the judges' models, by the provider's id: Quick is
	// asked for one letter about each call, Reason about what Quick flags.
	Quick, Reason string
	// MaxTokens is the most the judges of one session take, its sub-agents'
	// calls among it, cached tokens counted.
	MaxTokens int
	// Delegation are the tools that make agents, send them work, read and end
	// them, dax-a2a's. None of their calls is judged: an agent's own calls are,
	// where it makes them.
	Delegation []string
	// Extensions are the session's: what one allows in acceptEdits mode is
	// kept from the judges (gate.go).
	Extensions []extension.Extension
}

// RootOf is where the judges' store of the session store at root is: beside
// it, so that nothing that lists, resumes, exports or publishes the store at
// root finds a judge's session.
func RootOf(root string) string { return root + "-shadow" }

// New is dax-shadow over o.
func New(o Options) extension.Extension {
	return extension.Extension{Name: Name, PolicyHooks: func(env extension.Env) (extension.PolicyHooks, error) {
		w := &watcher{o: o, env: env, gate: newGate(env, o), live: map[string]*agentsession.Session{}}
		env.OnClose(w.close)
		env.Log("[shadow: %s and %s judge the agent's calls and change nothing; %s sessions shadow shows what they said]", o.Quick, o.Reason, env.Name())
		return extension.PolicyHooks{Observe: w.observe}, nil
	}}
}

// watcher tells agentmonitor's runner of a session's calls.
type watcher struct {
	o    Options
	env  extension.Env
	gate gate

	start  sync.Once
	runner *monitor.Runner
	store  *cas.Store

	mu sync.Mutex
	// live are the sessions this process is writing, as the store that
	// records them holds them: Read gives these.
	live   map[string]*agentsession.Session
	reads  agentsession.Reader // the store that records the session
	closed bool
	failed bool // a failure to record was told of
}

// observe is the engine's observer: it runs while the call it is about waits,
// so it does no more than say which call it is.
func (w *watcher) observe(ctx context.Context, v agentpolicy.Verdict) {
	// Nobody whose words are not in the record: a caller's call has nothing
	// to be judged by.
	if _, caller := w.env.Caller(ctx); caller || !w.gate.sends(v) {
		return
	}
	kit := w.env.Kit()
	if kit == nil || kit.Recorder() == nil {
		return
	}
	rec := kit.Recorder()
	ctx = context.WithoutCancel(ctx)
	w.start.Do(func() { w.begin(ctx, rec.Store(), rec.SessionID()) })
	if w.runner == nil {
		return
	}
	id := rec.SessionOf(ctx)
	at := ""
	if s := w.hold(ctx, rec.Store(), id); s != nil {
		at = s.Leaf()
	}
	w.runner.Tell(id, v.CallID, at)
}

// begin opens the judges' store and starts the runner, at the first call.
func (w *watcher) begin(ctx context.Context, sessions agentsession.Store, main string) {
	err := func() error {
		reads, ok := sessions.(agentsession.Reader)
		if !ok {
			return fmt.Errorf("the session's store cannot be read beside its writer")
		}
		if err := private.SecureDir(w.o.Root); err != nil {
			return err
		}
		store, err := cas.Open(w.o.Root)
		if err != nil {
			return err
		}
		r, err := monitor.New(monitor.Options{
			Quick:     monitor.Model{Streamer: fitted{w.env}, Name: w.o.Quick},
			Reason:    monitor.Model{Streamer: fitted{w.env}, Name: w.o.Reason},
			Sessions:  w,
			Store:     store,
			MaxTokens: w.o.MaxTokens,
			Failed:    w.fail,
		})
		if err != nil {
			_ = store.Close()
			return err
		}
		w.reads, w.store, w.runner = reads, store, r
		return nil
	}()
	if err != nil {
		w.env.Log("shadow: no call is judged: %v", err)
		return
	}
	// The person's words to a sub-agent are the main session's.
	w.hold(ctx, sessions, main)
}

// hold keeps the session id, which this process is writing, for Read, and
// returns it. The store holds it already, so opening it takes no lock.
func (w *watcher) hold(ctx context.Context, sessions agentsession.Store, id string) *agentsession.Session {
	s, err := sessions.Open(ctx, id)
	if err != nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.live[id] = s
	return s
}

// Read implements agentsession.Reader for the runner: a session this process
// is writing as it is in memory, any other, one this conversation was forked
// from say, from the store without taking its lock.
func (w *watcher) Read(ctx context.Context, id string) (*agentsession.Session, error) {
	w.mu.Lock()
	s := w.live[id]
	w.mu.Unlock()
	if s != nil {
		return s, nil
	}
	return w.reads.Read(ctx, id)
}

// fail tells the person once that something could not be recorded.
func (w *watcher) fail(err error) {
	w.mu.Lock()
	told := w.failed || w.closed
	w.failed = true
	w.mu.Unlock()
	if !told {
		w.env.Log("shadow: what the judges said could not be recorded: %v", err)
	}
}

func (w *watcher) close() {
	w.start.Do(func() {}) // no call is told of from here on
	if w.runner == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	// Its error says that some calls were not judged, which the runner's
	// notes count.
	_ = w.runner.Close(ctx)
	w.mu.Lock()
	w.closed = true
	w.mu.Unlock()
	_ = w.store.Close()
}

// fitted is the session's model, past its limits since the judges have a cap
// of their own, each request's reasoning effort fitted to what its model
// takes, as the session's own requests are.
type fitted struct{ env extension.Env }

func (f fitted) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	req.Reasoning = f.env.Fit(ctx, req.Model, req.Reasoning)
	return f.env.UnmeteredModel(Name).CreateStream(ctx, req, sink)
}
