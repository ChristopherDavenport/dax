package a2a_test

// Work at the agents a loop makes, sent with agent_send: whose it is, the
// approvals it needs, and its end by a cancel, a close and the session's.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
)

func sendAgent(name, input string) [2]string {
	return [2]string{daxa2a.AgentSendTool, agentCall(name, input, "")}
}

// callOf is the id of the call that returned what is given.
func callOf(t *testing.T, s *agent.Session, returned string) string {
	t.Helper()
	for _, it := range s.Agent().State().Transcript {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok && o.Output.Text == returned {
			return o.CallID
		}
	}
	t.Fatalf("no call returned %q", returned)
	return ""
}

// watched is a session over model, with what its hub holds.
func watched(t *testing.T, model openresponses.Streamer, edit func(*agent.Options)) (*agent.Session, *daxa2a.Watch, agent.Options) {
	t.Helper()
	w := &daxa2a.Watch{}
	o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub}.Watching(w))}
	if edit != nil {
		edit(&o)
	}
	s, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, w, o
}

// While work goes on in a context, a second message that names the context
// alone is refused as busy, and the work stays the first call's: its approval is
// asked under that call and its session is linked once. The refused one gives
// back its own hold alone.
func TestARefusedMessageDoesNotTakeOverTheWork(t *testing.T) {
	t.Parallel()
	model := &told{hold: make(chan struct{})}
	s, w, o := watched(t, model, nil)
	asked, _ := asks(t, s)
	beginMain(t, s, daxa2a.CreateTool, makes("scout", "S", ""))
	first := beginMain(t, s, daxa2a.AgentSendTool, agentCall("scout", `wait bash {"command":"touch x"}`, ""))
	eventually(t, "the work to begin", func() bool { return model.requests("S") > 0 })
	at := contextOf(t, first)
	second := beginMain(t, s, daxa2a.AgentSendTool, agentCall("scout", "and this", `,"context":"`+at+`"`))
	if strings.Contains(second, handedBack) || !strings.Contains(second, "refused") {
		t.Fatalf("the second message = %q, want it refused", second)
	}
	if n := w.Origins(); n != 1 {
		t.Fatalf("%d calls' contexts are held, want the first's", n)
	}
	close(model.hold)
	q := next(t, asked, "question")
	if want := callOf(t, s, first); q.CallID != want {
		t.Errorf("asked under the call %s, want the first's, %s", q.CallID, want)
	}
	if err := s.Reply(t.Context(), q.ID, agenttool.Answer{Action: agenttool.ActionAccept}); err != nil {
		t.Fatal(err)
	}
	if err := s.Agent().WaitForTasks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if out := lateOf(s, first); !strings.Contains(out, "S got ") || strings.Contains(out, "and this") {
		t.Errorf("the first message's answer = %q", out)
	}
	if _, err := os.Stat(filepath.Join(o.Dir, "x")); err != nil {
		t.Errorf("the call allowed did not run: %v", err)
	}
	if ids := spawnIDsOf(t, s); len(ids) != 1 || ids[0] != at {
		t.Errorf("the record links %q, want %s once", ids, at)
	}
	eventually(t, "every hold to be given back", func() bool { return w.Origins() == 0 })
}

// A message that names a working task joins its work; the answer comes once.
func TestAMessageToAMadeAgentsTaskJoinsIt(t *testing.T) {
	t.Parallel()
	model := &told{hold: make(chan struct{})}
	s, w, _ := watched(t, model, nil)
	beginMain(t, s, daxa2a.CreateTool, makes("scout", "S", ""))
	first := beginMain(t, s, daxa2a.AgentSendTool, agentCall("scout", "wait one", ""))
	eventually(t, "the work to begin", func() bool { return model.requests("S") > 0 })
	second := beginMain(t, s, daxa2a.AgentSendTool, agentCall("scout", "two", `,"task":"`+taskOf(t, first)+`"`))
	if !strings.Contains(second, "The answer comes with the task already running.") {
		t.Errorf("the second message = %q", second)
	}
	if n := len(s.Agent().Tasks()); n != 1 {
		t.Errorf("%d tasks, want the first's", n)
	}
	close(model.hold)
	if err := s.Agent().WaitForTasks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if out := lateOf(s, first); !strings.Contains(out, `"two"`) {
		t.Errorf("the answer = %q, want the second message read", out)
	}
	eventually(t, "every hold to be given back", func() bool { return w.Origins() == 0 })
}

