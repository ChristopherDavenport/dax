package agents_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
)

// waiting is a child's error when it stopped on calls nobody could
// approve, and on a question that is no call.
type waiting struct{}

func (waiting) Error() string { return "input required" }

func (waiting) PendingCalls() []agentturn.WaitingCall {
	return []agentturn.WaitingCall{
		{ID: "c1", Name: "bash", Args: json.RawMessage(`{"command":"make"}`)},
		{ID: "m1"},
		{ID: "c2", Name: "write", Args: json.RawMessage(`{"path":"a"}`)},
	}
}

// A job that failed returns its error as an error result; one that
// finished or stopped on a call nobody could approve is not one.
func TestALateResultIsAnErrorOnlyWhenTheWorkFailed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		res  agenttool.Result
		err  error
		want bool
		out  string
		text string
	}{
		{"finished", agenttool.Text("done"), nil, false, extension.LateFinished, "done"},
		{"failed", agenttool.Result{}, errors.New("turn limit"), true, extension.LateFailed, "turn limit"},
		{"waits on a call", agenttool.Result{}, fmt.Errorf("the child: %w", waiting{}), false, extension.LateNeedsApproval,
			`[waiting on: bash {"command":"make"}; write {"path":"a"}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := agents.LateResult(extension.LateDetails{Kind: extension.LateSubAgent, Name: "task"}, time.Now(), tc.res, tc.err)
			if got.IsError != tc.want {
				t.Errorf("IsError = %v, want %v", got.IsError, tc.want)
			}
			if got.Output.Text != tc.text {
				t.Errorf("output %q, want %q", got.Output.Text, tc.text)
			}
			if d, _ := extension.LateDetailsOf(&got); d.Outcome != tc.out {
				t.Errorf("outcome %v, want %v", d.Outcome, tc.out)
			}
		})
	}
}
