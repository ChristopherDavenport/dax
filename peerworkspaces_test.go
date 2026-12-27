package dax

// Workspaces made by a created peer (dax-workspaces' tools are PeerTools): whose they
// are, who is given them, what agent_close does with them, and what a resume keeps.

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/policy"
)

// peerStep is one call of a peerModel, made once something it has read holds wait.
type peerStep struct{ wait, name, args string }

// peerModel is the model of a peer: it makes its calls in turn, ending its turn while
// the next one waits, and keeps what its last request held. prompted's lock guards it.
type peerModel struct {
	steps []peerStep
	// offered are the tools of its last request, told its instructions, read every
	// output and message of it, and outs what each of its calls answered.
	offered    []string
	told, read string
	outs       []string
}

func (p *peerModel) answer(req openresponses.Request, sink openresponses.EventSink) error {
	p.offered, p.told, p.outs = nil, req.Instructions, nil
	for _, tl := range req.Tools {
		if f, ok := tl.(*openresponses.FunctionTool); ok {
			p.offered = append(p.offered, f.Name)
		}
	}
	made := 0
	var read []string
	input := answeredInput(req)
	for _, it := range input {
		switch v := it.(type) {
		case *openresponses.FunctionCall:
			made++
		case *openresponses.FunctionCallOutput:
			read, p.outs = append(read, v.Output.Text), append(p.outs, v.Output.Text)
		case *openresponses.Message:
			read = append(read, v.Text())
		}
	}
	p.read = strings.Join(read, "\n")
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	// A message is being worked on: its answer wakes the peer.
	if unanswered(input) {
		return em.Complete()
	}
	if made < len(p.steps) && strings.Contains(p.read, p.steps[made].wait) {
		call, err := em.FunctionCall("", p.steps[made].name)
		if err != nil {
			return err
		}
		if err := call.Arguments(p.steps[made].args); err != nil {
			return err
		}
		if err := call.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text("done"); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// peers gives the rig's model the peers, by the mark in each one's instructions.
func (r *spacesRig) peers(peers map[string]*peerModel) {
	r.model.mu.Lock()
	defer r.model.mu.Unlock()
	r.model.peers = peers
}

// made is the agent_create of the peer name, marked, with more of its arguments.
func made(name, more string) [2]string {
	return [2]string{"agent_create", `{"name":"` + name + `","description":"d","instructions":"MARK-` + name + `."` + more + `}`}
}

// held is a command that says in the file at that it runs, and goes on until the
// file let is there; until is one that waits for a file, and touch one that makes
// it. With them a test's main agent does its next step once a peer is at work, and
// lets the peer end after it, however slow the machine is.
func held(at, let string) string {
	return "touch '" + at + "'; while [ ! -e '" + let + "' ]; do sleep 0.05; done"
}

func until(file string) [2]string {
	return bashOf("while [ ! -e '" + file + "' ]; do sleep 0.05; done")
}

func touch(file string) [2]string { return bashOf("touch '" + file + "'") }

func bashOf(command string) [2]string { return [2]string{"bash", commandOf(command)} }

func commandOf(command string) string {
	a, _ := json.Marshal(map[string]string{"command": command})
	return string(a)
}

func sendTo(name string) [2]string {
	a, _ := json.Marshal(map[string]any{"agent": name, "input": "go"})
	return [2]string{"agent_send", string(a)}
}

const (
	makerTools = `,"tools":["workspace_create","workspaces","workspace_close","agent_create","agent_send"]`
	createWA   = `{"name":"wa"}`
	noWA       = `no workspace "wa"`
	unusedWA   = "the name wa cannot be used: choose another"
)

func says(t *testing.T, what, got string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("%s: no %q in %q", what, w, got)
		}
	}
}

