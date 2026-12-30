package a2a_test

// Every message to an agent is a task: the call returns once the agent has it,
// and what the agent says arrives by itself.

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// inOneResponse is a main agent that makes calls in one response and then says
// ok; rest is the model of the agents it makes.
func inOneResponse(rest openresponses.Streamer, calls ...[2]string) openresponses.Streamer {
	return modelFunc(func(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
		if roleMark.MatchString(req.Instructions) {
			return rest.CreateStream(ctx, req, sink)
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
}

// until is a hook of roles that holds the requests of role until release closes.
func until(role string, release <-chan struct{}) func(context.Context, string, string, []string) error {
	return func(ctx context.Context, r, _ string, _ []string) error {
		if r != role {
			return nil
		}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Ten messages sent at once with room for eight: eight are on their way and
// two are refused, whichever they are.
func TestMessagesSentAtOnceCannotAllFindRoom(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	calls := [][2]string{made("slow", "S", "")}
	for range 10 {
		calls = append(calls, sendAgent("slow", "go"))
	}
	sess, _, w := rolesSession(t, inOneResponse(&roles{hook: until("S", release)}, calls...))
	out := begun(t, sess)
	if len(out) != 11 {
		t.Fatalf("outputs %q", out)
	}
	sent, refused := 0, 0
	for _, o := range out[1:] {
		switch {
		case strings.Contains(o, handedBack):
			sent++
		case strings.Contains(o, "8 messages to agents are being worked on, the most there may be (max_subagents)"):
			refused++
		}
	}
	if sent != 8 || refused != 2 {
		t.Errorf("%d sent and %d refused, want 8 and 2: %q", sent, refused, out[1:])
	}
	close(release)
	rest(t, sess)
	eventually(t, "every hold to be given back", func() bool { return w.Origins() == 0 })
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

// An interrupt cancels the messages to made agents of the run it interrupts, and
// leaves an earlier run's going: the agent's request to its model is cut too.
func TestAnInterruptCancelsItsRunsMessagesAlone(t *testing.T) {
	t.Parallel()
	release, held, cut := make(chan struct{}), make(chan struct{}, 1), make(chan string, 2)
	free := sync.OnceFunc(func() { close(release) })
	slow, stays := until("S", release), sync.Once{}
	model := &roles{calls: map[string][][2]string{}, hook: func(ctx context.Context, role, last string, outs []string) error {
		if role == "main" && last == "stay" && len(outs) == 1 {
			stays.Do(func() {
				held <- struct{}{}
				<-ctx.Done()
			})
			return ctx.Err()
		}
		err := slow(ctx, role, last, outs)
		if err != nil {
			cut <- last
		}
		return err
	}}
	model.then(map[string][][2]string{"main": {made("slow", "S", ""), sendAgent("slow", "early")}})
	// Its run goes on with the message sent.
	sess, _, _ := rolesSession(t, model, func(o *agent.Options) { o.Streamer = model })
	t.Cleanup(free)
	begun(t, sess)
	early := sess.Agent().Tasks()
	first := one(t, early)
	model.then(map[string][][2]string{"main": {sendAgent("slow", "late")}})
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	done := make(chan *agentturn.RunEnd, 1)
	go func() {
		end, _ := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("stay"))
		done <- end
	}()
	next(t, held, "second run to hold its message's task")
	eventually(t, "both messages to be worked on", func() bool { return model.of("S").requests == 2 })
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
	if said := next(t, cut, "agent's request to be cut"); said != "late" {
		t.Errorf("the request about %q was cut, want the interrupted run's", said)
	}
	// The earlier one still works, to its answer.
	free()
	select {
	case <-first.Done():
	case <-ctx.Done():
		t.Fatal("the earlier message did not end")
	}
	if st, err := first.State(ctx); err != nil || st.Status != agenttool.TaskCompleted {
		t.Errorf("the earlier message: %+v, %v", st, err)
	}
	rest(t, sess)
}

// A message's task cancelled gives up its place.
func TestAMessagesTaskIsCancelled(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	model := &roles{calls: map[string][][2]string{}, hook: until("S", release)}
	model.then(map[string][][2]string{"main": {made("slow", "S", ""), sendAgent("slow", "one"), sendAgent("slow", "two")}})
	sess, _, w := rolesSession(t, model, func(o *agent.Options) { o.Streamer, o.MaxSubagents = model, 1 })
	t.Cleanup(sync.OnceFunc(func() { close(release) }))
	if out := begun(t, sess); len(out) != 3 || !strings.Contains(out[2], "1 messages to agents are being worked on") {
		t.Fatalf("outputs %q, want the second refused", out)
	}
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	held := one(t, sess.Agent().Tasks())
	model.then(map[string][][2]string{"main": nil})
	if err := held.Cancel(ctx); err != nil {
		t.Fatal(err)
	}
	<-held.Done()
	if st, err := held.State(ctx); err != nil || st.Status != agenttool.TaskCancelled {
		t.Errorf("state %+v, %v, want cancelled", st, err)
	}
	rest(t, sess)
	eventually(t, "its hold to be given back", func() bool { return w.Origins() == 0 })
	// The place is free: the same message again is taken.
	model.then(map[string][][2]string{"main": {sendAgent("slow", "two")}})
	if out := begun(t, sess); len(out) != 1 || !strings.Contains(out[0], handedBack) {
		t.Errorf("outputs %q, want the message sent", out)
	}
}

// A call that takes no tasks is told how to read the answer, which is there once
// the agent has it.
func TestACallWithNoTasksIsToldHowToReadTheAnswer(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	model := script(map[string][][2]string{"main": {made("builder", "B", "")}})
	model.hook = until("B", release)
	sess, _, _ := rolesSession(t, model)
	begun(t, sess)
	out := toolOf(t, sess, daxa2a.AgentSendTool, sendAgent("builder", "go")[1])
	if strings.Contains(out, handedBack) || !strings.Contains(out, "The task has not ended. Read it with agent_read; wait: true has it answer at the end.") {
		t.Errorf("result = %q", out)
	}
	close(release)
	eventually(t, "the answer", func() bool {
		return strings.Contains(toolOf(t, sess, daxa2a.AgentReadTool, `{"agent":"builder","task":"`+taskOf(t, out)+`"}`), "B says: ")
	})
}

// The record of a session of before a2a-mcp, with the conversation of a
// configured peer on it, opens, and a task of the older route, which names no
// agent, is lost.
func TestAnEarlierConfiguredPeersRecordOpens(t *testing.T) {
	t.Parallel()
	up := serve(t, echoing{})
	store, dir, userDir := agentsession.NewMemoryStore(), t.TempDir(), t.TempDir()
	first, err := agent.New(t.Context(), reaching(up.URL, store, dir, userDir))
	if err != nil {
		t.Fatal(err)
	}
	beginMain(t, first, daxa2a.CreateTool, makes("builder", "B", ""))
	for ns, data := range map[string]map[string]string{
		".conversation": {"peer": "painter", "conversation": "main", "context": "c1", "url": up.URL},
		".task":         {"task": "t1", "peer": "painter", "conversation": "main"},
	} {
		if _, err := first.Recorder().Annotate(t.Context(), daxa2a.PeerNS+ns, data); err != nil {
			t.Fatal(err)
		}
	}
	id := first.ID()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := agent.Resume(t.Context(), reaching(up.URL, store, dir, userDir), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { again.Close() })
	if out := beginMain(t, again, daxa2a.AgentsTool, `{}`); !strings.Contains(out, `agent "builder"`) || !strings.Contains(out, `agent "painter"`) {
		t.Errorf("agents = %q", out)
	}
	send, ok := again.Kit.LookupTool(daxa2a.AgentSendTool)
	if !ok {
		t.Fatal("no agent_send")
	}
	for _, task := range []string{"t1", "painter/t1x"} {
		if _, err := agenttool.ResumeTaskOf(t.Context(), send, agenttool.Background{ID: task}); !errors.Is(err, agenttool.ErrTaskLost) {
			t.Errorf("the task %s: %v, want it lost", task, err)
		}
	}
	if _, out := tellMain(t, again, daxa2a.AgentSendTool, agentCall("painter", "hi", "")); !strings.Contains(out, "echo: hi") {
		t.Errorf("the configured agent = %q", out)
	}
}