// A message past the limit gives back what it took, and the context chosen for
// it is none of the loop's.
func TestAMessagePastTheLimitLeavesNothing(t *testing.T) {
	t.Parallel()
	model := &told{hold: make(chan struct{})}
	s, w, _ := watched(t, model, func(o *agent.Options) { o.MaxSubagents = 1 })
	beginMain(t, s, daxa2a.CreateTool, makes("scout", "S", ""))
	beginMain(t, s, daxa2a.CreateTool, makes("other", "O", ""))
	first := beginMain(t, s, daxa2a.AgentSendTool, agentCall("scout", "wait one", ""))
	if out := beginMain(t, s, daxa2a.AgentSendTool, agentCall("other", "two", "")); !strings.Contains(out, "1 messages to agents are being worked on") {
		t.Errorf("past the limit = %q", out)
	}
	if n := w.Origins(); n != 1 {
		t.Errorf("%d calls' contexts are held, want the first's", n)
	}
	// The agent it was for is not at work, so it can be closed.
	if out := beginMain(t, s, daxa2a.CloseTool, `{"name":"other"}`); !strings.Contains(out, "Closed the agent other.") {
		t.Errorf("closing it = %q", out)
	}
	close(model.hold)
	if err := s.Agent().WaitForTasks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, out := tellMain(t, s, daxa2a.AgentSendTool, agentCall("scout", "three", "")); !strings.Contains(out, "S heard") {
		t.Errorf("once there is room = %q; the first was %q", out, first)
	}
}

// A made agent's call is asked as the session's policy put it, naming the agent,
// and "always" is offered for it as a rule of this session; the answer is
// recorded in the agent's session as the person's, a refusal with its note.
func TestAMadeAgentsApproval(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		ans  agenttool.Answer
		ran  bool
		want string // the decision on the agent's record
	}{
		{"yes", agenttool.Answer{Action: agenttool.ActionAccept}, true, "proceed human"},
		{"no", agenttool.Answer{Action: agenttool.ActionDecline, Note: "not that file"}, false, "reject human"},
		{"put away", agenttool.Answer{Action: agenttool.ActionCancel}, false, "reject human"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _, o := watched(t, &told{}, nil)
			asked, _ := asks(t, s)
			beginMain(t, s, daxa2a.CreateTool, makes("scout", "S", ""))
			first := beginMain(t, s, daxa2a.AgentSendTool, agentCall("scout", `bash {"command":"touch x"}`, ""))
			q := next(t, asked, "question")
			if !strings.HasPrefix(q.Elicitation.Message, "the scout sub-agent asks: ") || q.Call == nil || q.Call.Name != "bash" || q.Call.Callee != "scout" {
				t.Errorf("asked %q about %+v", q.Elicitation.Message, q.Call)
			}
			if rule := s.QuestionOffer(t.Context(), q).Rule; rule == "" {
				t.Error("no rule is offered with it")
			}
			if err := s.Reply(t.Context(), q.ID, tc.ans); err != nil {
				t.Fatal(err)
			}
			if err := s.Agent().WaitForTasks(t.Context()); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(o.Dir, "x")); (err == nil) != tc.ran {
				t.Errorf("the call ran: %v, want %v", err == nil, tc.ran)
			}
			out := lateOf(s, first)
			if !strings.Contains(out, "S got ") || !strings.Contains(out, tc.ans.Note) {
				t.Errorf("the work ended with %q", out)
			}
			if got := decidedIn(t, s, o.Store, contextOf(t, first)); !slices.Contains(got, tc.want) {
				t.Errorf("the agent's decisions are %q, want %q", got, tc.want)
			}
		})
	}
}

