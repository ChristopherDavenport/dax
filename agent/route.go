package agent

// A peer in a place of its own (dax-a2a's peer_create, place clone) is the same
// tools under the same policy, run in its own place: the session binds one
// executor and routes a call, its claim and its replay to the executor of the
// place the call's context names (extension.PlaceCell), so the policy decides on
// what the place says of the call and the tool runs there, whatever the
// executor is. The model never sees which.

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/workspace-mcp/connect"

	"github.com/ChristopherDavenport/dax/extension"
)

// errNoPlace is the answer to a call made for a peer whose place is not open.
var errNoPlace = errors.New("this peer has no place open: send it a message first")

// routeExec is the session's executor, with a call made under a place cell
// routed to that place's executor.
type routeExec struct {
	connect.Executor
	// lost, when set, is told the error of each call and claim made to the
	// session's own executor, and nil for each that succeeded (the session's
	// notice that the connection is gone, unavailable.go).
	lost   func(error)
	mu     sync.Mutex
	places map[string]connect.Executor
	seq    int
}

func newRouteExec(x connect.Executor) *routeExec {
	return &routeExec{Executor: x, places: map[string]connect.Executor{}}
}

// add routes calls under a key of its own to x, until detach, and returns the
// key. The key is the session's: one never names two places, whichever
// extension.Places attached them, so a peer's calls reach its own place alone.
func (r *routeExec) add(x connect.Executor) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	key := fmt.Sprintf("place-%d", r.seq)
	r.places[key] = x
	return key
}

func (r *routeExec) detach(key string) {
	r.mu.Lock()
	delete(r.places, key)
	r.mu.Unlock()
}

// to is the executor a call on ctx goes to: the session's, or the place's the
// context's cell names. A cell with no place open is an error.
func (r *routeExec) to(ctx context.Context) (connect.Executor, error) {
	cell := extension.PlaceCellFrom(ctx)
	if cell == nil {
		return r.Executor, nil
	}
	r.mu.Lock()
	x := r.places[cell.Key()]
	r.mu.Unlock()
	if x == nil {
		return nil, errNoPlace
	}
	return x, nil
}

// Facts implements connect.Executor.
func (r *routeExec) Facts(ctx context.Context, c connect.Call) (agenttool.Facts, error) {
	x, err := r.to(ctx)
	if err != nil {
		return agenttool.Facts{}, err
	}
	f, err := x.Facts(ctx, c)
	r.told(ctx, err)
	return f, err
}

// told says the session's executor answered or failed, for a call or claim made to it
// and not to a peer's place.
func (r *routeExec) told(ctx context.Context, err error) {
	if r.lost != nil && extension.PlaceCellFrom(ctx) == nil {
		r.lost(err)
	}
}

// Replay implements connect.Executor.
func (r *routeExec) Replay(ctx context.Context, c connect.Call) agenttool.Replay {
	x, err := r.to(ctx)
	if err != nil {
		return agenttool.ReplayUnknown
	}
	return x.Replay(ctx, c)
}

// Call implements connect.Executor.
func (r *routeExec) Call(ctx context.Context, c connect.Call) (agenttool.Result, error) {
	x, err := r.to(ctx)
	if err != nil {
		return agenttool.Result{}, err
	}
	res, err := x.Call(ctx, c)
	r.told(ctx, err)
	return res, err
}

// BatchFacts implements connect.Batcher, as the executors beneath do.
func (r *routeExec) BatchFacts(ctx context.Context, calls []connect.Call) ([]agenttool.Facts, []error, error) {
	x, err := r.to(ctx)
	if err != nil {
		return nil, nil, err
	}
	if b, ok := x.(connect.Batcher); ok {
		facts, errs, err := b.BatchFacts(ctx, calls)
		r.told(ctx, err)
		return facts, errs, err
	}
	facts, errs := make([]agenttool.Facts, len(calls)), make([]error, len(calls))
	for i, c := range calls {
		facts[i], errs[i] = x.Facts(ctx, c)
	}
	return facts, errs, nil
}

// ResumeTask implements connect.TaskResumer.
func (r *routeExec) ResumeTask(ctx context.Context, tool string, started agenttool.Background) (agenttool.Task, error) {
	x, err := r.to(ctx)
	if err != nil {
		return nil, err
	}
	if tr, ok := x.(connect.TaskResumer); ok {
		return tr.ResumeTask(ctx, tool, started)
	}
	return nil, agenttool.ErrTaskLost
}
