package a2a_test

// Which call of a loop's a message to an agent it made is of, with more than one
// going on.

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/extension"
)

// Messages to one agent that are on their way at once, as those of a run that was cut
// and of the next may be, each begin work of their own that says which call wrote it.
func TestMessagesToOneAgentAtOnceAreEachOfTheirCall(t *testing.T) {
	t.Parallel()
	const n = 4
	var env extension.Env
	model := script(map[string][][2]string{"main": {made("scout", "A", "")}})
	sess, o, _ := rolesSession(t, model, func(o *agent.Options) {
		o.MaxSubagents = n
		o.Extensions = append(o.Extensions, extension.Extension{Name: "env", Kit: func(e extension.Env) ([]agentkit.Option, error) {
			env = e
			return nil, nil
		}})
	})
	answered(t, sess, agent.Rules{})
	send, ok := env.Tool(daxa2a.AgentSendTool)
	if !ok {
		t.Fatal("no agent_send")
	}
	var calls sync.WaitGroup
	for i := range n {
		calls.Go(func() {
			call := agenttool.Call{ID: fmt.Sprintf("call-%d", i), Args: json.RawMessage(sendAgent("scout", fmt.Sprintf("written by call-%d", i))[1])}
			if res, err := send.Execute(agenttool.WithCall(t.Context(), call), call); err != nil || res.IsError {
				t.Errorf("%s: %s, %v", call.ID, res.Output.Text, err)
			}
		})
	}
	calls.Wait()
	wrote, says := regexp.MustCompile(`written by (call-\d)`), regexp.MustCompile(`"call":"([^"]*)"`)
	waitUntil(t, "each message on the record of a conversation of its own", func() bool {
		of := map[string]string{}
		for _, s := range trailsOf(t, o.Store, sess.ID()).all[1:] {
			b, err := json.Marshal(s.Entries())
			if err != nil {
				t.Fatal(err)
			}
			if m := wrote.FindSubmatch(b); m != nil {
				of[string(m[1])] = "none"
				if by := says.FindSubmatch(b); by != nil {
					of[string(m[1])] = string(by[1])
				}
			}
		}
		if len(of) < n {
			return false
		}
		for msg, by := range of {
			if msg != by {
				t.Errorf("the message of %s says that %s wrote it", msg, by)
			}
		}
		return true
	})
}
