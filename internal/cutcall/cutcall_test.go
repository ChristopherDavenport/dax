package cutcall

import (
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/policy"
)

// A refusal the record gives no reason of is still read as one.
func TestARefusalWithNoReason(t *testing.T) {
	for _, refused := range []string{"", "  ", "Error: "} {
		out := Answer(agentturn.PendingCall{
			Call: &openresponses.FunctionCall{CallID: "c"}, Reason: agentturn.PendingRejected, Refused: refused,
		})
		want := "Error: this call was refused and did not run. " + policy.NoWorkAround
		if got := strings.TrimSpace(out.Output.Text); got != want || !openresponses.ItemIsError(out) || out.CallID != "c" {
			t.Errorf("Refused %q reads %q, want %q as an error", refused, got, want)
		}
	}
}
