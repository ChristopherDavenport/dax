package taskguide

import (
	"strings"
	"testing"
)

// TestStartedSaysWhatTheModelNeeds checks the guidance names the work
// and the task, says the result arrives by itself, says not to poll, and
// names the task tools, which a real model needed in order not to poll.
func TestStartedSaysWhatTheModelNeeds(t *testing.T) {
	got := Started("Background process [3]", "task-abc")
	for _, want := range []string{
		"Background process [3] is running as task task-abc.",
		"comes to you by itself",
		"do not poll",
		OutputTool, WaitTool, CancelTool,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Started lacks %q:\n%s", want, got)
		}
	}
}

// TestDescriptionsSayResultsArrive checks every task tool says results
// arrive by themselves and not to call it in a loop.
func TestDescriptionsSayResultsArrive(t *testing.T) {
	for name, desc := range map[string]string{
		ListTool: ListDesc, OutputTool: OutputDesc, WaitTool: WaitDesc, CancelTool: CancelDesc,
	} {
		for _, want := range []string{"arrive by themselves", "Never call it in a loop"} {
			if !strings.Contains(desc, want) {
				t.Errorf("%s's description lacks %q", name, want)
			}
		}
	}
}
