package dax

import (
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
)

// A question the editor cannot be asked is declined; one about a call is
// left to the permission path.
func TestAQuestionTheEditorCannotBeAskedIsDeclined(t *testing.T) {
	t.Parallel()
	ans, ok := acpUnasked(agentturn.Question{Elicitation: agenttool.Elicitation{Message: "a tool asks: go?"}})
	if !ok || ans.Action != agenttool.ActionDecline || ans.By != "" {
		t.Errorf("a tool's question: %+v, %v; want a decline", ans, ok)
	}
	// A page to open is nobody's choice here: cancelled.
	ans, ok = acpUnasked(agentturn.Question{Elicitation: agenttool.Elicitation{Message: "open it", URL: "https://example.com/"}})
	if !ok || ans.Action != agenttool.ActionCancel || ans.By != agenttool.ByPolicy {
		t.Errorf("a page's question: %+v, %v; want a cancel", ans, ok)
	}
	ans, ok = acpUnasked(agentturn.Question{Call: &agentturn.AskedCall{CallID: "c"}, Elicitation: agenttool.Elicitation{Message: "run it?"}})
	if ok {
		t.Errorf("a call's question was answered unasked: %+v", ans)
	}
}
