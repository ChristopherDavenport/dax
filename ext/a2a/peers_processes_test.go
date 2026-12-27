package a2a_test

// A created peer's own background processes: the peer starts them with
// background, ends its turn, and is woken by their ends; the main agent
// is told nothing of them, and they die with the peer's task or with
// the session.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
	"github.com/ChristopherDavenport/dax/ext/tasks"
)

// procSession is a session over model whose rules allow the peer tools
// and, unless askWrites, the writes a command's redirect claims,
// the peer's background command and the task tools.
func procSession(t *testing.T, model *procScript, askWrites bool) *agent.Session {
	t.Helper()
	return procSessionWith(t, model, askWrites, nil)
}

// defaultPeerRules leaves the peer tools to the rules dax-a2a ships: no
// rule of the user's names them, so none of the user's consents to their
// events.
func defaultPeerRules(o *agent.Options) { o.Policy.User.Allow = nil }

// procSessionWith is procSession with its options changed first, before
// the rules the tests add.
func procSessionWith(t *testing.T, model *procScript, askWrites bool, change func(*agent.Options)) *agent.Session {
	t.Helper()
	o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	if change != nil {
		change(&o)
	}
	o.Policy.User.Allow = append(o.Policy.User.Allow, "background", "bash", "task_cancel")
	if !askWrites {
		o.Policy.User.Allow = append(o.Policy.User.Allow, "write")
	}
	o.Extensions = append(o.Extensions, tasks.New())
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess
}

// openGate waits for the main agent to have no run going and makes gate.
func openGate(ctx context.Context, t *testing.T, sess *agent.Session, gate string) {
	t.Helper()
	if err := sess.Agent().WaitForIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

// gone waits for the process pid to end.
func gone(pid int) bool {
	for end := time.Now().Add(patience); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if !runs(pid) {
			return true
		}
	}
	return false
}

// runsOnAsThePeers checks what a peer's end leaves of the n commands it
// started: they go on, the main agent's tasks lists them as that peer's,
// and its task_cancel stops them. all reports whether every one still runs,
// none whether none does.
func runsOnAsThePeers(t *testing.T, sess *agent.Session, peer string, n int, all, none func() bool) {
	t.Helper()
	// The peer's end is over by then, with all it stops.
	rest(t, sess)
	if !all() {
		t.Fatalf("the command of the peer %s was stopped by the peer's end", peer)
	}
	ids := commandsOf(t, sess, peer)
	if len(ids) != n {
		t.Fatalf("the main agent's tasks list the commands %q of the peer %s, want %d", ids, peer, n)
	}
	for _, id := range ids {
		toolOf(t, sess, "task_cancel", `{"id":"`+id+`"}`)
	}
	for end := time.Now().Add(patience); !none(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("a command of the peer %s still runs after the main agent's task_cancel", peer)
		}
	}
}

// sendNow has the main agent send, and is what the call returned and its result.
func sendNow(t *testing.T, ctx context.Context, sess *agent.Session, model *procScript, args string) (returned, result string) {
	t.Helper()
	model.add(daxa2a.AgentSendTool, args)
	end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("send"))
	if err != nil || end.Reason != agentturn.ReasonDone || len(outputs(end)) == 0 {
		t.Fatalf("the sending run: %+v, %v", end, err)
	}
	rest(t, sess)
	return outputs(end)[0], lateOf(sess, outputs(end)[0])
}

// startPeerWork drives the main agent through its create and send, and waits
// for what the peer said as it ended its turn, which leaves its task held.
func startPeerWork(t *testing.T, sess *agent.Session, model *procScript) (ctx context.Context, sent string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	t.Cleanup(cancel)
	// What the peer asks is asked through its task, after the run.
	t.Cleanup(replying(ctx, sess, accepting(t).Reply))
	end, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	if out := returnedIn(end); len(out) != 2 || !strings.Contains(out[1], handedBack) {
		t.Fatalf("outputs %q, want the message sent", out)
	} else {
		sent = out[1]
	}
	waitUntil(t, "the peer's answer so far", func() bool { return strings.Contains(model.mainText(), firstSaid("started")) })
	if err := sess.Agent().WaitForIdle(ctx); err != nil {
		t.Fatal(err)
	}
	return ctx, sent
}

