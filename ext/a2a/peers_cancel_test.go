package a2a_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
)

// Cancelling an agent ends the work of the agents it gave work to: the run of
// each ends, and the records say so. A
// command the cancelled agent left running in the workspace goes on.
func TestACancelEndsTheAgentsAgentAndNoCommand(t *testing.T) {
	t.Parallel()
	left, busy := filepath.Join(t.TempDir(), "left"), filepath.Join(t.TempDir(), "busy")
	run, _ := json.Marshal(map[string]string{"command": serving(busy)})
	model := script(map[string][][2]string{
		"main": {makesWith("ay", "A", "background", daxa2a.CreateTool, daxa2a.AgentSendTool, "bash"), sendAgent("ay", "go")},
		"A":    {startIn(serving(left)), makesWith("bee", "B", "bash"), sendAgent("bee", "go")},
		"B":    {{"bash", string(run)}},
	})
	s, o, _ := rolesSession(t, model, func(o *agent.Options) {
		o.Policy.User.Allow = append(o.Policy.User.Allow, "bash", daxa2a.AgentCancelTool)
	})
	sent := begun(t, s)[1]
	kept, stopped := pidIn(t, left), pidIn(t, busy)
	model.then(map[string][][2]string{"main": {{daxa2a.AgentCancelTool, `{"agent":"ay","task":"` + taskOf(t, sent) + `"}`}}})
	answered(t, s, agent.Rules{})
	waitUntil(t, "the second agent's command to end", func() bool { return syscall.Kill(stopped, 0) != nil })
	if err := syscall.Kill(kept, 0); err != nil {
		t.Errorf("the command the cancelled agent left running was stopped: %v", err)
	}
	// ay's session is the main conversation's child, and bee's is ay's.
	ay := madeBy(t, o.Store, s.ID())
	waitUntil(t, "the second agent's record to say its run was cut", func() bool {
		return slices.ContainsFunc(madeBy(t, o.Store, ay.Header().ID).Entries(), func(e agentsession.Entry) bool {
			r, ok := e.(*agentsession.RunEntry)
			return ok && r.Phase == agentsession.RunEnd && r.Reason == "interrupted" && r.Ref == "context canceled"
		})
	})
	// The first one's says what became of the work it gave.
	waitUntil(t, "the first agent's record to say its work was cancelled", func() bool {
		return slices.ContainsFunc(madeBy(t, o.Store, s.ID()).Entries(), func(e agentsession.Entry) bool {
			c, ok := e.(*agentsession.CustomEntry)
			return ok && strings.Contains(string(c.Data), `"cancelled: `)
		})
	})
}

// madeBy is the session of the agent the session parent made.
func madeBy(t *testing.T, store agentsession.Store, parent string) *agentsession.Session {
	t.Helper()
	sess, err := store.Open(t.Context(), parent)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range sess.Entries() {
		if l, ok := e.(*agentsession.LinkEntry); ok && l.SpawnID != "" {
			c, err := store.Open(t.Context(), agentsession.SpawnedSessionID(parent, l.SpawnID))
			if err != nil {
				t.Fatal(err)
			}
			return c
		}
	}
	t.Fatalf("%s made no agent", parent)
	return nil
}

// An agent that fails leaves nobody to read what its agents would answer, so
// their work ends with it too.
func TestAnAgentThatFailsEndsItsAgentsWork(t *testing.T) {
	t.Parallel()
	busy := filepath.Join(t.TempDir(), "busy")
	run, _ := json.Marshal(map[string]string{"command": serving(busy)})
	began := make(chan struct{})
	model := script(map[string][][2]string{
		"main": {makesWith("ay", "A", daxa2a.CreateTool, daxa2a.AgentSendTool, "bash"), sendAgent("ay", "go")},
		"A":    {makesWith("bee", "B", "bash"), sendAgent("bee", "go")},
		"B":    {{"bash", string(run)}},
	})
	model.hook = func(ctx context.Context, role, _ string, outs []string) error {
		if role != "A" || len(outs) < 2 {
			return nil
		}
		select {
		case <-began:
		case <-ctx.Done():
		}
		return errors.New("the model is gone")
	}
	s, _, _ := rolesSession(t, model, func(o *agent.Options) {
		// The agent goes on once its message is handed back.
		o.Streamer = model
		o.Policy.User.Allow = append(o.Policy.User.Allow, "bash")
	})
	begun(t, s)
	pid := pidIn(t, busy)
	close(began)
	waitUntil(t, "the second agent's command to end", func() bool { return syscall.Kill(pid, 0) != nil })
}

// The session's close cancels nothing at an agent the user configured, that a
// made agent sent work to either.
//
// Serial: a wrong cancel has 300 ms to come, which under load it might not do.
func TestACloseLeavesTheWorkAMadeAgentGaveAConfiguredOne(t *testing.T) {
	release := make(chan struct{})
	up := frontAgent(t, gated{release})
	t.Cleanup(func() { close(release) })
	model := script(map[string][][2]string{
		"main": {made("ay", "A", `,"tools":["read"],"agents":["painter"]`), sendAgent("ay", "go")},
		"A":    {sendAgent("painter", "paint")},
	})
	s, o, _ := rolesSession(t, model, func(o *agent.Options) {
		o.Policy.User.Allow = append(o.Policy.User.Allow, "peer(painter)")
		o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub, CardTimeout: patience,
			Remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}})}
	})
	begun(t, s)
	waitUntil(t, "the made agent to have handed the work over", func() bool {
		return up.sent() > 0 && slices.ContainsFunc(madeBy(t, o.Store, s.ID()).Entries(), func(e agentsession.Entry) bool {
			ie, ok := e.(*agentsession.ItemEntry)
			if !ok {
				return false
			}
			out, ok := ie.Item.(*openresponses.FunctionCallOutput)
			return ok && strings.Contains(out.Output.Text, `agent "painter"`)
		})
	})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if n := up.count("tasks/cancel"); n != 0 {
		t.Errorf("the close sent the configured agent %d cancels", n)
	}
}
