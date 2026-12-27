//go:build oldroute

package a2a_test

// Every message to a peer is a task: the call returns once the peer has it,
// and what the peer says arrives by itself.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/extension"
)

// settle waits for the session's tasks and the runs they start, and returns
// what each of its calls came to.
func settle(t *testing.T, sess *agent.Session) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := sess.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	if err := sess.Agent().WaitForIdle(ctx); err != nil {
		t.Fatal(err)
	}
	return outputs(&agentturn.RunEnd{Items: came(sess.Agent().State().Transcript, 0)})
}

// slowPeer is peer_create of a peer whose requests holding answers once
// released.
var slowPeer = [2]string{daxa2a.CreateTool, `{"name":"slow","description":"works slowly","instructions":"You are the ` + peerMarker + ` SLOW-PEER."}`}

func slowSend(conversation, input string) [2]string {
	return [2]string{daxa2a.SendTool, fmt.Sprintf(`{"peer":"slow","conversation":%q,"input":%q}`, conversation, input)}
}

// drivenPeers is a session over holding, its peer released when the test
// ends.
func drivenPeers(t *testing.T, calls ...[2]string) (*agent.Session, func(), *agentturn.RunEnd) {
	t.Helper()
	release := make(chan struct{})
	free := sync.OnceFunc(func() { close(release) })
	o := peerOptions(holding{release: release, peerScript: &peerScript{together: 1, calls: calls}}, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	o.Extensions = append(o.Extensions, tasks.New())
	o.Policy.User.Allow = append(o.Policy.User.Allow, "task_cancel")
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	t.Cleanup(free)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	end, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	return sess, free, end
}

// Ten messages sent at once with room for eight: eight are on their way and
// two are refused, whichever they are.
func TestMessagesSentAtOnceCannotAllFindRoom(t *testing.T) {
	calls := [][2]string{slowPeer}
	for i := range 10 {
		calls = append(calls, slowSend(fmt.Sprintf("c%d", i), "go"))
	}
	sess, free, end := drivenPeers(t, calls...)
	out := outputs(end)
	if len(out) != 11 {
		t.Fatalf("outputs %q", out)
	}
	sent, refused := 0, 0
	for _, o := range out[1:] {
		switch {
		case strings.Contains(o, " is running as task "):
			sent++
		case strings.Contains(o, "8 messages to peers are being worked on, the most there may be (max_subagents)"):
			refused++
		}
	}
	if sent != 8 || refused != 2 {
		t.Errorf("%d sent and %d refused, want 8 and 2: %q", sent, refused, out[1:])
	}
	free()
	settle(t, sess)
}

// A second message of one response to a conversation is delivered into the
// first's work.
func TestASecondMessageIsDeliveredIntoTheFirstsWork(t *testing.T) {
	sess, free, end := drivenPeers(t, slowPeer, slowSend("main", "one"), slowSend("main", "two"))
	out := outputs(end)
	if len(out) != 3 || !strings.Contains(out[1], " is running as task ") || !strings.Contains(out[2], "which is still working on its task") {
		t.Fatalf("outputs %q", out)
	}
	free()
	if got := settle(t, sess); !strings.Contains(got[1], "two") {
		t.Errorf("the first message's answer = %q, want the work to have read the second", got[1])
	}
}

// A message the peer refuses because its task has just ended there starts the
// next task; one it refuses while the task goes on is an error.
func TestAMessageAnEndingTaskRefuses(t *testing.T) {
	for _, tc := range []struct {
		name string
		ends time.Duration
		want string
	}{{"ending", 200 * time.Millisecond, "peer saw 2 user messages: [one | two]"}, {"working on", 0, "delivering to the working conversation main of builder"}} {
		t.Run(tc.name, func(t *testing.T) {
			w := &daxa2a.Watch{}
			model := &peerScript{calls: [][2]string{creating(), sendCall("builder", "one")}}
			o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
			o.Extensions = []extension.Extension{daxa2a.New(daxa2a.Options{Subagent: scriptedSub}.Watching(w)), coding.New(0)}
			sess, err := agent.New(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { sess.Close() })
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			if _, err := driven(t, ctx, sess, agent.Rules{}, openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			w.Ending("builder", "main", tc.ends)
			model.mu.Lock()
			model.calls = append(model.calls, sendCall("builder", "two"))
			model.mu.Unlock()
			end, err := driven(t, ctx, sess, agent.Rules{}, openresponses.UserText("again"))
			if err != nil {
				t.Fatal(err)
			}
			if out := outputs(end); len(out) != 1 || !strings.Contains(out[0], tc.want) {
				t.Errorf("the second message came to %q, want %q", out, tc.want)
			}
		})
	}
}

// staying sends the peer slow a message to the conversation the user's text
// names, and then, for "stay", holds its run open until it is interrupted.
type staying struct {
	holding
	held chan struct{}
	once *sync.Once
}

func (m staying) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	said, sent := "", false
	for _, it := range req.Input {
		switch it := it.(type) {
		case *openresponses.Message:
			// The session's note of what still runs is not the user's.
			if it.Role == openresponses.RoleUser && !strings.HasPrefix(it.Text(), "[") {
				said, sent = it.Text(), false
			}
		case *openresponses.FunctionCall:
			sent = true
		}
	}
	if strings.Contains(req.Instructions, peerMarker) || said == "create" {
		return m.holding.CreateStream(ctx, req, sink)
	}
	if !sent {
		send := slowSend(said, "go")
		return scriptCall(req, sink, send[0], send[1])
	}
	if said == "stay" {
		m.once.Do(func() {
			m.held <- struct{}{}
			<-ctx.Done()
		})
	}
	return agentSays(req, sink, "sent")
}

// one is the one task held.
func one(t *testing.T, held map[string]agenttool.Task) agenttool.Task {
	t.Helper()
	if len(held) != 1 {
		t.Fatalf("%d tasks held, want one", len(held))
	}
	for _, task := range held {
		return task
	}
	return nil
}

// An interrupt cancels the messages of the run it interrupts, and leaves an
// earlier run's going.
func TestAnInterruptCancelsItsRunsMessagesAlone(t *testing.T) {
	release := make(chan struct{})
	free := sync.OnceFunc(func() { close(release) })
	model := staying{holding: holding{release: release, peerScript: &peerScript{calls: [][2]string{slowPeer}}}, held: make(chan struct{}, 1), once: &sync.Once{}}
	o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	o.Streamer = model // it holds its run open itself
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	t.Cleanup(free)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for _, say := range []string{"create", "early"} {
		if _, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText(say)); err != nil {
			t.Fatal(err)
		}
	}
	early := sess.Agent().Tasks()
	first := one(t, early)
	done := make(chan *agentturn.RunEnd, 1)
	go func() {
		end, _ := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("stay"))
		done <- end
	}()
	<-model.held
	second := sess.Agent().Tasks()
	if len(second) != 2 {
		t.Fatalf("%d tasks after the second message", len(second))
	}
	sess.Abort()
	if end := <-done; end == nil || end.Reason != agentturn.ReasonAborted {
		t.Errorf("run ended %+v, want aborted", end)
	}
	for id, task := range second {
		if early[id] != nil {
			continue
		}
		select {
		case <-task.Done():
		case <-ctx.Done():
			t.Fatal("the interrupted run's message was not cancelled")
		}
		if st, err := task.State(ctx); err != nil || st.Status != agenttool.TaskCancelled {
			t.Errorf("the interrupted run's message: %+v, %v", st, err)
		}
	}
	select {
	case <-first.Done():
		t.Error("the earlier run's message was cancelled too")
	case <-time.After(300 * time.Millisecond):
	}
	free()
	if err := sess.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	if st, err := first.State(ctx); err != nil || st.Status != agenttool.TaskCompleted {
		t.Errorf("the earlier message: %+v, %v", st, err)
	}
}

