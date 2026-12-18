package extension

import "github.com/ChristopherDavenport/agenttool"

// Late outcomes: how a background job ended, as LateDetails.Outcome.
const (
	// LateFinished: the work ended with an answer.
	LateFinished = "finished"
	// LateFailed: the work ended with an error. The task itself is
	// completed (the error is its result, agenttool.RunAsTask); the
	// outcome is what the work says.
	LateFailed = "failed"
	// LateNeedsApproval: the work stopped on a call nobody could
	// approve; its output names what it waits on.
	LateNeedsApproval = "needs_approval"
)

// Late kinds: what ran, as LateDetails.Kind.
const (
	LateSubAgent    = "sub-agent"
	LatePeerMessage = "peer message"
)

// LateDetails is what a background job's late result carries beside its
// output, as the Details of the task's result: the facts dax used to
// write into a header on the answer itself. The output is the answer,
// raw; the session's frame for the late result words these when the
// result still has them (the process that ran the job lives), and
// leaves them out of the plain header after a restart.
type LateDetails struct {
	// Kind is LateSubAgent or LatePeerMessage.
	Kind string `json:"kind"`
	// Name is the sub-agent's tool name ("fork"), or for a peer message
	// the peer's.
	Name string `json:"name,omitempty"`
	// Peer and Conversation name the peer and its conversation of a
	// peer message.
	Peer         string `json:"peer,omitempty"`
	Conversation string `json:"conversation,omitempty"`
	// Outcome is LateFinished, LateFailed or LateNeedsApproval.
	Outcome    string `json:"outcome"`
	DurationMS int64  `json:"duration_ms"`
	// ForegroundHint says how to have a call that needed approval asked
	// ("run the fork in the foreground"); set with LateNeedsApproval.
	ForegroundHint string `json:"foreground_hint,omitempty"`
	// Note is a sentence of the job's own for the model, such as that a
	// peer kept nothing of the message.
	Note string `json:"note,omitempty"`
}

// LateDetailsOf is the LateDetails a result carries, if it carries
// one.
func LateDetailsOf(res *agenttool.Result) (LateDetails, bool) {
	if res == nil {
		return LateDetails{}, false
	}
	switch d := res.Details.(type) {
	case LateDetails:
		return d, true
	case *LateDetails:
		if d != nil {
			return *d, true
		}
	}
	return LateDetails{}, false
}
