package a2a_test

// The questions a nested peer's run puts to the person, and what becomes
// of a call it asks about after the main agent's send has returned.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// askBranch is an extension whose tool puts a question of its own (an
// elicitation), and notes each answer in got.
func askBranch(got *[]string, mu *sync.Mutex) extension.Extension {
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
			mu.Lock()
			*got = append(*got, string(a.Action)+" by "+a.By)
			mu.Unlock()
			return agenttool.Result{Output: openresponses.FunctionCallOutputData{Text: "answered " + string(a.Action)}}, nil
		})
	return extension.Extension{
		Name:   "test-ask",
		Policy: policy.Rules{Allow: []string{"ask_branch"}},
		Tools:  func(extension.ToolEnv) []agenttool.Tool { return []agenttool.Tool{ask} },
	}
}

// A question for information a tool puts inside a peer's run is nobody's
// but the peer's model's: it is not passed up, and is cancelled by policy,
// at whatever level it is.
func TestAToolsQuestionInAPeersRunIsNotPassedUp(t *testing.T) {
	model := &nestScript{calls: map[string][][2]string{
		"main": {
			{"peer_create", `{"name":"ay","description":"d","instructions":"You are ROLE-A.","tools":["ask_branch","peer_create","peer_send"]}`},
			{"peer_send", sendTo("ay", "go")},
		},
		"A": {
			{"ask_branch", `{}`},
			{"peer_create", `{"name":"bee","description":"d","instructions":"You are ROLE-B.","tools":["ask_branch"]}`},
			{"peer_send", sendTo("bee", "go")},
		},
		"B": {{"ask_branch", `{}`}},
	}}
	o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	var mu sync.Mutex
	var asked, answers []string
	o.Extensions = append(o.Extensions, askBranch(&answers, &mu))
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	end, err := driven(t, ctx, sess, agent.Rules{Reply: func(q agentturn.Question) agenttool.Answer {
		mu.Lock()
		asked = append(asked, q.Elicitation.Message)
		mu.Unlock()
		return agenttool.Answer{Action: agenttool.ActionAccept}
	}}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"cancel by policy", "cancel by policy"}
	if len(asked) != 0 || strings.Join(answers, "\n") != strings.Join(want, "\n") {
		t.Errorf("the person was asked %q and the tools answered %q, want %q", asked, answers, want)
	}
}

