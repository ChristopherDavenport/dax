package agent

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	tasktools "github.com/ChristopherDavenport/agentturn/tools/tasks"
	"github.com/ChristopherDavenport/openresponses"
)

// TestTheTaskGuideTellsTheModelOfATaskItWasNotTold checks the wrap
// appends the task id and the task tools' guidance to a result that hands
// back a task and does not name it, after its text or its parts, and
// leaves every other result, and an error, as they are.
func TestTheTaskGuideTellsTheModelOfATaskItWasNotTold(t *testing.T) {
	t.Parallel()
	guide := tasktools.Started("The work of slow", "t-1")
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

// A task ID a remote server chose is quoted in the guidance, and a text
// that names it quoted is not told it again.
func TestTheTaskGuideQuotesARemotesID(t *testing.T) {
	t.Parallel()
	task := jobTask{id: hostileID, done: make(chan struct{})}
	run := func(said string) string {
		inner := agenttool.NewFunc("slow", "A slow tool.", nil, func(context.Context, agenttool.Call) (agenttool.Result, error) {
			r := agenttool.Text(said)
			r.Task = task
			return r, nil
		})
		got, err := withTaskGuide(inner).Execute(context.Background(), agenttool.Call{ID: "c1"})
		if err != nil {
			t.Fatal(err)
		}
		return got.Output.Text
	}
	got := run("under way")
	if want := "under way\n" + tasktools.Started("The work of slow", strconv.Quote(hostileID)); got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
	if strings.Count(got, "\n") != 1 {
		t.Errorf("the ID added a line: %q", got)
	}
	named := "its task " + strconv.Quote(hostileID) + " waits"
	if got := run(named); got != named {
		t.Errorf("text = %q, want it as it was", got)
	}
	// A very long ID is cut in the guidance.
	task.id = strings.Repeat("a", 1000)
	if got, want := run("under way"), "under way\n"+tasktools.Started("The work of slow", strings.Repeat("a", 256)); got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
}
