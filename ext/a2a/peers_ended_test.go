package a2a_test

// What becomes of the work a made agent has given others when its own task ends.

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/extension"
)

// giving is a session whose main agent made ay, and ay has given work to painter,
// which the user configured, or which ay made itself.
type giving struct {
	s     *agent.Session
	o     agent.Options
	model *roles
	// up is the user's painter, which has a task of its own only when configured.
	up *served
	// sent is what the main agent's agent_send returned.
	sent string
	// answer has painter answer, and fail has ay's model fail once.
	answer, fail chan struct{}
	// lingers is how long ay's own painter takes to stop once it is cancelled.
	lingers time.Duration
}

// givesOn makes one, configured or made, and waits until ay's record says that the work
// is handed over. The options are changed by edit last.
func givesOn(t *testing.T, configured bool, edit ...func(*agent.Options)) *giving {
	t.Helper()
	g := &giving{answer: make(chan struct{}), fail: make(chan struct{})}
	g.up = frontAgent(t, gated{g.answer})
	t.Cleanup(func() {
		select {
		case <-g.answer:
		default:
			close(g.answer)
		}
	})
	if configured {
		g.model = script(map[string][][2]string{
			"main": {made("ay", "A", `,"tools":["read"],"agents":["painter"]`), sendAgent("ay", "go")},
			"A":    {sendAgent("painter", "paint")},
		})
	} else {
		// ay does not reach the user's painter, so the name is free to it.
		g.model = script(map[string][][2]string{
			"main": {makesWith("ay", "A", daxa2a.CreateTool, daxa2a.AgentSendTool, "read"), sendAgent("ay", "go")},
			"A":    {makesWith("painter", "P", "read"), sendAgent("painter", "paint")},
		})
	}
	over := false
	g.model.hook = func(ctx context.Context, role, _ string, outs []string) error {
		switch {
		case role == "P":
			select {
			case <-g.answer:
			case <-ctx.Done():
				time.Sleep(g.lingers)
				return ctx.Err()
			}
		case role == "A" && len(outs) > 0 && strings.Contains(outs[len(outs)-1], handedBack) && !over:
			// The one request ay makes with its work handed over.
			over = true
			select {
			case <-g.fail:
				return errors.New("the model is gone")
			case <-g.answer:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}
	g.s, g.o, _ = rolesSession(t, g.model, func(o *agent.Options) {
		// ay goes on once its message is handed back.
		o.Streamer = g.model
		o.Policy.User.Allow = append(o.Policy.User.Allow, "peer(painter)")
		o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub, CardTimeout: patience,
			Remotes: []daxa2a.Remote{{Name: "painter", URL: g.up.URL}}}), tasks.New()}
		for _, f := range edit {
			f(o)
		}
	})
	g.sent = begun(t, g.s)[1]
	waitUntil(t, "ay to have handed the work over", func() bool {
		return strings.Contains(g.ay(t), `agent \"painter\"; task`)
	})
	return g
}

// ay is all of the record of ay's session.
func (g *giving) ay(t *testing.T) string {
	t.Helper()
	return entriesOf(t, childOf(t, g.o.Store, g.s.ID(), contextOf(t, g.sent)))
}

// end ends ay's task that way, and waits until the main agent has read it: what it read.
func (g *giving) end(t *testing.T, how string) string {
	t.Helper()
	switch how {
	case "cancel":
		g.model.then(map[string][][2]string{"main": {{daxa2a.AgentCancelTool, `{"agent":"ay","task":"` + taskOf(t, g.sent) + `"}`}}})
		answered(t, g.s, agent.Rules{})
	case "failure":
		close(g.fail)
	case "answer":
		close(g.answer)
	}
	rest(t, g.s)
	return lateOf(g.s, g.sent)
}

// The end of work that takes a while to stop is on the record of the agent that gave it:
// the way to the agent that works is not closed before it has ended.
func TestTheEndOfWorkThatStopsSlowlyIsOnTheRecord(t *testing.T) {
	t.Parallel()
	g := givesOn(t, false)
	g.lingers = 500 * time.Millisecond
	g.end(t, "cancel")
	if ay := g.ay(t); !strings.Contains(ay, `"reason":"cancelled: the task of the agent that began it ended: agent `) {
		t.Errorf("ay's record does not say why the work it gave ended:\n%s", ay)
	}
	if got := g.painted(t); got != "interrupted" {
		t.Errorf("the painter's run is %q, want it interrupted", got)
	}
}

