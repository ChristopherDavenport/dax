package agent

import (
	"errors"
	"sync/atomic"
	"testing"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentturn"
)

// A sub-agent's call is never let run because the session's engine is missing.
func TestASubAgentsCallNeedsTheEngine(t *testing.T) {
	t.Parallel()
	var none atomic.Pointer[agentpolicy.Engine]
	s := &Session{}
	if d, err := s.childPolicy("scout", &none, nil)(t.Context(), agentturn.ToolCallInfo{}); !errors.Is(err, errNoEngine) {
		t.Errorf("a call: %+v, %v; want errNoEngine", d, err)
	}
	if got, _, err := s.childRelease(&none, nil)(t.Context(), &agentturn.RunEnd{}, []agentturn.Answer{agentturn.Approve("c")}); !errors.Is(err, errNoEngine) {
		t.Errorf("an approval: %+v, %v; want errNoEngine", got, err)
	}
}
