package a2a

import (
	"net/http"
	"slices"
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
