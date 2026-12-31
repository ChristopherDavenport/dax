// Package cutcall is what a model reads of a call that will never get a
// real answer: the main agent's on a resume (package agent), and a made
// agent's when its conversation goes on (ext/a2a). Each text says what the
// loop's PendingReason says and no more.
package cutcall

import (
	"strings"

	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/policy"
)

const (
	// Aborted is a call cut off in flight, which may have taken effect. A command
	// of a dax that was killed runs on, and may write later.
	Aborted = "Error: this call was cut off while it was running; it may have taken effect, and a command it started may still be running."
	// Denied is a deferred call that never ran.
	Denied = "Error: the user denied this call. " + policy.NoWorkAround
	// Unknown is a call the record says nothing about, which nobody can
	// account for.
	Unknown = "Error: an earlier run left this call unanswered; whether it ran is not recorded."
	// NeverRan is a call that did not reach its tool.
	NeverRan = "Error: this call was cut off before it reached its tool; it did not run."
	// Held is a call that was held after its dispatch.
	Held = "Error: this call was waiting for approval when the session stopped, and may have run before it was held; it will not run again."
	// Waiting is a made agent's call that a person had yet to approve: it
	// never ran, and the question went with the dax that held it.
	Waiting = "Error: this call was waiting for approval when dax stopped, so it did not run. Call it again if it is still needed."
	// refused begins a call that was refused and whose output the stop left
	// unwritten; what the record says of the refusal follows it.
	refused = "Error: this call was refused and did not run"
)

// Answer is the output the model is given for p: a call whose tool returned
// before a stop is owed what it returned (#162), and every other call what
// is known of it.
func Answer(p agentturn.PendingCall) *openresponses.FunctionCallOutput {
	if p.Reason == agentturn.PendingReturned && p.Ran != nil {
		out := *p.Ran
		out.CallID = p.Call.CallID
		return &out
	}
	if p.Reason == agentturn.PendingRejected {
		return openresponses.MarkError(openresponses.NewFunctionCallOutput(p.Call.CallID, rejected(p.Refused)))
	}
	return openresponses.NewFunctionCallOutput(p.Call.CallID, text(p))
}

// text is what the model is told about an unanswered call.
func text(p agentturn.PendingCall) string {
	switch p.Reason {
	case agentturn.PendingDeferred:
		if p.Dispatched {
			return Held
		}
		return Denied
	case agentturn.PendingAborted, agentturn.PendingAnswered:
		return Aborted
	case agentturn.PendingUndispatched:
		return NeverRan
	}
	return Unknown
}

// rejected is the output of a refused call. The record's words are a rule's
// ("denied by bash") or all a person's refusal had the model read, which
// begins as an error does.
func rejected(record string) string {
	why := strings.TrimSpace(record)
	why = strings.TrimSpace(strings.TrimPrefix(why, "Error:"))
	if why == "" {
		return refused + ". " + policy.NoWorkAround
	}
	return refused + ": " + why
}
