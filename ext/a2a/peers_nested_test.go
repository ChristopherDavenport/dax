package a2a_test

// A peer that holds the peer tools is a loop of its own: it creates
// peers and converses with them as the main agent does, over one set of
// peers a loop (peers_loops.go).

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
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
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/ext/plan"
	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/ext/toolsearch"
	"github.com/ChristopherDavenport/dax/extension"
)

// roleMark finds the role a request's instructions name: ROLE-<name>.
var roleMark = regexp.MustCompile(`ROLE-([A-Za-z0-9]+)`)

// nestScript is the model of every agent of a nested session. The
// agent's role is the ROLE-<name> its instructions hold ("main" for the
// main agent, which has none); it makes its role's calls, one a
// request, in order, counted after the last user message, and then
// answers "<role> says: <the last output>".
type nestScript struct {
	calls map[string][][2]string
	// answers, by role, replace the closing text: a func of what the
	// calls of the message returned.
	answers map[string]func(outs []string) string

	mu    sync.Mutex
	asked []string
	// users is, by role, the user messages the role's last request held.
	users map[string][]string
}

// read reports whether a user message of role's last request holds every
// one of words.
func (s *nestScript) read(role string, words ...string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.users[role], func(u string) bool {
		for _, w := range words {
			if !strings.Contains(u, w) {
				return false
			}
		}
		return true
	})
}

func (s *nestScript) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	role := "main"
	if m := roleMark.FindStringSubmatch(fmt.Sprint(req.Instructions)); m != nil {
		role = m[1]
	}
	outputs, last, lastUser, task := 0, "", "", ""
	var outs, users []string
	for _, it := range sentInput(req) {
		switch it := it.(type) {
		case *openresponses.Message:
			if it.Role == openresponses.RoleUser {
				users = append(users, it.Text())
				outputs, last, outs, lastUser = 0, "", nil, it.Text()
			}
		case *openresponses.FunctionCallOutput:
			outputs++
			last = it.Output.Text
			outs = append(outs, last)
			// The last task a call's output names is the caller's own: a
			// nested peer's answer passed up names its own before.
			if all := heldTask.FindAllStringSubmatch(last, -1); len(all) > 0 {
				task = strings.TrimSuffix(all[len(all)-1][1], ".")
			}
		}
	}
	s.mu.Lock()
	calls := s.calls[role]
	s.mu.Unlock()
	s.mu.Lock()
	s.asked = append(s.asked, role)
	if s.users == nil {
		s.users = map[string][]string{}
	}
	s.users[role] = users
	s.mu.Unlock()
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	// A late result wakes an agent, and so does a peer's report.
	woken := strings.Contains(lastUser, "late result") || strings.Contains(lastUser, `[Event from the peer "`)
	if outputs < len(calls) && !woken {
		c, err := em.FunctionCall("", calls[outputs][0])
		if err != nil {
			return err
		}
		if err := c.Arguments(strings.ReplaceAll(calls[outputs][1], "$TASK", task)); err != nil {
			return err
		}
		if err := c.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	text := role + " says: " + last
	if woken {
		text = role + " woken: " + lastUser
	} else if f := s.answers[role]; f != nil {
		text = f(outs)
	}
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text(text); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// createPlain is a peer_create of the default tools.
func createPlain(name, role string) string {
	return fmt.Sprintf(`{"name":%q,"description":"the peer %s","instructions":"You are ROLE-%s."}`, name, name, role)
}

// createHolding is a peer_create giving the peer the peer tools and the
// background tool, so the peers it creates with the default tools have
// it: a peer hands on no more than it was given.
func createHolding(name, role string) string {
	return fmt.Sprintf(`{"name":%q,"description":"the peer %s","instructions":"You are ROLE-%s.","tools":["peer_create","peer_send","peers","background"]}`, name, name, role)
}

// create is the arguments of a peer_create giving the peer the peer
// tools and the role.
func create(name, role string) string {
	return fmt.Sprintf(`{"name":%q,"description":"the peer %s","instructions":"You are ROLE-%s.","tools":["peer_create","peer_send","peers"]}`, name, name, role)
}

// sendTo is the arguments of a peer_send.
func sendTo(peer, input string) string {
	return fmt.Sprintf(`{"peer":%q,"input":%q}`, peer, input)
}

// driveMain runs one message of the main agent and returns the call
// outputs.
func driveMain(t *testing.T, sess *agent.Session, input string) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	end, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText(input))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	return outputs(end)
}

// withDepth is newSession's options with max_subagent_depth set.
func nestedSession(t *testing.T, model openresponses.Streamer, store agentsession.Store, depth int) *agent.Session {
	t.Helper()
	o := peerOptions(model, store, t.TempDir(), t.TempDir())
	o.MaxSubagentDepth = &depth
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess
}