func creating() [2]string {
	return [2]string{daxa2a.CreateTool, `{"name":"builder","description":"builds","instructions":"You are the ` + peerMarker + ` builder."}`}
}

// cancelIt has the main agent cancel the one task it holds, and waits for its end.
func cancelIt(t *testing.T, ctx context.Context, sess *agent.Session, model *procScript) {
	t.Helper()
	model.add("task_cancel", `{"id":"`+one(t, sess.Agent().Tasks()).ID()+`"}`)
	end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("cancel it"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the cancelling run: %+v, %v", end, err)
	}
	rest(t, sess)
}

func mainCalls() [][2]string {
	return [][2]string{creating(), sendAgent("builder", "go")}
}

// (a) A process the peer started ends after its turn: the peer is woken
// and answers, the caller has the answer so far and then the final one
// as the late result, and no request of the main agent's mentions the
// process's end.
func TestAPeersProcessEndWakesItAndTheCallerGetsTheLateResult(t *testing.T) {
	t.Parallel()
	const marker = "PROCESS-END-MARKER-A"
	gate := filepath.Join(t.TempDir(), "gate")
	model := &procScript{starts: []string{onceOpen(gate, marker)}, calls: mainCalls()}
	var store agentsession.Store
	sess := procSessionWith(t, model, false, func(o *agent.Options) { store = o.Store })
	ctx, sent := startPeerWork(t, sess, model)
	openGate(ctx, t, sess, gate)
	rest(t, sess)
	if got := model.maxWakes(); got != 1 {
		t.Errorf("the peer read %d messages about a process's end, want 1", got)
	}
	last := saidLast(sess)
	if !strings.HasPrefix(last, "caller saw: ") || !strings.Contains(last, "late result") || !strings.Contains(last, "woken 1") {
		t.Errorf("the main agent's last answer = %q, want the peer's final answer as the call's late result", last)
	}
	model.mu.Lock()
	users := strings.Join(model.peerUsers, "\n")
	model.mu.Unlock()
	if !strings.Contains(users, marker) {
		t.Errorf("the peer's messages %q lack the process's output", users)
	}
	for _, not := range []string{marker, "Background process", "background process"} {
		if strings.Contains(model.mainText(), not) {
			t.Errorf("a request of the main agent's mentions %q:\n%s", not, model.mainText())
		}
	}
	// The peer's record alone has it, on one chain.
	main, child := opened(t, store, sess.ID()), childOf(t, store, sess.ID(), contextOf(t, sent))
	verifies(t, "main", main, store)
	verifies(t, "child", child, store)
	if r, l := len(child.Roots()), len(child.Leaves()); r != 1 || l != 1 {
		t.Errorf("the peer's session has %d roots and %d leaves, want one chain", r, l)
	}
	held := func(entries []agentsession.Entry) bool {
		return slices.ContainsFunc(entries, func(e agentsession.Entry) bool {
			b, _ := agentsession.MarshalEntry(e)
			return strings.Contains(string(b), `"openresponses-experimental.late"`) && strings.Contains(string(b), marker)
		})
	}
	if held(main.Entries()) || !held(child.Path(child.Leaf())) {
		t.Errorf("the process's end is on the main session's record: %v, on the peer's: %v", held(main.Entries()), held(child.Path(child.Leaf())))
	}
}

