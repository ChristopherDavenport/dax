package a2a_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"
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

// What the record holds to say behind the calls follows their outputs: also what
// it says of a call that was answered, which waited for the cut one, and of no
// call at all; and not again what the record already has as an item.
func TestWhatIsHeldBehindCutCallsFollowsTheirOutputs(t *testing.T) {
	t.Parallel()
	user := openresponses.UserText
	note := func(text string) openresponses.Item { return openresponses.DeveloperText(text) }
	call := func(id string) openresponses.Item {
		return &openresponses.FunctionCall{CallID: id, Name: "bash", Arguments: "{}"}
	}
	ran := openresponses.NewFunctionCallOutput("a", "ran")
	for _, tc := range []struct {
		name  string
		items agentturn.Transcript
		held  map[string]string // the call each note is about, by its text
		want  []string
	}{
		{name: "behind an answered call and a cut one, and behind none",
			items: agentturn.Transcript{user("go"), call("a"), call("b"), ran, user("more")},
			held:  map[string]string{"of a": "a", "of b": "b", "of none": ""},
			want:  []string{"go", "call a", "call b", "output a", "output b", "of a", "of b", "of none", "more"}},
		{name: "said already",
			items: agentturn.Transcript{user("go"), call("b"), note("of b"), user("more")},
			held:  map[string]string{"of b": "b"},
			want:  []string{"go", "call b", "output b", "of b", "more"}},
		{name: "every call answered",
			items: agentturn.Transcript{user("go"), call("a"), ran},
			held:  map[string]string{"of a": "a"},
			want:  []string{"go", "call a", "output a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			child, err := agentsession.NewMemoryStore().Create(t.Context(), agentsession.Header{})
			if err != nil {
				t.Fatal(err)
			}
			add := func(e agentsession.Entry) {
				if _, err := child.Append(e); err != nil {
					t.Fatal(err)
				}
			}
			for _, item := range tc.items {
				add(&agentsession.ItemEntry{Item: item})
			}
			var held session.HeldNotes
			for _, text := range slices.Sorted(maps.Keys(tc.held)) {
				b, err := json.Marshal(note(text))
				if err != nil {
					t.Fatal(err)
				}
				held.Notes = append(held.Notes, session.HeldNote{Item: b, CallID: tc.held[text]})
			}
			data, err := json.Marshal(held)
			if err != nil {
				t.Fatal(err)
			}
			add(&agentsession.CustomEntry{NS: session.HeldNotesNS, Data: data})
			var got []string
			for _, it := range daxa2a.CutCalls(t.Context(), child, tc.items, nil) {
				switch v := it.(type) {
				case *openresponses.Message:
					got = append(got, v.Text())
				case *openresponses.FunctionCall:
					got = append(got, "call "+v.CallID)
				case *openresponses.FunctionCallOutput:
					got = append(got, "output "+v.CallID)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("the conversation is %q, want %q", got, tc.want)
			}
		})
	}
}
