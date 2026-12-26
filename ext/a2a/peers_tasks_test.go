package a2a_test

// A created peer's background work.
// The peer's A2A task is held for it, the main agent holds a task that
// mirrors it, the mirrored task can be cancelled, and a message to the
// working conversation is delivered into it.

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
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
	"github.com/ChristopherDavenport/dax/ext/tasks"
)

// heldTask finds, in a peer_send output, the task the call handed back.
var heldTask = regexp.MustCompile(`is running as task ([A-Za-z0-9_:-]+)\.`)

// heldScript is the model of both sides. The main agent makes calls, one
// a request, in order, and answers anything else with "caller saw: " and
// what it read last; "$TASK" in a call's arguments is the task the last
// peer_send output named. The peer starts command in the background,
// ends its turn, and answers the command's late result with its last
// word; any answer after the start says PINEAPPLE when a user message
// it sees does, and how many user messages it sees.
type heldScript struct {
	command string

	mu      sync.Mutex
	calls   [][2]string
	mainSaw []string
	peerSaw []string
	tools   []string
	// mainReqs is each main request's input, a line an item.
	mainReqs []string
	// peer, when set, decides the peer's next call from how many calls
	// it has made, the user messages and the outputs it sees; nil from
	// it leaves the default below.
	peer func(made int, users, outs []string) *[2]string
	// peerOuts is the outputs the peer's last request saw.
	peerOuts []string
}

func (s *heldScript) add(name, args string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, [2]string{name, args})
}

func (s *heldScript) sawLate() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.peerSaw {
		if strings.Contains(p, "late result") {
			return true
		}
	}
	return false
}

func (s *heldScript) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	call := func(name, args string) error {
		c, err := em.FunctionCall("", name)
		if err != nil {
			return err
		}
		if err := c.Arguments(args); err != nil {
			return err
		}
		if err := c.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	say := func(text string) error {
		msg, err := em.Message(openresponses.PhaseFinalAnswer)
		if err != nil {
			return err
		}
		if err := msg.Text(text); err != nil {
			return err
		}
		if err := msg.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	made, last, task := 0, "", ""
	var users, outs, lines []string
	for _, it := range presented(req) {
		switch v := it.(type) {
		case *openresponses.Message:
			lines = append(lines, fmt.Sprintf("%s: %s", v.Role, v.Text()))
		case *openresponses.FunctionCall:
			lines = append(lines, fmt.Sprintf("call %s %s", v.Name, v.Arguments))
		case *openresponses.FunctionCallOutput:
			outs = append(outs, v.Output.Text)
			lines = append(lines, fmt.Sprintf("output: %s", v.Output.Text))
		}
	}
	for _, it := range presented(req) {
		switch v := it.(type) {
		case *openresponses.Message:
			if v.Role == openresponses.RoleUser {
				users = append(users, v.Text())
				last = fmt.Sprintf("[user message] %s", v.Text())
			}
		case *openresponses.FunctionCall:
			made++
		case *openresponses.FunctionCallOutput:
			last = fmt.Sprintf("[output of %s] %s", v.CallID, v.Output.Text)
			if m := heldTask.FindStringSubmatch(v.Output.Text); m != nil {
				task = strings.TrimSuffix(m[1], ".")
			}
		}
	}
	if !strings.Contains(fmt.Sprint(req.Instructions), peerMarker) {
		s.mu.Lock()
		s.mainSaw = append(s.mainSaw, last)
		s.mainReqs = append(s.mainReqs, strings.Join(lines, "\n"))
		var next *[2]string
		if made < len(s.calls) {
			next = &s.calls[made]
		}
		s.mu.Unlock()
		if next != nil {
			return call(next[0], strings.ReplaceAll(next[1], "$TASK", task))
		}
		return say("caller saw: " + last)
	}
	lastUser := ""
	if len(users) > 0 {
		lastUser = users[len(users)-1]
	}
	s.mu.Lock()
	s.peerSaw = append(s.peerSaw, lastUser)
	if s.tools == nil {
		for _, t := range req.Tools {
			s.tools = append(s.tools, toolName(t))
		}
	}
	s.peerOuts = outs
	hook := s.peer
	s.mu.Unlock()
	if hook != nil {
		if next := hook(made, users, outs); next != nil {
			return call(next[0], next[1])
		}
	}
	if made == 0 {
		args, _ := json.Marshal(map[string]string{"action": "start", "command": s.command})
		return call("background", string(args))
	}
	reply := "ending my turn"
	if i := strings.LastIndex(lastUser, "DONE"); i >= 0 && strings.Contains(lastUser, "late result") {
		reply = "it said " + strings.TrimSpace(lastUser[i:])
	}
	if strings.Contains(strings.Join(users, " "), "PINEAPPLE") {
		reply += " PINEAPPLE"
	}
	return say(fmt.Sprintf("%s (user messages: %d)", reply, len(users)))
}

// heldSession is a session over model whose rules allow the peer tools,
// the peer's background command and the task tools.
func heldSession(t *testing.T, model *heldScript, store agentsession.Store) *agent.Session {
	t.Helper()
	sess, err := agent.New(t.Context(), heldOptions(model, store, t.TempDir(), t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess
}

// heldOptions are heldSession's options, made anew each call as a
// process starting again makes them.
func heldOptions(model *heldScript, store agentsession.Store, dir, userDir string) agent.Options {
	o := peerOptions(model, store, dir, userDir)
	o.Streamer = model // its calls go on while a message is worked on
	o.Policy.User.Allow = append(o.Policy.User.Allow, "background", "bash", "task_cancel")
	o.Extensions = append(o.Extensions, tasks.New())
	return o
}

// mainRead says a request of the main agent's held every one of words.
func (s *heldScript) mainRead(words ...string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.mainReqs, func(r string) bool {
		return !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(r, w) })
	})
}

