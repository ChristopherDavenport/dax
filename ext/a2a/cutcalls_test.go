package a2a_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// Every cut call gets one output, after the whole of its response, and
// nothing else moves: an output put between a response's items would split it.
func TestEachCutCallOfAResponseGetsOneOutputAfterIt(t *testing.T) {
	t.Parallel()
	user := openresponses.UserText
	think := &openresponses.ReasoningItem{ID: "r"}
	call := func(id string) openresponses.Item {
		return &openresponses.FunctionCall{CallID: id, Name: "bash", Arguments: "{}"}
	}
	answer := openresponses.NewFunctionCallOutput("b", "ran")
	show := func(items []openresponses.Item) []string {
		var out []string
		for _, it := range items {
			switch v := it.(type) {
			case *openresponses.Message:
				out = append(out, "message "+v.Text())
			case *openresponses.FunctionCall:
				out = append(out, "call "+v.CallID)
			case *openresponses.FunctionCallOutput:
				out = append(out, "output "+v.CallID)
			default:
				out = append(out, fmt.Sprintf("%T", v))
			}
		}
		return out
	}
	for _, tc := range []struct {
		name  string
		items agentturn.Transcript
		added int // where the two outputs go
	}{
		{name: "the run was cut there", added: 6,
			items: agentturn.Transcript{user("go"), think, call("a"), call("b"), call("c"), answer}},
		{name: "another message follows", added: 6,
			items: agentturn.Transcript{user("go"), think, call("a"), call("b"), call("c"), answer, user("more")}},
		{name: "reasoning between the calls", added: 6,
			items: agentturn.Transcript{user("go"), call("a"), think, call("b"), call("c"), answer, user("more")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			want := slices.Insert(show(tc.items), tc.added, "output a", "output c")
			got := daxa2a.CutCalls(t.Context(), &agentsession.Session{}, tc.items, nil)
			if !slices.Equal(show(got), want) {
				t.Errorf("the conversation is %q, want %q", show(got), want)
			}
		})
	}
}
