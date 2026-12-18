package agents_test

import (
	"errors"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
)

// A job that failed returns its error as an error result; one that
// finished or stopped on a call nobody could approve is not one.
func TestALateResultIsAnErrorOnlyWhenTheWorkFailed(t *testing.T) {
	for _, tc := range []struct {
		name string
		res  agenttool.Result
		err  error
		want bool
		out  string
	}{
		{"finished", agenttool.Text("done"), nil, false, extension.LateFinished},
		{"failed", agenttool.Result{}, errors.New("turn limit"), true, extension.LateFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := agents.LateResult(extension.LateDetails{Kind: extension.LateSubAgent, Name: "task"}, time.Now(), tc.res, tc.err)
			if got.IsError != tc.want {
				t.Errorf("IsError = %v, want %v", got.IsError, tc.want)
			}
			if d, _ := extension.LateDetailsOf(&got); d.Outcome != tc.out {
				t.Errorf("outcome %v, want %v", d.Outcome, tc.out)
			}
		})
	}
}
