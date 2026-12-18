package a2a_test

// The questions a nested peer's run puts to the person, and what becomes
// of a call it asks about after the main agent's send has returned.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// askBranch is an extension whose tool puts a question of its own to the
// person, as an MCP server's tool may (an elicitation).
func askBranch() extension.Extension {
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
			return agenttool.Result{Output: openresponses.FunctionCallOutputData{Text: "answered " + string(a.Action)}}, nil
		})
	return extension.Extension{
		Name:   "test-ask",
		Policy: policy.Rules{Allow: []string{"ask_branch"}},
		Tools:  func(extension.ToolEnv) []agenttool.Tool { return []agenttool.Tool{ask} },
	}
}

// A question a tool itself puts inside a peer's run reaches the person
// naming that peer, once, at whatever level it is.
func TestAToolsQuestionInAPeersRunNamesThePeer(t *testing.T) {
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
	o.Extensions = append(o.Extensions, askBranch())
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var mu sync.Mutex
	var asked []string
	end, err := agent.Drive(ctx, sess, agent.Rules{Reply: func(q agentturn.Question) agenttool.Answer {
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
	want := []string{"a tool asks: [the peer ay] which branch?", "a tool asks: [the peer bee] which branch?"}
	if strings.Join(asked, "\n") != strings.Join(want, "\n") {
		t.Errorf("the person was asked %q, want %q", asked, want)
	}
}

// lateAsking is a nestScript whose role B, woken by the end of the
// process it started, or sent "again", makes a call the policy asks
// about. The process waits for the file release, which is made once the
// main agent and ROLE-A have both read the output of their send: from then
// on no send is waiting, however slow the machine.
type lateAsking struct {
	*nestScript
	release string

	sentMu sync.Mutex
	sent   map[string]bool
}

// noteSent makes the release file once both senders' sends have returned.
func (s *lateAsking) noteSent(role string) error {
	s.sentMu.Lock()
	defer s.sentMu.Unlock()
	if s.sent == nil {
		s.sent = map[string]bool{}
	}
	s.sent[role] = true
	if !s.sent["main"] || !s.sent["A"] {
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
	if outputs == 2 && (m == nil || m[1] == "A") {
		// Its peer_create and its peer_send have both returned.
		role := "main"
		if m != nil {
			role = m[1]
		}
		if err := s.noteSent(role); err != nil {
			return err
		}
	}
	if m == nil || m[1] != "B" || outputs > 0 || (!strings.Contains(last, "late result") && last != "again") {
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

// A nested peer that asks about a call after the main agent's send was
// handed back as a task, or in a message sent in the background, is not
// answered in the person's place: the send's late result names the call,
// and the next message down the chain has the peer make it again, asked
// of the person, naming the peer.
func TestANestedPeersCallAskedAfterTheSendReturnedStaysAnswerable(t *testing.T) {
	for _, how := range []string{"held", "background"} {
		t.Run(how, func(t *testing.T) {
			send := sendTo("ay", "go")
			if how == "background" {
				send = `{"peer":"ay","input":"go","background":true}`
			}
			dir := t.TempDir()
			release := filepath.Join(t.TempDir(), "release")
			start, _ := json.Marshal(map[string]string{"action": "start", "command": fmt.Sprintf("while [ ! -e %q ]; do sleep 0.05; done; echo END", release)})
			model := &lateAsking{release: release, nestScript: &nestScript{calls: map[string][][2]string{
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
			o.Policy.User.Allow = append(o.Policy.User.Allow, "background")
			sess, err := agent.New(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { sess.Close() })
			ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
			defer cancel()
			// The person stays attached after the run, to answer what is
			// asked later.
			defer sess.Answering()()
			var mu sync.Mutex
			var asked []agentturn.Question
			defer sess.Subscribe(func(_ context.Context, ev agentturn.Event) error {
				if q, ok := ev.(*agentturn.Question); ok {
					mu.Lock()
					asked = append(asked, *q)
					mu.Unlock()
					id := q.ID
					go sess.Reply(ctx, id, agenttool.Answer{Action: agenttool.ActionAccept})
				}
				return nil
			})()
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
			drive := func(input string) {
				t.Helper()
				end, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText(input))
				if err != nil || end.Reason != agentturn.ReasonDone {
					t.Fatalf("the run: %+v, %v", end, err)
				}
				if err := sess.Agent().WaitForTasks(ctx); err != nil {
					t.Fatal(err)
				}
			}
			made := func() bool {
				_, err := os.Stat(filepath.Join(dir, "x"))
				return err == nil
			}

			drive("go")
			if got := touches(); len(got) != 0 || made() {
				t.Fatalf("after the send returned: asked %d times, x made %v", len(got), made())
			}
			if last := lastAnswer(sess); !strings.Contains(last, `agent "bee" needs input before it can finish: 1 pending tool call(s): bash(`) {
				t.Errorf("the main agent was not told of the pending call: %q", last)
			}

			model.mu.Lock()
			model.calls["main"] = [][2]string{{"peer_send", sendTo("ay", "again")}}
			model.calls["A"] = [][2]string{{"peer_send", sendTo("bee", "again")}}
			model.mu.Unlock()
			drive("again")
			got := touches()
			if len(got) != 1 || !strings.Contains(got[0].Elicitation.Message, "bee") {
				t.Errorf("the person was asked %d times about the call, want once, naming bee: %+v", len(got), got)
			}
			if !made() {
				t.Error("the allowed command did not run")
			}
		})
	}
}

// hangingB is a nestScript whose role B, its call made, does not answer
// until its run is cancelled.
type hangingB struct{ *nestScript }

func (s hangingB) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if m := roleMark.FindStringSubmatch(fmt.Sprint(req.Instructions)); m != nil && m[1] == "B" {
		for _, it := range sentInput(req) {
			if _, ok := it.(*openresponses.FunctionCallOutput); ok {
				<-ctx.Done()
				return ctx.Err()
			}
		}
	}
	return s.nestScript.CreateStream(ctx, req, sink)
}

// A nested peer's background process ends when the person interrupts the
// foreground send that reached the peer.
func TestANestedPeersProcessEndsWhenThePersonInterruptsTheSend(t *testing.T) {
	pidfile := filepath.Join(t.TempDir(), "server.pid")
	start, _ := json.Marshal(map[string]string{"action": "start", "command": serverCommand(pidfile)})
	model := hangingB{&nestScript{calls: map[string][][2]string{
		"main": {{"peer_create", createHolding("ay", "A")}, {"peer_send", sendTo("ay", "go")}},
		"A":    {{"peer_create", createPlain("bee", "B")}, {"peer_send", sendTo("bee", "start")}},
		"B":    {{"background", string(start)}},
	}}}
	o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	o.Policy.User.Allow = append(o.Policy.User.Allow, "background", "bash")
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
	sess.Abort()
	select {
	case end := <-ran:
		if end == nil || end.Reason != agentturn.ReasonAborted {
			t.Fatalf("the interrupted run: %+v", end)
		}
	case <-ctx.Done():
		t.Fatal("the run did not end")
	}
	if !gone(pid) {
		t.Errorf("pid %d still runs after the interrupt", pid)
	}
}