// A peer makes a workspace whose tools it has from its next turn, unasked. No other
// agent is told of it: not the main agent, nor another peer that makes one.
func TestAPeerMakesAWorkspaceOfItsOwn(t *testing.T) {
	t.Parallel()
	r := newSpacesRig(t, false, nil)
	a := &peerModel{steps: []peerStep{
		{"", "workspace_create", createWA},
		{"is made", "mcp__wa__bash", `{"command":"echo made-by-a"}`},
		{"made-by-a", "workspaces", `{}`},
	}}
	b := &peerModel{steps: []peerStep{
		{"", "workspace_create", `{"name":"wb"}`},
		{"is made", "workspaces", `{}`},
		{"", "workspace_create", `{"name":"x","from":"wa"}`},
		{"", "agent_create", `{"name":"n","description":"d","workspace":"wa"}`},
		{"", "workspace_create", createWA},
		{"", "workspace_close", `{"name":"wa"}`},
	}}
	r.peers(map[string]*peerModel{"MARK-a.": a, "MARK-b.": b})
	r.run(t, made("a", makerTools), sendTo("a"))
	if !strings.Contains(strings.Join(a.outs, "\n"), "made-by-a\n[exit 0]") {
		t.Fatalf("the maker's calls answered %q", a.outs)
	}
	listed := a.outs[len(a.outs)-1]
	says(t, "the maker's list", listed, "- wa: a copy of the directory")
	if !slices.Contains(a.offered, "mcp__wa__bash") || slices.ContainsFunc(a.offered, func(n string) bool {
		return n == "mcp__wa__make" || n == "mcp__wa__return" || n == agentkit.ToolSearchTool
	}) {
		t.Errorf("the maker is offered %v", a.offered)
	}
	if !slices.Equal(r.asked, []string{"workspace_create"}) || !strings.Contains(r.why[0], "after a yes every tool in the workspace runs unasked") {
		t.Errorf("asked %v: %q", r.asked, r.why)
	}

	// From here nothing asks.
	if _, err := r.s.SetMode(context.Background(), policy.ModeBypass); err != nil {
		t.Fatal(err)
	}
	r.run(t, made("b", makerTools), sendTo("b"))
	others := strings.Join(b.outs, "\n")
	if strings.Contains(others, "- wa") || strings.Count(others, noWA) != 3 {
		t.Errorf("another maker is answered %q", b.outs)
	}
	says(t, "another maker", others, "- wb: a copy", unusedWA)

	// One call a run: the scripted model takes a task's end for another answer.
	var answers []string
	for _, call := range [][2]string{
		{"workspaces", `{}`},
		{"workspace_close", `{"name":"wa"}`},
		{"workspace_create", createWA},
		{"workspace_create", `{"name":"x","from":"wa"}`},
		made("m", `,"workspace":"wa"`),
		made("k", `,"tools":["mcp__wa__bash"]`),
		bashCall("wa", "echo from-main"),
	} {
		answers = append(answers, r.run(t, call)...)
	}
	mine := strings.Join(answers, "\n")
	says(t, "the main agent", mine, noWA, unusedWA, "mcp__wa__bash is not one of your tools")
	if strings.Contains(mine, "- wa") || strings.Contains(mine, "- wb") || strings.Contains(mine, "from-main\n") || strings.Count(mine, noWA) != 3 {
		t.Errorf("the main agent is answered %q", mine)
	}
	r.model.mu.Lock()
	defer r.model.mu.Unlock()
	if slices.ContainsFunc(r.model.sent, func(n string) bool { return strings.HasPrefix(n, "mcp__") }) {
		t.Errorf("the main agent is offered %v", r.model.sent)
	}
}

// A maker hands a tool of its workspace, or the workspace, to its own peer. Once it
// closes it, the tools are gone from its list and it hands on none.
func TestAPeerHandsOnItsWorkspace(t *testing.T) {
	t.Parallel()
	r := newSpacesRig(t, false, nil)
	a := &peerModel{steps: []peerStep{
		{"", "workspace_create", createWA},
		{"is made", "agent_create", made("i", `,"tools":["mcp__wa__bash"]`)[1]},
		{"", "agent_send", sendTo("i")[1]},
		{"", "agent_create", made("j", `,"workspace":"wa","tools":["workspace_close"]`)[1]},
		{"", "agent_send", sendTo("j")[1]},
		{"", "workspace_close", `{"name":"wa"}`},
		{"is closed", "agent_create", made("k", `,"tools":["mcp__wa__bash"]`)[1]},
	}}
	i := &peerModel{steps: []peerStep{{"", "mcp__wa__bash", `{"command":"echo from-i"}`}}}
	j := &peerModel{steps: []peerStep{{"", "mcp__wa__bash", `{"command":"echo from-j"}`}, {"", "workspace_close", `{"name":"wa"}`}}}
	r.peers(map[string]*peerModel{"MARK-a.": a, "MARK-i.": i, "MARK-j.": j})
	r.run(t, made("a", makerTools), sendTo("a"))
	says(t, "a peer handed the tool", strings.Join(i.outs, "\n"), "from-i\n[exit 0]")
	says(t, "a peer handed the workspace", strings.Join(j.outs, "\n"), "from-j\n[exit 0]")
	says(t, "a peer handed the workspace is told", j.told, "You work in the workspace wa")
	says(t, "a peer that closes the workspace it works in", strings.Join(j.outs, "\n"), "wa is not closed: working in it")
	says(t, "after the close", a.outs[len(a.outs)-1], "mcp__wa__bash is not one of your tools")
	if slices.ContainsFunc(a.offered, func(n string) bool { return strings.HasPrefix(n, "mcp__wa__") }) {
		t.Errorf("after the close the maker is offered %v", a.offered)
	}
}