// A peer that creates a peer gets its answer, and the answer travels up
// to the main agent. Three levels deep, the fourth creation is refused
// with a sub-agent's wording.
func TestAPeerCreatesAPeerAndThreeLevelsDeepThenTheDepthIsRefused(t *testing.T) {
	script := &nestScript{calls: map[string][][2]string{
		"main": {{daxa2a.CreateTool, create("ay", "A")}, {daxa2a.SendTool, sendTo("ay", "go")}},
		"A":    {{daxa2a.CreateTool, create("bee", "B")}, {daxa2a.SendTool, sendTo("bee", "from a")}},
		"B":    {{daxa2a.CreateTool, create("cee", "C")}, {daxa2a.SendTool, sendTo("cee", "from b")}},
		"C":    {{daxa2a.CreateTool, create("dee", "D")}},
	}}
	sess := nestedSession(t, script, agentsession.NewMemoryStore(), 2)
	out := driveMain(t, sess, "go")
	if len(out) != 2 {
		t.Fatalf("outputs = %q", out)
	}
	answer := out[1]
	t.Logf("the answer: %s", answer)
	// C's creation of D is refused; C says so, B passes it up, A passes
	// it up, the main agent reads it.
	for _, want := range []string{"A says:", "B says:", "C says:", "sub-agents nest at most 2 deep"} {
		if !strings.Contains(answer, want) {
			t.Errorf("the answer lacks %q: %q", want, answer)
		}
	}
}

// Two loops each have a peer of one name, and each lists its own alone.
func TestTwoLoopsMayEachHaveAPeerOfTheSameName(t *testing.T) {
	script := &nestScript{calls: map[string][][2]string{
		"main": {
			{daxa2a.CreateTool, create("worker", "W1")},
			{daxa2a.CreateTool, create("ay", "A")},
			{daxa2a.SendTool, sendTo("ay", "go")},
			{daxa2a.SendTool, sendTo("worker", "main's")},
			{daxa2a.ListTool, `{}`},
		},
		"A": {
			{daxa2a.CreateTool, create("worker", "W2")},
			{daxa2a.SendTool, sendTo("worker", "a's")},
			{daxa2a.ListTool, `{}`},
		},
	}, answers: map[string]func([]string) string{
		"A": func(outs []string) string { return "A: " + strings.Join(outs, " || ") },
	}}
	sess := nestedSession(t, script, agentsession.NewMemoryStore(), 3)
	out := driveMain(t, sess, "go")
	if len(out) != 5 {
		t.Fatalf("outputs = %q", out)
	}
	fromA := out[2]
	if !strings.Contains(fromA, "W2 says:") || strings.Contains(fromA, "W1") || strings.Count(fromA, "1 peer.") != 1 {
		t.Errorf("A's worker answered: %q", fromA)
	}
	if !strings.Contains(out[3], "W1 says:") {
		t.Errorf("the main agent's worker answered: %q", out[3])
	}
	// The main agent lists its own two peers; A's list has its worker.
	if !strings.Contains(out[4], "worker") || !strings.Contains(out[4], "ay") || strings.Contains(out[4], "2 peers.") == false {
		t.Errorf("the main agent's list: %q", out[4])
	}
}

// definitionsOf are the created peers' names the session's path defines.
func definitionsOf(t *testing.T, s *agentsession.Session) []string {
	t.Helper()
	var names []string
	for _, e := range s.Path(s.Leaf()) {
		if ce, ok := e.(*agentsession.CustomEntry); ok && ce.NS == daxa2a.PeerNS {
			var d daxa2a.Definition
			if err := json.Unmarshal(ce.Data, &d); err != nil {
				t.Fatal(err)
			}
			names = append(names, d.Name)
		}
	}
	return names
}

