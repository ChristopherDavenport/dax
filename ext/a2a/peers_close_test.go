package a2a_test

// agent_close: what it frees, what it refuses and asks, and what is left of an
// agent closed at work.

import (
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
)

var (
	reviewer = made("reviewer", "R", "")
	listThem = [2]string{daxa2a.AgentsTool, `{}`}
	dropping = func(name string) [2]string {
		return [2]string{daxa2a.CloseTool, `{"name":"` + name + `","drop_work":true}`}
	}
	noSuch    = func(name string) string { return `there is no agent "` + name + `"` }
	noneNamed = func(name string) string { return `there is no agent "` + name + `"` }
)

// The tool is offered with the two arguments and a description that says what
// closing frees and what drop_work cancels.
func TestPeerCloseIsAToolWithTwoArguments(t *testing.T) {
	t.Parallel()
	s, _, _ := rolesSession(t, script(nil))
	tl, ok := s.Kit.LookupTool(daxa2a.CloseTool)
	if !ok {
		t.Fatal("agent_close is not offered")
	}
	for _, want := range []string{`"name"`, `"drop_work"`, `"boolean"`} {
		if !strings.Contains(string(tl.Parameters()), want) {
			t.Errorf("the schema %s lacks %s", tl.Parameters(), want)
		}
	}
	for _, want := range []string{"name is free", "close it with drop_work, which cancels what it does", "The person is asked"} {
		if !strings.Contains(tl.Description(), want) {
			t.Errorf("the description %q lacks %q", tl.Description(), want)
		}
	}
}

// A closed agent is no longer listed, a message to it is refused, and its name is
// free for agent_create again. A name none has and a configured agent's are errors.
func TestPeerCloseEndsAPeerAndFreesItsName(t *testing.T) {
	t.Parallel()
	up := frontAgent(t, &told{})
	model := script(map[string][][2]string{"main": {
		reviewer, sendAgent("reviewer", "one"), closeCall("ghost"), closeCall("painter"), closeCall("reviewer"),
		listThem, sendAgent("reviewer", "two"), reviewer,
	}})
	s, _, _ := rolesSession(t, model, func(o *agent.Options) {
		o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub, CardTimeout: patience,
			Remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}})}
	})
	out := answered(t, s, agent.Rules{})
	if len(out) != 8 {
		t.Fatalf("%d outputs, want 8: %q", len(out), out)
	}
	for i, want := range map[int]string{
		1: "R says:", 2: noneNamed("ghost"), 3: "painter was configured: only one you made can be closed", 4: "Closed the agent reviewer.",
		5: "painter", 6: noSuch("reviewer"), 7: "Made the agent reviewer",
	} {
		if !strings.Contains(out[i], want) {
			t.Errorf("output %d = %q, want %q", i, out[i], want)
		}
	}
	// The agent started nothing, so the close says nothing of a command.
	if strings.Contains(out[4], "left running") || strings.Contains(out[5], "reviewer") {
		t.Errorf("the close = %q, and agents after it %q", out[4], out[5])
	}
}

// A resumed session does not bring a closed agent back, its name is free there, and
// one made of that name is another: its context is not the closed one's.
func TestAResumedSessionDoesNotReviveAClosedPeer(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{"main": {reviewer, sendAgent("reviewer", "one"), closeCall("reviewer")}})
	s, o, _ := rolesSession(t, model)
	at := contextOf(t, answered(t, s, agent.Rules{})[1])
	model.then(map[string][][2]string{"main": {
		listThem, sendAgent("reviewer", "two"), reviewer,
		{daxa2a.AgentSendTool, agentCall("reviewer", "three", `,"context":"`+at+`"`)}, sendAgent("reviewer", "four"),
	}})
	out := answered(t, reopened(t, s, o, model), agent.Rules{})
	if len(out) != 5 {
		t.Fatalf("%d outputs, want 5: %q", len(out), out)
	}
	if strings.Contains(out[0], "reviewer") {
		t.Errorf("agents lists the closed one: %q", out[0])
	}
	for i, want := range []string{"", noSuch("reviewer"), "Made the agent reviewer", "no such context or task of yours", "R says:"} {
		if !strings.Contains(out[i], want) {
			t.Errorf("output %d = %q, want %q", i, out[i], want)
		}
	}
}