// accepting answers every question put to the person with yes, and logs
// it: the tests' rules should leave none.
func accepting(t *testing.T) agent.Rules {
	return agent.Rules{Reply: func(q agentturn.Question) agenttool.Answer {
		t.Logf("QUESTION put to the person: %q", q.Elicitation.Message)
		return agenttool.Answer{Action: agenttool.ActionAccept}
	}}
}

func lastAnswer(sess *agent.Session) string {
	last := ""
	for _, it := range sess.Agent().State().Transcript {
		if m, ok := it.(*openresponses.Message); ok && m.Role == openresponses.RoleAssistant {
			last = m.Text()
		}
	}
	return last
}

func creating() [2]string {
	return [2]string{daxa2a.CreateTool, `{"name":"builder","description":"builds","instructions":"You are the ` + peerMarker + ` builder."}`}
}

// A created peer whose model starts a background command and ends its
// turn keeps its A2A task working, as a served dax does; the main
// agent's peer_send returns with the peer's answer so far and the main
// agent holds a task for the rest, whose end, the peer's last answer,
// reaches it as the call's late result in a run of its own.
func TestACreatedPeersBackgroundWorkIsHeldAndMirrored(t *testing.T) {
	// The command outlasts both runs, so the second send finds the task
	// still working even on a loaded runner.
	model := &heldScript{command: "sleep 4; echo DONE-P"}
	model.calls = [][2]string{creating(), {daxa2a.SendTool, `{"peer":"builder","input":"go"}`}}
	store := agentsession.NewMemoryStore()
	sess := heldSession(t, model, store)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	if model.sawLate() {
		t.Errorf("the main agent's run ended after the peer's background command did: its call waited for it")
	}
	out := outputs(end)
	for i, o := range out {
		t.Logf("output %d: %q", i, o)
	}
	t.Logf("the peer's tools: %v", model.tools)
	if len(out) != 2 || !strings.Contains(out[1], "is running as task") {
		t.Fatalf("peer_send's output = %q, want the message sent", out)
	}
	heard(t, ctx, sess)
	if !model.mainRead("[Event from the peer \"builder\"", "ending my turn") {
		t.Errorf("the peer's answer so far did not come as a report")
	}
	held := sess.Agent().Tasks()
	for callID, task := range held {
		st, _ := task.State(ctx)
		t.Logf("the main agent's task: call %s id %s status %s message %q", callID, task.ID(), st.Status, st.Message)
	}
	if len(held) != 1 {
		t.Fatalf("the main agent holds %d tasks, want the call's", len(held))
	}
	if err := sess.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	model.mu.Lock()
	for i, s := range model.mainSaw {
		t.Logf("main request %d read last: %q", i, s)
	}
	for i, s := range model.peerSaw {
		t.Logf("peer request %d read last user message: %q", i, s)
	}
	model.mu.Unlock()
	last := lastAnswer(sess)
	t.Logf("the main agent's last answer: %q", last)
	if !strings.HasPrefix(last, "caller saw: ") || !strings.Contains(last, "late result") || !strings.Contains(last, "it said DONE-P") {
		t.Errorf("the main agent's last answer = %q, want it to have read the peer's last answer as the call's late result", last)
	}

	mainID := sess.ID()
	main, err := store.Open(ctx, mainID)
	if err != nil {
		t.Fatal(err)
	}
	dump(t, "main", main)
	for _, e := range main.Entries() {
		b, _ := agentsession.MarshalEntry(e)
		if s := string(b); strings.Contains(s, "DONE-P") && !strings.Contains(s, "it said DONE-P") {
			t.Errorf("the main session holds the peer's own late result: %s", s)
		}
	}
	if n := verified(t, "main", main, store); n != 0 {
		t.Errorf("the main session: %d verifier findings", n)
	}
	spawn := daxa2a.SpawnID("builder", "main")
	child, err := store.Open(ctx, agentsession.SpawnedSessionID(mainID, spawn))
	if err != nil {
		t.Fatal(err)
	}
	dump(t, "child", child)
	if r, l := len(child.Roots()), len(child.Leaves()); r != 1 || l != 1 {
		t.Errorf("the child session has %d roots and %d leaves, want one chain", r, l)
	}
	late := false
	for _, e := range child.Path(child.Leaf()) {
		b, _ := agentsession.MarshalEntry(e)
		if s := string(b); strings.Contains(s, `"openresponses-experimental.late"`) && strings.Contains(s, "DONE-P") {
			late = true
		}
	}
	if !late {
		t.Errorf("the child session's path holds no late result of the command")
	}
	if n := verified(t, "child", child, store); n != 0 {
		t.Errorf("the child session: %d verifier findings", n)
	}
}

