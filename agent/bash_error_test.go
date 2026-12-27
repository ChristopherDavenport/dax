package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
)

// bashOnce is a model that calls bash with command on the first prompt
// and says "noted" after it.
type bashOnce struct{ command string }

func (m *bashOnce) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	called := false
	for _, it := range sentInput(req) {
		if _, ok := it.(*openresponses.FunctionCall); ok {
			called = true
		}
	}
	if !called {
		call, err := em.FunctionCall("", "bash")
		if err != nil {
			return err
		}
		args, _ := json.Marshal(map[string]string{"command": m.command})
		if err := call.Arguments(string(args)); err != nil {
			return err
		}
		if err := call.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text("noted"); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// A bash command that exits non-zero is an error result: its output is
// recorded marked is_error and its entry failed, the text unchanged, and
// one that exits 0 is neither.
func TestABashCommandThatExitsNonZeroIsRecordedAsAnErrorResult(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		command, tail string
		failed        bool
	}{
		{"echo out; exit 3", "[exit 3]", true},
		{"echo out", "[exit 0]", false},
	} {
		o := options(t, &bashOnce{command: tc.command})
		s, err := New(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		if end, err := s.ag.Prompt(t.Context(), openresponses.UserText("run it")); err != nil || end.Reason != agentturn.ReasonDone {
			t.Fatalf("%s: run: %v, %v", tc.command, end, err)
		}
		id := s.ID()
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		var found bool
		for _, e := range record(t, o, id) {
			it, ok := e.(*agentsession.ItemEntry)
			if !ok {
				continue
			}
			out, ok := it.Item.(*openresponses.FunctionCallOutput)
			if !ok {
				continue
			}
			found = true
			if got := agentsession.IsErrorOf(out); got != tc.failed {
				t.Errorf("%s: is_error = %v, want %v", tc.command, got, tc.failed)
			}
			if it.Failed != tc.failed {
				t.Errorf("%s: entry failed = %v, want %v", tc.command, it.Failed, tc.failed)
			}
			if txt := out.Output.String(); !strings.HasPrefix(txt, "out\n") || !strings.HasSuffix(strings.TrimSpace(txt), tc.tail) {
				t.Errorf("%s: text = %q", tc.command, txt)
			}
		}
		if !found {
			t.Errorf("%s: no output on the record", tc.command)
		}
	}
}