// An agent working in the background is not closed unless drop_work says so, which
// cancels what it is doing: its message ends cancelled, and what it would have
// answered comes to nobody. The command it left running goes on, listed to the main
// agent as its, which stops it; the name is free after.
func TestPeerCloseRefusesAWorkingPeerUnlessDropWork(t *testing.T) {
	t.Parallel()
	pidfile := filepath.Join(t.TempDir(), "pid")
	model := script(map[string][][2]string{
		"main": {makesWith("builder", "A", "background"), sendAgent("builder", "go")},
		"A":    {startIn(serving(pidfile))},
	})
	s, _, _ := rolesSession(t, model)
	t.Cleanup(replying(t.Context(), s, accepting(t).Reply))
	sent := begun(t, s)[1]
	pid := pidIn(t, pidfile)
	waitUntil(t, "the agent to end its turn", func() bool { return model.told("main", `[Event from the agent "builder"`, "A says:") })
	if err := s.Agent().WaitForIdle(t.Context()); err != nil {
		t.Fatal(err)
	}
	model.then(map[string][][2]string{"main": {closeCall("builder"), dropping("builder"), makesWith("builder", "A", "background")}})
	answered(t, s, agent.Rules{Permit: func(*openresponses.FunctionCall, string) agent.PermitAnswer {
		return agent.PermitAnswer{Allow: true}
	}})
	outs := outputs(endOf(s))
	if len(outs) != 5 {
		t.Fatalf("outputs %q", outs)
	}
	out := outs[2:]
	for i, want := range []string{"the agent builder is still working: wait for it, cancel its task with agent_cancel", "Closed the agent builder.", "Made the agent builder"} {
		if !strings.Contains(out[i], want) {
			t.Errorf("output %d = %q, want %q", i, out[i], want)
		}
	}
	for _, want := range []string{"Its work was cancelled: no answer comes from it.", "A command it left running goes on"} {
		if !strings.Contains(out[1], want) {
			t.Errorf("the close with drop_work = %q, want %q", out[1], want)
		}
	}
	if late := lateOf(s, sent); late == sent || !strings.Contains(late, " canceled; ") || strings.Contains(late, "A woken") {
		t.Errorf("the message's end = %q, want it cancelled", late)
	}
	ids := commandsOf(t, s, "builder")
	if !runs(pid) || len(ids) != 1 {
		t.Fatalf("the command runs: %v; the main agent's tasks list %q", runs(pid), ids)
	}
	toolOf(t, s, "task_cancel", `{"id":"`+ids[0]+`"}`)
	waitUntil(t, "the command to be stopped", func() bool { return !runs(pid) })
}

// The shipped rules allow a plain close unasked wherever a message to a made agent
// is, and ask the person about drop_work: no rule allows dropping work.
func TestPeerCloseAsksOnlyForDropWork(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{"main": {reviewer, closeCall("reviewer"), reviewer, dropping("reviewer")}})
	s, _, _ := rolesSession(t, model, allowing())
	var mu sync.Mutex
	var asks []string
	answered(t, s, agent.Rules{Permit: func(call *openresponses.FunctionCall, reason string) agent.PermitAnswer {
		mu.Lock()
		defer mu.Unlock()
		asks = append(asks, call.Name+": "+reason)
		return agent.PermitAnswer{Allow: true}
	}})
	if out := outputs(endOf(s)); len(out) != 4 || !strings.Contains(out[1], "Closed the agent reviewer.") || !strings.Contains(out[3], "Closed the agent reviewer.") {
		t.Fatalf("outputs %q", out)
	}
	if len(asks) != 1 || !strings.Contains(asks[0], "peer:drop:reviewer") {
		t.Errorf("the person was asked %q, want one question, about peer:drop:reviewer", asks)
	}
}