// painted is the state of the one task of ay's own painter, read on its record.
func (g *giving) painted(t *testing.T) string {
	t.Helper()
	ay := childOf(t, g.o.Store, g.s.ID(), contextOf(t, g.sent))
	for _, e := range madeBy(t, g.o.Store, ay.Header().ID).Entries() {
		if r, ok := e.(*agentsession.RunEntry); ok && r.Phase == agentsession.RunEnd {
			return r.Reason
		}
	}
	return "going"
}

// Work ends with the task of the agent that gave it at an agent dax made, whatever its
// name. At one the user configured it goes on when that agent failed, and a cancel
// reaches it.
//
// Serial: a wrong cancel has 300 ms to come, which under load it might not do.
func TestWhatEndsWithTheAgentThatGaveIt(t *testing.T) {
	const cut, on = "The work it had given painter was cancelled with it.", "The work it had given painter goes on there, and nobody is told of its end."
	for _, tc := range []struct {
		how        string
		configured bool
		cancels    int
		painted    string
		told       string
	}{
		{"cancel", true, 1, "", cut},
		{"failure", true, 0, "", on},
		{"answer", true, 0, "", ""},
		{"cancel", false, 0, "interrupted", cut},
		{"failure", false, 0, "interrupted", cut},
		{"answer", false, 0, "done", ""},
	} {
		at := "made"
		if tc.configured {
			at = "configured"
		}
		t.Run(filepath.Join(at, tc.how), func(t *testing.T) {
			g := givesOn(t, tc.configured)
			read := g.end(t, tc.how)
			if want := map[string]string{"cancel": "canceled", "failure": "the model is gone", "answer": "A says:"}[tc.how]; !strings.Contains(read, want) {
				t.Errorf("the main agent read %q, want %q in it", read, want)
			}
			if n := strings.Count(read, "The work it had given"); tc.told == "" && n > 0 || tc.told != "" && (n != 1 || !strings.HasSuffix(read, "\n"+tc.told)) {
				t.Errorf("the main agent read %q, want it to end in %q", read, tc.told)
			}
			// lateOf is of the transcript: the record has it, and a request had it.
			main, err := g.o.Store.Open(t.Context(), g.s.ID())
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(entriesOf(t, main), tc.told) || !strings.Contains(strings.Join(g.model.of("main").everRead, "\n"), tc.told) {
				t.Errorf("%q is not on the main agent's record, or was in no request", tc.told)
			}
			// Nothing closed the session. What goes on, or was cancelled at a configured
			// agent, has no end on the record of the agent that gave it.
			reason := `"reason":"cancelled: the task of the agent that began it ended: agent `
			waitUntil(t, "ay's record to say why its work ended", func() bool {
				return strings.Contains(g.ay(t), reason) == (!tc.configured && tc.told != "")
			})
			if strings.Contains(g.ay(t), "session closed") {
				t.Error("ay's record says that the session closed")
			}
			if !tc.configured {
				waitUntil(t, "the made painter's run to end "+tc.painted, func() bool { return g.painted(t) == tc.painted })
				if n := g.up.sent() + g.up.count("tasks/cancel"); n != 0 {
					t.Errorf("the user's own painter was called %d times", n)
				}
				return
			}
			if tc.cancels > 0 {
				waitUntil(t, "the cancel to arrive", func() bool { return g.up.count("tasks/cancel") > 0 })
			}
			time.Sleep(300 * time.Millisecond)
			if n := g.up.count("tasks/cancel"); n != tc.cancels {
				t.Errorf("the configured agent got %d cancels, want %d", n, tc.cancels)
			}
		})
	}
}

// Work left going at a configured agent is cancelled when the agent that gave it is
// closed, and the close says so: what was said of it before no longer holds.
func TestACloseSaysTheWorkLeftGoingIsCancelled(t *testing.T) {
	t.Parallel()
	g := givesOn(t, true)
	g.end(t, "failure")
	g.model.then(map[string][][2]string{"main": {{daxa2a.CloseTool, `{"name":"ay"}`}}})
	if got, want := answered(t, g.s, agent.Rules{})[0], "Closed the agent ay.\nThe work it had given painter was cancelled with it."; got != want {
		t.Errorf("the close said %q, want %q", got, want)
	}
	waitUntil(t, "the cancel to arrive", func() bool { return g.up.count("tasks/cancel") == 1 })
}
