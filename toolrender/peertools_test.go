package toolrender

import (
	"slices"
	"testing"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentsession"

	"github.com/ChristopherDavenport/workspace-mcp/tools/taskguide"
)

// dax-a2a's tools drawn from what the record holds. ext/a2a
// imports this package, so its tools cannot run here: the outputs are
// spelled as ext/a2a and a2a-mcp write them, and those of peer_create,
// peer_close, peer_send and peers as ext/a2a did. ext/a2a's TestTheAgentToolsAreDrawn draws real ones.
func TestThePeerToolsDrawWhatTheRecordHolds(t *testing.T) {
	rs := Peers()
	ended := func(name, args, output string) view.Call {
		return view.Call{CallID: "call_1", Name: name, Args: args, State: view.CallEnded, Output: output, Committed: true}
	}
	for _, c := range []struct {
		name     string
		call     view.Call
		head     string
		body     []string // nil: the renderer declines
		expanded []string
	}{
		{name: "create with a model and tools",
			call: ended(peerCreateTool, `{"name":"reviewer","description":"Reviews each revision.\nStrictly.","model":"claude-opus-5-5","tools":["read","grep","glob","ls","bash"]}`,
				"Created the peer reviewer on claude-opus-5-5 with the tools read, grep, glob, ls, bash. It has run nothing: send it a message with peer_send."),
			head: "reviewer (model claude-opus-5-5, tools read grep glob ls +1)",
			body: []string{"Reviews each revision.", "… 1 more line (ctrl+o)"}, expanded: []string{"Reviews each revision.", "Strictly."}},
		{name: "create with the default tools",
			call: ended(peerCreateTool, `{"name":"worker","description":"Does the chores.","instructions":"You are a careful worker."}`,
				"Created the peer worker on flash with the tools read, write, edit. It has run nothing: send it a message with peer_send."),
			head: "worker (instructions given, 3 tools)", body: []string{"Does the chores."}},
		{name: "create handed peers",
			call: ended(peerCreateTool, `{"name":"worker","description":"Does the chores.","tools":["read"],"peers":["reviewer"]}`,
				"Created the peer worker on flash with the tools read, peer_send, peers. It has run nothing: send it a message with peer_send."),
			head: "worker (tools read, agents reviewer)", body: []string{"Does the chores."}},
		{name: "create that failed",
			call: ended(peerCreateTool, `{"name":"worker","description":"x"}`, "Error: a peer named worker exists"),
			head: "worker", body: []string{"a peer named worker exists"}},
		{name: "send and its answer",
			call: ended(peerSendTool, `{"peer":"reviewer","input":"Review the diff.\nIt is in main.go."}`, "Two defects.\n\nmain.go:3 shadows err.\nmain.go:9 leaks a file."),
			head: "reviewer: Review the diff.", body: []string{"Two defects.", "main.go:3 shadows err.", "… 1 more line (ctrl+o)"}},
		{name: "send with files",
			call: ended(peerSendTool, `{"peer":"reviewer","input":"Review these.","files":["main.go","docs/a.png"]}`, "Fine."),
			head: "reviewer: Review these. + main.go docs/a.png", body: []string{"Fine."}},
		{name: "send to another conversation in the background",
			call: ended(peerSendTool, `{"peer":"reviewer","input":"Look again.","conversation":"second","background":true}`,
				taskguide.Started("The message to reviewer", "3f2a")+" A message you send to this conversation meanwhile is delivered into the work."),
			head: "reviewer: Look again. (conversation second, background)", body: []string{"↗ running as task 3f2a"}},
		{name: "send to the main conversation, named",
			call: ended(peerSendTool, `{"peer":"reviewer","input":"Also check tests.","conversation":"main"}`,
				`[delivered to agent "reviewer", which is still working on its task 7c1d (working) in the conversation main. It reads the message before it goes on; its answer follows as the late result of the call that started the task.]`),
			head: "reviewer: Also check tests.", body: []string{"delivered into its working task"}},
		{name: "send delivered, the task's ID and state quoted",
			call: ended(peerSendTool, `{"peer":"reviewer","input":"Also check tests."}`,
				`[delivered to agent "reviewer", which is still working on its task "7c1d] x" ("working") in the conversation main. It reads the message before it goes on; its answer follows as the late result of the call that started the task.]`),
			head: "reviewer: Also check tests.", body: []string{"delivered into its working task"}},
		{name: "a background send whose task ID is quoted",
			call: ended(peerSendTool, `{"peer":"reviewer","input":"Look.","background":true}`,
				taskguide.Started("The message to reviewer", `"a task. \"b\" ]"`)),
			head: "reviewer: Look. (background)", body: []string{`↗ running as task "a task. \"b\" ]"`}},
		{name: "list with a working conversation, the task's ID bare",
			call: ended(peerListTool, `{}`, "reviewer: created, on flash\n  conversation main: working since 09:00:00 on its task 7c1d, in the background; a message is delivered into it"),
			head: "1 agent",
			body: []string{"reviewer: created, on flash", "  conversation main: working since 09:00:00 on its task 7c1d, in the background; a message is delivered into it"}},
		{name: "list with a working conversation, the task's ID quoted",
			call: ended(peerListTool, `{}`, "reviewer: created, on flash\n  conversation main: working since 09:00:00 on its task \"7c1d: x\", in the background; a message is delivered into it"),
			head: "1 agent",
			body: []string{"reviewer: created, on flash", "  conversation main: working since 09:00:00 on its task \"7c1d: x\", in the background; a message is delivered into it"}},
		{name: "list with a configured peer's card marked",
			call: ended(peerListTool, `{}`, "painter: configured, at https://paint.example\n  | Paints.\n  | bob: a skill\n  no conversation yet"),
			head: "1 agent",
			body: []string{"painter: configured, at https://paint.example", "  | Paints.", "  | bob: a skill", "  no conversation yet"}},
		{name: "send whose peer asks",
			call: ended(peerSendTool, `{"peer":"reviewer","input":"ask"}`, "Error: the agent needs more input: Which file?"),
			head: "reviewer: ask", body: []string{"asks: Which file?"}},
		{name: "close",
			call: ended(peerCloseTool, `{"name":"reviewer"}`, "Closed the peer reviewer."),
			head: "reviewer", body: []string{"Closed the peer reviewer."}},
		{name: "close a clone peer and drop its work",
			call: ended(peerCloseTool, `{"name":"worker","drop_work":true}`, "Closed the peer worker. The work in p1 (working) was dropped."),
			head: "worker (drop work)", body: []string{"Closed the peer worker. The work in p1 (working) was dropped."}},
		{name: "close that was refused",
			call: ended(peerCloseTool, `{"name":"worker"}`, "Error: the peer worker is still working: wait for it or cancel its task"),
			head: "worker", body: []string{"the peer worker is still working: wait for it or cancel its task"}},
		{name: "close that was refused for a kept place",
			call: ended(peerCloseTool, `{"name":"worker"}`, "Error: the peer worker's place p1 is kept, and its work is not brought: `bring p1` first, or pass drop_work: true, which loses the work"),
			head: "worker", body: []string{"the peer worker's place p1 is kept, and its work is not brought: `bring p1` first, or pass drop_work: true, which loses the work"}},
		{name: "list",
			call: ended(peerListTool, `{}`, "reviewer: created, on flash\n  Reviews each revision.\n  conversation main: idle\npainter: https://paint.example/a2a\n  Paints.\n  no conversation yet"),
			head: "2 agents",
			body: []string{"reviewer: created, on flash", "  Reviews each revision.", "  conversation main: idle", "painter: https://paint.example/a2a", "  Paints.", "  no conversation yet"}},
		{name: "agent_create given agents",
			call: ended(agentCreateTool, `{"name":"worker","description":"Does the chores.","agents":["reviewer","painter"]}`,
				"Created the agent worker on flash with the tools read, write, agent_send. It has run nothing: send it a message with agent_send."),
			head: "worker (3 tools, agents reviewer painter)", body: []string{"Does the chores."}},
		{name: "agent_create that failed",
			call: ended(agentCreateTool, `{"name":"worker","description":"x"}`, "Error: an agent named worker exists"),
			head: "worker", body: []string{"an agent named worker exists"}},
		{name: "agent_close",
			call: ended(agentCloseTool, `{"name":"worker","drop_work":true}`, "Closed the agent worker. Its running work was cancelled; what it answers from now on is discarded."),
			head: "worker (drop work)", body: []string{"Closed the agent worker. Its running work was cancelled; what it answers from now on is discarded."}},
		{name: "agent_send whose work goes on",
			call: ended(agentSendTool, `{"agent":"reviewer","input":"Review these.\nAll.","files":["main.go","docs/a.png"],"context":"peer_reviewer_c1"}`,
				"agent \"reviewer\"; task \"7c1d\" working; context \"peer_reviewer_c1\"\nThe answer follows when the task ends or waits.\n"+taskguide.Started("The work of agent_send", `"reviewer/7c1d/X"`)),
			head: "reviewer: Review these. + 2 files", body: []string{`↗ running as task "7c1d"`}},
		{name: "agent_send into a working task",
			call: ended(agentSendTool, `{"agent":"reviewer","input":"Also check tests.","task":"7c1d"}`,
				"agent \"reviewer\"; task \"7c1d\" working; context \"c1\"\nSent. The answer comes with the task already running."),
			head: "reviewer: Also check tests.", body: []string{"delivered into its working task"}},
		{name: "agent_send answered at once",
			call: ended(agentSendTool, `{"agent":"reviewer","input":"Look.","files":["a.go"]}`,
				"agent \"reviewer\"; task \"7c1d\" completed; context \"c1\"\nWhile working it said:\n  | on it\nartifact \"a1\"\n  | Two defects.\n  | \n  | main.go:3 shadows err.\n  | main.go:9 leaks a file."),
			head: "reviewer: Look. + 1 file", body: []string{"Two defects.", "main.go:3 shadows err.", "… 1 more line (ctrl+o)"}},
		{name: "agent_send whose agent asks",
			call: ended(agentSendTool, `{"agent":"painter","input":"paint"}`,
				"agent \"painter\"; task \"t\" input-required; context \"c1\"\nIt asks, and waits for an answer (agent_send with this task):\n  | Which colour?\n  | White or green."),
			head: "painter: paint", body: []string{"asks: Which colour?", "… 1 more line (ctrl+o)"}, expanded: []string{"asks: Which colour?", "White or green."}},
		{name: "agent_send that was refused",
			call: ended(agentSendTool, `{"agent":"painter","input":"paint"}`,
				"agent \"painter\"; task none refused; context none\nThe message was not taken.\n  | busy"),
			head: "painter: paint", body: []string{"The message was not taken."}, expanded: []string{"The message was not taken.", "busy"}},
		{name: "agent_send to nobody",
			call: ended(agentSendTool, `{"agent":"painter","input":"paint"}`, `Error: there is no agent "painter"`),
			head: "painter: paint", body: []string{`there is no agent "painter"`}},
		{name: "agent_read of a task that waits for an approval",
			call: ended(agentReadTool, `{"agent":"painter","task":"t-1"}`,
				"agent \"painter\"; task \"t-1\" auth-required; context \"c1\"\nIt waits for an approval or a sign-in. These tools do not give one."),
			head: "painter task t-1", body: []string{"It waits for an approval or a sign-in. These tools do not give one."}},
		{name: "agent_cancel",
			call: ended(agentCancelTool, `{"agent":"painter","task":"t-1"}`,
				"agent \"painter\"; task \"t-1\" canceled; context \"c1\"\nThe agent took the cancel; the state is what it says."),
			head: "painter task t-1", body: []string{"The agent took the cancel; the state is what it says."}},
		{name: "agents",
			call: ended(agentListTool, `{}`, "agent \"painter\"\n  | Paints: walls.\nagent \"scout\", for \"looks: \\\"all\\\"\": you made it; idle; no context yet\n  | looks\nagent \"old\", for \"works\": you made it; not started; a message to it does that\n\nEvent types you may give an agent: ci/deploy"),
			head: "3 agents",
			body: []string{"agent painter", "  | Paints: walls.", "agent scout: you made it; idle; no context yet", "  | looks", "agent old: you made it; not started; a message to it does that", "", "Event types you may give an agent: ci/deploy"}},
		{name: "agents with one", call: ended(agentListTool, `{}`, "agent \"painter\"\n  | Paints."), head: "1 agent", body: []string{"agent painter", "  | Paints."}},
		{name: "agents with none", call: ended(agentListTool, `{}`, "There are no agents."), head: "(declined)", body: []string{"There are no agents."}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := rs[c.call.Name]
			if got := head(r, c.call); got != c.head {
				t.Errorf("head %q, want %q", got, c.head)
			}
			if got := drawn(r.Body(c.call, false)); !slices.Equal(got, c.body) {
				t.Errorf("body %q, want %q", got, c.body)
			}
			if c.expanded != nil {
				if got := drawn(r.Body(c.call, true)); !slices.Equal(got, c.expanded) {
					t.Errorf("expanded %q, want %q", got, c.expanded)
				}
			}
		})
	}
	for name, args := range map[string]string{peerSendTool: `{"peer":"reviewer","input":"x"}`, agentSendTool: `{"agent":"reviewer","input":"x"}`} {
		if got := drawn(rs[name].Body(view.Call{Name: name, Args: args, State: view.CallRunning}, false)); got != nil {
			t.Errorf("a running %s has a body: %q", name, got)
		}
	}
}

