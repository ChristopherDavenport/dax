package dax

// This file is how -p tells its caller the way its run ended: an exit
// status per end reason, --timeout, and --result's JSON, which names the
// snapshot entries --snapshot recorded.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
)

// Exit statuses of -p by how its run ended. 0 is done and 1 an error,
// as for any command; the rest are a run that ended without being done.
// A stop the provider made has its own: its content filter refused the
// response (refused), or its output limit cut the answer (cut).
const (
	exitStopped       = 3
	exitInputRequired = 4
	exitAborted       = 5
	exitRefused       = 6
	exitCut           = 7
)

// exitStatus is the status -p exits with after a run that ended so.
func exitStatus(end *agentturn.RunEnd) int {
	switch end.Reason {
	case agentturn.ReasonDone:
		return 0
	case agentturn.ReasonStopped:
		switch end.Cause {
		case agentturn.StopContentFilter:
			return exitRefused
		case agentturn.StopMaxOutputTokens:
			return exitCut
		}
		return exitStopped
	case agentturn.ReasonInputRequired:
		return exitInputRequired
	case agentturn.ReasonAborted:
		return exitAborted
	}
	return 1
}

// runEnded is a -p run that ended other than done, whose end line is
// already printed: Main exits with its status and prints nothing more.
type runEnded struct {
	status int
	reason string
}

func (e *runEnded) Error() string { return "the run ended " + e.reason }

// statusError is a failure whose exit status is not 1: its message is
// printed as any error's, and Main exits with status. dax execute refuses
// a place statement it cannot serve with 2, which a box host reads as a
// refused start, not a crash.
type statusError struct {
	status int
	err    error
}

func (e *statusError) Error() string { return e.err.Error() }
func (e *statusError) Unwrap() error { return e.err }

// endReason is how -p names a run's end: agentturn's reason, but
// refused for a run the provider's content filter stopped and cut for
// one whose answer its output limit cut, which agentturn ends stopped.
func endReason(end *agentturn.RunEnd) string {
	if end.Reason == agentturn.ReasonStopped {
		switch end.Cause {
		case agentturn.StopContentFilter:
			return "refused"
		case agentturn.StopMaxOutputTokens:
			return "cut"
		}
	}
	return string(end.Reason)
}

// timeoutError is --timeout's cause: the run's context ends with it, so
// the run's end, and the record, say the run was aborted at the
// deadline rather than "context canceled".
type timeoutError struct{ d time.Duration }

func (e *timeoutError) Error() string { return fmt.Sprintf("timeout: --timeout %s reached", e.d) }

// runUsage sums the main agent's model calls and their tokens, from the
// run's events.
type runUsage struct {
	mu sync.Mutex
	u  resultUsage
}

func (r *runUsage) count(_ context.Context, ev agentturn.Event) error {
	if e, ok := ev.(*agentturn.ResponseEnd); ok {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.u.ModelCalls++
		if u := e.Response.Usage; u != nil {
			r.u.InputTokens += u.InputTokens
			r.u.CachedTokens += u.InputTokensDetails.CachedTokens
			r.u.OutputTokens += u.OutputTokens
		}
	}
	return nil
}

func (r *runUsage) total() resultUsage {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.u
}

// runResult is what --result writes: the run's end as the record has it
// (reason, as endReason names it, cause, error, the calls left
// pending, and for a stop the provider made its refusal and details),
// the session it is recorded in, the status -p would have exited with,
// and the main agent's usage (a sub-agent's calls are its own
// session's).
type runResult struct {
	Session string `json:"session,omitempty"`
	Reason  string `json:"reason"`
	Cause   string `json:"cause,omitempty"`
	Error   string `json:"error,omitempty"`
	// Refusal is the text of the refused response's refusal parts, and
	// Incomplete its incomplete_details as the provider gave them
	// (anthropic.refusal_category among them), for a run refused or
	// cut.
	Refusal    string                           `json:"refusal,omitempty"`
	Incomplete *openresponses.IncompleteDetails `json:"incomplete,omitempty"`
	Pending    []resultCall                     `json:"pending"`
	Exit       int                              `json:"exit"`
	Usage      resultUsage                      `json:"usage"`
	// Snapshot names the entry that records the workspace's change
	// when the run ended (--snapshot), and StartSnapshot the one that
	// records the change already there when it started, for a tree
	// that was dirty; absent when none was recorded.
	Snapshot      *resultSnapshot `json:"snapshot,omitempty"`
	StartSnapshot *resultSnapshot `json:"start_snapshot,omitempty"`
	// CheckoutSnapshots name the entries that record the change of each
	// other git checkout the session follows that the run changed (a
	// worktree it made, a repository below the root), each by the path
	// the env entry gives it.
	CheckoutSnapshots []*resultSnapshot `json:"checkout_snapshots,omitempty"`
}

// resultSnapshot is a snapshot entry as --result names it: its ID in the
// session, the base its patch applies to, the patch's digest and size,
// or why it holds no patch.
type resultSnapshot struct {
	Path   string `json:"path,omitempty"`
	Entry  string `json:"entry"`
	Base   string `json:"base,omitempty"`
	Digest string `json:"digest,omitempty"`
	Size   int64  `json:"size"`
	Error  string `json:"error,omitempty"`
}

func resultSnapshotOf(w *agent.SnapshotWritten) *resultSnapshot {
	if w == nil {
		return nil
	}
	return &resultSnapshot{Path: w.Path, Entry: w.Entry, Base: w.Base, Digest: w.Digest, Size: w.Size, Error: w.Error}
}

type resultCall struct {
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Why       string `json:"why"`
}

type resultUsage struct {
	ModelCalls   int `json:"model_calls"`
	InputTokens  int `json:"input_tokens"`
	CachedTokens int `json:"cached_tokens"`
	OutputTokens int `json:"output_tokens"`
}

// writeResult writes --result's file, private to the user, as the rest
// of what dax writes about a session is.
func writeResult(path, session string, end *agentturn.RunEnd, usage resultUsage, snaps *agent.Snapshots) error {
	r := runResult{Session: session, Reason: endReason(end), Cause: string(end.Cause), Refusal: end.Refusal, Incomplete: end.Incomplete, Pending: []resultCall{}, Exit: exitStatus(end), Usage: usage}
	if snaps != nil {
		r.Snapshot, r.StartSnapshot = resultSnapshotOf(snaps.Final), resultSnapshotOf(snaps.Start)
		for _, w := range snaps.Checkouts {
			r.CheckoutSnapshots = append(r.CheckoutSnapshots, resultSnapshotOf(w))
		}
	}
	if end.Err != nil {
		r.Error = end.Err.Error()
	}
	for _, p := range end.Pending {
		if p.Call == nil {
			continue
		}
		r.Pending = append(r.Pending, resultCall{CallID: p.Call.CallID, Name: p.Call.Name, Arguments: p.Call.Arguments, Why: string(p.Reason)})
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("--result: %w", err)
	}
	return nil
}

// sessionIDOf is the ID of the session t records, "" when it says none.
func sessionIDOf(t agentturn.Control) string {
	if s, ok := t.(interface{ ID() string }); ok {
		return s.ID()
	}
	return ""
}
