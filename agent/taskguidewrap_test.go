package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/workspace-mcp/tools/taskguide"
)

// TestTheTaskGuideTellsTheModelOfATaskItWasNotTold checks the wrap
// appends the task id and taskguide's guidance to a result that hands
// back a task and does not name it, after its text or its parts, and
// leaves every other result, and an error, as they are.
func TestTheTaskGuideTellsTheModelOfATaskItWasNotTold(t *testing.T) {
	guide := taskguide.Started("The work of slow", "t-1")
	task := jobTask{id: "t-1", done: make(chan struct{})}
	withTask := func(r agenttool.Result) agenttool.Result { r.Task = task; return r }
	parts := func(texts ...string) agenttool.Result {
		var r agenttool.Result
		for _, s := range texts {
			r.Output.Parts = append(r.Output.Parts, &openresponses.InputText{Text: s})
		}
		return r
	}
	failed := errors.New("failed")
	for _, tc := range []struct {
		name      string
		res       agenttool.Result
		err       error
		text      string
		partTexts []string
	}{
		{name: "no task", res: agenttool.Text("done"), text: "done"},
		{name: "an error", res: withTask(agenttool.Text("under way")), err: failed, text: "under way"},
		{name: "a text without the id", res: withTask(agenttool.Text("slow is under way")), text: "slow is under way\n" + guide},
		{name: "a text naming the id", res: withTask(agenttool.Text("running as t-1")), text: "running as t-1"},
		{name: "no output", res: withTask(agenttool.Result{}), text: guide},
		{name: "parts without the id", res: withTask(parts("under way")), partTexts: []string{"under way", guide}},
		{name: "parts naming the id", res: withTask(parts("started", "task t-1")), partTexts: []string{"started", "task t-1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inner := agenttool.NewFunc("slow", "A slow tool.", nil, func(context.Context, agenttool.Call) (agenttool.Result, error) {
				return tc.res, tc.err
			})
			got, err := withTaskGuide(inner).Execute(context.Background(), agenttool.Call{ID: "c1"})
			if !errors.Is(err, tc.err) {
				t.Fatalf("err = %v, want %v", err, tc.err)
			}
			if got.Output.Text != tc.text {
				t.Errorf("text = %q, want %q", got.Output.Text, tc.text)
			}
			var gotParts []string
			for _, p := range got.Output.Parts {
				gotParts = append(gotParts, p.(*openresponses.InputText).Text)
			}
			if strings.Join(gotParts, "|") != strings.Join(tc.partTexts, "|") {
				t.Errorf("parts = %q, want %q", gotParts, tc.partTexts)
			}
		})
	}
	if withTaskGuide(nil) != nil {
		t.Error("withTaskGuide(nil) is not nil")
	}
}
