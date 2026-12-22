package dax

import (
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
)

// A question the editor cannot be asked is declined; one about a call is
// left to the permission path.
func TestAQuestionTheEditorCannotBeAskedIsDeclined(t *testing.T) {
	ans, ok := acpUnasked(agentturn.Question{Elicitation: agenttool.Elicitation{Message: "a tool asks: go?"}})
	if !ok || ans.Action != agenttool.ActionDecline || ans.By != "" {
		t.Errorf("a tool's question: %+v, %v; want a decline", ans, ok)
	}
	ans, ok = acpUnasked(agentturn.Question{Call: &agentturn.AskedCall{CallID: "c"}, Elicitation: agenttool.Elicitation{Message: "run it?"}})
	if ok {
		t.Errorf("a call's question was answered unasked: %+v", ans)
	}
}
