package a2a_test

// Every message to a peer is a task: the call returns once the peer has it,
// and what the peer says arrives by itself.

import (
	"context"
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
	"github.com/a2aproject/a2a-go/a2a"
	"github.com/a2aproject/a2a-go/a2asrv"
	"github.com/a2aproject/a2a-go/a2asrv/eventqueue"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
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

// later is a remote agent whose task works until release closes, and then
// says "painted".
type later struct{ release chan struct{} }

func (l later) Execute(ctx context.Context, reqCtx *a2asrv.RequestContext, q eventqueue.Queue) error {
	if err := q.Write(ctx, a2a.NewStatusUpdateEvent(reqCtx, a2a.TaskStateWorking, nil)); err != nil {
		return err
	}
	select {
	case <-l.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	ev := a2a.NewStatusUpdateEvent(reqCtx, a2a.TaskStateCompleted, a2a.NewMessageForTask(a2a.MessageRoleAgent, reqCtx, a2a.TextPart{Text: "painted"}))
	ev.Final = true
	return q.Write(ctx, ev)
}

func (later) Cancel(ctx context.Context, reqCtx *a2asrv.RequestContext, q eventqueue.Queue) error {
	ev := a2a.NewStatusUpdateEvent(reqCtx, a2a.TaskStateCanceled, nil)
	ev.Final = true
	return q.Write(ctx, ev)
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

// A message the peer refuses because its task is just ending starts the next
// task; one it refuses while it goes on working is an error.
func TestAMessageAnEndingTaskRefuses(t *testing.T) {
	for _, tc := range []struct {
		name string
		ends bool
		want string
	}{{"ending", true, "painted"}, {"working on", false, "the message was not delivered"}} {
		t.Run(tc.name, func(t *testing.T) {
			release := make(chan struct{})
			free := sync.OnceFunc(func() { close(release) })
			up := serve(t, later{release})
			t.Cleanup(free)
			send := func(input string) [2]string {
				return [2]string{daxa2a.SendTool, fmt.Sprintf(`{"peer":"painter","input":%q}`, input)}
			}
			model := &peerScript{calls: [][2]string{send("one"), send("two")}}
			o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
			o.Streamer = model // it goes on without the answers
			o.Policy.User.Allow = append(o.Policy.User.Allow, "peer(painter)")
			o.Extensions = []extension.Extension{daxa2a.New(daxa2a.Options{Subagent: scriptedSub,
				Remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, CardTimeout: 2 * time.Second})}
			sess, err := agent.New(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { sess.Close() })
			if tc.ends {
				time.AfterFunc(500*time.Millisecond, free)
			}
			startMain(t, sess, "go")
			free()
			if out := settle(t, sess); len(out) != 2 || !strings.Contains(out[0], "painted") || !strings.Contains(out[1], tc.want) {
				t.Errorf("the messages came to %q, want %q for the second", out, tc.want)
			}
		})
	}
}

// task_cancel ends a message's task, the peer's too, and its place is free.
func TestAMessagesTaskIsCancelled(t *testing.T) {
	agentSide, up := newStalling(t)
	send := func(conversation string) [2]string {
		return [2]string{daxa2a.SendTool, fmt.Sprintf(`{"peer":"painter","conversation":%q,"input":"go"}`, conversation)}
	}
	model := &peerScript{calls: [][2]string{send("one"), send("two")}}
	o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	o.Streamer = model // it goes on without the answers
	o.MaxSubagents = 1
	o.Policy.User.Allow = append(o.Policy.User.Allow, "peer(painter)")
	o.Extensions = []extension.Extension{tasks.New(), daxa2a.New(daxa2a.Options{Subagent: scriptedSub,
		Remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, CardTimeout: 2 * time.Second})}
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	end, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("go"))
	if err != nil {
		t.Fatal(err)
	}
	if out := outputs(end); len(out) != 2 || !strings.Contains(out[1], "1 messages to peers are being worked on") {
		t.Fatalf("outputs %q, want the second refused", out)
	}
	task := <-agentSide.started
	held := sess.Agent().Tasks()
	if len(held) != 1 {
		t.Fatalf("%d tasks held", len(held))
	}
	for _, h := range held {
		if err := h.Cancel(ctx); err != nil {
			t.Fatal(err)
		}
		<-h.Done()
		if st, err := h.State(ctx); err != nil || st.Status != agenttool.TaskCancelled {
			t.Errorf("state %+v, %v, want cancelled", st, err)
		}
	}
	select {
	case id := <-agentSide.cancelled:
		if id != task {
			t.Errorf("cancelled %s, want %s", id, task)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the peer saw no tasks/cancel")
	}
	settle(t, sess)
	// The place is free: the same message again is taken.
	model.mu.Lock()
	model.calls = append(model.calls, send("three"))
	model.mu.Unlock()
	end, err = agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("again"))
	if err != nil {
		t.Fatal(err)
	}
	if out := outputs(end); len(out) != 1 || !strings.Contains(out[0], " is running as task ") {
		t.Errorf("outputs %q, want the message sent", out)
	}
}

// interrupted sends the message a user's text names, and then, for "stay",
// holds its run open until it is interrupted.
type interrupted struct{ held chan struct{} }

func (m interrupted) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	in := sentInput(req)
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	said := ""
	for _, it := range in {
		// The session's note of what still runs is not the user's.
		if msg, ok := it.(*openresponses.Message); ok && msg.Role == openresponses.RoleUser && !strings.HasPrefix(msg.Text(), "[") {
			said = msg.Text()
		}
	}
	if _, ok := in[len(in)-1].(*openresponses.Message); ok {
		c, err := em.FunctionCall("", daxa2a.SendTool)
		if err != nil {
			return err
		}
		if err := c.Arguments(fmt.Sprintf(`{"peer":"painter","conversation":%q,"input":"go"}`, said)); err != nil {
			return err
		}
		if err := c.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	if said == "stay" {
		m.held <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	}
	if err := em.Item(openresponses.AssistantText("sent")); err != nil {
		return err
	}
	return em.Complete()
}

// An interrupt cancels the tasks of the run it interrupts, at the peer too,
// and leaves an earlier run's message going.
func TestAnInterruptCancelsItsRunsMessagesAlone(t *testing.T) {
	for _, rel := range []string{daxa2a.Subsession, daxa2a.Peer} {
		t.Run(rel, func(t *testing.T) {
			agentSide, up := newStalling(t)
			model := interrupted{held: make(chan struct{}, 1)}
			o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
			o.Streamer = model // it holds its run open itself
			o.Policy = &policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{"peer(painter)"}}}
			o.Extensions = []extension.Extension{daxa2a.New(daxa2a.Options{Subagent: scriptedSub,
				Remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL, Relation: rel}}, CardTimeout: 2 * time.Second})}
			sess, err := agent.New(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { sess.Close() })
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			if _, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("early")); err != nil {
				t.Fatal(err)
			}
			<-agentSide.started
			done := make(chan *agentturn.RunEnd, 1)
			go func() {
				end, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("stay"))
				if err != nil {
					t.Logf("the second run: %v", err)
				}
				done <- end
			}()
			second := <-agentSide.started
			<-model.held
			sess.Abort()
			if end := <-done; end == nil || end.Reason != agentturn.ReasonAborted {
				t.Errorf("run ended %+v, want aborted", end)
			}
			select {
			case id := <-agentSide.cancelled:
				if id != second {
					t.Errorf("cancelled %s, want the interrupted run's %s", id, second)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the peer saw no tasks/cancel")
			}
			select {
			case id := <-agentSide.cancelled:
				t.Errorf("the earlier run's task %s was cancelled too", id)
			case <-time.After(300 * time.Millisecond):
			}
			// The cancel is on the record as sent to the link of the
			// interrupted run's task, which did not answer the call, and
			// none to the earlier run's.
			waitUntil(t, "the record to say the cancel was sent", func() bool {
				cs := callees(t, sess)
				return len(cs) == 2 && slices.ContainsFunc(cs, func(c agentsession.CalleeLink) bool {
					return c.Task == string(second) && c.Rel == rel && c.Cancelled && !c.Answered
				}) && slices.ContainsFunc(cs, func(c agentsession.CalleeLink) bool {
					return c.Task != string(second) && c.Rel == rel && !c.Cancelled
				})
			})
			going := 0
			for _, task := range sess.Agent().Tasks() {
				select {
				case <-task.Done():
				default:
					going++
				}
			}
			if going != 1 {
				t.Errorf("%d tasks still working, want the earlier run's", going)
			}
		})
	}
}