// A permission a peer, or a peer's peer, asks with nobody there to answer,
// however many levels down, as when the person leaves right after sending,
// waits: whoever attaches is asked, and the call runs. task_cancel and the session's close end the task
// promptly instead, and the call is not run.
func TestATaskWaitingOnAnUnansweredPermissionEnds(t *testing.T) {
	touch := [2]string{"bash", `{"command":"touch x"}`}
	for levels := range 3 {
		for _, how := range []string{"attach", "task_cancel", "close"} {
			t.Run(fmt.Sprintf("%d levels nested, %s", levels, how), func(t *testing.T) {
				calls := map[string][][2]string{
					"main": {
						{"peer_create", `{"name":"ay","description":"d","instructions":"You are ROLE-A.","tools":["peer_create","peer_send","bash"]}`},
						{"peer_send", sendTo("ay", "go")},
					},
					"A": {touch},
				}
				for i := range levels {
					next := string(rune('B' + i))
					calls[string(rune('A'+i))] = [][2]string{
						{"peer_create", `{"name":"p-` + strings.ToLower(next) + `","description":"d","instructions":"You are ROLE-` + next + `.","tools":["peer_create","peer_send","bash"]}`},
						{"peer_send", sendTo("p-"+strings.ToLower(next), "go")},
					}
					calls[next] = [][2]string{touch}
				}
				dir := t.TempDir()
				o := peerOptions(&nestScript{calls: calls}, agentsession.NewMemoryStore(), dir, t.TempDir())
				depth := 3
				o.MaxSubagentDepth = &depth
				o.Extensions = append(o.Extensions, tasks.New())
				sess, err := agent.New(t.Context(), o)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { sess.Close() })
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				before := inElicit()
				// Nobody answers: no rules, and nobody attached.
				end, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("go"))
				if err != nil || end.Reason != agentturn.ReasonDone {
					t.Fatalf("the run: %+v, %v", end, err)
				}
				awaitElicit(t, before+1, 10*time.Second, "with nobody there")
				held := sess.Agent().Tasks()
				if len(held) != 1 {
					t.Fatalf("%d tasks, want the message's", len(held))
				}
				for _, task := range held {
					if how == "attach" {
						asked := make(chan agentturn.Question, 4)
						defer replying(ctx, sess, func(q agentturn.Question) agenttool.Answer {
							asked <- q
							return agenttool.Answer{Action: agenttool.ActionAccept}
						})()
						select {
						case q := <-asked:
							if q.Call == nil || q.Call.Name != "bash" {
								t.Fatalf("asked %+v, want the call of bash", q)
							}
						case <-time.After(10 * time.Second):
							t.Fatal("not asked once somebody attached")
						}
						<-task.Done()
						if _, err := os.Stat(filepath.Join(dir, "x")); err != nil {
							t.Errorf("the call allowed did not run: %v", err)
						}
						return
					}
					start := time.Now()
					if how == "close" {
						if err := sess.Close(); err != nil {
							t.Fatal(err)
						}
					} else {
						taskTool(t, sess, "task_cancel", `{"id":"`+task.ID()+`"}`)
					}
					select {
					case <-task.Done():
					case <-time.After(5 * time.Second):
						t.Fatalf("the task had not ended 5s after the %s", how)
					}
					awaitElicit(t, before, 5*time.Second, "after the "+how)
					if took := time.Since(start); took > 5*time.Second {
						t.Errorf("the %s took %s", how, took)
					}
				}
				if _, err := os.Stat(filepath.Join(dir, "x")); err == nil {
					t.Error("the call nobody allowed ran")
				}
			})
		}
	}
}

// inElicit is how many goroutines are in a session's elicitor: a question
// shown to somebody, or waiting for somebody.
func inElicit() int {
	buf := make([]byte, 1<<20)
	for {
		if n := runtime.Stack(buf, true); n < len(buf) {
			return strings.Count(string(buf[:n]), "dax/agent.(*Session).elicit(")
		}
		buf = make([]byte, 2*len(buf))
	}
}

