package a2a_test

// What the end of a failed message to an agent says of the commands the agent
// left running.

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestAFailedMessageNamesTheCommandsLeftRunning(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{
		"main": {makesWith("helper", "A", "background"), sendAgent("helper", "go")},
		"A":    {startIn("sleep 43.1111")},
	})
	model.hook = func(_ context.Context, role, _ string, outs []string) error {
		if role == "A" && len(outs) > 0 {
			return errors.New("the model is down")
		}
		return nil
	}
	s, _, _ := rolesSession(t, model)
	out := answered(t, s, accepting(t))
	for _, want := range []string{"the model is down", "A command it left running goes on until it is stopped or the session ends"} {
		if !strings.Contains(out[1], want) {
			t.Errorf("the message's end lacks %q: %q", want, out[1])
		}
	}
}
