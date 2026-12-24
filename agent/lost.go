package agent

import (
	"context"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
)

// toldExec is the session's executor, telling lost the error of each call and claim
// made to it, and nil for each that succeeded: the session's notice that the
// connection is gone (unavailable.go).
type toldExec struct {
	connect.Executor
	lost func(error) // set once the session is made, nil until then
}

func (r *toldExec) told(err error) {
	if r.lost != nil {
		r.lost(err)
	}
}

// Facts implements connect.Executor.
func (r *toldExec) Facts(ctx context.Context, c connect.Call) (agenttool.Facts, error) {
	f, err := r.Executor.Facts(ctx, c)
	r.told(err)
	return f, err
}

// Call implements connect.Executor.
func (r *toldExec) Call(ctx context.Context, c connect.Call) (agenttool.Result, error) {
	res, err := r.Executor.Call(ctx, c)
	r.told(err)
	return res, err
}

// BatchFacts implements connect.Batcher, as the executors beneath do.
func (r *toldExec) BatchFacts(ctx context.Context, calls []connect.Call) ([]agenttool.Facts, []error, error) {
	if b, ok := r.Executor.(connect.Batcher); ok {
		facts, errs, err := b.BatchFacts(ctx, calls)
		r.told(err)
		return facts, errs, err
	}
	facts, errs := make([]agenttool.Facts, len(calls)), make([]error, len(calls))
	for i, c := range calls {
		facts[i], errs[i] = r.Executor.Facts(ctx, c)
	}
	return facts, errs, nil
}

// ResumeTask implements connect.TaskResumer.
func (r *toldExec) ResumeTask(ctx context.Context, tool string, started agenttool.Background) (agenttool.Task, error) {
	if tr, ok := r.Executor.(connect.TaskResumer); ok {
		return tr.ResumeTask(ctx, tool, started)
	}
	return nil, agenttool.ErrTaskLost
}
