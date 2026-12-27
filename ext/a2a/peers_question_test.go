package a2a_test

// The questions an agent's run puts to the person, at whatever level it is, and
// what becomes of a call it asks about once the main agent's message has returned.

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// askBranch is an extension whose tool puts a question of its own (an
// elicitation), and tells each answer to got.
func askBranch(got func(string)) extension.Extension {
	ask := agenttool.NewFunc("ask_branch", "Ask which branch.", json.RawMessage(`{"type":"object","properties":{}}`),
		func(ctx context.Context, _ agenttool.Call) (agenttool.Result, error) {
			elicit, ok := agenttool.ElicitorFrom(ctx)
			if !ok {
				return agenttool.Result{}, fmt.Errorf("nobody to ask")
			}
			a, err := elicit(ctx, agenttool.Elicitation{Message: "which branch?"})
			if err != nil {
				return agenttool.Result{}, err
			}
			got(string(a.Action) + " by " + a.By)
			return agenttool.Result{Output: openresponses.FunctionCallOutputData{Text: "answered " + string(a.Action)}}, nil
		})
	return extension.Extension{
		Name:   "test-ask",
		Policy: policy.Rules{Allow: []string{"ask_branch"}},
		Tools:  func(extension.ToolEnv) []agenttool.Tool { return []agenttool.Tool{ask} },
	}
}

// A question for information a tool puts inside an agent's run is nobody's but the
// agent's model's: it is not passed up, and is cancelled by policy, at whatever level
// it is.
func TestAToolsQuestionInAPeersRunIsNotPassedUp(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{
		"main": {makesWith("ay", "A", "ask_branch", daxa2a.CreateTool, daxa2a.AgentSendTool), sendAgent("ay", "go")},
		"A":    {{"ask_branch", `{}`}, makesWith("bee", "B", "ask_branch"), sendAgent("bee", "go")},
		"B":    {{"ask_branch", `{}`}},
	})
	var mu sync.Mutex
	var asked, answers []string
	s, _, _ := rolesSession(t, model, func(o *agent.Options) {
		o.Extensions = append(o.Extensions, askBranch(func(a string) {
			mu.Lock()
			defer mu.Unlock()
			answers = append(answers, a)
		}))
	})
	answered(t, s, agent.Rules{Reply: func(q agentturn.Question) agenttool.Answer {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, q.Elicitation.Message)
		return agenttool.Answer{Action: agenttool.ActionAccept}
	}})
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"cancel by policy", "cancel by policy"}; len(asked) != 0 || !slices.Equal(answers, want) {
		t.Errorf("the person was asked %q and the tools answered %q, want %q", asked, answers, want)
	}
}

// chain are the calls of agents each made by the one before, levels of them below
// the first, the last of which makes the call last.
func chain(levels int, tools []string, last ...[2]string) (*roles, string) {
	calls := map[string][][2]string{"main": {makesWith("ay", "A", append(tools, daxa2a.CreateTool, daxa2a.AgentSendTool)...), sendAgent("ay", "go")}}
	for i := range levels {
		next := string(rune('B' + i))
		name := "p-" + strings.ToLower(next)
		calls[string(rune('A'+i))] = [][2]string{makesWith(name, next, append(tools, daxa2a.CreateTool, daxa2a.AgentSendTool)...), sendAgent(name, "go")}
	}
	asker := string(rune('A' + levels))
	calls[asker] = last
	return script(calls), asker
}

var touchX = [2]string{"bash", `{"command":"touch x"}`}

// waitingAsks waits until want questions wait for somebody, or are shown.
func waitingAsks(t *testing.T, want int, when string) {
	t.Helper()
	eventually(t, fmt.Sprintf("%d waiting questions %s", want, when), func() bool { return inElicit(t) == want })
}

// A permission an agent, or an agent's agent, asks with nobody there to answer,
// however many levels down, as when the person leaves right after sending, waits:
// whoever attaches is asked, once, and the call runs. task_cancel and the session's
// close end the task promptly instead, and the call is not run.
//
// Serial: an end has five seconds, which other tests' load could use up. Its rows run side by side.
func TestATaskWaitingOnAnUnansweredPermissionEnds(t *testing.T) {
	for levels := range 3 {
		for _, how := range []string{"attach", "task_cancel", "close"} {
			t.Run(fmt.Sprintf("%d levels nested, %s", levels, how), func(t *testing.T) {
				t.Parallel()
				ownGoroutines(t)
				model, _ := chain(levels, []string{"bash"}, touchX)
				s, o, w := rolesSession(t, model, depth(3))
				// Nobody answers: no rules, and nobody attached.
				begun(t, s)
				waitingAsks(t, 1, "with nobody there")
				held := s.Agent().Tasks()
				if len(held) != 1 {
					t.Fatalf("%d tasks, want the message's", len(held))
				}
				for _, task := range held {
					endsWaiting(t, s, o, w, task, how)
				}
			})
		}
	}
}

// endsWaiting ends a task whose agent's call of touchX waits, how says by what.
func endsWaiting(t *testing.T, s *agent.Session, o agent.Options, w *daxa2a.Watch, task agenttool.Task, how string) {
	t.Helper()
	start := time.Now()
	switch how {
	case "attach":
		asked := make(chan agentturn.Question, 4)
		defer replying(t.Context(), s, func(q agentturn.Question) agenttool.Answer {
			asked <- q
			return agenttool.Answer{Action: agenttool.ActionAccept}
		})()
		if q := next(t, asked, "question once somebody attached"); q.Call == nil || q.Call.Name != "bash" {
			t.Fatalf("asked %+v, want the call of bash", q)
		}
		rest(t, s)
		if !ran(t, o, "x") {
			t.Error("the call allowed did not run")
		}
		if n := len(asked); n != 0 {
			t.Errorf("asked %d more times", n)
		}
		return
	case "close":
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	default:
		toolOf(t, s, "task_cancel", `{"id":"`+task.ID()+`"}`)
	}
	select {
	case <-task.Done():
	case <-time.After(patience):
		t.Fatalf("the task had not ended after the %s", how)
	}
	waitingAsks(t, 0, "after the "+how)
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("the %s took %s", how, took)
	}
	if ran(t, o, "x") {
		t.Error("the call nobody allowed ran")
	}
	if how != "close" {
		eventually(t, "the calls' contexts to go", func() bool { return w.Origins() == 0 })
	}
}