// A peer handed a tool of the main agent's workspace hands on none once it is closed.
func TestAClosedWorkspacesToolIsNotHandedOn(t *testing.T) {
	t.Parallel()
	r := newSpacesRig(t, false, nil)
	r.create(t, `{"name":"w"}`)
	p := &peerModel{steps: []peerStep{{"", "agent_create", made("i", `,"tools":["mcp__w__bash"]`)[1]}}}
	r.peers(map[string]*peerModel{"MARK-p.": p})
	r.run(t, made("p", `,"tools":["mcp__w__bash","agent_create"]`), [2]string{"workspace_close", `{"name":"w"}`}, sendTo("p"))
	says(t, "the hand-on", strings.Join(p.outs, "\n"), "mcp__w__bash is not one of your tools")
}

// agent_close of a maker brings back what it and its peer made, committed and not, with
// drop_work too. A close that fails leaves the peer, which takes a message. A maker
// holds a tool of the session's (read), so it may copy the box by name.
func TestClosingAMakerBringsItsWorkBack(t *testing.T) {
	t.Parallel()
	r := newSpacesRig(t, true, func(o *agent.Options) { o.Policy.User.Allow = []string{"workspace_create"} })
	a := &peerModel{steps: []peerStep{
		{"", "workspace_create", `{"name":"wa","from":"box"}`},
		{"is made", "mcp__wa__bash", `{"command":"echo c > committed.txt && git add committed.txt && git -c user.name=t -c user.email=t@t commit -qm c && echo u > loose.txt && echo written"}`},
		{"written", "agent_create", made("i", `,"tools":["workspace_create"]`)[1]},
		{"", "agent_send", sendTo("i")[1]},
	}}
	i := &peerModel{steps: []peerStep{{"", "workspace_create", `{"name":"wi"}`}}}
	r.peers(map[string]*peerModel{"MARK-a.": a, "MARK-i.": i})
	r.run(t, made("a", strings.Replace(makerTools, `[`, `["read",`, 1)), sendTo("a"))
	says(t, "the peer's peer", i.read, "Workspace wi is made")

	fail := true
	r.m.returning = func() error {
		if fail {
			fail = false
			return errors.New("boom")
		}
		return nil
	}
	drop := [2]string{"agent_close", `{"name":"a","drop_work":true}`}
	out := r.run(t, drop, sendTo("a"))
	says(t, "a close that fails", out[0], "the agent a stays", "wa is not closed", "boom")
	says(t, "the peer it left", out[1], "done")

	out = r.run(t, drop, [2]string{"agents", `{}`})
	says(t, "the close", out[0], "Closed the agent a.", "Workspace wa is closed", "brought/wa/main", "Workspace wi is closed")
	says(t, "after it", out[1], "There are no agents.")
	box := r.m.dirOf(r.b.ownID)
	for _, f := range []string{"committed.txt", "loose.txt"} {
		peerGit(t, box, "cat-file", "-e", "refs/heads/brought/wa/main:"+f)
	}
}