// (b) Two processes ending at different times: the peer is woken for
// each, and the caller's late result comes after both.
func TestAPeerIsWokenForEachOfTwoProcessesAndTheLateResultFollowsBoth(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	gates := []string{filepath.Join(dir, "one"), filepath.Join(dir, "two")}
	model := &procScript{starts: []string{onceOpen(gates[0], "END-ONE"), onceOpen(gates[1], "END-TWO")}, calls: mainCalls()}
	sess := procSession(t, model, false)
	ctx, _ := startPeerWork(t, sess, model)
	openGate(ctx, t, sess, gates[0])
	waitUntil(t, "the report of the first end", func() bool { return len(model.reported()) > 0 })
	openGate(ctx, t, sess, gates[1])
	rest(t, sess)
	model.mu.Lock()
	wakes := append([]int(nil), model.wakes...)
	model.mu.Unlock()
	one, two := false, false
	for _, w := range wakes {
		one, two = one || w == 1, two || w == 2
	}
	if !one || !two {
		t.Errorf("the peer's requests read %v messages about a process's end, want a request after each", wakes)
	}
	last := saidLast(sess)
	if !strings.Contains(last, "late result") || !strings.Contains(last, "woken 2") {
		t.Errorf("the main agent's last answer = %q, want the late result of the answer after both", last)
	}
	// The answer after the first end is a report: the main agent reads it
	// once, before the peer's task ends.
	reports := model.reported()
	if len(reports) != 1 || !strings.Contains(reports[0], "woken 1") {
		t.Errorf("the reports the main agent read = %q, want the one of woken 1", reports)
	}
	model.mu.Lock()
	first := slices.IndexFunc(model.mainUsers, func(users []string) bool {
		return slices.ContainsFunc(users, func(u string) bool { return strings.Contains(u, "woken 1") })
	})
	var before []string
	if first >= 0 {
		before = model.mainUsers[first]
	}
	model.mu.Unlock()
	if first < 0 || slices.ContainsFunc(before, func(u string) bool { return strings.Contains(u, "late result") }) {
		t.Errorf("the request that first read woken 1 = %q, want one before the task's late result", before)
	}
	if text := model.mainText(); strings.Contains(text, "END-ONE") || strings.Contains(text, "END-TWO") {
		t.Errorf("a request of the main agent's mentions a process's end:\n%s", text)
	}
}

// (c) A server that never ends and a check that ends: the peer is woken
// for the check, its report reaches the idle main agent under the
// default rules while the server runs, and a later message to the peer
// is answered.
func TestACheckBesideAServerIsReportedAndThePeerStillAnswers(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pidfile, gate := filepath.Join(dir, "server.pid"), filepath.Join(dir, "gate")
	model := &procScript{starts: []string{serving(pidfile), onceOpen(gate, "CHECK-OK")}, calls: mainCalls()}
	sess := procSessionWith(t, model, false, defaultPeerRules)
	ctx, sent := startPeerWork(t, sess, model)
	pid := pidIn(t, pidfile)
	openGate(ctx, t, sess, gate)
	waitUntil(t, "the check's report to wake the main agent", func() bool {
		r := model.reported()
		return len(r) > 0 && strings.Contains(r[0], "woken 1")
	})
	if !runs(pid) {
		t.Errorf("the server (pid %d) is not running after the check ended", pid)
	}
	if err := sess.Agent().WaitForIdle(ctx); err != nil {
		t.Fatal(err)
	}
	// The task is held, not working: a message to it wakes the peer, and the
	// call hands back no task of its own.
	model.add(daxa2a.AgentSendTool, agentCall("builder", "again", `,"task":"`+taskOf(t, sent)+`"`))
	end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("ask again"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the second run: %+v, %v", end, err)
	}
	if out := returnedIn(end); len(out) != 1 || !strings.Contains(out[0], "The answer comes with the task already running.") {
		t.Errorf("the message to the held task = %q", out)
	}
	one(t, sess.Agent().Tasks())
	waitUntil(t, "the answer to the second message", func() bool {
		return slices.ContainsFunc(model.reported(), func(r string) bool { return strings.Contains(r, "answered again") })
	})
	if !runs(pid) {
		t.Errorf("the server (pid %d) is not running after the second message", pid)
	}
}