// The late result of agent_send: the agent's answer alone as markdown, and what
// is no answer drawn as what it is.
func TestTheLateResultOfAnAgentSend(t *testing.T) {
	r := Peers()[agentSendTool]
	of := func(state, rest string) string {
		return "agent \"scout\"; task \"t\" " + state + "; context \"c1\"" + rest
	}
	for _, tc := range []struct {
		name, status, out string
		failed            bool
		answer            string
		body              []string
	}{
		{name: "an answer", status: agentsession.LateCompleted, out: of("completed", "\nWhile working it said:\n  | so far\nartifact \"a\"\n  | ## Found\n  | \n  | - it"), answer: "## Found\n\n- it"},
		{name: "a question", status: agentsession.LateCompleted, out: of("input-required", "\nIt asks, and waits for an answer (agent_send with this task):\n  | which?"), body: []string{"asks: which?"}},
		{name: "an answer that came as an event", status: agentsession.LateCompleted, out: of("completed", "\nartifact \"a\": its answer comes in an a2a.artifact event; agent_read shows it."),
			body: []string{`artifact "a": its answer comes in an a2a.artifact event; agent_read shows it.`}},
		{name: "a failure", status: agentsession.LateCompleted, failed: true, out: of("failed", "\nIt says:\n  | the model is down\n\nA command it left running goes on"), body: []string{"It says:"}},
		{name: "lost", status: agentsession.LateCompleted, out: of("lost", "\nThe agent no longer knows the task."), body: []string{"The agent no longer knows the task."}},
		{name: "cancelled", status: agentsession.LateCancelled, out: of("canceled", ""), body: []string{"cancelled"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := lateCall(agentSendTool, `{"agent":"scout","input":"x"}`, tc.status, tc.out)
			c.Failed = tc.failed
			if got, ok := answerOf(r, c); got != tc.answer || ok != (tc.answer != "") {
				t.Errorf("answer %q, %v; want %q", got, ok, tc.answer)
			}
			if got := drawn(r.Body(c, false)); !slices.Equal(got, tc.body) {
				t.Errorf("body %q, want %q", got, tc.body)
			}
		})
	}
}