// decidedIn is each decision on the record of the child of s that spawn names:
// its verdict and who decided.
func decidedIn(t *testing.T, s *agent.Session, store agentsession.Store, spawn string) (out []string) {
	t.Helper()
	sess, err := store.Open(t.Context(), agentsession.SpawnedSessionID(s.ID(), spawn))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range sess.Entries() {
		if d, ok := e.(*agentsession.DecisionEntry); ok {
			out = append(out, d.Verdict+" "+d.By)
		}
	}
	return out
}

// Under -p a made agent's call is refused at once, by policy and in no person's
// name.
func TestAMadeAgentsCallNobodyCanDecide(t *testing.T) {
	t.Parallel()
	s, _, o := watched(t, &told{}, func(o *agent.Options) { o.OneShot = true })
	beginMain(t, s, daxa2a.CreateTool, makes("scout", "S", ""))
	first, out := tellMain(t, s, daxa2a.AgentSendTool, agentCall("scout", `bash {"command":"touch x"}`, ""))
	if !strings.Contains(out, "nobody can be asked to allow this call, so it was not allowed: go on without it") {
		t.Errorf("the work ended with %q", out)
	}
	if got := decidedIn(t, s, o.Store, contextOf(t, first)); !slices.Contains(got, "reject policy") || slices.Contains(got, "reject human") {
		t.Errorf("the agent's decisions are %q, want a refusal by policy", got)
	}
}

