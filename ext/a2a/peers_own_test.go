//go:build oldroute

package a2a_test

// A created peer's own task tools.

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// ownTask finds, in the background tool's output, the task it started.
var ownTask = regexp.MustCompile(`is running as task (\S+)\.`)

// A created peer is offered tasks, task_output and task_cancel beside
// the tools it was granted. Its tasks lists the command it started and
// not the main agent's mirrored task; the main agent's tasks lists the
// mirrored peer_send task and, as the peer's, its command; and the peer's
// task_cancel of its own task ends the conversation's held task, whose
// answer reaches the main agent as the late result. No call is asked
// about.
func TestACreatedPeerHasItsOwnTaskTools(t *testing.T) {
	taskTools := []string{"tasks", "task_output", "task_cancel"}
	for _, tc := range []struct {
		name, grant, command string
		granted              []string
	}{
		{"the default tools", ``, "sleep 33.5127", []string{"read", "write", "edit", "glob", "grep", "ls", "bash", "background"}},
		{"bash and background", `,"tools":["bash","background"]`, "sleep 34.6238", []string{"bash", "background"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := &heldScript{command: tc.command}
			var mu sync.Mutex
			var peerOuts []string
			model.peer = func(made int, users, outs []string) *[2]string {
				mu.Lock()
				if len(outs) > len(peerOuts) {
					peerOuts = slices.Clone(outs)
				}
				mu.Unlock()
				switch {
				case made == 1:
					return &[2]string{"tasks", `{}`}
				case made == 2 && strings.Contains(strings.Join(users, " "), "CANCEL-YOURS"):
					m := ownTask.FindStringSubmatch(strings.Join(outs, "\n"))
					if m == nil {
						return nil
					}
					return &[2]string{"task_cancel", `{"id":"` + m[1] + `"}`}
				}
				return nil
			}
			model.calls = [][2]string{
				{daxa2a.CreateTool, `{"name":"builder","description":"builds","instructions":"You are the ` + peerMarker + ` builder."` + tc.grant + `}`},
				{daxa2a.SendTool, `{"peer":"builder","input":"go"}`},
			}
			var questions atomic.Int32
			rules := agent.Rules{Reply: func(q agentturn.Question) agenttool.Answer {
				questions.Add(1)
				t.Logf("QUESTION put to the person: %q", q.Elicitation.Message)
				return agenttool.Answer{Action: agenttool.ActionAccept}
			}}
			sess := heldSession(t, model, agentsession.NewMemoryStore())
			ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
			defer cancel()
			end, err := agent.Drive(ctx, sess, rules, openresponses.UserText("go"))
			if err != nil || end.Reason != agentturn.ReasonDone {
				t.Fatalf("the run: %+v, %v", end, err)
			}
			for i, o := range outputs(end) {
				t.Logf("main, first run, output %d: %q", i, o)
			}
			heard(t, ctx, sess)
			model.mu.Lock()
			offered := slices.Clone(model.tools)
			model.mu.Unlock()
			t.Logf("the peer's first request offers: %v", offered)
			// The task tools and peer_send come with being a peer.
			want := append(append(slices.Clone(tc.granted), taskTools...), daxa2a.SendTool)
			got := slices.Clone(offered)
			slices.Sort(want)
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("the peer is offered %v, want its grant and the task tools %v", got, want)
			}
			if n := len(sess.Agent().Tasks()); n != 1 {
				t.Fatalf("the main agent holds %d tasks, want the call's", n)
			}

			model.add("tasks", `{}`)
			model.add(daxa2a.SendTool, `{"peer":"builder","input":"CANCEL-YOURS now"}`)
			end, err = agent.Drive(ctx, sess, rules, openresponses.UserText("look, then have it stop"))
			if err != nil || end.Reason != agentturn.ReasonDone {
				t.Fatalf("the second run: %+v, %v", end, err)
			}
			out := outputs(end)
			for i, o := range out {
				t.Logf("main, second run, output %d: %q", i, o)
			}
			if len(out) != 2 {
				t.Fatalf("the second run has %d outputs, want tasks' and peer_send's", len(out))
			}
			if !strings.Contains(out[0], daxa2a.SendTool) || !strings.Contains(lineOf(out[0], tc.command), "(started by the peer builder)") {
				t.Errorf("the main agent's tasks = %q, want its mirrored %s task and the peer's command as the peer's", out[0], daxa2a.SendTool)
			}
			if !strings.Contains(out[1], "delivered") {
				t.Errorf("the message to the working peer = %q, want it delivered", out[1])
			}
			if err := sess.Agent().WaitForTasks(ctx); err != nil {
				t.Fatal(err)
			}
			last := lastAnswer(sess)
			t.Logf("the main agent's last answer: %q", last)
			if !strings.Contains(last, "late result") {
				t.Errorf("the main agent's last answer = %q, want the late result of the peer's task", last)
			}
			gone := false
			for wait := time.Now().Add(5 * time.Second); time.Now().Before(wait); time.Sleep(50 * time.Millisecond) {
				if !running(tc.command) {
					gone = true
					break
				}
			}
			if !gone {
				t.Errorf("the peer's command still runs 5s after its own task_cancel")
			}
			mu.Lock()
			seen := slices.Clone(peerOuts)
			mu.Unlock()
			for i, o := range seen {
				t.Logf("peer, output %d: %q", i, o)
			}
			if len(seen) < 3 {
				t.Fatalf("the peer saw %d outputs, want background's, tasks' and task_cancel's", len(seen))
			}
			if !strings.Contains(seen[1], tc.command) || strings.Contains(seen[1], daxa2a.SendTool) {
				t.Errorf("the peer's tasks = %q, want its own command and nothing of the main agent's", seen[1])
			}
			model.mu.Lock()
			for i, s := range model.peerSaw {
				t.Logf("peer request %d read last user message: %q", i, s)
			}
			model.mu.Unlock()
			if n := questions.Load(); n != 0 {
				t.Errorf("%d questions were put to the person, want none: the task tools are allowed by dax-tasks' rule", n)
			}
		})
	}
}
