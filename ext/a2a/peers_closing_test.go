package a2a_test

// What is recorded, and told to the resumed session, of an agent's task that the
// session's close finds.

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	a2amcp "github.com/ChristopherDavenport/a2a-mcp"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/extension"
)

// endsOn are the reasons of the ended records of tasks on a session's record, by the
// call each is of.
func endsOn(t *testing.T, s *agentsession.Session) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, e := range s.Entries() {
		c, ok := e.(*agentsession.CustomEntry)
		if !ok || c.NS != agenttool.BackgroundNS {
			continue
		}
		var b agenttool.Background
		if err := json.Unmarshal(c.Data, &b); err != nil {
			t.Fatal(err)
		}
		if b.Kind == agenttool.BackgroundKindTask && b.Phase != agenttool.BackgroundStarted {
			out[b.ID] = append(out[b.ID], b.Reason)
		}
	}
	return out
}

// ended fails the test unless the record holds the end of one task, once, for reason.
func ended(t *testing.T, name string, s *agentsession.Session, reason string) {
	t.Helper()
	var all [][]string
	for _, reasons := range endsOn(t, s) {
		all = append(all, reasons)
	}
	// What the agent that had the task said of its end follows the reason.
	if len(all) != 1 || len(all[0]) != 1 || !strings.HasPrefix(all[0][0]+": ", reason+": ") {
		t.Errorf("%s: the ends on the record are %q, want %q once", name, all, reason)
	}
}

// asItCloses is an extension that calls fn once as the session closes: before any of
// its tasks is cancelled, and before what an extension registered before it does at the
// close.
func asItCloses(fn func()) extension.Extension {
	return extension.Extension{Name: "as-it-closes", Kit: func(env extension.Env) ([]agentkit.Option, error) {
		once := sync.OnceFunc(fn)
		env.OnClose(once)
		if e, ok := env.(interface {
			EndsWithSession(func(agentturn.KeptTask) bool)
		}); ok {
			e.EndsWithSession(func(agentturn.KeptTask) bool { once(); return false })
		}
		return nil, nil
	}}
}

// The one task of a session's main agent.
func onlyTask(t *testing.T, s *agent.Session) agenttool.Task {
	t.Helper()
	tasks := s.Agent().Tasks()
	if len(tasks) != 1 {
		t.Fatalf("the main agent holds %d tasks, want one", len(tasks))
	}
	for _, task := range tasks {
		return task
	}
	return nil
}

// A made agent that answers as the session closes has its answer delivered: the task is
// recorded as completed, once, and the resumed session's first request holds the answer
// and nothing of a task that the close ended.
func TestAnAnswerThatComesAsTheSessionClosesReachesTheResumedModel(t *testing.T) {
	t.Parallel()
	const answer = "the answer is forty-two"
	for _, heard := range []bool{true, false} {
		// Not heard, the task is completed at the agent and the session has not learnt of it.
		name := map[bool]string{true: "heard", false: "not heard"}[heard]
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			gate := make(chan struct{})
			model := script(map[string][][2]string{"main": {makesWith("scout", "A", "read"), sendAgent("scout", "go")}})
			model.answers = map[string]func([]string) string{"A": func([]string) string { return answer }}
			model.hook = func(ctx context.Context, role, _ string, _ []string) error {
				if role != "A" {
					return nil
				}
				select {
				case <-gate:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			var task agenttool.Task
			var (
				s *agent.Session
				o agent.Options
				w *daxa2a.Watch
			)
			s, o, w = rolesSession(t, model, func(o *agent.Options) {
				o.Extensions = append(o.Extensions, asItCloses(func() {
					close(gate)
					if heard {
						<-task.Done()
						return
					}
					_, id, _ := a2amcp.SplitTaskID(task.ID())
					for done := false; !done; time.Sleep(time.Millisecond) {
						var err error
						if done, err = w.Completed(t.Context(), "scout", id); err != nil {
							t.Error(err)
							return
						}
					}
				}))
			})
			begun(t, s)
			task = onlyTask(t, s)
			model.then(map[string][][2]string{"main": {}})
			resumed := reopened(t, s, o, model)
			main, err := o.Store.Open(t.Context(), resumed.ID())
			if err != nil {
				t.Fatal(err)
			}
			ended(t, "main", main, "completed")
			verifies(t, "main", main, o.Store)
			answered(t, resumed, agent.Rules{})
			if n := strings.Count(strings.Join(model.of("main").everRead, "\n"), answer); n != 1 {
				t.Errorf("the resumed session's request held the answer %d times, want once: %q", n, model.of("main").everRead)
			}
			if model.told("main", "ended when the session closed") {
				t.Errorf("the resumed session was told that the close ended it: %q", model.of("main").users)
			}
		})
	}
}