// A configured peer's work is found again after a restart, and its late
// result says whose it was.
func TestAMessageToAConfiguredPeerIsFoundAfterARestart(t *testing.T) {
	agentSide := later{release: make(chan struct{})}
	up := serve(t, agentSide)
	store := agentsession.NewMemoryStore()
	dir, userDir := t.TempDir(), t.TempDir()
	options := func(model openresponses.Streamer) agent.Options {
		o := peerOptions(model, store, dir, userDir)
		o.Policy = &policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{"peer(painter)"}}}
		o.Extensions = []extension.Extension{daxa2a.New(daxa2a.Options{Subagent: scriptedSub,
			Remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, CardTimeout: 2 * time.Second})}
		return o
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	send := [2]string{daxa2a.SendTool, `{"peer":"painter","input":"go"}`}
	first, err := agent.New(t.Context(), options(&peerScript{calls: [][2]string{send}}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Drive(ctx, first, agent.Rules{}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	id := first.ID()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	model := &mainSaw{peerScript: &peerScript{calls: [][2]string{send}}}
	resumed, err := agent.Resume(t.Context(), options(model), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resumed.Close() })
	close(agentSide.release)
	if _, err := agent.Drive(ctx, resumed, agent.Rules{}, openresponses.UserText("go on")); err != nil {
		t.Fatal(err)
	}
	if out := settle(t, resumed); len(out) != 1 || !strings.Contains(out[0], "painted") {
		t.Fatalf("outputs %q, want the peer's answer", out)
	}
	if !model.has("It was a message to the peer painter, conversation main, and it finished after ") {
		t.Errorf("the late result does not say whose it was: %q", model.said())
	}
}

// mainSaw is peerScript, keeping the user messages of its requests.
type mainSaw struct {
	*peerScript
	mu  sync.Mutex
	saw []string
}

func (m *mainSaw) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	m.mu.Lock()
	for _, it := range presented(req) {
		if msg, ok := it.(*openresponses.Message); ok && msg.Role == openresponses.RoleUser {
			m.saw = append(m.saw, msg.Text())
		}
	}
	m.mu.Unlock()
	return m.peerScript.CreateStream(ctx, req, sink)
}

