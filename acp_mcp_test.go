package dax

import (
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
)

// A question the editor cannot be asked is declined, except an MCP
// server's, which is cancelled: nobody chose, as when no front answers.
func TestAnMCPQuestionTheEditorCannotBeAskedIsCancelledNotDeclined(t *testing.T) {
	for _, tc := range []struct {
		name    string
		q       agentturn.Question
		want    agenttool.Action
		by      string
		handled bool
	}{
		{"an MCP server's", agentturn.Question{Elicitation: agenttool.Elicitation{Message: `the MCP server "srv" asks: go?`}}, agenttool.ActionCancel, agenttool.ByPolicy, true},
		{"an MCP server's through a peer", agentturn.Question{Elicitation: agenttool.Elicitation{Message: `[the peer bee] the MCP server "srv" asks: go?`}}, agenttool.ActionCancel, agenttool.ByPolicy, true},
		{"a tool's", agentturn.Question{Elicitation: agenttool.Elicitation{Message: "a tool asks: go?"}}, agenttool.ActionDecline, "", true},
		{"a tool that only sounds like one", agentturn.Question{Elicitation: agenttool.Elicitation{Message: `a tool asks: the MCP server "srv" asks: go?`}}, agenttool.ActionDecline, "", true},
		{"a call's", agentturn.Question{Call: &agentturn.AskedCall{CallID: "c"}, Elicitation: agenttool.Elicitation{Message: "run it?"}}, "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ans, ok := acpUnasked(tc.q)
			if ok != tc.handled || ans.Action != tc.want || ans.By != tc.by {
				t.Errorf("acpUnasked = %+v, %v; want %s by %q, handled %v", ans, ok, tc.want, tc.by, tc.handled)
			}
		})
	}
}
