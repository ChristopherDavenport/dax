package agents

import (
	"errors"
	"strings"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
)

// LateResult is the result of a call's work that ran as a task, as the
// task returns it: the answer itself in the output, whole (the frame the
// model reads is the session's, which cuts it once), and the facts the
// model is told beside it as the result's [extension.LateDetails]: d is
// what the job knows (Kind, Name, Peer, Conversation, Note), and LateResult
// adds the outcome and how long it took since started. A job that ended in an error returns the error's text as its
// output; one that stopped on a call nobody could approve returns
// "[waiting on: ...]" naming the call. The task is completed in each
// case, as agenttool.RunAsTask makes a work error: Outcome says how the
// work ended. It is exported so that work of another tool's that runs as
// a task, a message of dax-a2a's peer_send say, ends in this shape, and a
// program's own may.
func LateResult(d extension.LateDetails, started time.Time, res agenttool.Result, err error) agenttool.Result {
	d.DurationMS = time.Since(started).Milliseconds()
	// Whatever engine ran the child, a child agent or a peer: the error
	// names what it waits on in one shape (agentturn.InputRequired).
	var ire agentturn.InputRequired
	switch {
	case errors.As(err, &ire):
		d.Outcome = extension.LateNeedsApproval
		var calls []string
		for _, p := range ire.PendingCalls() {
			if p.Name != "" {
				calls = append(calls, p.Name+" "+string(p.Args))
			}
		}
		res.Output = openresponses.FunctionCallOutputData{Text: "[waiting on: " + strings.Join(calls, "; ") + "]"}
	case err != nil:
		// The task's own cancel or the session's close: the task ends
		// cancelled, whatever this says.
		d.Outcome = extension.LateFailed
		res.Output = openresponses.FunctionCallOutputData{Text: err.Error()}
		res.IsError = true
	default:
		d.Outcome = extension.LateFinished
	}
	res.Details = d
	return res
}
