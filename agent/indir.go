package agent

// A peer given a working directory (dax-a2a's agent_create, workdir) works
// from it: the extensions that say how (extension.Extension.InDir) have a
// call of their tools made from that directory, and its claim too, whatever
// executor runs it. It is done where the session binds the executor, so the
// policy decides on the paths the call touches in the workspace and the tool
// runs the same call: the directory travels on the context of the peer's run
// (extension.WithWorkdir).

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/workspace-mcp/connect"

	"github.com/ChristopherDavenport/dax/extension"
)

// inDirExec is the executor as the session binds it, with a call made from a
// working directory carried out from it.
type inDirExec struct {
	connect.Executor
	// rewrite is each tool's extension's InDir, by the session's name for the
	// tool. It is filled before any call.
	rewrite map[string]func(dir, tool string, args json.RawMessage) json.RawMessage
}

// root is c as made from the directory ctx names, and the arguments the
// call was given, for a call whose tool has a rewrite and a context that
// names a directory; otherwise c as it is, and ok false.
func (x *inDirExec) root(ctx context.Context, c connect.Call) (rooted connect.Call, ok bool) {
	dir := extension.WorkdirFrom(ctx)
	if dir == "" {
		return c, false
	}
	fn := x.rewrite[c.Tool]
	if fn == nil {
		return c, false
	}
	args := fn(dir, c.Tool, c.Call.Args)
	if bytes.Equal(args, c.Call.Args) {
		return c, false
	}
	c.Call.Args = args
	return c, true
}

// Facts implements connect.Executor: the claim of the call made from the
// directory. A rewrite the claim asks for (bash's stamp) is told as the stamp
// on the arguments the model gave, since the call is made from the directory
// again when it runs.
func (x *inDirExec) Facts(ctx context.Context, c connect.Call) (agenttool.Facts, error) {
	rooted, ok := x.root(ctx, c)
	f, err := x.Executor.Facts(ctx, rooted)
	if ok {
		f.Rewrite = unrooted(c.Call.Args, rooted.Call.Args, f.Rewrite)
	}
	return f, err
}

// Replay implements connect.Executor.
func (x *inDirExec) Replay(ctx context.Context, c connect.Call) agenttool.Replay {
	rooted, _ := x.root(ctx, c)
	return x.Executor.Replay(ctx, rooted)
}

// Call implements connect.Executor.
func (x *inDirExec) Call(ctx context.Context, c connect.Call) (agenttool.Result, error) {
	rooted, _ := x.root(ctx, c)
	return x.Executor.Call(ctx, rooted)
}

// BatchFacts implements connect.Batcher, as the executor beneath does.
func (x *inDirExec) BatchFacts(ctx context.Context, calls []connect.Call) ([]agenttool.Facts, []error, error) {
	rooted := make([]connect.Call, len(calls))
	was := make([]bool, len(calls))
	for i, c := range calls {
		rooted[i], was[i] = x.root(ctx, c)
	}
	b, ok := x.Executor.(connect.Batcher)
	if !ok {
		facts, errs := make([]agenttool.Facts, len(calls)), make([]error, len(calls))
		for i, c := range rooted {
			facts[i], errs[i] = x.Executor.Facts(ctx, c)
		}
		x.unrootAll(calls, rooted, was, facts)
		return facts, errs, nil
	}
	facts, errs, err := b.BatchFacts(ctx, rooted)
	x.unrootAll(calls, rooted, was, facts)
	return facts, errs, err
}

func (x *inDirExec) unrootAll(calls, rooted []connect.Call, was []bool, facts []agenttool.Facts) {
	for i := range min(len(facts), len(calls)) {
		if was[i] {
			facts[i].Rewrite = unrooted(calls[i].Call.Args, rooted[i].Call.Args, facts[i].Rewrite)
		}
	}
}

// ResumeTask implements connect.TaskResumer as the executor beneath does.
func (x *inDirExec) ResumeTask(ctx context.Context, tool string, started agenttool.Background) (agenttool.Task, error) {
	if tr, ok := x.Executor.(connect.TaskResumer); ok {
		return tr.ResumeTask(ctx, tool, started)
	}
	return nil, agenttool.ErrTaskLost
}

// unrooted is the rewrite a claim of the rooted arguments asks for, put on the
// arguments the model gave: every member the rewrite changed from the rooted
// arguments (the stamp) is set on the given ones, and the rest stays as given,
// so the call, made from the directory again, is the one that was claimed.
func unrooted(given, rooted, rewrite json.RawMessage) json.RawMessage {
	if len(rewrite) == 0 {
		return rewrite
	}
	var g, r, w map[string]json.RawMessage
	if json.Unmarshal(given, &g) != nil || json.Unmarshal(rooted, &r) != nil || json.Unmarshal(rewrite, &w) != nil {
		return rewrite
	}
	for k, v := range w {
		if !bytes.Equal(v, r[k]) {
			g[k] = v
		}
	}
	out, err := json.Marshal(g)
	if err != nil {
		return rewrite
	}
	return out
}
