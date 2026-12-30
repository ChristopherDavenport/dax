package a2a

import (
	"context"
	"net/http"
	"slices"
	"weak"

	"github.com/ChristopherDavenport/agentturn"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	"github.com/a2aproject/a2a-go/v2/a2a"
)

// WithTransport is o with its clients' requests carried by rt, to trust
// a test server's certificate.
func (o Options) WithTransport(rt http.RoundTripper) Options {
	o.transport = rt
	return o
}

// Watch reads what the sessions' loops hold, for a test.
type Watch struct{ h *hub }

// Watching is o with the hub of the session it starts read by w.
func (o Options) Watching(w *Watch) Options {
	o.watch = func(h *hub) { w.h = h }
	return o
}

// MaxWatchRuns is the watching peers' limit.
const MaxWatchRuns = maxWatchRuns

// Spend counts n runs against the limit, and Runs is the count since the
// person last wrote.
func (w *Watch) Spend(n int) { w.h.spend(n) }

func (w *Watch) Runs() int {
	w.h.spend(0)
	w.h.watches.mu.Lock()
	defer w.h.watches.mu.Unlock()
	return w.h.watches.runs
}

// Loops are the keys of the loops that have a set of peers, sorted.
func (w *Watch) Loops() []string {
	w.h.setsMu.Lock()
	defer w.h.setsMu.Unlock()
	var keys []string
	for k := range w.h.sets {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// Origins is how many conversations of created peers the hub keeps the
// context of a call of.
func (w *Watch) Origins() int {
	w.h.originMu.Lock()
	defer w.h.originMu.Unlock()
	return len(w.h.origins)
}

// Wall is what the main conversation's peer of that name does for a context
// ID, asked past every tool: what its executor's hooks do (record, and a new
// store's Load and Owner), and send, a message to the executor itself.
type Wall struct {
	Record func(ctx context.Context, contextID string) error
	Load   func(ctx context.Context, contextID string) (agentturn.Transcript, error)
	Owner  func(ctx context.Context, contextID string) (string, bool, error)
	Send   func(ctx context.Context, contextID string) error
}

func (w *Watch) Wall(peer string) Wall {
	c := w.h.main()
	c.mu.Lock()
	p := c.peers[peer]
	c.mu.Unlock()
	fresh := func() *recordedConversations {
		return &recordedConversations{MemoryStore: &fronta2a.MemoryStore{}, p: p}
	}
	return Wall{
		Record: func(ctx context.Context, id string) error {
			_, release, err := p.record(ctx, id, agentturn.New(p.kit.Config()))
			if err == nil {
				release()
			}
			return err
		},
		Load: func(ctx context.Context, id string) (agentturn.Transcript, error) { return fresh().Load(ctx, id) },
		Owner: func(ctx context.Context, id string) (string, bool, error) {
			return fresh().Owner(ctx, "context:"+id)
		},
		Send: func(ctx context.Context, id string) error {
			m := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("let me in"))
			m.ContextID = id
			_, err := p.client.SendMessage(ctx, &a2a.SendMessageRequest{Message: m})
			return err
		},
	}
}

// Completed says whether the made agent peer has the task of that id as completed.
func (w *Watch) Completed(ctx context.Context, peer, id string) (bool, error) {
	c := w.h.main()
	c.mu.Lock()
	p := c.peers[peer]
	c.mu.Unlock()
	task, err := p.client.GetTask(ctx, &a2a.GetTaskRequest{ID: a2a.TaskID(id)})
	return err == nil && task.Status.State == a2a.TaskStateCompleted, err
}

// Scopes are the grant scopes the conversations of the made agent peer ran
// under, which its kit tells them apart by.
func (w *Watch) Scopes(peer string) (out []string) {
	c := w.h.main()
	c.mu.Lock()
	p := c.peers[peer]
	c.mu.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, ctx := range p.scopes {
		out = append(out, p.kit.GrantScope(ctx))
	}
	return out
}

// Holds says, of the made agent peer, what of it something still holds, asked
// again at each call.
func (w *Watch) Holds(name string) func() []string {
	c := w.h.main()
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.peers[name]
	kit, exec, made := weak.Make(p.kit), weak.Make(p.exec), weak.Make(p)
	return func() (held []string) {
		if kit.Value() != nil {
			held = append(held, "kit")
		}
		if exec.Value() != nil {
			held = append(held, "executor")
		}
		if made.Value() != nil {
			held = append(held, "peer")
		}
		return held
	}
}

// Made is how many agents the main conversation has made and not closed.
func (w *Watch) Made() int {
	c := w.h.main()
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.defs)
}

// CutCalls is cutCalls.
var CutCalls = cutCalls
