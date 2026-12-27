package agent

import (
	"context"
	"testing"

	"github.com/ChristopherDavenport/agentturn"
)

// What counts as the person's (extension.Env.PersonPrompts): what is under
// the person's trigger, and nothing that claims nobody.
func TestWhatCountsAsThePersons(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		by   agentturn.Trigger
		want uint64
	}{
		{"the person at the terminal", AtTerminal, 1},
		{"a caller that claims nobody", agentturn.Trigger{}, 0},
		{"a driver over the control", agentturn.Trigger{Kind: "control", Ref: "ci"}, 0},
		{"an event", agentturn.Trigger{Kind: agentturn.TriggerSourceEvent}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s Session
			s.heard(agentturn.ContextWithTrigger(context.Background(), tc.by))
			if got := s.prompts.Load(); got != tc.want {
				t.Errorf("prompts = %d, want %d", got, tc.want)
			}
		})
	}
}

// A command the person runs counts, though its output is queued under no
// trigger, as words that are not theirs.
func TestAUserCommandCountsAsThePersons(t *testing.T) {
	t.Parallel()
	s, err := New(t.Context(), options(t, &seeing{}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.RunUserCommand(t.Context(), "true"); err != nil {
		t.Fatal(err)
	}
	if got := s.prompts.Load(); got != 1 {
		t.Errorf("prompts = %d after a command of the person's, want 1", got)
	}
}
