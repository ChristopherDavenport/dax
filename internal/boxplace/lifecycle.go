package boxplace

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/maker"
	"github.com/ChristopherDavenport/workspace-mcp/tools"
)

// ReturnTimeout bounds a session's return or abandon, which the harness calls
// with a context of its own (Lifecycle). It is the box server's own bound.
const ReturnTimeout = 10 * time.Minute

// The lifecycle tools' names, as the box server serves them.
const (
	toolMake    = "make"
	toolReturn  = "return"
	toolAbandon = "abandon"
	toolSweep   = "sweep"
)

// Caller is what the box's tools are called through: a connected executor's
// Call (connect.Remote's), or any other that answers a call the same way.
type Caller interface {
	Call(ctx context.Context, c connect.Call) (agenttool.Result, error)
}

// Lifecycle is the harness's client of a box server's lifecycle tools: the
// sweep at a session's start, the make, and the return or abandon at its end.
// Each call runs inline, as the harness's own, so a call that answers a task is
// an error, as connect.Maker's is.
type Lifecycle struct{ c Caller }

// NewLifecycle is the lifecycle client that calls the box through c.
func NewLifecycle(c Caller) *Lifecycle { return &Lifecycle{c: c} }

// makeArgs are make's arguments: the mode and persistence the call chooses. The
// box refuses a mode or persistence its server does not allow.
type makeArgs struct {
	Mode       agentworkspace.MakeMode `json:"mode,omitempty"`
	Persistent bool                    `json:"persistent,omitempty"`
}

// Sweep finds the places left behind and settles them, and answers what was
// done with each. It runs before a make.
func (l *Lifecycle) Sweep(ctx context.Context) ([]agentworkspace.Swept, error) {
	var out []agentworkspace.Swept
	err := l.call(ctx, toolSweep, struct{}{}, &out, &out)
	return out, err
}

// Make makes the session's place in mode, persistent or not, when the box
// server allows them. found reports whether the box took the location's running
// persistent place rather than making one; a box that does not say reads as
// made. On an error, the place the make left behind, if any, comes back beside
// it.
func (l *Lifecycle) Make(ctx context.Context, mode agentworkspace.MakeMode, persistent bool) (agentworkspace.Made, bool, error) {
	var ans struct {
		Made  agentworkspace.Made `json:"made"`
		Found bool                `json:"found"`
	}
	var partial agentworkspace.Made
	if err := l.call(ctx, toolMake, makeArgs{Mode: mode, Persistent: persistent}, &ans, &partial); err != nil {
		return partial, false, err
	}
	return ans.Made, ans.Found, nil
}

// Return brings the session's place's work back to its location. The call is
// not cut by ctx's cancel: it ends when the box's maker does, or at
// ReturnTimeout. A partial result comes back beside an error.
func (l *Lifecycle) Return(ctx context.Context) (agentworkspace.Returned, error) {
	return l.end(ctx, toolReturn)
}

// Abandon ends the session's place and brings back what its return can, under
// the same bound as Return.
func (l *Lifecycle) Abandon(ctx context.Context) (agentworkspace.Returned, error) {
	return l.end(ctx, toolAbandon)
}

// end is Return or Abandon: the tool runs under ReturnTimeout, and ctx's cancel
// does not reach it.
func (l *Lifecycle) end(ctx context.Context, tool string) (agentworkspace.Returned, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ReturnTimeout)
	defer cancel()
	var out agentworkspace.Returned
	err := l.call(ctx, tool, struct{}{}, &out, &out)
	return out, err
}

// call runs tool with args inline: ctx carries no task store, so the box runs
// the tool in the call. A task answer is an error. On success the answer's
// text is decoded into out. On an error, the partial result the failure record
// carries, if any, is decoded into partial, and the error stands with the
// tool's text.
func (l *Lifecycle) call(ctx context.Context, tool string, args, out, partial any) error {
	raw, err := json.Marshal(args)
	if err != nil {
		return err
	}
	ctx = agenttool.ContextWithTasks(ctx, nil)
	res, err := l.c.Call(ctx, connect.Call{Tool: tool, Call: agenttool.Call{Args: raw}})
	f, hasFailure := failureOf(res.Details)
	if err != nil {
		if hasFailure && len(f.Partial) > 0 {
			// A partial that does not decode leaves the value out; the error stands.
			_ = json.Unmarshal(f.Partial, partial)
		}
		if hasFailure && f.ModeUnsupported {
			return modeError{err}
		}
		return err
	}
	if res.Task != nil {
		return fmt.Errorf("boxplace: %s ran as a task, which the lifecycle client does not wait for", tool)
	}
	text := tools.Text(res)
	if err := json.Unmarshal([]byte(text), out); err != nil {
		return fmt.Errorf("boxplace: %s answered %q, which is not its result: %w", tool, text, err)
	}
	return nil
}

// failure is the record a box's error result carries, in maker's namespace: the
// partial result beside the error, and whether the error is
// workspace.ErrModeUnsupported.
type failure struct {
	ModeUnsupported bool            `json:"mode_unsupported,omitempty"`
	Partial         json.RawMessage `json:"partial,omitempty"`
}

// failureOf is the failure record in details, which is the record itself in
// process and the RemoteRecord an MCP client makes of it.
func failureOf(details any) (failure, bool) {
	rec, err := agenttool.RecordOf(details)
	if err != nil || rec == nil || rec.NS != maker.RecordNS {
		return failure{}, false
	}
	var f failure
	if err := json.Unmarshal(rec.Data, &f); err != nil {
		return failure{}, false
	}
	return f, true
}

// modeError is the error of a mode the maker does not support: its text is the
// tool's, and errors.Is matches workspace.ErrModeUnsupported as well.
type modeError struct{ err error }

func (e modeError) Error() string   { return e.err.Error() }
func (e modeError) Unwrap() []error { return []error{agentworkspace.ErrModeUnsupported, e.err} }