// A peer still working is not closed, its own peer's work in its workspace among what
// it works at, and nothing of it is closed.
func TestAWorkingMakerIsNotClosed(t *testing.T) {
	t.Parallel()
	at, let := filepath.Join(t.TempDir(), "at"), filepath.Join(t.TempDir(), "let")
	r := newSpacesRig(t, false, nil)
	a := &peerModel{steps: []peerStep{
		{"", "workspace_create", createWA},
		{"is made", "agent_create", made("i", `,"workspace":"wa"`)[1]},
		{"", "agent_send", sendTo("i")[1]},
	}}
	i := &peerModel{steps: []peerStep{{"", "mcp__wa__bash", commandOf(held(at, let) + "; echo slept")}}}
	r.peers(map[string]*peerModel{"MARK-a.": a, "MARK-i.": i})
	out := r.run(t, made("a", makerTools), sendTo("a"), until(at), [2]string{"agent_close", `{"name":"a"}`}, touch(let))
	all := strings.Join(out, "\n")
	says(t, "a close while its peer works", all, "the agent a is still working")
	if strings.Contains(all, "is closed") {
		t.Errorf("something was closed: %q", out)
	}
	says(t, "its peer", i.read, "slept")
	says(t, "a close once it is done", r.run(t, [2]string{"agent_close", `{"name":"a"}`})[0], "Closed the agent a.", "Workspace wa is closed")
}

// Plan mode refuses a peer as it does the main agent: its workspace's tools, and the
// three tools.
func TestPlanModeRefusesAPeersWorkspace(t *testing.T) {
	t.Parallel()
	r := newSpacesRig(t, false, nil)
	a := &peerModel{steps: []peerStep{
		{"", "workspace_create", createWA},
		{"is made", "mcp__wa__bash", `{"command":"echo before"}`},
		{"again", "mcp__wa__bash", `{"command":"echo after"}`},
		{"", "workspace_create", `{"name":"x"}`},
		{"", "workspace_close", `{"name":"wa"}`},
	}}
	r.peers(map[string]*peerModel{"MARK-a.": a})
	at := contextIn(t, strings.Join(r.run(t, made("a", makerTools), sendTo("a")), "\n"))
	says(t, "before plan", strings.Join(a.outs, "\n"), "before\n[exit 0]")
	if _, err := r.s.SetMode(context.Background(), policy.ModePlan); err != nil {
		t.Fatal(err)
	}
	r.run(t, [2]string{"agent_send", `{"agent":"a","input":"again","context":"` + at + `"}`})
	after := a.outs[3:]
	if len(after) != 3 || slices.ContainsFunc(after, func(o string) bool {
		return !strings.Contains(o, "plan mode") && !strings.Contains(o, "denied")
	}) {
		t.Errorf("in plan the peer was answered %q", after)
	}
}

// A drop_work close cancels the peer's work, and its peers' stops a moment behind it:
// the close is refused while one still works in the workspace, and a second one
// succeeds. Nothing is ever dropped.
func TestADropCloseWhileAPeerUnderStillWorks(t *testing.T) {
	t.Parallel()
	at, let := filepath.Join(t.TempDir(), "at"), filepath.Join(t.TempDir(), "let")
	r := newSpacesRig(t, false, nil)
	a := &peerModel{steps: []peerStep{
		{"", "workspace_create", createWA},
		{"is made", "agent_create", made("i", `,"workspace":"wa"`)[1]},
		{"", "agent_send", sendTo("i")[1]},
	}}
	i := &peerModel{steps: []peerStep{{"", "mcp__wa__bash", commandOf(held(at, let) + "; echo slept")}}}
	r.peers(map[string]*peerModel{"MARK-a.": a, "MARK-i.": i})
	drop := [2]string{"agent_close", `{"name":"a","drop_work":true}`}
	out := r.run(t, made("a", makerTools), sendTo("a"), until(at), drop, touch(let))
	all := strings.Join(out, "\n")
	if !strings.Contains(all, "Closed the agent a.") {
		says(t, "a close while a peer under it works", all, "the agent a stays: wa is not closed: working in it", "Call agent_close again")
		says(t, "the peer it left", r.run(t, sendTo("a"))[0], "done")
		all = r.run(t, drop)[0]
	}
	says(t, "the close", all, "Closed the agent a.", "Workspace wa is closed")
	if strings.Contains(all, "dropped") {
		t.Errorf("work was dropped: %q", all)
	}
}