// A message's task cancelled gives up its place.
func TestAMessagesTaskIsCancelled(t *testing.T) {
	release := make(chan struct{})
	free := sync.OnceFunc(func() { close(release) })
	script := &peerScript{calls: [][2]string{slowPeer, slowSend("one", "go"), slowSend("two", "go")}}
	model := holding{release: release, peerScript: script}
	o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	o.Streamer, o.MaxSubagents = model, 1 // it goes on without the answers
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	t.Cleanup(free)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	end, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("go"))
	if err != nil {
		t.Fatal(err)
	}
	if out := outputs(end); len(out) != 3 || !strings.Contains(out[2], "1 messages to peers are being worked on") {
		t.Fatalf("outputs %q, want the second refused", out)
	}
	held := one(t, sess.Agent().Tasks())
	if err := held.Cancel(ctx); err != nil {
		t.Fatal(err)
	}
	<-held.Done()
	if st, err := held.State(ctx); err != nil || st.Status != agenttool.TaskCancelled {
		t.Errorf("state %+v, %v, want cancelled", st, err)
	}
	settle(t, sess)
	// The place is free: the same message again is taken.
	script.mu.Lock()
	// The cancelled call's late result is an output too.
	script.calls = append(script.calls, slowSend("three", "go"), slowSend("three", "go"))
	script.mu.Unlock()
	end, err = agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("again"))
	if err != nil {
		t.Fatal(err)
	}
	if out := outputs(end); len(out) == 0 || !strings.Contains(out[0], " is running as task ") {
		t.Errorf("outputs %q, want the message sent", out)
	}
}

