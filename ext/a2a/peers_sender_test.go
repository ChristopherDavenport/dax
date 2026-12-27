package a2a_test

// agent_send to sender says something to whoever sent an agent its message,
// while it goes on working.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// toldSender starts what an agent_send to sender returns.
const toldSender = "Sent to whoever sent you your message."

// pausing holds role once it has told its sender, until release closes.
func pausing(role string, release <-chan struct{}) func(context.Context, string, string, []string) error {
	hold := until(role, release)
	return func(ctx context.Context, r, last string, outs []string) error {
		if len(outs) == 0 || !strings.HasPrefix(outs[len(outs)-1], toldSender) {
			return nil
		}
		return hold(ctx, r, last, outs)
	}
}

// An agent not given agent_send tells the main agent something while it works, in
// every mode unasked: the message arrives framed with the agent's name while the
// task is open, and the answer later as the call's late result.
func TestAPeerTellsItsSenderWhileItWorks(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"", policy.ModePlan, policy.ModeDontAsk, policy.ModeBypass} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			release := make(chan struct{})
			model := script(map[string][][2]string{
				"main": {made("ay", "A", ""), sendAgent("ay", "go")},
				"A":    {sendAgent("sender", "found it")},
			})
			model.hook = pausing("A", release)
			sess, _, _ := rolesSession(t, model, func(o *agent.Options) {
				o.Policy = &policy.Settings{Builtin: true, Fallback: "ask", Mode: mode}
			})
			free := sync.OnceFunc(func() { close(release) })
			t.Cleanup(free)
			created := begun(t, sess)[0]
			waitUntil(t, "the message", func() bool {
				return model.told("main", `[Event from the agent "ay"`, "a message it sent while it goes on working", "found it")
			})
			if len(stillWorking(sess)) != 1 {
				t.Error("the message's task had ended when the agent's message arrived")
			}
			// The tools it was given, then its own, each once.
			if !strings.Contains(created, "with the tools read, write, edit,") || strings.Count(created, "task_output") != 1 || strings.Contains(created, "agent_send,") {
				t.Errorf("created = %q", created)
			}
			saw := model.of("A")
			if n := len(slices.DeleteFunc(slices.Clone(saw.tools), func(n string) bool { return n != daxa2a.AgentSendTool })); n != 1 {
				t.Errorf("the agent was offered %d agent_send, want 1", n)
			}
			if !strings.Contains(saw.instructions, "with agent_send to the agent `sender`") {
				t.Errorf("the agent's instructions do not say how to tell its sender: %s", saw.instructions)
			}
			free()
			rest(t, sess)
			// The answer is the late result of the message's call.
			if got := cameOf(sess); len(got) != 2 || !strings.Contains(got[1], "A says: "+toldSender) {
				t.Errorf("the calls came to %q, want the agent's final answer", got)
			}
		})
	}
}

// The sender of an agent's agent is its creator, not the main agent.
func TestANestedPeersSenderIsItsCreator(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	model := script(map[string][][2]string{
		"main": {makesWith("ay", "A", append([]string{"read"}, reachTools...)...), sendAgent("ay", "go")},
		"A":    {made("bee", "B", ""), sendAgent("bee", "from a")},
		"B":    {sendAgent("sender", "from below")},
	})
	model.hook = pausing("B", release)
	sess, _, _ := rolesSession(t, model, depth(2))
	free := sync.OnceFunc(func() { close(release) })
	t.Cleanup(free)
	begun(t, sess)
	waitUntil(t, "the message", func() bool { return model.told("A", `[Event from the agent "bee"`, "from below") })
	none := func() {
		t.Helper()
		if got := reports(t, sess); slices.ContainsFunc(got, func(r agentReport) bool { return r.Agent == "bee" }) {
			t.Errorf("the main agent has the messages %q, want none from bee", got)
		}
	}
	none()
	free()
	rest(t, sess)
	none()
}

// An agent not given agent_send reaches its sender alone: no configured agent,
// none of its creator's and none it creates, unasked; and it cannot hand
// agent_send on.
func TestAnAgentNotGivenAgentSendReachesItsSenderAlone(t *testing.T) {
	t.Parallel()
	const alone = "you may send to sender alone"
	up := serve(t, echoing{})
	calls := []struct {
		call [2]string
		want string
	}{
		{made("kid", "K", ""), "Created the agent kid"},
		{makesWith("two", "K", daxa2a.AgentSendTool), "is not one of your tools"},
		{made("six", "K", `,"tools":["read"],"agents":["kid"]`), "you cannot send to agents yourself"},
		{sendAgent("painter", "go"), alone},
		{[2]string{daxa2a.AgentSendTool, agentCall("painter", "go", `,"files":["a.txt"]`)}, alone},
		{sendAgent("other", "go"), alone},
		{sendAgent("kid", "go"), alone},
		{sendAgent("sender", "still here"), toldSender},
	}
	var mine [][2]string
	for _, c := range calls {
		mine = append(mine, c.call)
	}
	model := script(map[string][][2]string{
		"main": {made("other", "O", ""), makesWith("ay", "A", daxa2a.CreateTool, "read"), sendAgent("ay", "go")},
		"A":    mine,
	})
	got := make(chan []string, 1)
	model.answers = map[string]func([]string) string{"A": func(outs []string) string { got <- outs; return "done" }}
	sess, _, _ := rolesSession(t, model, func(o *agent.Options) {
		o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub,
			Remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, CardTimeout: patience})}
	})
	var mu sync.Mutex
	var asked []string
	answered(t, sess, agent.Rules{Reply: func(q agentturn.Question) agenttool.Answer {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, q.Elicitation.Message)
		return agenttool.Answer{Action: agenttool.ActionDecline}
	}})
	outs := next(t, got, "agent's calls")
	if len(outs) != len(calls) {
		t.Fatalf("outputs %q", outs)
	}
	for i, c := range calls {
		if !strings.Contains(outs[i], c.want) {
			t.Errorf("%s = %q, want %q", c.call, outs[i], c.want)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(asked) != 0 {
		t.Errorf("asked %q, want nobody asked", asked)
	}
}

// The name sender is no agent's (what a message to it may hold is
// TestAnAgentSendToSender's).
func TestTheNameSender(t *testing.T) {
	t.Parallel()
	sess, _, _ := rolesSession(t, script(map[string][][2]string{"main": {made("sender", "S", ""), {daxa2a.AgentsTool, `{}`}}}))
	if out := answered(t, sess, agent.Rules{}); len(out) != 2 || !strings.Contains(out[0], "means whoever sent you your message") || out[1] != "There are no agents." {
		t.Errorf("outputs %q", out)
	}
	err := daxa2a.Remote{Name: "sender", URL: "https://example.com"}.Check()
	if err == nil || !strings.Contains(err.Error(), "it means whoever sent an agent its message") {
		t.Errorf("a configured agent named sender: %v", err)
	}
}

// A task takes 32 messages: the 33rd's error is the call's result.
func TestAPeerTellsItsSenderAtMost32Times(t *testing.T) {
	t.Parallel()
	var mine [][2]string
	for i := range 33 {
		mine = append(mine, sendAgent("sender", fmt.Sprintf("note %d", i)))
	}
	model := script(map[string][][2]string{"main": {made("ay", "A", ""), sendAgent("ay", "go")}, "A": mine})
	got := make(chan []string, 1)
	model.answers = map[string]func([]string) string{"A": func(outs []string) string { got <- outs; return "done" }}
	sess, _, _ := rolesSession(t, model)
	answered(t, sess, agent.Rules{})
	outs := next(t, got, "agent's calls")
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
