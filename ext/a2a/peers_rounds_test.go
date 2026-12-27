package a2a_test

// How many of an agent's calls one message has the person answer.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/agent"
)

// One message to an agent has the person answer as many of its calls as it makes:
// an agent that waits on a check, or edits many files, asks more often than any
// bound on rounds that a remote agent might be held to.
func TestOneMessageToACreatedPeerAnswersManyOfItsCalls(t *testing.T) {
	t.Parallel()
	const n = 24
	var calls [][2]string
	for i := range n {
		calls = append(calls, [2]string{"bash", fmt.Sprintf(`{"command":"touch f%d"}`, i)})
	}
	s, o, _ := rolesSession(t, script(map[string][][2]string{
		"main": {makesWith("worker", "W", "bash"), sendAgent("worker", "make the files")},
		"W":    calls,
	}))
	var asked atomic.Int32
	out := answered(t, s, agent.Rules{Reply: func(agentturn.Question) agenttool.Answer {
		asked.Add(1)
		return agenttool.Answer{Action: agenttool.ActionAccept}
	}})
	if len(out) != 2 || !strings.Contains(out[1], "W says:") {
		t.Errorf("the message read %q, want the agent's answer", out)
	}
	if asked.Load() != n {
		t.Errorf("the person was asked %d questions, want %d", asked.Load(), n)
	}
	for i := range n {
		if _, err := os.Stat(filepath.Join(o.Dir, fmt.Sprintf("f%d", i))); errors.Is(err, os.ErrNotExist) {
			t.Errorf("call %d did not run", i)
		}
	}
}