// A call that takes no tasks waits for the answer.
func TestACallWithNoTasksWaitsForTheAnswer(t *testing.T) {
	sess := newSession(t, &peerScript{calls: [][2]string{creating()}}, agentsession.NewMemoryStore())
	if _, err := agent.Drive(t.Context(), sess, agent.Rules{}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	tools := sess.Agent().Config().ResolveTools(t.Context())
	send := tools[slices.IndexFunc(tools, func(tl agenttool.Tool) bool { return tl.Name() == daxa2a.SendTool })]
	res, err := send.Execute(t.Context(), agenttool.Call{ID: "c1", Args: []byte(sendCall("builder", "go")[1])})
	if err != nil || res.Task != nil || !strings.Contains(res.Output.Text, "peer saw 1 user messages: [go]") {
		t.Errorf("result = %+v, %v, want the answer", res, err)
	}
}

// The record of a session of before a2a-mcp, with the conversation and the task
// of a configured peer on it, opens: the task is lost, in words that say what
// reaches the agent now.
func TestAnEarlierConfiguredPeersRecordOpens(t *testing.T) {
	up := serve(t, echoing{})
	store := agentsession.NewMemoryStore()
	dir, userDir := t.TempDir(), t.TempDir()
	options := func(model openresponses.Streamer) agent.Options {
		o := peerOptions(model, store, dir, userDir)
		o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub,
			Remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, CardTimeout: 5 * time.Second})}
		return o
	}
	first, err := agent.New(t.Context(), options(&peerScript{calls: [][2]string{creating()}}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Drive(t.Context(), first, agent.Rules{}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	rec := first.Recorder()
	if _, err := rec.Annotate(t.Context(), daxa2a.PeerNS+".conversation", map[string]string{"peer": "painter", "conversation": "main", "context": "c1", "url": up.URL}); err != nil {
		t.Fatal(err)
	}
	if _, err := rec.Annotate(t.Context(), daxa2a.TaskNS, daxa2a.PeerTask{Task: "t1", Peer: "painter", Conversation: "main"}); err != nil {
		t.Fatal(err)
	}
	id := first.ID()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := agent.Resume(t.Context(), options(&peerScript{calls: [][2]string{creating(), {daxa2a.ListTool, `{}`}}}), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { again.Close() })
	end, err := agent.Drive(t.Context(), again, agent.Rules{}, openresponses.UserText("who is there?"))
	if err != nil {
		t.Fatal(err)
	}
	if out := outputs(end); len(out) != 1 || !strings.Contains(out[0], "builder: created") || strings.Contains(out[0], "painter") {
		t.Errorf("peers = %q", out)
	}
	tools := again.Agent().Config().ResolveTools(t.Context())
	send := tools[slices.IndexFunc(tools, func(tl agenttool.Tool) bool { return tl.Name() == daxa2a.SendTool })]
	_, err = agenttool.ResumeTaskOf(t.Context(), send, agenttool.Background{ID: "t1"})
	if !errors.Is(err, agenttool.ErrTaskLost) || !strings.Contains(err.Error(), "painter is now an agent reached with agent_send") {
		t.Errorf("the task: %v", err)
	}
}
