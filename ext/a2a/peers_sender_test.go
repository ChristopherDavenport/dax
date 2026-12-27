//go:build oldroute

package a2a_test

// peer_send to the peer sender says something to whoever sent an agent its
// message, while it goes on working.

import (
	"context"
	"encoding/json"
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

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// toldSender starts what a peer_send to sender returns.
const toldSender = "Sent to whoever sent you your message."

// tell is the arguments of a peer_send to sender.
func tell(input string) string { return sendTo("sender", input) }

// pausing is a nestScript whose agent of role, once it has told its sender,
// answers only when release closes. It keeps what that role was offered.
type pausing struct {
	*nestScript
	role    string
	release chan struct{}

	mu           sync.Mutex
	tools        []string
	instructions string
}

func (p *pausing) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if m := roleMark.FindStringSubmatch(fmt.Sprint(req.Instructions)); m != nil && m[1] == p.role {
		p.mu.Lock()
		p.tools, p.instructions = nil, fmt.Sprint(req.Instructions)
		for _, t := range req.Tools {
			p.tools = append(p.tools, toolName(t))
		}
		p.mu.Unlock()
		in := sentInput(req)
		if o, ok := in[len(in)-1].(*openresponses.FunctionCallOutput); ok && strings.HasPrefix(o.Output.Text, toldSender) {
			select {
			case <-p.release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	return p.nestScript.CreateStream(ctx, req, sink)
}

// offered is the tools and instructions of the role's last request.
func (p *pausing) offered() ([]string, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.tools), p.instructions
}

// working reports whether a task of the session's still works.
func working(sess *agent.Session) bool {
	for _, task := range sess.Agent().Tasks() {
		select {
		case <-task.Done():
		default:
			return true
		}
	}
	return false
}

// senders are the peers whose messages the main conversation holds.
func senders(t *testing.T, sess *agent.Session) []string {
	t.Helper()
	var out []string
	for _, it := range sess.Agent().State().Transcript {
		if ev, ok := agenttool.EventOf(it); ok {
			var d struct{ Agent string }
			if err := json.Unmarshal(ev.Data, &d); err != nil {
				t.Fatal(err)
			}
			out = append(out, d.Agent)
		}
	}
	return out
}

// A peer not given peer_send tells the main agent something while it works,
// in every mode unasked: the message arrives framed with the peer's name
// while the task is open, and the answer later as the call's late result.
func TestAPeerTellsItsSenderWhileItWorks(t *testing.T) {
	for _, mode := range []string{"", policy.ModePlan, policy.ModeDontAsk, policy.ModeBypass} {
		t.Run(mode, func(t *testing.T) {
			model := &pausing{role: "A", release: make(chan struct{}), nestScript: &nestScript{calls: map[string][][2]string{
				"main": {{daxa2a.CreateTool, createPlain("ay", "A")}, {daxa2a.SendTool, sendTo("ay", "go")}},
				"A":    {{daxa2a.SendTool, tell("found it")}},
			}}}
			o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
			o.Policy = &policy.Settings{Builtin: true, Fallback: "ask", Mode: mode}
			sess, err := agent.New(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { sess.Close() })
			free := sync.OnceFunc(func() { close(model.release) })
			t.Cleanup(free)
			out := startMain(t, sess, "go")
			waitUntil(t, "the message", func() bool {
				return model.read("main", `[Event from the peer "ay"`, "a message it sent while it goes on working", "found it")
			})
			if !working(sess) {
				t.Error("the message's task had ended when the peer's message arrived")
			}
			// The tools it was given, then its own, each once.
			created := out[0]
			if !strings.Contains(created, "with the tools read, write, edit,") || strings.Count(created, "task_output") != 1 || strings.Contains(created, "peer_send,") {
				t.Errorf("created = %q", created)
			}
			tools, instructions := model.offered()
			if n := len(slices.DeleteFunc(tools, func(n string) bool { return n != daxa2a.SendTool })); n != 1 {
				t.Errorf("the peer was offered %d peer_send, want 1", n)
			}
			if !strings.Contains(instructions, "with peer_send to the peer `sender`") {
				t.Errorf("the peer's instructions do not say how to tell its sender: %s", instructions)
			}
			free()
			// The answer is the late result of the message's call.
			if got := settle(t, sess); len(got) != 2 || !strings.Contains(got[1], "A says: "+toldSender) {
				t.Errorf("the calls came to %q, want the peer's final answer", got)
			}
		})
	}
}

// A nested peer's sender is its creator, not the main agent.
func TestANestedPeersSenderIsItsCreator(t *testing.T) {
	model := &pausing{role: "B", release: make(chan struct{}), nestScript: &nestScript{calls: map[string][][2]string{
		"main": {{daxa2a.CreateTool, createHolding("ay", "A")}, {daxa2a.SendTool, sendTo("ay", "go")}},
		"A":    {{daxa2a.CreateTool, createPlain("bee", "B")}, {daxa2a.SendTool, sendTo("bee", "from a")}},
		"B":    {{daxa2a.SendTool, tell("from below")}},
	}}}
	sess := newSession(t, model, agentsession.NewMemoryStore())
	free := sync.OnceFunc(func() { close(model.release) })
	t.Cleanup(free)
	startMain(t, sess, "go")
	waitUntil(t, "the message", func() bool {
		return model.read("A", `[Event from the peer "bee"`, "from below")
	})
	if got := senders(t, sess); slices.Contains(got, "bee") {
		t.Errorf("the main agent has messages from %q, want none from bee", got)
	}
	free()
	settle(t, sess)
	if got := senders(t, sess); slices.Contains(got, "bee") {
		t.Errorf("the main agent has messages from %q, want none from bee", got)
	}
}

// A peer not given peer_send reaches its sender alone: no configured peer,
// none of its creator's and none it creates, unasked; and it cannot hand
// peer_send on.
func TestAPeerNotGivenPeerSendReachesItsSenderAlone(t *testing.T) {
	const alone = "you may send to the peer sender alone"
	up := serve(t, echoing{})
	calls := []struct{ tool, args, want string }{
		{daxa2a.CreateTool, createPlain("kid", "K"), "Created the peer kid"},
		{daxa2a.CreateTool, `{"name":"two","description":"d","tools":["peer_send"]}`, "is not one of your tools"},
		{daxa2a.CreateTool, `{"name":"six","description":"d","tools":["read"],"peers":["kid"]}`, "you cannot send to peers yourself"},
		{daxa2a.SendTool, sendTo("painter", "go"), alone},
		{daxa2a.SendTool, `{"peer":"painter","input":"go","files":["a.txt"]}`, alone},
		{daxa2a.SendTool, sendTo("other", "go"), alone},
		{daxa2a.SendTool, sendTo("kid", "go"), alone},
		{daxa2a.SendTool, tell("still here"), toldSender},
	}
	var mine [][2]string
	for _, c := range calls {
		mine = append(mine, [2]string{c.tool, c.args})
	}
	got := make(chan []string, 1)
	model := &nestScript{calls: map[string][][2]string{
		"main": {
			{daxa2a.CreateTool, createPlain("other", "O")},
			{daxa2a.CreateTool, `{"name":"ay","description":"d","instructions":"You are ROLE-A.","tools":["peer_create","read"]}`},
			{daxa2a.SendTool, sendTo("ay", "go")},
		},
		"A": mine,
	}, answers: map[string]func([]string) string{"A": func(outs []string) string {
		got <- outs
		return "done"
	}}}
	o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub,
		Remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, CardTimeout: 2 * time.Second})}
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	var asked []string
	var mu sync.Mutex
	end, err := driven(t, ctx, sess, agent.Rules{Reply: func(q agentturn.Question) agenttool.Answer {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, q.Elicitation.Message)
		return agenttool.Answer{Action: agenttool.ActionDecline}
	}}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	outs := <-got
	if len(outs) != len(calls) {
		t.Fatalf("outputs %q", outs)
	}
	for i, c := range calls {
		if !strings.Contains(outs[i], c.want) {
			t.Errorf("%s %s = %q, want %q", c.tool, c.args, outs[i], c.want)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(asked) != 0 {
		t.Errorf("asked %q, want nobody asked", asked)
	}
}

// The name sender is no peer's, a message to it takes no files and no
// conversation, and the main agent has no sender.
func TestTheNameSender(t *testing.T) {
	const nobody, alone = "nobody is listening", "takes the message alone"
	calls := []struct{ tool, args, want string }{
		{daxa2a.CreateTool, `{"name":"sender","description":"d"}`, "means whoever sent you your message"},
		{daxa2a.ListTool, `{}`, "No peers"},
		{daxa2a.SendTool, tell("hi"), nobody},
		{daxa2a.SendTool, `{"peer":"sender","input":"hi","files":["a.txt"]}`, alone},
		{daxa2a.SendTool, `{"peer":"sender","input":"hi","conversation":"main"}`, alone},
	}
	var mine [][2]string
	for _, c := range calls {
		mine = append(mine, [2]string{c.tool, c.args})
	}
	sess := newSession(t, &nestScript{calls: map[string][][2]string{"main": mine}}, agentsession.NewMemoryStore())
	out := driveMain(t, sess, "go")
	if len(out) != len(calls) {
		t.Fatalf("outputs %q", out)
	}
	for i, c := range calls {
		if !strings.Contains(out[i], c.want) {
			t.Errorf("%s %s = %q, want %q", c.tool, c.args, out[i], c.want)
		}
	}
	err := daxa2a.Remote{Name: "sender", URL: "https://example.com"}.Check()
	if err == nil || !strings.Contains(err.Error(), "it means whoever sent an agent its message") {
		t.Errorf("a configured peer named sender: %v", err)
	}
}

// A task takes 32 messages: the 33rd's error is the call's result.
func TestAPeerTellsItsSenderAtMost32Times(t *testing.T) {
	var mine [][2]string
	for i := range 33 {
		mine = append(mine, [2]string{daxa2a.SendTool, tell(fmt.Sprintf("note %d", i))})
	}
	got := make(chan []string, 1)
	model := &nestScript{calls: map[string][][2]string{
		"main": {{daxa2a.CreateTool, createPlain("ay", "A")}, {daxa2a.SendTool, sendTo("ay", "go")}},
		"A":    mine,
	}, answers: map[string]func([]string) string{"A": func(outs []string) string {
		got <- outs
		return "done"
	}}}
	sess := newSession(t, model, agentsession.NewMemoryStore())
	driveMain(t, sess, "go")
	outs := <-got
	if len(outs) != 33 {
		t.Fatalf("outputs %q", outs)
	}
	for i, out := range outs[:32] {
		if !strings.HasPrefix(out, toldSender) {
			t.Errorf("message %d = %q", i, out)
		}
	}
	if !strings.Contains(outs[32], "the task has sent 32 messages, the limit") || strings.Contains(outs[32], toldSender) {
		t.Errorf("the 33rd = %q, want the limit's error", outs[32])
	}
}