// awaitElicit waits until want goroutines are in an elicitor.
func awaitElicit(t *testing.T, want int, within time.Duration, when string) {
	t.Helper()
	deadline := time.Now().Add(within)
	for inElicit() != want {
		if time.Now().After(deadline) {
			t.Fatalf("%s: %d goroutines in an elicitor, want %d", when, inElicit(), want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A held task's permission with nobody there is asked as soon as somebody
// attaches, once, whether the task is the main agent's or one a created
// peer holds for a peer of its own; and a task cancelled, or a session
// closed, while it waits leaves nothing waiting.
func TestAPermissionThatWaitsIsAskedWhenSomebodyAttaches(t *testing.T) {
	for _, of := range []string{"the main agent's task", "a peer's own task"} {
		for _, then := range []string{"somebody attaches", "the task is cancelled", "the session is closed"} {
			t.Run(of+", "+then, func(t *testing.T) {
				nested := of == "a peer's own task"
				dir := t.TempDir()
				release := filepath.Join(t.TempDir(), "release")
				start, _ := json.Marshal(map[string]string{"action": "start", "command": fmt.Sprintf("while [ ! -e %q ]; do sleep 0.05; done; echo END", release)})
				calls := map[string][][2]string{
					"main": {
						{"peer_create", `{"name":"ay","description":"d","instructions":"You are ROLE-A.","tools":["peer_create","peer_send","bash","background"]}`},
						{"peer_send", sendTo("ay", "go")},
					},
					"A": {{"background", string(start)}},
				}
				asker := "A"
				if nested {
					asker = "B"
					calls["A"] = [][2]string{
						{"peer_create", `{"name":"bee","description":"d","instructions":"You are ROLE-B.","tools":["bash","background"]}`},
						{"peer_send", sendTo("bee", "start")},
					}
					calls["B"] = [][2]string{{"background", string(start)}}
				}
				model := &lateAsking{release: release, manual: true, asker: asker, nestScript: &nestScript{calls: calls}}
				o := peerOptions(model, agentsession.NewMemoryStore(), dir, t.TempDir())
				o.Policy.User.Allow = append(o.Policy.User.Allow, "background")
				sess, err := agent.New(t.Context(), o)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { sess.Close() })
				ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
				defer cancel()
				before := inElicit()
				// Somebody is there while the message runs, to allow the
				// process started, and leaves once it is done.
				done := sess.Answering()
				unsubscribe := sess.Subscribe(func(_ context.Context, ev agentturn.Event) error {
					if q, ok := ev.(*agentturn.Question); ok {
						go sess.Reply(ctx, q.ID, agenttool.Answer{Action: agenttool.ActionAccept})
					}
					return nil
				})
				end, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("go"))
				if err != nil || end.Reason != agentturn.ReasonDone {
					t.Fatalf("the run: %+v, %v", end, err)
				}
				// The message has returned, the peer still at work. Once it has
				// been heard from, its process runs as background work: one
				// released within the start call's own wait answers in the call,
				// wakes nobody, and the asker never asks.
				heard(t, ctx, sess)
				done()
				unsubscribe()
				if err := os.WriteFile(release, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				awaitElicit(t, before+1, 20*time.Second, "with nobody there")

				switch then {
				case "the task is cancelled":
					tasks := sess.Agent().Tasks()
					if len(tasks) != 1 {
						t.Fatalf("%d tasks, want 1", len(tasks))
					}
					for _, task := range tasks {
						if err := task.Cancel(ctx); err != nil {
							t.Fatal(err)
						}
					}
					awaitElicit(t, before, 15*time.Second, "once the task is cancelled")
				case "the session is closed":
					started := time.Now()
					if err := sess.Close(); err != nil {
						t.Fatal(err)
					}
					if took := time.Since(started); took > 15*time.Second {
						t.Errorf("closing took %s", took)
					}
					awaitElicit(t, before, 15*time.Second, "once the session is closed")
				default:
					asked := make(chan agentturn.Question, 16)
					defer sess.Subscribe(func(_ context.Context, ev agentturn.Event) error {
						if q, ok := ev.(*agentturn.Question); ok {
							asked <- *q
						}
						return nil
					})()
					defer sess.Answering()()
					// A generous bound for a loaded machine: a waiting
					// question has no backoff left that could ask it by
					// accident, only the arrival.
					select {
					case q := <-asked:
						if q.Call == nil || q.Call.Name != "bash" {
							t.Fatalf("asked %+v, want the call of bash", q)
						}
						if err := sess.Reply(ctx, q.ID, agenttool.Answer{Action: agenttool.ActionAccept}); err != nil {
							t.Fatal(err)
						}
					case <-time.After(15 * time.Second):
						t.Fatal("not asked once somebody attached")
					}
					if err := sess.Agent().WaitForTasks(ctx); err != nil {
						t.Fatal(err)
					}
					if _, err := os.Stat(filepath.Join(dir, "x")); err != nil {
						t.Errorf("the call allowed did not run: %v", err)
					}
					if n := len(asked); n != 0 {
						t.Errorf("asked %d more times", n)
					}
				}
			})
		}
	}
}

// lateAsking is a nestScript whose role asker (B when empty), woken by the
// end of the process it started, or sent "again", makes a call the policy
// asks about. The process waits for the file release, which is made once the
// main agent and ROLE-A have both read the output of their send and the asker
// that of its start: from then on no send is waiting and the process is
// background work, however slow the machine. A process that ends within the
// start call's own wait answers in the call and wakes nobody.
type lateAsking struct {
	*nestScript
	release string

	sentMu sync.Mutex
	sent   map[string]bool
	// manual leaves the release file for the test to make.
	manual bool
	asker  string
}

// returned says whether role has read what noteSent notes of it.
func (s *lateAsking) returned(role string) bool {
	s.sentMu.Lock()
	defer s.sentMu.Unlock()
	return s.sent[role]
}

// noteSent makes the release file once both senders' sends and the asker's
// start have returned.
func (s *lateAsking) noteSent(role string) error {
	s.sentMu.Lock()
	defer s.sentMu.Unlock()
	if s.sent == nil {
		s.sent = map[string]bool{}
	}
	s.sent[role] = true
	if s.manual || !s.sent["main"] || !s.sent["A"] || !s.sent[cmp.Or(s.asker, "B")] {
		return nil
	}
	return os.WriteFile(s.release, nil, 0o600)
}

func (s *lateAsking) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	last, outputs := "", 0
	for _, it := range sentInput(req) {
		switch v := it.(type) {
		case *openresponses.Message:
			if v.Role == openresponses.RoleUser {
				last, outputs = v.Text(), 0
			}
		case *openresponses.FunctionCallOutput:
			outputs++
		}
	}
	m := roleMark.FindStringSubmatch(fmt.Sprint(req.Instructions))
	role := "main"
	if m != nil {
		role = m[1]
	}
	asker := cmp.Or(s.asker, "B")
	// The senders' peer_create and peer_send have both returned, or the
	// asker's start has.
	if outputs == 2 && role != asker && (role == "main" || role == "A") || outputs == 1 && role == asker {
		if err := s.noteSent(role); err != nil {
			return err
		}
	}
	if m == nil || m[1] != asker || outputs > 0 || (!strings.Contains(last, "late result") && last != "again") {
		return s.nestScript.CreateStream(ctx, req, sink)
	}
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	c, err := em.FunctionCall("", "bash")
	if err != nil {
		return err
	}
	if err := c.Arguments(`{"command":"touch x"}`); err != nil {
		return err
	}
	if err := c.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// A nested peer that asks about a call after the main agent's send returned
// has the permission asked of the person, naming the peer, and their answer
// holds.
// With nobody to answer it waits for somebody; under -p the call is not
// run and the work ends.
func TestANestedPeersCallAskedAfterTheSendReturned(t *testing.T) {
	for _, how := range []string{"held", "held, denied", "held, -p", "held, attached later"} {
		t.Run(how, func(t *testing.T) {
			later := how == "held, attached later"
			allow := how == "held" || later
			nobody := how == "held, -p"
			send := sendTo("ay", "go")
			dir := t.TempDir()
			release := filepath.Join(t.TempDir(), "release")
			start, _ := json.Marshal(map[string]string{"action": "start", "command": fmt.Sprintf("while [ ! -e %q ]; do sleep 0.05; done; echo END", release)})
			// Whether the person is there when the touch is asked about:
			// in the other two variants they leave after the send
			// returned, before the process ends.
			leaves := nobody || later
			model := &lateAsking{release: release, manual: leaves, nestScript: &nestScript{calls: map[string][][2]string{
				"main": {
					{"peer_create", `{"name":"ay","description":"d","instructions":"You are ROLE-A.","tools":["peer_create","peer_send","bash","background"]}`},
					{"peer_send", send},
				},
				"A": {
					{"peer_create", `{"name":"bee","description":"d","instructions":"You are ROLE-B.","tools":["bash","background"]}`},
					{"peer_send", sendTo("bee", "start")},
				},
				"B": {{"background", string(start)}},
			}}}
			o := peerOptions(model, agentsession.NewMemoryStore(), dir, t.TempDir())
			o.Streamer = model // it reads that its send returned
			o.Policy.User.Allow = append(o.Policy.User.Allow, "background")
			o.OneShot = nobody
			sess, err := agent.New(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { sess.Close() })
			ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
			defer cancel()
			// The person stays attached after the run, to answer what is
			// asked later.
			done := sess.Answering()
			defer func() { done() }()
			before := inElicit()
			var mu sync.Mutex
			var asked []agentturn.Question
			subscribe := func() func() {
				return sess.Subscribe(func(_ context.Context, ev agentturn.Event) error {
					if q, ok := ev.(*agentturn.Question); ok {
						mu.Lock()
						asked = append(asked, *q)
						mu.Unlock()
						id := q.ID
						action := agenttool.ActionDecline
						// Only the touch is denied, not the process before it.
						if allow || (q.Call != nil && q.Call.Name != "bash") {
							action = agenttool.ActionAccept
						}
						go sess.Reply(ctx, id, agenttool.Answer{Action: action})
					}
					return nil
				})
			}
			unsubscribe := subscribe()
			defer func() { unsubscribe() }()
			// The calls of touch x the person was asked about.
			touches := func() []agentturn.Question {
				mu.Lock()
				defer mu.Unlock()
				var out []agentturn.Question
				for _, q := range asked {
					if q.Call != nil && q.Call.Name == "bash" {
						out = append(out, q)
					}
				}
				return out
			}
			made := func() bool {
				_, err := os.Stat(filepath.Join(dir, "x"))
				return err == nil
			}
			drive := func(input string) {
				t.Helper()
				end, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText(input))
				if err != nil || end.Reason != agentturn.ReasonDone {
					t.Fatalf("the run: %+v, %v", end, err)
				}
				if leaves {
					// The process runs as background work before it is
					// released, else it ends in its start call.
					for deadline := time.Now().Add(20 * time.Second); !model.returned("B"); time.Sleep(10 * time.Millisecond) {
						if time.Now().After(deadline) {
							t.Fatal("the peer's peer never started its process")
						}
					}
					done()
					unsubscribe()
					done, unsubscribe = func() {}, func() {}
					if err := os.WriteFile(release, nil, 0o600); err != nil {
						t.Fatal(err)
					}
				}
				if later {
					// Nobody answers: the permission waits.
					awaitElicit(t, before+1, 20*time.Second, "with nobody answering")
					if len(sess.Agent().Tasks()) == 0 || made() {
						t.Fatalf("with nobody answering: %d tasks, x made %v", len(sess.Agent().Tasks()), made())
					}
					unsubscribe, done = subscribe(), sess.Answering()
					// Asked because somebody attached: it was waiting, with
					// no backoff left that could ask it by accident, so the
					// bound is generous for a loaded machine.
					for deadline := time.Now().Add(15 * time.Second); len(touches()) == 0; time.Sleep(10 * time.Millisecond) {
						if time.Now().After(deadline) {
							t.Fatal("not asked once somebody attached")
						}
					}
				}
				if err := sess.Agent().WaitForTasks(ctx); err != nil {
					t.Fatal(err)
				}
				// And for the runs the late results start.
				if err := sess.Agent().WaitForIdle(ctx); err != nil {
					t.Fatal(err)
				}
			}

			drive("go")
			got := touches()
			if want := map[bool]int{false: 1, true: 0}[nobody]; len(got) != want {
				t.Fatalf("the person was asked %d times about the call, want %d: %+v", len(got), want, got)
			}
			if !nobody && !strings.Contains(got[0].Elicitation.Message, "bee") {
				t.Errorf("the question does not name the peer: %q", got[0].Elicitation.Message)
			}
			if made() != allow {
				t.Errorf("x made %v, want %v", made(), allow)
			}
			// The end of the peer's peer is passed up in the late result of
			// the message, which the main agent's model reads and repeats.
			if nobody && !slices.ContainsFunc(sess.Agent().State().Transcript, func(it openresponses.Item) bool {
				m, ok := it.(*openresponses.Message)
				return ok && m.Role == openresponses.RoleAssistant && strings.HasPrefix(m.Text(), "main woken: [The late result of your call") &&
					strings.Contains(m.Text(), "needs approval for a call, and nobody answered") &&
					strings.Contains(m.Text(), `[waiting on: bash {"command":"touch x"}]`)
			}) {
				t.Errorf("the main agent was not told of the call left waiting: %q", model.users["main"])
			}
		})
	}
}

// hangingB is a nestScript whose role B, its call made, does not answer
// until its run is cancelled; answered is told when the call has.
type hangingB struct {
	*nestScript
	answered chan struct{}
}

func (s hangingB) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if m := roleMark.FindStringSubmatch(fmt.Sprint(req.Instructions)); m != nil && m[1] == "B" {
		for _, it := range sentInput(req) {
			if _, ok := it.(*openresponses.FunctionCallOutput); ok {
				select {
				case s.answered <- struct{}{}:
				default:
				}
				<-ctx.Done()
				return ctx.Err()
			}
		}
	}
	return s.nestScript.CreateStream(ctx, req, sink)
}

// heldOpen is a model whose main agent, its message sent, goes on until its
// run is interrupted.
type heldOpen struct{ openresponses.Streamer }

func (s heldOpen) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	in := presented(req)
	if o, ok := in[len(in)-1].(*openresponses.FunctionCallOutput); ok && strings.HasPrefix(o.Output.Text, "The message to the peer ay,") &&
		!roleMark.MatchString(fmt.Sprint(req.Instructions)) {
		<-ctx.Done()
		return ctx.Err()
	}
	return s.Streamer.CreateStream(ctx, req, sink)
}