// A peer's peers are recorded under the peer: the definition is in the
// peer's session, its conversation a subsession of the peer's, every
// session verifies, and a resumed session that sends to the peer again
// finds the peers the peer had.
func TestAPeersPeersAreRecordedUnderItAndFoundAgainOnAResume(t *testing.T) {
	store := agentsession.NewMemoryStore()
	dir, userDir := t.TempDir(), t.TempDir()
	first := &nestScript{calls: map[string][][2]string{
		"main": {{daxa2a.CreateTool, create("ay", "A")}, {daxa2a.SendTool, sendTo("ay", "go")}},
		"A":    {{daxa2a.CreateTool, create("bee", "B")}, {daxa2a.SendTool, sendTo("bee", "hello")}},
	}}
	one, err := agent.New(t.Context(), peerOptions(first, store, dir, userDir))
	if err != nil {
		t.Fatal(err)
	}
	out := driveMain(t, one, "go")
	if len(out) != 2 || !strings.Contains(out[1], "B says:") {
		t.Fatalf("the first session's outputs: %q", out)
	}
	mainID := one.ID()
	if err := one.Close(); err != nil {
		t.Fatal(err)
	}

	ctx := t.Context()
	main, err := store.Open(ctx, mainID)
	if err != nil {
		t.Fatal(err)
	}
	aID := agentsession.SpawnedSessionID(mainID, daxa2a.SpawnID("ay", "main"))
	a, err := store.Open(ctx, aID)
	if err != nil {
		t.Fatalf("A's session %s: %v", aID, err)
	}
	bID := agentsession.SpawnedSessionID(aID, daxa2a.SpawnID("bee", "main"))
	b, err := store.Open(ctx, bID)
	if err != nil {
		t.Fatalf("B's session %s, a child of A's: %v", bID, err)
	}
	if got := definitionsOf(t, main); !slices.Equal(got, []string{"ay"}) {
		t.Errorf("the main session defines %v, want only ay", got)
	}
	if got := definitionsOf(t, a); !slices.Equal(got, []string{"bee"}) {
		t.Errorf("A's session defines %v, want bee", got)
	}
	for name, s := range map[string]*agentsession.Session{"main": main, "A": a, "B": b} {
		if n := verified(t, name, s, store); n != 0 {
			t.Errorf("%s: %d verifier findings", name, n)
		}
	}

	// The resumed session sends to A, which sends to the peer it had.
	second := &nestScript{calls: map[string][][2]string{
		"main": {{daxa2a.SendTool, sendTo("ay", "again")}},
		"A":    {{daxa2a.SendTool, sendTo("bee", "again from a")}},
	}}
	two, err := agent.Resume(t.Context(), peerOptions(second, store, dir, userDir), mainID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { two.Close() })
	out = driveMain(t, two, "go on")
	if len(out) != 1 || !strings.Contains(out[0], "B says:") {
		t.Fatalf("the resumed session's outputs: %q", out)
	}
	a, err = store.Open(ctx, aID)
	if err != nil {
		t.Fatal(err)
	}
	if n := verified(t, "A resumed", a, store); n != 0 {
		t.Errorf("A resumed: %d verifier findings", n)
	}
	b, err = store.Open(ctx, bID)
	if err != nil {
		t.Fatal(err)
	}
	// B has seen both messages in its one session.
	users := 0
	for _, e := range b.Path(b.Leaf()) {
		if it, ok := e.(*agentsession.ItemEntry); ok {
			if m, ok := it.Item.(*openresponses.Message); ok && m.Role == openresponses.RoleUser {
				users++
			}
		}
	}
	if users != 2 {
		t.Errorf("B's session holds %d user messages, want 2", users)
	}
}

// nestedProcSession is a session over model whose rules allow the peer
// tools and a peer's background commands and task_cancel.
func nestedProcSession(t *testing.T, model *nestScript, set ...func(*agent.Options)) *agent.Session {
	t.Helper()
	o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	o.Policy.User.Allow = append(o.Policy.User.Allow, "background", "bash", "task_cancel", "write")
	o.Extensions = append(o.Extensions, tasks.New())
	for _, f := range set {
		f(&o)
	}
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess
}

// startNested runs the main agent's message that creates the chain
// and sends down it, which leaves the nested peer's task held.
func startNested(t *testing.T, sess *agent.Session) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	out := outputs(end)
	if len(out) != 2 || !strings.Contains(out[1], "B started") || !strings.Contains(out[1], "is still working") {
		t.Fatalf("outputs %q, want B's answer so far, passed up, and that it is still working", out)
	}
	return ctx
}

// A nested peer's background process ends after its turn: the nested
// peer is woken, answers, and the answer travels up as the late result of
// each call, to the main agent.
func TestANestedPeersProcessWakesItAndTheAnswerTravelsUp(t *testing.T) {
	start, _ := json.Marshal(map[string]string{"action": "start", "command": "sleep 2; echo NESTED-END"})
	model := &nestScript{calls: map[string][][2]string{
		"main": {{daxa2a.CreateTool, createHolding("ay", "A")}, {daxa2a.SendTool, sendTo("ay", "go")}},
		"A":    {{daxa2a.CreateTool, createPlain("bee", "B")}, {daxa2a.SendTool, sendTo("bee", "start")}},
		"B":    {{"background", string(start)}},
	}, answers: map[string]func([]string) string{
		"B": func(outs []string) string { return "B started: " + strings.Join(outs, "|") },
	}}
	sess := nestedProcSession(t, model)
	ctx := startNested(t, sess)
	if err := sess.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	last := lastAnswer(sess)
	t.Logf("the main agent's last answer: %q", last)
	for _, want := range []string{"main woken:", "A woken:", "B woken:", "NESTED-END"} {
		if !strings.Contains(last, want) {
			t.Errorf("the main agent's last answer lacks %q", want)
		}
	}
}