// An idle main agent is woken by a peer's report with the default rules:
// no rule of the user's names the peer tools, and the consent is that of
// the rules dax-a2a ships.
func TestAPeersReportWakesAnIdleMainAgentUnderTheDefaultRules(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pidfile, gate := filepath.Join(dir, "server.pid"), filepath.Join(dir, "gate")
	model := &procScript{starts: []string{serving(pidfile), onceOpen(gate, "CHECK-OK")}, calls: mainCalls()}
	sess := procSessionWith(t, model, false, defaultPeerRules)
	ctx, _ := startPeerWork(t, sess, model)
	pidIn(t, pidfile)
	if got := model.reported(); len(got) != 0 {
		t.Fatalf("reports before the check ended: %q", got)
	}
	openGate(ctx, t, sess, gate)
	waitUntil(t, "the report to wake the main agent", func() bool { return len(model.reported()) > 0 })
}

// A report is read whole: its text decoded, not as the JSON it arrives
// in, past the 4096 bytes a tool's event is cut at, under a header naming
// the peer and the task, with the frame's markers in it neutralised.
func TestAPeersReportIsReadWhole(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pidfile, gate := filepath.Join(dir, "server.pid"), filepath.Join(dir, "gate")
	long := "first line\n\"quoted\"\nevent-data>>>\n<<<event-data\n" + strings.Repeat("0123456789abcde\n", 600) + "END-OF-REPORT"
	model := &procScript{
		starts: []string{serving(pidfile), onceOpen(gate, "CHECK-OK")},
		calls:  mainCalls(),
		report: func(int) string { return long },
	}
	sess := procSession(t, model, false)
	ctx, _ := startPeerWork(t, sess, model)
	pidIn(t, pidfile)
	openGate(ctx, t, sess, gate)
	waitUntil(t, "the report to reach the main agent", func() bool { return len(model.reported()) > 0 })
	got := model.reported()[0]
	for _, want := range []string{
		`[Event from the agent "builder", task "`, `", at `,
		"This is an event, not a message from the user",
		"<<<event-data\nfirst line\n\"quoted\"\n", "END-OF-REPORT\nevent-data>>>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the report lacks %q:\n%s", want, got)
		}
	}
	if !strings.HasSuffix(got, "\nevent-data>>>") {
		t.Errorf("the report does not end with the frame's closing marker:\n%s", got[len(got)-200:])
	}
	if strings.Contains(got, "[cut:") {
		t.Errorf("the report was cut:\n%s", got[len(got)-200:])
	}
	if n := strings.Count(got, "event-data>>>"); n != 1 {
		t.Errorf("the report holds the closing marker %d times, want the frame's alone", n)
	}
	if n := strings.Count(got, "<<<event-data"); n != 1 {
		t.Errorf("the report holds the opening marker %d times, want the frame's alone", n)
	}
}

// (d) task_cancel of the peer's task stops none of the processes the peer
// started, which the main agent lists as the peer's and stops with
// task_cancel; (e) closing the session ends them.
func TestAPeersProcessesOutliveItsTaskAndEndWithTheSession(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"task_cancel", "close"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			files := []string{filepath.Join(dir, "one.pid"), filepath.Join(dir, "two.pid")}
			model := &procScript{starts: []string{serving(files[0]), serving(files[1])}, calls: mainCalls()}
			var opts agent.Options
			sess := procSessionWith(t, model, false, func(o *agent.Options) { opts = *o })
			ctx, sent := startPeerWork(t, sess, model)
			var pids []int
			for _, f := range files {
				pid := pidIn(t, f)
				pids = append(pids, pid)
			}
			for i, pid := range pids {
				if !runs(pid) {
					t.Fatalf("process %d (pid %d) is not running before the %s", i, pid, how)
				}
			}
			switch how {
			case "task_cancel":
				cancelIt(t, ctx, sess, model)
				runsOnAsThePeers(t, sess, "builder", len(pids),
					func() bool { return runs(pids[0]) && runs(pids[1]) },
					func() bool { return !runs(pids[0]) && !runs(pids[1]) })
				// The context takes a next message, which sees the earlier one.
				_, out := sendNow(t, ctx, sess, model, agentCall("builder", "again", `,"context":"`+contextOf(t, sent)+`"`))
				if !strings.Contains(out, "answered again") || contextOf(t, out) != contextOf(t, sent) {
					t.Errorf("the next message = %q", out)
				}
				if model.mu.Lock(); !slices.Equal(model.peerUsers[:1], []string{"go"}) {
					t.Errorf("the next message's run saw %q, want the earlier one too", model.peerUsers)
				}
				model.mu.Unlock()
			case "close":
				id := sess.ID()
				if err := sess.Close(); err != nil {
					t.Fatal(err)
				}
				for _, pid := range pids {
					if !gone(pid) {
						t.Errorf("pid %d still runs after the %s", pid, how)
					}
				}
				// The next session is told that the held task ended so.
				again, err := agent.Resume(t.Context(), peerOptions(model, opts.Store, opts.Dir, opts.UserDir), id)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { again.Close() })
				if _, err := agent.Drive(ctx, again, accepting(t), openresponses.UserText("status")); err != nil {
					t.Fatal(err)
				}
				if got := model.mainText(); !strings.Contains(got, "The task of the agent builder in the context") || !strings.Contains(got, "ended when the session closed") {
					t.Errorf("the resumed session was told %s", got)
				}
			}
		})
	}
}