// A create, a message to what it makes and a close, written in one response, run
// in that order.
func TestACreateAndAnAgentSendInOneResponse(t *testing.T) {
	t.Parallel()
	calls := [][2]string{createCall(makes("scout", "S", "")), sendAgent("scout", "one"), closeCall("scout")}
	all := modelFunc(func(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
		if roleMark.MatchString(req.Instructions) {
			return agentSays(req, sink, "S heard it")
		}
		if len(callOutputs(req)) > 0 {
			return agentSays(req, sink, "ok")
		}
		em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
		for _, c := range calls {
			fc, err := em.FunctionCall("", c[0])
			if err != nil {
				return err
			}
			if err := fc.Arguments(c[1]); err != nil {
				return err
			}
			if err := fc.Close(); err != nil {
				return err
			}
		}
		return em.Complete()
	})
	s, _, _ := watched(t, all, nil)
	end, err := agent.Drive(t.Context(), s, agent.Rules{}, openresponses.UserText("go"))
	if err != nil {
		t.Fatal(err)
	}
	out := returnedIn(end)
	// The close finds the agent at work, or done if it was that quick.
	if len(out) != 3 || !strings.Contains(out[0], "Made the agent scout") || !strings.Contains(out[1], `agent "scout"; task `) ||
		!strings.Contains(out[2], "still working") && !strings.Contains(out[2], "Closed the agent") {
		t.Errorf("outputs %q", out)
	}
	if err := s.Agent().WaitForTasks(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// agent_send to sender goes back over the task the agent works on, as an event
// of its caller's, and to nobody where nobody sent the message.
func TestAnAgentSendToSender(t *testing.T) {
	t.Parallel()
	model := &told{}
	s, _, _ := watched(t, model, nil)
	beginMain(t, s, daxa2a.CreateTool, makes("scout", "S", `,"tools":["agent_send"]`))
	_, out := tellMain(t, s, daxa2a.AgentSendTool, agentCall("scout", daxa2a.AgentSendTool+" "+agentCall("sender", "A-FINDING", ""), ""))
	if !strings.Contains(out, "S got Sent to whoever sent you your message.") {
		t.Errorf("the agent's answer = %q", out)
	}
	if !strings.Contains(out, "A-FINDING") {
		t.Errorf("what it told its sender is not in the result: %q", out)
	}
	for args, want := range map[string]string{
		agentCall("sender", "x", ""):                  "nobody is listening",
		agentCall("sender", "x", `,"task":"t"`):       "sender takes the message alone: leave out task",
		agentCall("sender", "x", `,"files":["a.go"]`): "sender takes the message alone: leave out files",
		`{"agent":"sender","input":""}`:               "input is empty",
	} {
		if out := beginMain(t, s, daxa2a.AgentSendTool, args); !strings.Contains(out, want) {
			t.Errorf("%s = %q, want %q", args, out, want)
		}
	}
}

// A file to a made agent is claimed as read claims it, and asks nothing more.
func TestAFileToAMadeAgent(t *testing.T) {
	t.Parallel()
	s, _, o := watched(t, &told{}, nil)
	for name, text := range map[string]string{"a.go": "package a\n", ".env": "KEY=1\n"} {
		if err := os.WriteFile(filepath.Join(o.Dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	beginMain(t, s, daxa2a.CreateTool, makes("scout", "S", ""))
	if _, out := tellMain(t, s, daxa2a.AgentSendTool, agentCall("scout", "look", `,"files":["a.go"]`)); !strings.Contains(out, "S heard") {
		t.Errorf("with a file = %q", out)
	}
	// The policy of read holds it: nobody says yes here.
	var why []string
	if _, err := agent.Drive(t.Context(), s, agent.Rules{Permit: func(_ *openresponses.FunctionCall, reason string) agent.PermitAnswer {
		why = append(why, reason)
		return agent.PermitAnswer{}
	}}, openresponses.UserText(daxa2a.AgentSendTool+" "+agentCall("scout", "look", `,"files":[".env"]`))); err != nil {
		t.Fatal(err)
	}
	if len(why) != 1 || strings.Contains(why[0], "peer_files") {
		t.Errorf("asked %q, want read's rule alone", why)
	}
}

// agent_close refuses an agent at work, and with drop_work cancels it; the name is
// free, and its contexts are none of the next one's.
func TestClosingAMadeAgentAtWork(t *testing.T) {
	t.Parallel()
	model := &told{hold: make(chan struct{})}
	s, w, _ := watched(t, model, func(o *agent.Options) {
		o.Policy.User.Allow = append(o.Policy.User.Allow, daxa2a.CloseTool)
	})
	beginMain(t, s, daxa2a.CreateTool, makes("scout", "S", ""))
	first := beginMain(t, s, daxa2a.AgentSendTool, agentCall("scout", "wait one", ""))
	if out := beginMain(t, s, daxa2a.CloseTool, `{"name":"scout"}`); !strings.Contains(out, "is still working") {
		t.Errorf("closing it at work = %q", out)
	}
	if out := beginMain(t, s, daxa2a.CloseTool, `{"name":"scout","drop_work":true}`); !strings.Contains(out, "Its work was cancelled") {
		t.Errorf("dropping its work = %q", out)
	}
	if err := s.Agent().WaitForTasks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := w.Origins(); n != 0 {
		t.Errorf("%d calls' contexts are held after the close", n)
	}
	if out := beginMain(t, s, daxa2a.AgentSendTool, agentCall("scout", "two", "")); !strings.Contains(out, `there is no agent "scout"`) {
		t.Errorf("a message to a closed agent = %q", out)
	}
	if out := beginMain(t, s, daxa2a.AgentsTool, `{}`); strings.Contains(out, "scout") {
		t.Errorf("agents still lists it: %q", out)
	}
	beginMain(t, s, daxa2a.CreateTool, makes("scout", "S", ""))
	if out := beginMain(t, s, daxa2a.AgentSendTool, agentCall("scout", "two", `,"context":"`+contextOf(t, first)+`"`)); !strings.Contains(out, "no such context or task of yours") {
		t.Errorf("the closed one's context at the new one = %q", out)
	}
}

// The session's close cancels a made agent's work, waits for its end, records it
// and tells the next session, which goes on in the context and finds no task
// lost.
//
// Serial: the close has three seconds, which load could use up.
func TestTheSessionsCloseEndsAMadeAgentsWork(t *testing.T) {
	store, dir, udir := agentsession.NewMemoryStore(), t.TempDir(), t.TempDir()
	model := &told{hold: make(chan struct{})}
	s, err := agent.New(t.Context(), peerOptions(model, store, dir, udir))
	if err != nil {
		t.Fatal(err)
	}
	beginMain(t, s, daxa2a.CreateTool, makes("scout", "S", ""))
	first := beginMain(t, s, daxa2a.AgentSendTool, agentCall("scout", "wait one", ""))
	eventually(t, "the work to begin", func() bool { return model.requests("S") > 0 })
	id, at := s.ID(), contextOf(t, first)
	start := time.Now()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("the close took %v", took)
	}
	asked := model.requests("S")
	sess, err := store.Open(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(sess.Entries())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "cancelled: session closed") {
		t.Error("the record does not say how the task ended")
	}
	close(model.hold)
	again, err := agent.Resume(t.Context(), peerOptions(model, store, dir, udir), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { again.Close() })
	_, out := tellMain(t, again, daxa2a.AgentSendTool, agentCall("scout", "two", `,"context":"`+at+`"`))
	if !strings.Contains(out, `S heard [`) || !strings.Contains(out, `"two"`) {
		t.Errorf("gone on with after the close = %q", out)
	}
	if n := model.requests("S") - asked; n != 1 {
		t.Errorf("the agent's model was asked %d times after the close, want the new message's", n)
	}
	read, err := json.Marshal(again.Agent().State().Transcript)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(read); !strings.Contains(got, "The task of the agent scout in the context") || !strings.Contains(got, "ended when the session closed") || strings.Contains(got, "lost") {
		t.Errorf("the resumed session was told %s", got)
	}
}

// Two levels of agents answer in well under the second one poll took before.
func TestTwoLevelsOfAgentsAnswerSoon(t *testing.T) {
	t.Parallel()
	s, _, _ := watched(t, &told{}, nil)
	beginMain(t, s, daxa2a.CreateTool, makes("ay", "A", `,"tools":["read","agent_create","agent_send"]`))
	_, ay := tellMain(t, s, daxa2a.AgentSendTool, agentCall("ay", daxa2a.CreateTool+" "+makes("bee", "B", `,"tools":["read"]`), ""))
	start := time.Now()
	_, out := tellMain(t, s, daxa2a.AgentSendTool, agentCall("ay", daxa2a.AgentSendTool+" "+agentCall("bee", "hello", ""), `,"context":"`+contextOf(t, ay)+`"`))
	t.Logf("took %v", time.Since(start))
	if !strings.Contains(out, `B heard ["hello"]`) {
		t.Errorf("the answer of two levels = %q", out)
	}
}

// An agent handed on is reached by its holder, one like the original of its own:
// the creator's conversation with the original is none of it.
func TestAnAgentHandedOnIsReached(t *testing.T) {
	t.Parallel()
	s, _, _ := watched(t, &told{}, nil)
	beginMain(t, s, daxa2a.CreateTool, makes("scout", "S", ""))
	_, own := tellMain(t, s, daxa2a.AgentSendTool, agentCall("scout", "the creator's", ""))
	beginMain(t, s, daxa2a.CreateTool, makes("ay", "A", `,"tools":["read","agent_send","agents"],"agents":["scout"]`))
	_, out := tellMain(t, s, daxa2a.AgentSendTool, agentCall("ay", daxa2a.AgentSendTool+" "+agentCall("scout", "the holder's", ""), ""))
	if !strings.Contains(out, `S heard ["the holder's"]`) {
		t.Errorf("the holder's agent answered %q", out)
	}
	_, out = tellMain(t, s, daxa2a.AgentSendTool, agentCall("ay", daxa2a.AgentSendTool+" "+agentCall("scout", "let me in", `,"context":"`+contextOf(t, own)+`"`), ""))
	if !strings.Contains(out, "no such context or task of yours") {
		t.Errorf("the creator's context, named by the holder = %q", out)
	}
	_, out = tellMain(t, s, daxa2a.AgentSendTool, agentCall("ay", daxa2a.AgentsTool+" {}", ""))
	if !strings.Contains(out, "scout") || strings.Contains(out, "agent \"ay\"\n") || strings.Contains(out, "model scripted") {
		t.Errorf("the holder's list = %q, want scout with nothing of what it was established with", out)
	}
}

// agents lists what a loop made: a built one with its model and tools, and after a
// resume one not built yet, which listing does not build.
func TestAgentsListsTheMadeOnes(t *testing.T) {
	t.Parallel()
	store, dir, udir := agentsession.NewMemoryStore(), t.TempDir(), t.TempDir()
	s, err := agent.New(t.Context(), peerOptions(&told{}, store, dir, udir))
	if err != nil {
		t.Fatal(err)
	}
	if out := beginMain(t, s, daxa2a.AgentsTool, `{}`); out != "There are no agents." {
		t.Errorf("with none = %q", out)
	}
	beginMain(t, s, daxa2a.CreateTool, makes("scout", "S", `,"tools":["read"]`))
	if out := beginMain(t, s, daxa2a.AgentsTool, `{}`); !strings.Contains(out, `agent "scout"`) || !strings.Contains(out, "model scripted; tools read") {
		t.Errorf("with one = %q", out)
	}
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := agent.Resume(t.Context(), peerOptions(&told{}, store, dir, udir), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { again.Close() })
	for range 2 {
		if out := beginMain(t, again, daxa2a.AgentsTool, `{}`); !strings.Contains(out, "model scripted; tools read") || !strings.Contains(out, "not started; a message to it does that") {
			t.Errorf("after a resume = %q", out)
		}
	}
}

// agent_cancel of a made agent's task ends what the agent had begun at an agent
// of its own.
func TestCancellingAMadeAgentEndsWhatItBegan(t *testing.T) {
	t.Parallel()
	model := &told{hold: make(chan struct{})}
	s, w, _ := watched(t, model, func(o *agent.Options) {
		o.Policy.User.Allow = append(o.Policy.User.Allow, daxa2a.AgentCancelTool)
	})
	beginMain(t, s, daxa2a.CreateTool, makes("ay", "A", `,"tools":["read","agent_create","agent_send"]`))
	_, ay := tellMain(t, s, daxa2a.AgentSendTool, agentCall("ay", daxa2a.CreateTool+" "+makes("bee", "B", `,"tools":["read"]`), ""))
	first := beginMain(t, s, daxa2a.AgentSendTool, agentCall("ay", daxa2a.AgentSendTool+" "+agentCall("bee", "wait here", ""), `,"context":"`+contextOf(t, ay)+`"`))
	eventually(t, "the inner work to begin", func() bool { return model.requests("B") > 0 })
	if n := len(w.Loops()); n != 2 {
		t.Fatalf("%d loops, want the main conversation's and ay's: %q", n, w.Loops())
	}
	if out := beginMain(t, s, daxa2a.AgentCancelTool, `{"agent":"ay","task":"`+taskOf(t, first)+`"}`); !strings.Contains(out, "The agent took the cancel") {
		t.Errorf("agent_cancel = %q", out)
	}
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	if err := s.Agent().WaitForTasks(ctx); err != nil {
		t.Fatalf("the cancelled work did not end: %v", err)
	}
	eventually(t, "the inner work to end", func() bool { return w.Origins() == 0 && len(w.Loops()) == 1 })
	if out := lateOf(s, first); !strings.Contains(out, " canceled; ") {
		t.Errorf("the cancelled work ended with %q", out)
	}
}