// A nested peer's background process goes on when the person interrupts the
// run that sent the message that reached the peer, once the peer's call has
// answered: it is no call of the interrupted run's own. The main agent lists
// it as the peer's and stops it.
func TestANestedPeersProcessOutlivesThePersonsInterruptOfTheSend(t *testing.T) {
	pidfile := filepath.Join(t.TempDir(), "server.pid")
	start, _ := json.Marshal(map[string]string{"action": "start", "command": serverCommand(pidfile)})
	model := hangingB{answered: make(chan struct{}, 1), nestScript: &nestScript{calls: map[string][][2]string{
		"main": {{"peer_create", createHolding("ay", "A")}, {"peer_send", sendTo("ay", "go")}},
		"A":    {{"peer_create", createPlain("bee", "B")}, {"peer_send", sendTo("bee", "start")}},
		"B":    {{"background", string(start)}},
	}}}
	o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	o.Streamer = heldOpen{model} // the run that sent is still going
	o.Policy.User.Allow = append(o.Policy.User.Allow, "background", "bash")
	o.Extensions = append(o.Extensions, tasks.New())
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	ran := make(chan *agentturn.RunEnd, 1)
	go func() {
		end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("go"))
		if err != nil {
			t.Log(err)
		}
		ran <- end
	}()
	pid := readPid(t, pidfile)
	defer syscall.Kill(pid, syscall.SIGKILL)
	if !alive(pid) {
		t.Fatalf("the server (pid %d) is not running before the interrupt", pid)
	}
	select {
	case <-model.answered:
	case <-ctx.Done():
		t.Fatal("the peer's call never answered")
	}
	sess.Abort()
	select {
	case end := <-ran:
		if end == nil || end.Reason != agentturn.ReasonAborted {
			t.Fatalf("the interrupted run: %+v", end)
		}
	case <-ctx.Done():
		t.Fatal("the run did not end")
	}
	runsOnAsThePeers(t, sess, "bee", 1, func() bool { return alive(pid) }, func() bool { return !alive(pid) })
}
