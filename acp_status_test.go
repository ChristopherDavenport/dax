package dax

import (
	"testing"

	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/internal/acp"
)

// The status an editor is told of a tool call follows the output's own
// marker: an output marked as an error is failed even when its task
// completed, and an unmarked one is as it was.
func TestAnACPToolCallsStatusFollowsTheOutputsErrorMarker(t *testing.T) {
	t.Parallel()
	plain := openresponses.NewFunctionCallOutput("c", "done")
	bad := openresponses.MarkError(openresponses.NewFunctionCallOutput("c", "exited 3"))
	for _, tc := range []struct {
		name   string
		out    *openresponses.FunctionCallOutput
		failed bool
		want   string
	}{
		{"an ordinary output", plain, false, acp.StatusCompleted},
		{"an output marked as an error", bad, false, acp.StatusFailed},
		{"an output the record says failed", plain, true, acp.StatusFailed},
		{"a late output completed", openresponses.MarkLate(plain, openresponses.LateCompleted, "t1"), false, acp.StatusCompleted},
		{"a late output completed with an error", openresponses.MarkLate(bad, openresponses.LateCompleted, "t1"), false, acp.StatusFailed},
		{"a late output failed", openresponses.MarkLate(plain, openresponses.LateFailed, "t1"), false, acp.StatusFailed},
		{"an interim output", openresponses.MarkInterim(plain, "t1"), false, acp.StatusInProgress},
	} {
		if got := outputStatus(tc.out, tc.failed); got != tc.want {
			t.Errorf("%s: status %s, want %s", tc.name, got, tc.want)
		}
	}
}