// A nested peer's report reaches the peer that sent the message while
// that peer's own task is held, as a peer's reaches the main agent: B
// runs a check beside a server, A reads B's report of the check while B's
// server runs, and A's own answer to it is reported to the main agent.
// The default rules name no peer tool.
func TestANestedPeersReportReachesThePeerThatSentTheMessage(t *testing.T) {
	dir := t.TempDir()
	pidfile, gate := filepath.Join(dir, "server.pid"), filepath.Join(dir, "gate")
	check, _ := json.Marshal(map[string]string{"action": "start", "command": gatedCommand(gate, "NESTED-CHECK")})
	server, _ := json.Marshal(map[string]string{"action": "start", "command": serverCommand(pidfile)})
	model := &nestScript{calls: map[string][][2]string{
		"main": {{daxa2a.CreateTool, createHolding("ay", "A")}, {daxa2a.SendTool, sendTo("ay", "go")}},
		"A":    {{daxa2a.CreateTool, createPlain("bee", "B")}, {daxa2a.SendTool, sendTo("bee", "start")}},
		"B":    {{"background", string(server)}, {"background", string(check)}},
	}, answers: map[string]func([]string) string{
		"B": func([]string) string { return "B started" },
	}}
	o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	defaultPeerRules(&o)
	o.Policy.User.Allow = []string{"background", "write"}
	o.Extensions = append(o.Extensions, tasks.New())
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	ctx := startNested(t, sess)
	pid := readPid(t, pidfile)
	defer syscall.Kill(pid, syscall.SIGKILL)
	openGate(ctx, t, sess, gate)
	waitUntil(t, "A to read B's report", func() bool { return model.read("A", `[Event from the peer "bee", task "`, "B woken:") })
	if !alive(pid) {
		t.Errorf("B's server (pid %d) is not running: B ended before A read its report", pid)
	}
	waitUntil(t, "the main agent to read A's report", func() bool { return model.read("main", `[Event from the peer "ay", task "`, "A woken:") })
	if !alive(pid) {
		t.Errorf("B's server (pid %d) is not running when the main agent reads A's report", pid)
	}
}

// A nested peer's server dies with the session's close. The task_cancel of
// the main agent's task for the peer that created it leaves it running,
// listed to the main agent as the nested peer's, which stops it.
func TestANestedPeersServerDiesWithTheSessionAndOutlivesTheCancelOfItsCreatorsTask(t *testing.T) {
	for _, how := range []string{"task_cancel", "close"} {
		t.Run(how, func(t *testing.T) {
			pidfile := filepath.Join(t.TempDir(), "server.pid")
			start, _ := json.Marshal(map[string]string{"action": "start", "command": serverCommand(pidfile)})
			model := &nestScript{calls: map[string][][2]string{
				"main": {{daxa2a.CreateTool, createHolding("ay", "A")}, {daxa2a.SendTool, sendTo("ay", "go")}},
				"A":    {{daxa2a.CreateTool, createPlain("bee", "B")}, {daxa2a.SendTool, sendTo("bee", "start")}},
				"B":    {{"background", string(start)}},
			}, answers: map[string]func([]string) string{
				"B": func([]string) string { return "B started" },
			}}
			sess := nestedProcSession(t, model)
			ctx := startNested(t, sess)
			pid := readPid(t, pidfile)
			defer syscall.Kill(pid, syscall.SIGKILL)
			if !alive(pid) {
				t.Fatalf("the server (pid %d) is not running before the %s", pid, how)
			}
			switch how {
			case "task_cancel":
				model.mu.Lock()
				model.calls["main"] = [][2]string{{"task_cancel", `{"id":"$TASK"}`}}
				model.mu.Unlock()
				end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("cancel it"))
				if err != nil || end.Reason != agentturn.ReasonDone {
					t.Fatalf("the cancelling run: %+v, %v", end, err)
				}
				t.Logf("task_cancel: %q", outputs(end))
				// The server is B's, held by B's task, and then A's: the
				// main agent's background note names its own call to A,
				// and the server as B's.
				var notes []string
				model.mu.Lock()
				for _, u := range model.users["main"] {
					if strings.HasPrefix(u, "[Background, still running]") {
						notes = append(notes, u)
					}
				}
				model.mu.Unlock()
				if len(notes) != 1 || strings.Count(notes[0], "\n- ") != 2 || !strings.Contains(notes[0], "\n- "+daxa2a.SendTool+" ") ||
					!strings.Contains(notes[0], `"ay/main"`) || !strings.Contains(lineOf(notes[0], "- background "), "(started by the peer bee)") {
					t.Errorf("the main agent's notes = %q, want one, of its peer_send to ay and bee's server", notes)
				}
				runsOnAsThePeers(t, sess, "bee", 1, func() bool { return alive(pid) }, func() bool { return !alive(pid) })
			case "close":
				if err := sess.Close(); err != nil {
					t.Logf("close: %v", err)
				}
				if !gone(pid) {
					t.Errorf("pid %d still runs after the %s", pid, how)
				}
			}
		})
	}
}