// An agent, or an agent's agent, that asks about a call once the main agent's
// message has returned, woken by the end of a command it started, has it asked of the
// person, naming the agent, and their answer holds. With nobody there it waits for
// somebody, and leaves nothing waiting once its task is cancelled or the session
// closed; under -p it is refused at once and the work goes on without it.
//
// Serial: an end has five seconds, which other tests' load could use up. Its rows run side by side.
func TestANestedPeersCallAskedAfterTheSendReturned(t *testing.T) {
	for levels, asks := range []string{"ay", "p-b"} {
		for _, how := range []string{"allowed", "denied", "-p", "attach", "task_cancel", "close"} {
			t.Run(asks+", "+how, func(t *testing.T) {
				t.Parallel()
				ownGoroutines(t)
				gate := filepath.Join(t.TempDir(), "gate")
				model, asker := chain(levels, []string{"bash", "background"}, startIn(onceOpen(gate, "END")))
				model.woken = map[string][2]string{asker: touchX}
				s, o, w := rolesSession(t, model, func(o *agent.Options) { o.OneShot = how == "-p" })
				questions := make(chan agentturn.Question, 16)
				// Somebody is there while the message runs, to allow the command
				// started, and leaves once it is done.
				leave := replying(t.Context(), s, accepting(t).Reply)
				sent := begun(t, s)[1]
				waitUntil(t, "the agent's first turn to be told", func() bool { return model.told("main", `[Event from the agent "ay"`, asker+" says:") })
				leave()
				if how == "allowed" || how == "denied" {
					action := map[string]agenttool.Action{"allowed": agenttool.ActionAccept, "denied": agenttool.ActionDecline}[how]
					defer replying(t.Context(), s, func(q agentturn.Question) agenttool.Answer {
						questions <- q
						return agenttool.Answer{Action: action}
					})()
				}
				openUp(t, gate)
				switch how {
				case "allowed", "denied":
					q := next(t, questions, "question")
					if q.Call == nil || q.Call.Name != "bash" || !strings.Contains(q.Elicitation.Message, asks) {
						t.Errorf("asked %q about %+v, want the call of bash of %s", q.Elicitation.Message, q.Call, asks)
					}
					rest(t, s)
					if n := len(questions); n != 0 {
						t.Errorf("asked %d more times", n)
					}
					if ran(t, o, "x") != (how == "allowed") {
						t.Errorf("the call ran: %v", how != "allowed")
					}
				case "-p":
					rest(t, s)
					if ran(t, o, "x") {
						t.Error("the call nobody allowed ran")
					}
					if late := lateOf(s, sent); !strings.Contains(late, "nobody can be asked to allow this call, so it was not allowed: go on without it") || !strings.Contains(late, asker+" says:") {
						t.Errorf("the message came to %q, want the refusal and the agent's answer", late)
					}
				default:
					waitingAsks(t, 1, "with nobody there")
					held := s.Agent().Tasks()
					if len(held) != 1 {
						t.Fatalf("%d tasks, want the message's", len(held))
					}
					for _, task := range held {
						endsWaiting(t, s, o, w, task, how)
					}
				}
			})
		}
	}
}

// A nested agent's command goes on when the person interrupts the run that sent the
// message that reached the agent, once the agent's call has answered: it is no call of
// the interrupted run's own. The main agent lists it as the agent's and stops it.
func TestANestedPeersProcessOutlivesThePersonsInterruptOfTheSend(t *testing.T) {
	t.Parallel()
	pidfile := filepath.Join(t.TempDir(), "server.pid")
	model := nestedChain(startIn(serving(pidfile)))
	answeredB := make(chan struct{}, 4)
	model.hook = func(ctx context.Context, role, last string, outs []string) error {
		if role == "B" && len(outs) > 0 {
			answeredB <- struct{}{}
			<-ctx.Done()
			return ctx.Err()
		}
		return staysOpen(ctx, role, last, outs)
	}
	s, _, _ := rolesSession(t, model, goesOn)
	ended := make(chan *agentturn.RunEnd, 1)
	go func() {
		end, err := agent.Drive(t.Context(), s, accepting(t), openresponses.UserText("go"))
		if err != nil {
			t.Error(err)
		}
		ended <- end
	}()
	pid := pidIn(t, pidfile)
	next(t, answeredB, "answer of the agent's call")
	waitUntil(t, "the main agent to be told of its message", func() bool { return strings.HasPrefix(model.of("main").read, `agent "ay"; `) })
	s.Abort()
	if end := next(t, ended, "end of the interrupted run"); end == nil || end.Reason != agentturn.ReasonAborted {
		t.Fatalf("the interrupted run: %+v", end)
	}
	eventually(t, "the message's task to end", func() bool { return len(s.Agent().Tasks()) == 0 })
	ids := commandsOf(t, s, "bee")
	if !runs(pid) || len(ids) != 1 {
		t.Fatalf("the command runs: %v; the main agent's tasks list %q", runs(pid), ids)
	}
	toolOf(t, s, "task_cancel", `{"id":"`+ids[0]+`"}`)
	waitUntil(t, "the command to be stopped", func() bool { return !runs(pid) })
}