// An agent whose call waits for the person is at work: a plain close is refused, and
// drop_work withdraws the question, runs nothing and closes it.
func TestPeerCloseOfAnAgentWhoseCallWaits(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{
		"main": {makesWith("scout", "A", "bash"), sendAgent("scout", "go")},
		"A":    {{"bash", `{"command":"touch x"}`}},
	})
	s, o, w := rolesSession(t, model)
	asked, closed := asks(t, s)
	at := contextOf(t, begun(t, s)[1])
	q := next(t, asked, "question")
	if _, err := closing(t, s, `{"name":"scout"}`); err == nil || !strings.Contains(err.Error(), "is still working") {
		t.Errorf("closing it while its call waits: %v", err)
	}
	if out, err := closing(t, s, `{"name":"scout","drop_work":true}`); err != nil || !strings.Contains(out, "Its work was cancelled") {
		t.Errorf("dropping its work: %q, %v", out, err)
	}
	if id := next(t, closed, "withdrawal"); id != q.ID {
		t.Errorf("the question %s was withdrawn, want %s", id, q.ID)
	}
	rest(t, s)
	eventually(t, "the call's context to go", func() bool { return w.Origins() == 0 })
	if ran(t, o, "x") {
		t.Error("the call ran")
	}
	if got := decidedIn(t, s, o.Store, at); slices.Contains(got, "proceed human") || slices.Contains(got, "reject human") {
		t.Errorf("the agent's decisions are %q, and the person made none", got)
	}
}

// closing calls agent_close outside a run.
func closing(t *testing.T, s *agent.Session, args string) (string, error) {
	t.Helper()
	tl, ok := s.Kit.LookupTool(daxa2a.CloseTool)
	if !ok {
		t.Fatal("no agent_close")
	}
	res, err := tl.Execute(t.Context(), agenttool.Call{ID: "test", Args: []byte(args)})
	return res.Output.Text, err
}

// A session branched at a point before an agent was closed, and resumed there, has
// the agent: the close is not on the branch's path.
func TestABranchBeforeAClosedPeerHasThePeer(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{"main": {reviewer, sendAgent("reviewer", "one"), closeCall("reviewer")}})
	s, o, _ := rolesSession(t, model)
	answered(t, s, agent.Rules{})
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	sess, err := o.Store.Open(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	// The branch point is the last entry before the response that made the close.
	path := sess.Path(sess.Leaf())
	at := slices.IndexFunc(path, func(e agentsession.Entry) bool {
		c, ok := e.(*agentsession.CustomEntry)
		return ok && c.NS == daxa2a.PeerNS && strings.Contains(string(c.Data), `"closed":true`)
	})
	for at > 0 {
		at--
		if _, ok := path[at].(*agentsession.ResponseEntry); ok {
			break
		}
	}
	if at <= 0 {
		t.Fatal("no close on the path")
	}
	branch, err := o.Store.Create(t.Context(), agentsession.Header{Base: path[at-1].Base().ID, ParentSession: id})
	if err != nil {
		t.Fatal(err)
	}
	model.then(map[string][][2]string{"main": {listThem, goOn("reviewer", "two")}})
	next, _ := rolesOptions(model, o.Store, o.Dir, o.UserDir)
	again, err := agent.Resume(t.Context(), next, branch.Header().ID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { again.Close() })
	out := answered(t, again, agent.Rules{})
	if n := len(out); n < 2 || !strings.Contains(out[n-2], `agent "reviewer"`) || !strings.Contains(out[n-1], "R says:") {
		t.Errorf("the branch before the close has no such agent: %q", out)
	}
}

// An agent that holds agent_close closes only those it made: neither itself nor
// another of its creator's is one it can name.
func TestAPeerCannotCloseItselfOrItsParentsOtherPeers(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{
		"main": {makesWith("bee", "B", "read"), makesWith("ay", "A", append(reachTools, daxa2a.CloseTool)...), sendAgent("ay", "go"), listThem},
		"A":    {closeCall("ay"), closeCall("bee")},
	})
	s, _, _ := rolesSession(t, model)
	out := answered(t, s, agent.Rules{})
	if got := model.of("A").everRead; len(got) != 2 || !strings.Contains(got[0], noneNamed("ay")) || !strings.Contains(got[1], noneNamed("bee")) {
		t.Errorf("A's closes of itself and of its creator's other agent: %q", got)
	}
	if list := out[3]; !strings.Contains(list, `agent "ay"`) || !strings.Contains(list, `agent "bee"`) {
		t.Errorf("the main agent's agents after: %q", list)
	}
}