// A conversation has max_subagents background messages at once, 8 when
// not set: the one past it is refused, naming the setting.
func TestBackgroundMessagesAtOnce(t *testing.T) {
	for _, tc := range []struct {
		name      string
		set, most int
	}{
		{"the default", 0, 8},
		{"a set value", 2, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gates := map[string]chan struct{}{}
			calls := [][2]string{{daxa2a.CreateTool, createPlain("mine", "W")}}
			for i := 0; i <= tc.most; i++ {
				input := fmt.Sprintf("hold-%d", i)
				gates[input] = make(chan struct{})
				calls = append(calls, [2]string{daxa2a.SendTool, fmt.Sprintf(`{"peer":"mine","conversation":"c%d","input":%q,"background":true}`, i, input)})
			}
			model := &gatedScript{nestScript: &nestScript{calls: map[string][][2]string{"main": calls}}, gates: gates, woken: make(chan struct{})}
			o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
			o.Extensions = append(o.Extensions, tasks.New())
			o.MaxSubagents = tc.set
			sess, err := agent.New(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { sess.Close() })
			ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
			defer cancel()
			end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("go"))
			if err != nil || end.Reason != agentturn.ReasonDone {
				t.Fatalf("the run: %+v, %v", end, err)
			}
			out := outputs(end)
			if len(out) != tc.most+2 {
				t.Fatalf("outputs %q", out)
			}
			if n := strings.Count(strings.Join(out[1:tc.most+1], "\n"), "delivered into the work"); n != tc.most {
				t.Errorf("%d background messages started, want %d: %q", n, tc.most, out)
			}
			full := fmt.Sprintf("%d messages to peers are running in the background, the most there may be (max_subagents)", tc.most)
			if last := out[tc.most+1]; !strings.Contains(last, full) {
				t.Errorf("one more = %q, want %q", last, full)
			}
		})
	}
}

// A loop has its own max_subagents background messages, here 4: the main
// agent's and a nested peer's are counted apart, and the fifth of one
// loop is refused.
func TestBackgroundMessagesAreCountedALoop(t *testing.T) {
	start, _ := json.Marshal(map[string]string{"action": "start", "command": "sleep 20"})
	a := [][2]string{}
	for i := 1; i <= 5; i++ {
		name := fmt.Sprintf("w%d", i)
		a = append(a, [2]string{daxa2a.CreateTool, createPlain(name, "B")},
			[2]string{daxa2a.SendTool, fmt.Sprintf(`{"peer":%q,"input":"start","background":true}`, name)})
	}
	model := &nestScript{calls: map[string][][2]string{
		"main": {
			{daxa2a.CreateTool, createHolding("ay", "A")}, {daxa2a.SendTool, sendTo("ay", "go")},
			// The main agent's own background message, beside A's four.
			{daxa2a.CreateTool, createPlain("mine", "B")}, {daxa2a.SendTool, `{"peer":"mine","input":"start","background":true}`},
		},
		"A": a,
		"B": {{"background", string(start)}},
	}, answers: map[string]func([]string) string{
		"A": func(outs []string) string { return "A: " + strings.Join(outs, " || ") },
		"B": func([]string) string { return "B started" },
	}}
	sess := nestedProcSession(t, model, func(o *agent.Options) { o.MaxSubagents = 4 })
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	out := outputs(end)
	if len(out) != 4 {
		t.Fatalf("outputs %q", out)
	}
	fromA := out[1]
	if n := strings.Count(fromA, "4 messages to peers are running in the background"); n != 1 {
		t.Errorf("A's fifth background message was refused %d times, want once: %q", n, fromA)
	}
	if strings.Contains(out[3], "running in the background, the most") || strings.Contains(out[3], "Error") {
		t.Errorf("the main agent's own background message was refused: %q", out[3])
	}
}

// gatedScript is a nestScript whose agents of role W answer only once
// the gate their message names is opened. woken, by role, is closed when
// that agent first reads a late result.
type gatedScript struct {
	*nestScript
	gates map[string]chan struct{}

	wake  sync.Once
	woken chan struct{}
}

func (s *gatedScript) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	role, last := "main", ""
	if m := roleMark.FindStringSubmatch(fmt.Sprint(req.Instructions)); m != nil {
		role = m[1]
	}
	for _, it := range sentInput(req) {
		if m, ok := it.(*openresponses.Message); ok && m.Role == openresponses.RoleUser {
			last = m.Text()
		}
	}
	if role == "A1" && strings.Contains(last, "late result") {
		s.wake.Do(func() { close(s.woken) })
	}
	if gate := s.gates[last]; role == "W" && gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return s.nestScript.CreateStream(ctx, req, sink)
}

