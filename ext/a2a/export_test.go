package a2a

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	a2atool "github.com/ChristopherDavenport/agentturn/tools/a2a"
	"github.com/a2aproject/a2a-go/a2a"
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

// Ending has the main conversation's peer take the task of its conversation
// for one it no longer has, as in the moment between the end of a task at the
// peer and here: the task ends here after d, or, with none, goes on.
func (w *Watch) Ending(peer, conversation string, d time.Duration) {
	c := w.h.main()
	c.mu.Lock()
	p := c.peers[peer]
	c.mu.Unlock()
	t := endingTask{done: make(chan struct{})}
	if d > 0 {
		time.AfterFunc(d, func() { close(t.done) })
	}
	p.fly(conversation, &flight{task: t, info: a2atool.TaskInfo{TaskID: "gone", ContextID: p.choose(conversation)}})
}

type endingTask struct {
	agenttool.Task
	done chan struct{}
}

func (t endingTask) ID() string            { return "gone" }
func (t endingTask) Done() <-chan struct{} { return t.done }
func (t endingTask) State(context.Context) (agenttool.TaskState, error) {
	return agenttool.TaskState{}, nil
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
			_, release, err := p.record(ctx, id, agentturn.New(p.cfg))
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
			m := a2a.NewMessage(a2a.MessageRoleUser, a2a.TextPart{Text: "let me in"})
			m.ContextID = id
			_, err := p.client.SendMessage(ctx, &a2a.MessageSendParams{Message: m})
			return err
		},
	}
}
