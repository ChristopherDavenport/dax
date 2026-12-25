package toolrender

import (
	"slices"
	"testing"

	"github.com/ChristopherDavenport/agentconsole/view"

	"github.com/ChristopherDavenport/workspace-mcp/tools/taskguide"
)

// dax-a2a's peer tools drawn from what the record holds. ext/a2a
// imports this package, so its tools cannot run here: the outputs are
// spelled as ext/a2a writes them (peers.go, peers_list.go, and
// taskguide's Started for a background message), and ext/a2a's tests
// hold those formats.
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
			head: "worker (tools read, peers reviewer)", body: []string{"Does the chores."}},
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
			head: "1 peer",
			body: []string{"reviewer: created, on flash", "  conversation main: working since 09:00:00 on its task 7c1d, in the background; a message is delivered into it"}},
		{name: "list with a working conversation, the task's ID quoted",
			call: ended(peerListTool, `{}`, "reviewer: created, on flash\n  conversation main: working since 09:00:00 on its task \"7c1d: x\", in the background; a message is delivered into it"),
			head: "1 peer",
			body: []string{"reviewer: created, on flash", "  conversation main: working since 09:00:00 on its task \"7c1d: x\", in the background; a message is delivered into it"}},
		{name: "list with a configured peer's card marked",
			call: ended(peerListTool, `{}`, "painter: configured, at https://paint.example\n  | Paints.\n  | bob: a skill\n  no conversation yet"),
			head: "1 peer",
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
			head: "2 peers",
			body: []string{"reviewer: created, on flash", "  Reviews each revision.", "  conversation main: idle", "painter: https://paint.example/a2a", "  Paints.", "  no conversation yet"}},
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
	running := view.Call{Name: peerSendTool, Args: `{"peer":"reviewer","input":"x"}`, State: view.CallRunning}
	if got := drawn(rs[peerSendTool].Body(running, false)); got != nil {
		t.Errorf("a running send has a body: %q", got)
	}
}
