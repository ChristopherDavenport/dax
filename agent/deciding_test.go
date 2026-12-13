package agent

import (
	"context"
	"testing"

	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/executor"
)

// The session decides a call under a context marked with that call
// (extension.DecidingCall), so every reading of its claim, the policy's
// and the hooks', is of the same call however long apart they are.
func TestTheSessionMarksTheCallItDecides(t *testing.T) {
	var got string
	var marked bool
	s := &Session{set: &executor.Set{}}
	cfg := s.withPinnedFacts(agentturn.Config{BeforeToolCall: func(ctx context.Context, _ agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
		got, marked = extension.DecidingCall(ctx)
		return nil, nil
	}})
	info := agentturn.ToolCallInfo{RunID: "r1", Turn: 3, Call: &openresponses.FunctionCall{Name: "box_fetch", CallID: "c1"}}
	if _, err := cfg.BeforeToolCall(context.Background(), info); err != nil {
		t.Fatal(err)
	}
	if want := "r1\x003\x00c1"; !marked || got != want {
		t.Errorf("the decision's call = %q, %t; want %q", got, marked, want)
	}
}