// A message to a peer that is cancelled drops its loop, and the peers it made are built
// again from the record without the workspaces they had. Closing the maker still brings
// the work back, what such a peer made too.
func TestACancelledMakersPeerLosesItsWorkspaces(t *testing.T) {
	t.Parallel()
	atWork, let := filepath.Join(t.TempDir(), "at"), filepath.Join(t.TempDir(), "let")
	r := newSpacesRig(t, false, func(o *agent.Options) { o.Policy.User.Allow = []string{"workspace_create"} })
	p := &peerModel{steps: []peerStep{
		{"", "workspace_create", `{"name":"w0"}`},
		{"is made", "agent_create", made("q", `,"tools":["workspace_create","workspaces","mcp__w0__bash"]`)[1]},
		{"", "agent_send", `{"agent":"q","input":"MAKE"}`},
		{"again", "agent_send", `{"agent":"q","input":"again"}`},
		{"", "agent_send", `{"agent":"q","input":"once more"}`},
	}}
	q := &peerModel{steps: []peerStep{
		{"", "workspaces", `{}`},
		{"MAKE", "workspace_create", `{"name":"w"}`},
		{"is made", "mcp__w__bash", commandOf(held(atWork, let))},
	}}
	r.peers(map[string]*peerModel{"MARK-p.": p, "MARK-q.": q})
	at := contextIn(t, strings.Join(r.run(t, made("p", makerTools), sendTo("p"), until(atWork), [2]string{"task_cancel", `{"id":"$TASK"}`}, touch(let)), "\n"))
	says(t, "before the cancel", q.read, "Workspace w is made")
	r.run(t, [2]string{"agent_send", `{"agent":"p","input":"again","context":"` + at + `"}`})
	if answered := p.outs[len(p.outs)-2:]; slices.ContainsFunc(answered, func(o string) bool { return !strings.HasSuffix(o, "| done") }) {
		t.Errorf("the peer built again answered %q", answered)
	}
	says(t, "the peer built again", q.told, "You no longer have mcp__w0__bash")
	listed := q.outs[len(q.outs)-1]
	if !strings.Contains(listed, "this machine") || strings.Contains(listed, "- w") || slices.ContainsFunc(q.offered, func(n string) bool { return strings.HasPrefix(n, "mcp__") }) {
		t.Errorf("it lists %q and is offered %v", listed, q.offered)
	}
	says(t, "closing the maker", r.run(t, [2]string{"agent_close", `{"name":"p"}`})[0],
		"Closed the agent p.", "Workspace w0 is closed", "Workspace w is closed", "landed on dax/main")
}

// A peer given a tool of a server holds nothing of a workspace made under the server's
// name once it is removed: it does not list or close it, and hands none of it on.
func TestAToolOfARemovedServerHoldsNoWorkspace(t *testing.T) {
	t.Parallel()
	r := newSpacesRig(t, false, func(o *agent.Options) { o.Policy.User.Allow = []string{"workspace_create"} })
	label, err := r.s.AddMCP(t.Context(), "x", testServer())
	if err != nil {
		t.Fatal(err)
	}
	p := &peerModel{steps: []peerStep{
		{"", "workspaces", `{}`},
		{"", "workspace_close", `{"name":"x"}`},
		{"", "agent_create", made("i", `,"tools":["mcp__x__where"]`)[1]},
		{"", "agent_create", made("j", `,"workspace":"x"`)[1]},
	}}
	q := &peerModel{steps: []peerStep{{"", "workspace_create", `{"name":"x"}`}}}
	r.peers(map[string]*peerModel{"MARK-p.": p, "MARK-q.": q})
	r.run(t, made("p", `,"tools":["mcp__x__where","workspaces","workspace_close","agent_create"]`))
	if err := r.s.RemoveMCP(label); err != nil {
		t.Fatal(err)
	}
	r.run(t, made("q", makerTools), sendTo("q"))
	says(t, "the maker", q.read, "Workspace x is made")
	r.run(t, sendTo("p"))
	all := strings.Join(p.outs, "\n")
	says(t, "the peer of the old server", all, `no workspace "x": workspaces lists`, "mcp__x__where is not one of your tools")
	if strings.Contains(all, "- x:") || strings.Count(all, `no workspace "x"`) != 2 {
		t.Errorf("it is answered %q", p.outs)
	}
}