// running reports whether a process whose command line holds pattern
// runs.
func running(pattern string) bool {
	return exec.Command("pgrep", "-f", pattern).Run() == nil
}

// The main agent's mirrored task cancelled, the peer's task ends, its
// background command goes on, listed to the main agent as the peer's, which
// stops it, and the conversation takes a next message, which sees the
// earlier ones.
func TestACreatedPeersHeldTaskIsCancelled(t *testing.T) {
	const command = "sleep 31.7253"
	model := &heldScript{command: command}
	model.calls = [][2]string{creating(), {daxa2a.SendTool, `{"peer":"builder","input":"go"}`}}
	store := agentsession.NewMemoryStore()
	sess := heldSession(t, model, store)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	heard(t, ctx, sess)
	if n := len(sess.Agent().Tasks()); n != 1 {
		t.Fatalf("the main agent holds %d tasks, want the call's; outputs %q", n, outputs(end))
	}
	if !running(command) {
		t.Fatalf("the peer's command is not running before the cancel")
	}
	model.add("task_cancel", `{"id":"$TASK"}`)
	end, err = agent.Drive(ctx, sess, accepting(t), openresponses.UserText("cancel it"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the cancelling run: %+v, %v", end, err)
	}
	for i, o := range outputs(end) {
		t.Logf("cancelling run output %d: %q", i, o)
	}
	if err := sess.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(sess.Agent().Tasks()); n != 0 {
		t.Errorf("the main agent holds %d tasks after the cancel", n)
	}
	runsOnAsThePeers(t, sess, "builder", 1, func() bool { return running(command) }, func() bool { return !running(command) })
	model.add(daxa2a.SendTool, `{"peer":"builder","input":"again"}`)
	end, err = driven(t, ctx, sess, accepting(t), openresponses.UserText("again"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the next run: %+v, %v", end, err)
	}
	out := outputs(end)
	for i, o := range out {
		t.Logf("next run output %d: %q", i, o)
	}
	if len(out) == 0 || !strings.Contains(out[len(out)-1], "ending my turn") || strings.Contains(out[len(out)-1], "user messages: 1)") {
		t.Errorf("the next peer_send = %q, want an answer that saw the earlier messages", out)
	}
	model.mu.Lock()
	for i, s := range model.mainSaw {
		t.Logf("main request %d read last: %q", i, s)
	}
	for i, s := range model.peerSaw {
		t.Logf("peer request %d read last user message: %q", i, s)
	}
	model.mu.Unlock()
	main, err := store.Open(ctx, sess.ID())
	if err != nil {
		t.Fatal(err)
	}
	dump(t, "main", main)
	if child, err := store.Open(ctx, agentsession.SpawnedSessionID(sess.ID(), daxa2a.SpawnID("builder", "main"))); err == nil {
		dump(t, "child", child)
		verified(t, "child", child, store)
	}
	verified(t, "main", main, store)
}

// A message to a conversation whose task is held is delivered into the
// task: the call returns at once, and what the message asked for is in
// the task's late result.
func TestAMessageToAWorkingPeerIsDeliveredIntoItsTask(t *testing.T) {
	// The command outlasts both runs, so the second send finds the task
	// still working even on a loaded runner.
	model := &heldScript{command: "sleep 4; echo DONE-P"}
	model.calls = [][2]string{creating(), {daxa2a.SendTool, `{"peer":"builder","input":"go"}`}}
	sess := heldSession(t, model, agentsession.NewMemoryStore())
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	heard(t, ctx, sess)
	if n := len(sess.Agent().Tasks()); n != 1 {
		t.Fatalf("the main agent holds %d tasks, want the call's; outputs %q", n, outputs(end))
	}
	model.add(daxa2a.SendTool, `{"peer":"builder","input":"also say PINEAPPLE"}`)
	start := time.Now()
	end, err = agent.Drive(ctx, sess, accepting(t), openresponses.UserText("more"))
	took := time.Since(start)
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the second run: %+v, %v", end, err)
	}
	early := model.sawLate()
	out := outputs(end)
	for i, o := range out {
		t.Logf("second run output %d (run took %v): %q", i, took, o)
	}
	if len(out) != 1 || !strings.Contains(out[0], "delivered") || early {
		t.Errorf("the second peer_send = %q (the command had ended: %v), want it delivered while the task worked", out, early)
	}
	if err := sess.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	model.mu.Lock()
	for i, s := range model.mainSaw {
		t.Logf("main request %d read last: %q", i, s)
	}
	for i, s := range model.peerSaw {
		t.Logf("peer request %d read last user message: %q", i, s)
	}
	model.mu.Unlock()
	last := lastAnswer(sess)
	t.Logf("the main agent's last answer: %q", last)
	if !strings.Contains(last, "late result") || !strings.Contains(last, "PINEAPPLE") {
		t.Errorf("the main agent's last answer = %q, want the late result to hold PINEAPPLE", last)
	}
}

// OBSERVATION, asserting little: a message sent in the same run right
// after the mirrored task was cancelled. The main agent's task ends at
// once; the peer's A2A task ends when its background work has stopped.
func TestAMessageRightAfterACancelledPeerTask(t *testing.T) {
	model := &heldScript{command: "sleep 32.6141"}
	model.calls = [][2]string{creating(), {daxa2a.SendTool, `{"peer":"builder","input":"go"}`}}
	sess := heldSession(t, model, agentsession.NewMemoryStore())
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	if end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("go")); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	model.add("task_cancel", `{"id":"$TASK"}`)
	model.add(daxa2a.SendTool, `{"peer":"builder","input":"again"}`)
	start := time.Now()
	end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("cancel it and go on"))
	if err != nil {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	for i, o := range outputs(end) {
		t.Logf("after %v, output %d: %q", time.Since(start), i, o)
	}
	_ = sess.Agent().WaitForTasks(ctx)
	t.Logf("the main agent's last answer: %q", lastAnswer(sess))
}