func (m *mainSaw) said() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.saw...)
}

func (m *mainSaw) has(s string) bool {
	for _, u := range m.said() {
		if strings.Contains(u, s) {
			return true
		}
	}
	return false
}

// A conversation that keeps no tasks waits for the answer in the call.
func TestACallWithNoTasksWaitsForTheAnswer(t *testing.T) {
	up := serve(t, echoing{})
	sess, _ := open(t, []daxa2a.Remote{{Name: "painter", URL: up.URL}}, []string{"peer(painter)"}, "")
	for _, tool := range sess.Agent().Config().ResolveTools(t.Context()) {
		if tool.Name() != daxa2a.SendTool {
			continue
		}
		res, err := tool.Execute(t.Context(), agenttool.Call{ID: "c1", Args: []byte(`{"peer":"painter","input":"go"}`)})
		if err != nil || res.Task != nil || res.Output.Text != "echo: go" {
			t.Errorf("result = %+v, %v, want the answer", res, err)
		}
		return
	}
	t.Fatal("no peer_send")
}

// mixes asks for a colour, and with the reply says something at once and
// paints once release closes.
type mixes struct{ release chan struct{} }

func (m mixes) Execute(ctx context.Context, reqCtx *a2asrv.RequestContext, q eventqueue.Queue) error {
	say := func(state a2a.TaskState, text string) error {
		var msg *a2a.Message
		if text != "" {
			msg = a2a.NewMessageForTask(a2a.MessageRoleAgent, reqCtx, a2a.TextPart{Text: text})
		}
		ev := a2a.NewStatusUpdateEvent(reqCtx, state, msg)
		ev.Final = state != a2a.TaskStateWorking
		return q.Write(ctx, ev)
	}
	if reqCtx.StoredTask == nil {
		return say(a2a.TaskStateInputRequired, "which colour?")
	}
	if err := q.Write(ctx, a2a.NewArtifactEvent(reqCtx, a2a.TextPart{Text: "mixing"})); err != nil {
		return err
	}
	select {
	case <-m.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	return say(a2a.TaskStateCompleted, "painted")
}

func (mixes) Cancel(context.Context, *a2asrv.RequestContext, eventqueue.Queue) error { return nil }

// What the peer had already said when its task was handed back is in the
// call's output, after dax's words for the message.
func TestAReplysCallKeepsWhatTheTaskAlreadySaid(t *testing.T) {
	agentSide := mixes{release: make(chan struct{})}
	up := serve(t, agentSide)
	free := sync.OnceFunc(func() { close(agentSide.release) })
	send := func(input string) [2]string {
		return [2]string{daxa2a.SendTool, fmt.Sprintf(`{"peer":"painter","input":%q}`, input)}
	}
	o := peerOptions(&peerScript{calls: [][2]string{send("paint"), send("blue")}}, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	o.Policy = &policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{"peer(painter)"}}}
	o.Extensions = []extension.Extension{daxa2a.New(daxa2a.Options{Subagent: scriptedSub,
		Remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, CardTimeout: 2 * time.Second})}
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	t.Cleanup(free)
	startMain(t, sess, "go")
	// The calls' own outputs, their late results left out.
	sent := func() (out []string) {
		for _, it := range sess.Agent().State().Transcript {
			if o, ok := it.(*openresponses.FunctionCallOutput); ok {
				if _, late := openresponses.ItemLate(o); !late {
					out = append(out, o.Output.Text)
				}
			}
		}
		return out
	}
	waitUntil(t, "the reply", func() bool { return len(sent()) == 2 })
	reply := sent()[1]
	if !strings.HasPrefix(reply, "The message to the peer painter, conversation main is running as task ") ||
		!strings.HasSuffix(reply, "delivered into the work.\n\nmixing") || strings.Contains(reply, "which colour?") {
		t.Errorf("the reply's call = %q, want the words of the message and then what the peer had said", reply)
	}
	free()
	if got := settle(t, sess); len(got) != 2 || !strings.Contains(got[0], "which colour?") || !strings.Contains(got[1], "painted") {
		t.Errorf("the answers = %q", got)
	}
}