// The background messages of the person's loops are at most four times
// max_subagents together, here 16: four loops of four leave a fifth loop,
// which holds none, refused with the session's words, and one of the
// sixteen ending frees one slot.
func TestBackgroundMessagesAreSixteenOverTheSession(t *testing.T) {
	const full = "16 messages to peers are running in the background in this session"
	// bg is a background send to the peer's conversation, which also is
	// the message, the gate its answer waits on.
	bg := func(peer, conversation, input string) [2]string {
		return [2]string{daxa2a.SendTool, fmt.Sprintf(`{"peer":%q,"conversation":%q,"input":%q,"background":true}`, peer, conversation, input)}
	}
	gates := map[string]chan struct{}{}
	roles := map[string][][2]string{}
	answers := map[string]func([]string) string{}
	var main [][2]string
	for a := 1; a <= 4; a++ {
		name, role := fmt.Sprintf("a%d", a), fmt.Sprintf("A%d", a)
		main = append(main, [2]string{daxa2a.CreateTool, create(name, role)}, [2]string{daxa2a.SendTool, sendTo(name, "go")})
		roles[role] = [][2]string{{daxa2a.CreateTool, create("w", "W")}}
		for c := 1; c <= 4; c++ {
			input := fmt.Sprintf("hold-%d-%d", a, c)
			gates[input] = make(chan struct{})
			roles[role] = append(roles[role], bg("w", fmt.Sprintf("c%d", c), input))
		}
		answers[role] = func(outs []string) string { return strings.Join(outs, " || ") }
	}
	for _, input := range []string{"seventeenth", "freed", "over"} {
		gates[input] = make(chan struct{})
	}
	roles["main"] = append(main, [2]string{daxa2a.CreateTool, createPlain("mine", "W")}, bg("mine", "one", "seventeenth"))
	model := &gatedScript{nestScript: &nestScript{calls: roles, answers: answers}, gates: gates, woken: make(chan struct{})}

	o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	o.Extensions = append(o.Extensions, tasks.New())
	o.MaxSubagents = 4
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	drive := func(input string) []string {
		t.Helper()
		end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText(input))
		if err != nil || end.Reason != agentturn.ReasonDone {
			t.Fatalf("the run: %+v, %v", end, err)
		}
		return outputs(end)
	}

	out := drive("go")
	if len(out) != 10 {
		t.Fatalf("outputs %q", out)
	}
	for a := 1; a <= 4; a++ {
		from := out[2*a-1]
		if n := strings.Count(from, "delivered into the work"); n != 4 {
			t.Fatalf("loop a%d started %d background messages, want 4: %q", a, n, from)
		}
	}
	if !strings.Contains(out[9], full) {
		t.Errorf("the seventeenth background message = %q, want it refused: %q", out[9], full)
	}

	close(gates["hold-1-1"])
	select {
	case <-model.woken:
	case <-ctx.Done():
		t.Fatal("a1 was not woken with its message's answer")
	}
	model.mu.Lock()
	model.calls["main"] = [][2]string{bg("mine", "one", "freed"), bg("mine", "two", "over")}
	model.mu.Unlock()
	out = drive("again")
	if len(out) != 2 {
		t.Fatalf("outputs %q", out)
	}
	if !strings.Contains(out[0], "delivered into the work") {
		t.Errorf("after one ended, a background message = %q, want it started", out[0])
	}
	if !strings.Contains(out[1], full) {
		t.Errorf("the message after it = %q, want it refused: %q", out[1], full)
	}
}

// toolsOptions are the options of a session with the extensions whose
// tools a peer may or may not be given.
func grantSession(t *testing.T, model *nestScript) *agent.Session {
	t.Helper()
	o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	o.Extensions = append(o.Extensions, tasks.New(), plan.New(), toolsearch.New())
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess
}

// What a created peer may be given: the peer tools, which act on the
// loop that calls them, and not what acts on the person's session or on
// the main conversation's tasks. The default set holds no peer tool, and
// a peer hands on only what it holds.
func TestACreatedPeerMayBeGivenThePeerToolsAndNotWhatActsOnThePersonsSession(t *testing.T) {
	type grant struct {
		tool  string
		given bool
	}
	grants := []grant{
		{"peer_create", true}, {"peer_send", true}, {"peers", true}, {"read_output", true},
		{"tasks", false}, {"task_output", false}, {"task_cancel", false},
		{"exit_plan_mode", false}, {"tool_search", false}, {"peer", false}, {"peer_model", false},
	}
	var calls [][2]string
	for i, g := range grants {
		args := fmt.Sprintf(`{"name":"p%d","description":"d","instructions":"You are ROLE-X.","tools":[%q]}`, i, g.tool)
		calls = append(calls, [2]string{daxa2a.CreateTool, args})
	}
	model := &nestScript{calls: map[string][][2]string{"main": calls},
		answers: map[string]func([]string) string{"main": func(outs []string) string { return strings.Join(outs, "\n") }}}
	sess := grantSession(t, model)
	out := driveMain(t, sess, "go")
	if len(out) != len(grants) {
		t.Fatalf("outputs %q", out)
	}
	for i, g := range grants {
		refused := strings.Contains(out[i], "cannot be given to a peer")
		t.Logf("| %s | %v | %.110s", g.tool, !refused, strings.ReplaceAll(out[i], "\n", " "))
		if refused == g.given {
			t.Errorf("%s: given = %v, want %v: %q", g.tool, !refused, g.given, out[i])
		}
	}
}