// A made agent's task still going, and one whose agent waits for the person's answer to a
// call with a command left running, are ended by the close: recorded so, once, and told once
// to the resumed session.
func TestAMadeAgentsTaskThatGoesOnEndsWithTheSession(t *testing.T) {
	t.Parallel()
	for _, parked := range []bool{false, true} {
		name := map[bool]string{true: "waits for an approval", false: "at work"}[parked]
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pidfile := filepath.Join(t.TempDir(), "pid")
			calls := [][2]string{startIn(serving(pidfile))}
			if parked {
				calls = append(calls, [2]string{"bash", `{"command":"echo x > asked"}`})
			}
			model := script(map[string][][2]string{"main": {makesWith("scout", "A", "background", "bash"), sendAgent("scout", "go")}, "A": calls})
			s, o, _ := rolesSession(t, model)
			// The command writes a file, which the person allows; the next call waits.
			var asks atomic.Int32
			waits := make(chan struct{})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			stop := replying(ctx, s, func(agentturn.Question) agenttool.Answer {
				if asks.Add(1) == 1 {
					return agenttool.Answer{Action: agenttool.ActionAccept}
				}
				close(waits)
				<-ctx.Done()
				return agenttool.Answer{Action: agenttool.ActionCancel}
			})
			defer stop()
			at := contextOf(t, begun(t, s)[1])
			pid := pidIn(t, pidfile)
			if parked {
				<-waits
			}
			model.then(map[string][][2]string{"main": {}})
			start := time.Now()
			resumed := reopened(t, s, o, model)
			t.Logf("the close and the resume took %v", time.Since(start))
			waitUntil(t, "the agent's command to be stopped", func() bool { return !runs(pid) })
			main, err := o.Store.Open(t.Context(), resumed.ID())
			if err != nil {
				t.Fatal(err)
			}
			ended(t, "main", main, "cancelled: session closed")
			answered(t, resumed, agent.Rules{})
			told := 0
			for _, u := range model.of("main").users {
				if strings.Contains(u, "The task of the agent scout in the context") && strings.Contains(u, at) && strings.Contains(u, "ended when the session closed") {
					told++
				}
			}
			if told != 1 {
				t.Errorf("the resumed session was told %d times that the task ended, want once: %q", told, model.of("main").users)
			}
			if got := strings.Join(model.of("main").users, "\n") + model.of("main").read; strings.Contains(got, "lost") {
				t.Errorf("the resumed session was told of a lost task: %q", got)
			}
		})
	}
}

// The work a made agent gave another it made has one end on its record when the session
// closes, and the giver's own has one on the main agent's.
func TestANestedTaskEndsOnceAsTheSessionCloses(t *testing.T) {
	t.Parallel()
	g := givesOn(t, false)
	if err := g.s.Close(); err != nil {
		t.Fatal(err)
	}
	main, err := g.o.Store.Open(t.Context(), g.s.ID())
	if err != nil {
		t.Fatal(err)
	}
	ended(t, "main", main, "cancelled: session closed")
	ended(t, "ay", childOf(t, g.o.Store, g.s.ID(), contextOf(t, g.sent)), "cancelled: session closed")
	if got := g.painted(t); got != "interrupted" {
		t.Errorf("the painter's run is %q, want it interrupted", got)
	}
}

// Work at an agent the user configured has no end when the session closes, whoever gave it.
func TestWorkAtAConfiguredAgentHasNoEndAsTheSessionCloses(t *testing.T) {
	t.Parallel()
	g := givesOn(t, true)
	if err := g.s.Close(); err != nil {
		t.Fatal(err)
	}
	if ends := endsOn(t, childOf(t, g.o.Store, g.s.ID(), contextOf(t, g.sent))); len(ends) != 0 {
		t.Errorf("ay's record holds the ends %q, want none", ends)
	}
	if n := g.up.count("tasks/cancel"); n != 0 {
		t.Errorf("the configured agent got %d cancels, want none", n)
	}
}