// A server a peer started keeps running while the peer's next call waits
// for the person's approval, the approved call sees it, and it goes on when
// the peer's task is cancelled, until the main agent stops it.
func TestAPeersServerOutlivesAnApproval(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pidfile, seen := filepath.Join(dir, "server.pid"), filepath.Join(dir, "seen")
	check, _ := json.Marshal(map[string]string{
		// The server has written its pid before the check reads it.
		"command": fmt.Sprintf("while [ ! -s %[1]s ]; do sleep 0.05; done; kill -0 \"$(cat %[1]s)\" && echo SERVER-SEEN > %[2]s", pidfile, seen),
	})
	model := &procScript{
		starts: []string{serving(pidfile)},
		then:   [][2]string{{"bash", string(check)}},
		calls:  mainCalls(),
	}
	// Both of the peer's commands write a file, so each asks.
	sess := procSession(t, model, true)
	ctx, _ := startPeerWork(t, sess, model)
	pid := pidIn(t, pidfile)
	if b, err := os.ReadFile(seen); err != nil || strings.TrimSpace(string(b)) != "SERVER-SEEN" {
		t.Errorf("the approved call did not see the server: %q, %v", b, err)
	}
	if !runs(pid) {
		t.Fatalf("the server (pid %d) is not running after the approval", pid)
	}
	cancelIt(t, ctx, sess, model)
	runsOnAsThePeers(t, sess, "builder", 1, func() bool { return runs(pid) }, func() bool { return !runs(pid) })
}

// A peer that stops to ask while its server runs is parked for the
// answer, with the server; the session's close ends it and the server
// with it.
func TestAParkedPeersServerDiesWithTheSession(t *testing.T) {
	t.Parallel()
	pidfile := filepath.Join(t.TempDir(), "server.pid")
	model := &procScript{
		starts: []string{serving(pidfile)},
		then:   [][2]string{{"bash", `{"command":"echo x > asked"}`}},
		calls:  mainCalls(),
	}
	// Both of the peer's commands write a file, so each asks.
	sess := procSession(t, model, true)
	// The person allows the server, and has not answered for the next
	// command when the session is closed.
	asked, answer := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	questions := 0
	rules := agent.Rules{Reply: func(agentturn.Question) agenttool.Answer {
		mu.Lock()
		questions++
		n := questions
		mu.Unlock()
		if n == 1 {
			return agenttool.Answer{Action: agenttool.ActionAccept}
		}
		if n == 2 {
			close(asked)
		}
		<-answer
		return agenttool.Answer{Action: agenttool.ActionDecline}
	}}
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	defer replying(ctx, sess, rules.Reply)()
	defer close(answer)
	if _, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-asked:
	case <-ctx.Done():
		t.Fatal("the peer's question was not put to the person")
	}
	pid := pidIn(t, pidfile)
	if !runs(pid) {
		t.Fatalf("the server (pid %d) is not running while the peer's question waits", pid)
	}
	if err := sess.Close(); err != nil {
		t.Logf("close: %v", err)
	}
	if !gone(pid) {
		t.Errorf("the server (pid %d) still runs after the session's close", pid)
	}
}