// A peer hands on only the tools it holds, and its default set holds no
// peer tool: a peer given [read] alone creates a peer with no peer
// tools, and one named read that it does not hold is refused.
func TestAPeerHandsOnOnlyWhatItHoldsAndTheDefaultHoldsNoPeerTool(t *testing.T) {
	model := &nestScript{calls: map[string][][2]string{
		"main": {
			{daxa2a.CreateTool, create("ay", "A")},
			{daxa2a.SendTool, sendTo("ay", "go")},
			{daxa2a.CreateTool, `{"name":"plain","description":"d","instructions":"You are ROLE-P."}`},
			{daxa2a.ListTool, `{"name":"plain"}`},
		},
		"A": {
			{daxa2a.CreateTool, `{"name":"bee","description":"d","instructions":"You are ROLE-B.","tools":["read"]}`},
			{daxa2a.CreateTool, `{"name":"cee","description":"d","instructions":"You are ROLE-B.","tools":["peers"]}`},
			// A holds none of the default tools.
			{daxa2a.CreateTool, createPlain("dee", "B")},
		},
	}, answers: map[string]func([]string) string{"A": func(outs []string) string { return strings.Join(outs, "\n") }}}
	sess := newSessionFor(t, model)
	out := driveMain(t, sess, "go")
	if len(out) != 4 {
		t.Fatalf("outputs %q", out)
	}
	if !strings.Contains(out[1], "is not one of your tools") || !strings.Contains(out[1], "Created the peer cee") {
		t.Errorf("A's creations: %q", out[1])
	}
	if !strings.Contains(out[1], "you hold none of the default tools, so name the tools") || strings.Contains(out[1], "Created the peer dee") {
		t.Errorf("A's creation with the default tools, of which it holds none: %q", out[1])
	}
	if strings.Contains(out[3], "peer_create") || strings.Contains(out[3], "peer_send") {
		t.Errorf("a peer created with no tools has a peer tool: %q", out[3])
	}
}

func newSessionFor(t *testing.T, model *nestScript) *agent.Session {
	t.Helper()
	return newSession(t, model, agentsession.NewMemoryStore())
}

// A call of a nested peer is decided by the session's policy, and a
// question it asks is put to the person through each level, naming the
// peer that asks: allowed, it runs; declined, it does not, and the nested
// peer reads the refusal; "yes, always" is the grant of the call that
// asked, so its second asks nothing.
func TestANestedPeersAskedCallReachesThePersonNamingThePeer(t *testing.T) {
	for _, how := range []string{"allowed", "declined", "always"} {
		t.Run(how, func(t *testing.T) {
			model := &nestScript{calls: map[string][][2]string{
				"main": {
					{daxa2a.CreateTool, `{"name":"ay","description":"d","instructions":"You are ROLE-A.","tools":["peer_create","peer_send","bash"]}`},
					{daxa2a.SendTool, sendTo("ay", "go")},
				},
				"A": {
					{daxa2a.CreateTool, `{"name":"bee","description":"d","instructions":"You are ROLE-B.","tools":["bash"]}`},
					{daxa2a.SendTool, sendTo("bee", "make x")},
				},
				"B": {{"bash", `{"command":"touch x"}`}, {"bash", `{"command":"touch x"}`}},
			}, answers: map[string]func([]string) string{
				"B": func(outs []string) string { return "B read: " + strings.Join(outs, " || ") },
			}}
			dir := t.TempDir()
			sess := newSessionIn(t, model, agentsession.NewMemoryStore(), dir)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			var mu sync.Mutex
			var asked []agentturn.Question
			end, err := agent.Drive(ctx, sess, agent.Rules{
				Permit: func(call *openresponses.FunctionCall, reason string) agent.PermitAnswer {
					t.Logf("permit asked of the main agent's own call %s: %q", call.Name, reason)
					return agent.PermitAnswer{}
				},
				Reply: func(q agentturn.Question) agenttool.Answer {
					mu.Lock()
					asked = append(asked, q)
					mu.Unlock()
					t.Logf("QUESTION: %q call=%+v", q.Elicitation.Message, q.Call)
					switch how {
					case "declined":
						return agenttool.Answer{Action: agenttool.ActionDecline, Note: "not now"}
					case "always":
						if o := sess.QuestionOffer(ctx, q); o.Rule != "" {
							if err := sess.GrantQuestion(ctx, q, o.Rule); err != nil {
								t.Errorf("granting %s: %v", o.Rule, err)
							}
						} else {
							t.Errorf("no grant is offered with the question %q", q.Elicitation.Message)
						}
					}
					return agenttool.Answer{Action: agenttool.ActionAccept}
				},
			}, openresponses.UserText("go"))
			if err != nil || end.Reason != agentturn.ReasonDone {
				t.Fatalf("the run: %+v, %v", end, err)
			}
			out := outputs(end)
			t.Logf("outputs: %q", out)
			mu.Lock()
			defer mu.Unlock()
			// B makes two calls of one command: each is asked about, unless
			// the person's "yes, always" granted the first.
			want := 2
			if how == "always" {
				want = 1
			}
			if len(asked) != want {
				t.Errorf("the person was asked %d questions, want %d", len(asked), want)
			}
			for _, q := range asked {
				if q.Call == nil || q.Call.Name != "bash" || !strings.Contains(q.Elicitation.Message, "bee") {
					t.Errorf("the question = %q (call %+v), want one about bee's bash call", q.Elicitation.Message, q.Call)
				}
			}
			_, statErr := os.Stat(filepath.Join(dir, "x"))
			if how == "declined" {
				if statErr == nil {
					t.Errorf("the declined command ran")
				}
				if !strings.Contains(out[1], "not now") {
					t.Errorf("the outputs %q do not carry the refusal to the nested peer", out)
				}
			} else if statErr != nil {
				t.Errorf("the allowed command did not run: %v", statErr)
			}
		})
	}
}