// A created peer's held task ends when the session closes: its ended
// record says so, and the resumed session's first run tells the model,
// naming the peer and the conversation, so its transcript no longer
// says an answer will follow.
func TestAResumedSessionAndItsPeersHeldTask(t *testing.T) {
	model := &heldScript{command: "sleep 3; echo DONE-P"}
	model.calls = [][2]string{creating(), {daxa2a.SendTool, `{"peer":"builder","input":"go"}`}}
	store := agentsession.NewMemoryStore()
	dir, userDir := t.TempDir(), t.TempDir()
	sess, err := agent.New(t.Context(), heldOptions(model, store, dir, userDir))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	if end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("go")); err != nil || end.Reason != agentturn.ReasonDone {
		sess.Close()
		t.Fatalf("the run: %+v, %v", end, err)
	}
	id := sess.ID()
	t.Logf("before the close the main agent holds %d tasks", len(sess.Agent().Tasks()))
	closed := time.Now()
	if err := sess.Close(); err != nil {
		t.Logf("close: %v", err)
	}
	t.Logf("the close took %v; the peer's model had read a late result by then: %v", time.Since(closed), model.sawLate())
	resumed, err := agent.Resume(t.Context(), heldOptions(model, store, dir, userDir), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resumed.Close() })
	t.Logf("the resumed main agent holds %d tasks", len(resumed.Agent().Tasks()))
	model.add(daxa2a.SendTool, `{"peer":"builder","input":"again"}`)
	end, err := agent.Drive(ctx, resumed, accepting(t), openresponses.UserText("status"))
	if err != nil {
		t.Fatalf("the resumed run: %+v, %v", end, err)
	}
	for i, o := range outputs(end) {
		t.Logf("resumed run output %d: %q", i, o)
	}
	time.Sleep(3500 * time.Millisecond)
	model.mu.Lock()
	for i, s := range model.mainSaw {
		t.Logf("main request %d read last: %q", i, s)
	}
	told := false
	for _, r := range model.mainReqs {
		if i := strings.Index(r, "ended when the session closed"); i >= 0 && strings.Contains(r, "the conversation main of the peer builder") {
			told = true
			t.Logf("the resumed model read: %.400s", r[max(0, strings.LastIndex(r[:i], "\n")):])
		}
	}
	if !told {
		t.Errorf("no request of the resumed main agent says the peer builder's task ended when the session closed")
	}
	for i, s := range model.peerSaw {
		t.Logf("peer request %d read last user message: %q", i, s)
	}
	model.mu.Unlock()
	main, err := store.Open(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range main.Entries() {
		b, _ := agentsession.MarshalEntry(e)
		if s := string(b); strings.Contains(s, "agenttool.background") || strings.Contains(s, `"type":"queued"`) {
			if len(s) > 600 {
				s = s[:600]
			}
			t.Logf("main: %s", s)
		}
	}
	if child, err := store.Open(ctx, agentsession.SpawnedSessionID(id, daxa2a.SpawnID("builder", "main"))); err == nil {
		dump(t, "child", child)
		verified(t, "child", child, store)
	}
	verified(t, "main", main, store)
}
