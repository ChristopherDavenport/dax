package a2a_test

// What a configured agent says and makes while its task goes on, as events of
// the agent_send call (agentLink.hear).

import (
	"context"
	"encoding/json"
	"fmt"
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
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/a2aproject/a2a-go/a2a"
	"github.com/a2aproject/a2a-go/a2asrv"
	"github.com/a2aproject/a2a-go/a2asrv/eventqueue"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/extension"
)

// reporting is an agent that answers "so far" and holds its task, answers
// with each text it is sent, held still, and completes once the channel
// is closed.
type reporting chan string

// whole is an artifact of one text, told when it is whole.
func whole(at a2a.TaskInfoProvider, text string) *a2a.TaskArtifactUpdateEvent {
	ev := a2a.NewArtifactEvent(at, a2a.TextPart{Text: text})
	ev.LastChunk = true
	return ev
}

func (r reporting) Execute(ctx context.Context, reqCtx *a2asrv.RequestContext, q eventqueue.Queue) error {
	if err := q.Write(ctx, a2a.NewStatusUpdateEvent(reqCtx, a2a.TaskStateWorking, nil)); err != nil {
		return err
	}
	for text, ok := "so far", true; ok; {
		if err := q.Write(ctx, whole(reqCtx, text)); err != nil {
			return err
		}
		held := a2a.NewMessageForTask(a2a.MessageRoleAgent, reqCtx, a2a.TextPart{Text: "held"})
		held.SetMeta(fronta2a.MetaHeld, map[string]any{"tasks": float64(1)})
		if err := q.Write(ctx, a2a.NewStatusUpdateEvent(reqCtx, a2a.TaskStateWorking, held)); err != nil {
			return err
		}
		select {
		case text, ok = <-r:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	done := a2a.NewStatusUpdateEvent(reqCtx, a2a.TaskStateCompleted, nil)
	done.Final = true
	return q.Write(ctx, done)
}

func (reporting) Cancel(context.Context, *a2asrv.RequestContext, eventqueue.Queue) error { return nil }

// held is a session whose main agent has sent the configured agent
// "painter", a reporting one whose card has another name, a message and
// has its answer so far. finish completes the agent's task.
func held(t *testing.T) (ctx context.Context, sess *agent.Session, model *procScript, r reporting, finish func()) {
	t.Helper()
	r = make(reporting, 64)
	finish = sync.OnceFunc(func() { close(r) })
	up := serve(t, r) // its card's name is "Card Name"
	t.Cleanup(finish) // before the server closes, which waits for its requests

	model = &procScript{calls: [][2]string{{daxa2a.AgentSendTool, `{"agent":"painter","input":"go"}`}}}
	o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	o.Policy.User.Allow = append(o.Policy.User.Allow, "peer(painter)")
	o.Extensions = []extension.Extension{daxa2a.New(daxa2a.Options{Subagent: scriptedSub,
		Remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, CardTimeout: patience}), tasks.New()}
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	t.Cleanup(cancel)
	end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	if out := returnedIn(end); len(out) != 1 || !strings.Contains(out[0], handedBack) {
		t.Fatalf("outputs %q, want the message sent", out)
	}
	waitUntil(t, "the answer so far", func() bool { return strings.Contains(model.mainText(), firstSaid("so far")) })
	return ctx, sess, model, r, finish
}

// The card of a configured agent names it as it likes: the report names it by
// its configured name, and its task by the id agent_read takes.
func TestAnAgentsReportNamesItAsConfigured(t *testing.T) {
	t.Parallel()
	ctx, sess, model, r, finish := held(t)
	r <- "CHECK-OK"
	waitUntil(t, "the report to reach the main agent", func() bool { return len(model.reported()) > 0 })
	got := model.reported()[0]
	task := taskID.FindStringSubmatch(outputs(&agentturn.RunEnd{Items: openresponses.Items(sess.Agent().State().Transcript)})[0])[1]
	for _, want := range []string{`[Event from the agent "painter", task "`, `", at `, `; its task "` + task + `"]`, firstSaid("CHECK-OK")} {
		if !strings.Contains(got, want) {
			t.Errorf("the report lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Card Name") {
		t.Errorf("the report names the agent as its card does:\n%s", got)
	}
	finish()
	if err := sess.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
}

// A task's call passes on 32 reports, the answer so far among them, the last
// saying it is that and what shows the rest; the task's result names the
// artifacts of all.
func TestAnAgentsLaterAnswersAreNotReported(t *testing.T) {
	t.Parallel()
	// The answer so far is the call's first.
	const reports = 31
	ctx, sess, model, r, finish := held(t)
	answer := func(n int) string { return fmt.Sprintf("answer-%02d.", n) }
	for n := 1; n <= reports; n++ {
		// One at a time: the inbox holds only so many. Each is told once the next
		// is made.
		r <- answer(n)
		waitUntil(t, "report "+answer(n-1), func() bool { return len(model.reported()) >= n-1 })
	}
	r <- answer(reports + 1)
	r <- answer(reports + 2)
	finish()
	if err := sess.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	if err := sess.Agent().WaitForIdle(ctx); err != nil {
		t.Fatal(err)
	}
	got := model.reported()
	if len(got) != reports {
		t.Fatalf("%d reports, want %d", len(got), reports)
	}
	for i, text := range got {
		if !strings.Contains(text, answer(i+1)) {
			t.Errorf("report %d is not %s:\n%s", i+1, answer(i+1), text)
		}
		if last := strings.Contains(text, "the last you are told until you send to the task again: agent_read shows what it makes after this"); last != (i == reports-1) {
			t.Errorf("report %d says it is the last: %v", i+1, last)
		}
	}
	late := outputs(&agentturn.RunEnd{Items: came(sess.Agent().State().Transcript, 0)})
	// The last is in the result itself, the task having ended with it.
	if n := strings.Count(late[0], "in an a2a.artifact event; agent_read shows it."); n != reports+2 || !strings.Contains(late[0], answer(reports+2)) {
		t.Errorf("the result names %d artifacts, want %d and the last whole:\n%s", n, reports+2, late[0])
	}
}

// abrupt is an agent that, for each message, makes two artifacts once it is
// given a text, and ends in the same instant.
type abrupt chan string

func (r abrupt) Execute(ctx context.Context, reqCtx *a2asrv.RequestContext, q eventqueue.Queue) error {
	if err := q.Write(ctx, a2a.NewStatusUpdateEvent(reqCtx, a2a.TaskStateWorking, nil)); err != nil {
		return err
	}
	select {
	case text := <-r:
		done := a2a.NewStatusUpdateEvent(reqCtx, a2a.TaskStateCompleted, nil)
		done.Final = true
		for _, what := range []string{"FIRST-" + text, text} {
			if err := q.Write(ctx, whole(reqCtx, what)); err != nil {
				return err
			}
		}
		return q.Write(ctx, done)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (abrupt) Cancel(context.Context, *a2asrv.RequestContext, eventqueue.Queue) error { return nil }

// What an agent makes as its task ends reaches the model, whatever of it the loop
// learns first: what it made before its last as an event beside the result, which
// only names it, and its last in the result.
func TestWhatAnAgentMakesAsItEndsIsNotLost(t *testing.T) {
	t.Parallel()
	const times = 8
	r := make(abrupt)
	up := serve(t, r)
	send := [2]string{daxa2a.AgentSendTool, `{"agent":"painter","input":"go"}`}
	model := &chaining{}
	s := agentsSession{model: turnEnding{Streamer: model}, remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, rules: allowed("painter")}.open(t)
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	for n := range times {
		model.calls = append(model.calls, send)
		if _, err := agent.Drive(ctx, s, agent.Rules{}, openresponses.UserText("go")); err != nil {
			t.Fatal(err)
		}
		text := fmt.Sprintf("LAST-%d.", n)
		// At different moments of the poll loop's second.
		time.Sleep(time.Duration(n) * 130 * time.Millisecond)
		r <- text
		if err := s.Agent().WaitForTasks(ctx); err != nil {
			t.Fatal(err)
		}
		if err := s.Agent().WaitForIdle(ctx); err != nil {
			t.Fatal(err)
		}
		told, named, last := false, 0, ""
		for _, it := range s.Agent().State().Transcript {
			if ev, ok := agenttool.EventOf(it); ok && strings.Contains(string(ev.Data), "FIRST-"+text) {
				told = true
			}
			if o, ok := it.(*openresponses.FunctionCallOutput); ok && strings.Contains(o.Output.Text, "its text comes in an a2a.artifact event") {
				named++
				last = o.Output.Text
			}
		}
		// The first result may hold both: a2a-mcp leaves a text out once the
		// loop has fetched any.
		if !told || named < n || n > 0 && !strings.Contains(last, "| "+text) {
			t.Fatalf("time %d: told %v, %d results name an artifact without its text, the last result %q", n, told, named, last)
		}
	}
}

// A created peer's agent tells the peer and not the main conversation, and the
// peer's own task ends with its answer once the agent's has.
func TestAnAgentTellsTheLoopThatSentToIt(t *testing.T) {
	t.Parallel()
	r := make(reporting, 4)
	up := serve(t, r)
	finish := sync.OnceFunc(func() { close(r) })
	t.Cleanup(finish)
	model := &onceScript{calls: map[string][][2]string{
		"main": {
			{daxa2a.CreateTool, `{"name":"ay","description":"d","instructions":"You are ROLE-A.","agents":["painter"]}`},
			sendAgent("ay", "go"),
		},
		"A": {{daxa2a.AgentSendTool, `{"agent":"painter","input":"go"}`}},
	}}
	// told says whether the peer, or the main conversation, was sent an event
	// of the agent's with text in it.
	told := func(peer bool, text string) bool {
		model.mu.Lock()
		defer model.mu.Unlock()
		return slices.ContainsFunc(model.sent, func(sent string) bool {
			return strings.Contains(sent, `,"You are ROLE-A.`) == peer && strings.Contains(sent, `[Event from the agent \"painter\"`) && strings.Contains(sent, text)
		})
	}
	s := agentsSession{model: model, remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, rules: allowed("painter")}.open(t)
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	if _, err := agent.Drive(ctx, s, agent.Rules{}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the peer to be told", func() bool { return told(true, "so far") })
	r <- "PAINTED"
	eventually(t, "the peer to be told again", func() bool { return told(true, "PAINTED") })
	finish()
	if err := s.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	if told(false, "") {
		t.Error("the main conversation was told of the peer's agent")
	}
	if late := outputs(&agentturn.RunEnd{Items: came(s.Agent().State().Transcript, 0)}); len(late) != 2 || !strings.HasSuffix(late[1], "\n  | done") {
		t.Errorf("the peer's answer = %q", late)
	}
}

// What a task found again makes goes to the call it is resumed under.
func TestAResumedAgentsTaskReports(t *testing.T) {
	t.Parallel()
	r := make(reporting, 4)
	up := serve(t, r)
	finish := sync.OnceFunc(func() { close(r) })
	t.Cleanup(finish)
	a := agentsSession{
		model:   turnEnding{Streamer: &chaining{calls: [][2]string{{daxa2a.AgentSendTool, `{"agent":"painter","input":"go"}`}}}},
		remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, rules: allowed("painter"),
		store: agentsession.NewMemoryStore(), dir: t.TempDir(), udir: t.TempDir(),
	}
	first := a.open(t)
	if _, err := agent.Drive(t.Context(), first, agent.Rules{}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	id := first.ID()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := agent.Resume(t.Context(), a.options(t), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { again.Close() })
	// It is told of what is made once the agent's stream is taken up again:
	// until then the result has it.
	n := 0
	eventually(t, "a report", func() bool {
		if n++; n%50 == 1 {
			select {
			case r <- fmt.Sprintf("PAINTED-%d", n):
			default:
			}
		}
		return slices.ContainsFunc(again.Agent().State().Transcript, func(it openresponses.Item) bool {
			ev, ok := agenttool.EventOf(it)
			return ok && strings.Contains(string(ev.Data), "PAINTED-")
		})
	})
}

// busyMain is a main agent that sends to the agent painter and then stays in one
// request until free is closed.
type busyMain struct {
	free chan struct{}
	mu   sync.Mutex
	saw  string
}

func (m *busyMain) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	outs := callOutputs(req)
	if len(outs) == 0 {
		return scriptCall(req, sink, daxa2a.AgentSendTool, `{"agent":"painter","input":"go"}`)
	}
	b, err := json.Marshal(presented(req))
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.saw = string(b)
	m.mu.Unlock()
	select {
	case <-m.free:
	case <-ctx.Done():
		return ctx.Err()
	}
	return agentSays(req, sink, "done")
}

// More than the inbox holds, made while the agent is in one long request, the
// task over at once: the inbox drops some and nobody says so, and the result
// the model reads names every artifact and what shows it, which it does. The
// loop has heard of one before the rest are made: until then a2a-mcp leaves no
// text out of a result, and nothing is lost either way.
func TestWhatABusyAgentIsNotToldIsNamedInTheResult(t *testing.T) {
	t.Parallel()
	const pieces = 20
	r := make(reporting, 64)
	up := serve(t, r)
	finish := sync.OnceFunc(func() { close(r) })
	t.Cleanup(finish)
	model := &busyMain{free: make(chan struct{})}
	s := agentsSession{model: model, remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, rules: allowed("painter")}.open(t)
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	var heard atomic.Bool
	s.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		if q, ok := ev.(*agentturn.Queued); ok {
			if _, ok := agenttool.EventOf(q.Item); ok {
				heard.Store(true)
			}
		}
		return nil
	})
	go func() { _, _ = agent.Drive(ctx, s, agent.Rules{}, openresponses.UserText("go")) }()
	eventually(t, "the long request", func() bool { model.mu.Lock(); defer model.mu.Unlock(); return model.saw != "" })
	for n := range pieces {
		r <- fmt.Sprintf("piece-%02d.", n)
		if n == 0 {
			eventually(t, "the first artifact", heard.Load)
		}
	}
	finish()
	eventually(t, "the task to end", func() bool { return len(s.Agent().Tasks()) == 0 })
	close(model.free)
	if err := s.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Agent().WaitForIdle(ctx); err != nil {
		t.Fatal(err)
	}
	model.mu.Lock()
	saw := model.saw
	model.mu.Unlock()
	if n := strings.Count(saw, "piece-"); n >= pieces {
		t.Fatalf("the model was told %d pieces: the inbox dropped none, or the result has them all, and the test shows nothing", n)
	}
	named := map[string]bool{}
	for _, m := range regexp.MustCompile(`artifact \\"([^"\\]+)\\": its text comes in an a2a\.artifact event; agent_read shows it\.`).FindAllStringSubmatch(saw, -1) {
		named[m[1]] = true
	}
	// The answer so far is an artifact too, and the last is there whole.
	if last := fmt.Sprintf("  | piece-%02d.", pieces-1); len(named) != pieces || !strings.Contains(saw, last) {
		t.Errorf("the result the model reads names %d artifacts, want %d and the last whole: %s", len(named), pieces, saw)
	}
	tools := s.Agent().Config().ResolveTools(ctx)
	read := tools[slices.IndexFunc(tools, func(tl agenttool.Tool) bool { return tl.Name() == daxa2a.AgentReadTool })]
	at := taskID.FindStringSubmatch(callOutputs(openresponses.Request{Input: openresponses.Items(s.Agent().State().Transcript)})[0])[1]
	res, err := read.Execute(ctx, agenttool.Call{ID: "r", Args: []byte(`{"agent":"painter","task":"` + at + `"}`)})
	if err != nil {
		t.Fatal(err)
	}
	for n := range pieces {
		if piece := fmt.Sprintf("piece-%02d.", n); !strings.Contains(res.Output.Text, piece) {
			t.Errorf("agent_read does not show %s", piece)
		}
	}
	for id := range named {
		if !strings.Contains(res.Output.Text, id) {
			t.Errorf("agent_read does not show the artifact %s", id)
		}
	}
}