// nestedPolicySession is a session over model with the user's rules
// allow and a configured peer, staging, at up.
func nestedPolicySession(t *testing.T, model *nestScript, up *remote, allow []string) *agent.Session {
	t.Helper()
	opts := daxa2a.Options{Subagent: scriptedSub, CardTimeout: 2 * time.Second}
	if up != nil {
		opts.Remotes = []daxa2a.Remote{{Name: "staging", URL: up.URL}}
	}
	o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	o.Policy.User.Allow = append(o.Policy.User.Allow, allow...)
	o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(opts)}
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess
}

// The rules of the session decide a nested peer's calls as the main
// agent's: a message to a configured peer asks the person unless
// peer(<name>) allows it, and a created peer on a model outside the
// session's asks unless peer_model(<glob>) allows it.
func TestARuleOfThePersonDecidesANestedPeersCalls(t *testing.T) {
	up := serve(t, echoing{})
	for _, tc := range []struct {
		name   string
		allow  []string
		call   [2]string
		asked  int
		reason string
		output string
	}{
		{"a configured peer asks", nil, [2]string{daxa2a.SendTool, `{"peer":"staging","input":"hi"}`}, 1, "approval required by peer", ""},
		{"peer(name) allows it", []string{"peer(staging)"}, [2]string{daxa2a.SendTool, `{"peer":"staging","input":"hi"}`}, 0, "", "echo: hi"},
		{"a model outside the session's asks", nil, [2]string{daxa2a.CreateTool, `{"name":"far","description":"d","model":"other-model"}`}, 1, "approval required by peer_model", ""},
		{"peer_model(glob) allows it", []string{"peer_model(other-*)"}, [2]string{daxa2a.CreateTool, `{"name":"far","description":"d","model":"other-model"}`}, 0, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := &nestScript{calls: map[string][][2]string{
				"main": {
					{daxa2a.CreateTool, `{"name":"ay","description":"d","instructions":"You are ROLE-A.","tools":["peer_create","peer_send","peers"]}`},
					{daxa2a.SendTool, sendTo("ay", "go")},
				},
				"A": {tc.call},
			}}
			sess := nestedPolicySession(t, model, up, tc.allow)
			var mu sync.Mutex
			var asked []string
			end, err := agent.Drive(t.Context(), sess, agent.Rules{
				Permit: func(c *openresponses.FunctionCall, reason string) agent.PermitAnswer {
					t.Logf("asked of the main agent's own call %s: %s", c.Name, reason)
					return agent.PermitAnswer{}
				},
				Reply: func(q agentturn.Question) agenttool.Answer {
					mu.Lock()
					asked = append(asked, q.Elicitation.Message)
					mu.Unlock()
					return agenttool.Answer{Action: agenttool.ActionDecline, Note: "no"}
				},
			}, openresponses.UserText("go"))
			if err != nil || end.Reason != agentturn.ReasonDone {
				t.Fatalf("the run: %+v, %v", end, err)
			}
			out := outputs(end)
			t.Logf("outputs: %q; asked %q", out, asked)
			mu.Lock()
			defer mu.Unlock()
			if len(asked) != tc.asked {
				t.Fatalf("the person was asked %d questions %q, want %d", len(asked), asked, tc.asked)
			}
			if tc.asked > 0 && (!strings.Contains(asked[0], tc.reason) || !strings.Contains(asked[0], "ay")) {
				t.Errorf("the question %q lacks %q or the peer that asks", asked[0], tc.reason)
			}
			if tc.output != "" && !strings.Contains(out[len(out)-1], tc.output) {
				t.Errorf("the last output %q lacks %q", out[len(out)-1], tc.output)
			}
		})
	}
}
