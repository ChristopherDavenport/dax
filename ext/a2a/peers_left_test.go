package a2a_test

// What a failed message to a peer says of the commands the peer left running.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// afterOutput is teamScript whose AAA peer, once it has read a call's
// output, does then instead of going on.
type afterOutput struct {
	*teamScript
	then func(ctx context.Context) error
}

func (m afterOutput) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if strings.Contains(fmt.Sprint(req.Instructions), "AAA-MARKER") {
		for _, it := range sentInput(req) {
			if _, ok := it.(*openresponses.FunctionCallOutput); ok {
				return m.then(ctx)
			}
		}
	}
	return m.teamScript.CreateStream(ctx, req, sink)
}

const leftNote = "A command it left running goes on until it is stopped or the session ends"

// TestAFailedMessageNamesTheCommandsLeftRunning, in the call and in the
// background.
func TestAFailedMessageNamesTheCommandsLeftRunning(t *testing.T) {
	for _, tc := range []struct {
		name, more, command string
	}{
		{"in the call", "", "sleep 43.1111"},
		{"in the background", `,"background":true`, "sleep 43.2222"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := &teamScript{}
			model.add("main", daxa2a.CreateTool, createPeer("helper", "AAA-MARKER", `,"tools":["background"]`))
			model.add("main", daxa2a.SendTool, `{"peer":"helper","input":"go"`+tc.more+`}`)
			model.add("AAA", "background", startCommand(tc.command))
			sess := teamSession(t, model, func(o *agent.Options) {
				o.Streamer = afterOutput{model, func(context.Context) error { return errors.New("the model is down") }}
			})
			drive(t, sess, "go")
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			if err := sess.Agent().WaitForTasks(ctx); err != nil {
				t.Fatal(err)
			}
			if !holds(sess, "the model is down") || !holds(sess, leftNote) {
				t.Errorf("the message's end does not name the command: %v", model.outputsOf("main"))
			}
		})
	}
}
