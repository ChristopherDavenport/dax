package agents

import (
	"encoding/json"
	"testing"
)

// A background fork's words in the note are the work it was given.
func TestTaskWords(t *testing.T) {
	for _, tc := range []struct{ tool, args, want string }{
		{ForkTool, `{"input":"find x","background":true}`, "find x"},
		{ForkTool, `not json`, ""},
		{"other", `{"input":"find x"}`, ""},
	} {
		if got := taskWords(tc.tool, json.RawMessage(tc.args)); got != tc.want {
			t.Errorf("taskWords(%s, %s) = %q, want %q", tc.tool, tc.args, got, tc.want)
		}
	}
}
