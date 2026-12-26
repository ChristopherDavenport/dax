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
	"strconv"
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
	"github.com/ChristopherDavenport/dax/ext/tasks"
)

// procScript is the model of both sides. The main agent makes calls, one
// a request, in order, and answers anything else with "caller saw: " and
// what it read last; "$TASK" in a call's arguments is the task the last
// peer_send output named. The peer starts each of starts in the
// background, one a request, and then answers "started", or, as it is
// woken, "woken n" for the n-th message about a process it has read.
type procScript struct {
	starts []string
	// then are calls the peer makes after its starts, one a request.
	then [][2]string
	// report, when set, is the peer's answer to the n-th end it read, in
	// place of "woken n".
	report func(n int) string

	mu       sync.Mutex
	calls    [][2]string
	mainReqs []string
	// wakes is, for each of the peer's requests, how many messages about
	// a process's end it had read.
	wakes []int
	// peerUsers is the user messages the peer's last request held.
	peerUsers []string
	// mainUsers is, for each of the main agent's requests, the user
	// messages it held.
	mainUsers [][]string
}

func (s *procScript) add(name, args string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, [2]string{name, args})
}

func (s *procScript) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	made, wakes, last, task := 0, 0, "", ""
	var users, lines []string
	for _, it := range presented(req) {
		switch v := it.(type) {
		case *openresponses.Message:
			lines = append(lines, string(v.Role)+": "+v.Text())
			if v.Role == openresponses.RoleUser {
				users = append(users, v.Text())
				last = "[user message] " + v.Text()
				if strings.Contains(v.Text(), "late result") {
					wakes++
				}
			}
		case *openresponses.FunctionCall:
			made++
			lines = append(lines, "call "+v.Name+" "+v.Arguments)
		case *openresponses.FunctionCallOutput:
			lines = append(lines, "output: "+v.Output.Text)
			last = "[output] " + v.Output.Text
			if m := heldTask.FindStringSubmatch(v.Output.Text); m != nil {
				task = strings.TrimSuffix(m[1], ".")
			}
		}
	}
	call := func(name, args string) error {
		c, err := em.FunctionCall("", name)
		if err != nil {
			return err
		}
		if err := c.Arguments(args); err != nil {
			return err
		}
		if err := c.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	if !strings.Contains(fmt.Sprint(req.Instructions), peerMarker) {
		s.mu.Lock()
		s.mainReqs = append(s.mainReqs, strings.Join(lines, "\n"))
		s.mainUsers = append(s.mainUsers, users)
		var next *[2]string
		if made < len(s.calls) {
			next = &s.calls[made]
		}
		s.mu.Unlock()
		if next != nil {
			return call(next[0], strings.ReplaceAll(next[1], "$TASK", task))
		}
		return say(em, "caller saw: "+last)
	}
	s.mu.Lock()
	s.wakes = append(s.wakes, wakes)
	s.peerUsers = users
	s.mu.Unlock()
	if made < len(s.starts) {
		args, _ := json.Marshal(map[string]string{"action": "start", "command": s.starts[made]})
		return call("background", string(args))
	}
	if n := made - len(s.starts); n < len(s.then) {
		return call(s.then[n][0], s.then[n][1])
	}
	if len(users) > 0 && users[len(users)-1] == "again" {
		return say(em, "answered again")
	}
	if wakes == 0 {
		return say(em, "started")
	}
	if s.report != nil {
		return say(em, s.report(wakes))
	}
	return say(em, fmt.Sprintf("woken %d", wakes))
}

// reported is the main agent's messages that carry a report of the
// peer's or an agent's, as its last request held them, but for the first, what the peer had
// said when it ended the turn that left its work running.
func (s *procScript) reported() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	if len(s.mainUsers) > 0 {
		for _, u := range s.mainUsers[len(s.mainUsers)-1] {
			if (strings.Contains(u, `[Event from the peer "`) || strings.Contains(u, `[Event from the agent "`)) && !strings.Contains(u, firstSaid("started")) && !strings.Contains(u, firstSaid("so far")) {
				out = append(out, u)
			}
		}
	}
	return out
}

// firstSaid is a report of text alone, as its frame holds it.
func firstSaid(text string) string { return "<<<event-data\n" + text + "\nevent-data>>>" }

// maxWakes is the most processes' ends the peer has read in a request.
func (s *procScript) maxWakes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := 0
	for _, w := range s.wakes {
		m = max(m, w)
	}
	return m
}

// mainText is every request of the main agent's, joined.
func (s *procScript) mainText() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.mainReqs, "\n=====\n")
}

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

// waitUntil polls cond for up to 30 seconds.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(25 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// gatedCommand is a command that ends, saying word, once the file gate
// exists, which a test makes when the main agent is idle.
func gatedCommand(gate, word string) string {
	return "while [ ! -e " + gate + " ]; do sleep 0.05; done; echo " + word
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

// serverCommand is a command that writes its pid to file and stays.
func serverCommand(file string) string { return "echo $$ > " + file + "; exec sleep 300" }

// readPid is the pid file holds, once it does.
func readPid(t *testing.T, file string) int {
	t.Helper()
	pid := 0
	waitUntil(t, "the pid file "+filepath.Base(file), func() bool {
		b, err := os.ReadFile(file)
		if err != nil {
			return false
		}
		n, err := strconv.Atoi(strings.TrimSpace(string(b)))
		pid = n
		return err == nil && n > 0
	})
	return pid
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// gone waits for the process pid to end.
func gone(pid int) bool {
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if !alive(pid) {
			return true
		}
	}
	return false
}

// taskTool is the output of the main agent's task tool name, called as the
// session holds it.
func taskTool(t *testing.T, sess *agent.Session, name, args string) string {
	t.Helper()
	tl, ok := sess.Kit.LookupTool(name)
	if !ok {
		t.Fatalf("the session has no tool %s", name)
	}
	res, err := tl.Execute(t.Context(), agenttool.Call{ID: "test", Args: json.RawMessage(args)})
	if err != nil {
		t.Fatal(err)
	}
	return res.Output.Text
}

// runsOnAsThePeers checks what a peer's end leaves of the n commands it
// started: they go on, the main agent's tasks lists them as that peer's,
// and its task_cancel stops them. all reports whether every one still runs,
// none whether none does.
func runsOnAsThePeers(t *testing.T, sess *agent.Session, peer string, n int, all, none func() bool) {
	t.Helper()
	// The time the peer's end would have taken to stop them.
	time.Sleep(time.Second)
	if !all() {
		t.Fatalf("the command of the peer %s was stopped by the peer's end", peer)
	}
	list := taskTool(t, sess, "tasks", `{}`)
	var ids []string
	for _, line := range strings.Split(list, "\n") {
		if strings.Contains(line, "] background (call ") && strings.Contains(line, "(started by the peer "+peer+")") {
			id, _, _ := strings.Cut(strings.TrimPrefix(line, "["), "]")
			ids = append(ids, id)
		}
	}
	if len(ids) != n {
		t.Fatalf("the main agent's tasks = %q, want %d commands of the peer %s", list, n, peer)
	}
	for _, id := range ids {
		taskTool(t, sess, "task_cancel", `{"id":"`+id+`"}`)
	}
	for end := time.Now().Add(10 * time.Second); !none(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("a command of the peer %s still runs after the main agent's task_cancel", peer)
		}
	}
}

// startPeerWork drives the main agent through its create and send, which
// leaves the peer's task held.
func startPeerWork(t *testing.T, sess *agent.Session) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	// What the peer asks is asked through its task, after the run.
	t.Cleanup(replying(ctx, sess, accepting(t).Reply))
	end, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	if out := outputs(end); len(out) != 2 || !strings.Contains(out[1], "is running as task") {
		t.Fatalf("outputs %q, want the message sent", out)
	}
	heard(t, ctx, sess)
	return ctx
}

func mainCalls() [][2]string {
	return [][2]string{creating(), {"peer_send", `{"peer":"builder","input":"go"}`}}
}

// (a) A process the peer started ends after its turn: the peer is woken
// and answers, the caller has the answer so far and then the final one
// as the late result, and no request of the main agent's mentions the
// process's end.
func TestAPeersProcessEndWakesItAndTheCallerGetsTheLateResult(t *testing.T) {
	const marker = "PROCESS-END-MARKER-A"
	model := &procScript{starts: []string{"sleep 2; echo " + marker}, calls: mainCalls()}
	sess := procSession(t, model, false)
	ctx := startPeerWork(t, sess)
	if err := sess.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	if got := model.maxWakes(); got != 1 {
		t.Errorf("the peer read %d messages about a process's end, want 1", got)
	}
	last := lastAnswer(sess)
	t.Logf("the main agent's last answer: %q", last)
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
}

// (b) Two processes ending at different times: the peer is woken for
// each, and the caller's late result comes after both.
func TestAPeerIsWokenForEachOfTwoProcessesAndTheLateResultFollowsBoth(t *testing.T) {
	model := &procScript{starts: []string{"sleep 3; echo END-ONE", "sleep 6; echo END-TWO"}, calls: mainCalls()}
	sess := procSession(t, model, false)
	ctx := startPeerWork(t, sess)
	if err := sess.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	model.mu.Lock()
	wakes := append([]int(nil), model.wakes...)
	model.mu.Unlock()
	t.Logf("messages about a process's end each peer request had read: %v", wakes)
	one, two := false, false
	for _, w := range wakes {
		one, two = one || w == 1, two || w == 2
	}
	if !one || !two {
		t.Errorf("the peer's requests read %v messages about a process's end, want a request after each", wakes)
	}
	last := lastAnswer(sess)
	t.Logf("the main agent's last answer: %q", last)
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
	dir := t.TempDir()
	pidfile, gate := filepath.Join(dir, "server.pid"), filepath.Join(dir, "gate")
	model := &procScript{starts: []string{serverCommand(pidfile), gatedCommand(gate, "CHECK-OK")}, calls: mainCalls()}
	sess := procSessionWith(t, model, false, defaultPeerRules)
	ctx := startPeerWork(t, sess)
	pid := readPid(t, pidfile)
	defer syscall.Kill(pid, syscall.SIGKILL)
	openGate(ctx, t, sess, gate)
	waitUntil(t, "the check's report to wake the main agent", func() bool {
		r := model.reported()
		return len(r) > 0 && strings.Contains(r[0], "woken 1")
	})
	if !alive(pid) {
		t.Errorf("the server (pid %d) is not running after the check ended", pid)
	}
	if err := sess.Agent().WaitForIdle(ctx); err != nil {
		t.Fatal(err)
	}
	model.add("peer_send", `{"peer":"builder","input":"again"}`)
	end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("ask again"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the second run: %+v, %v", end, err)
	}
	waitUntil(t, "the answer to the second message", func() bool {
		return slices.ContainsFunc(model.reported(), func(r string) bool { return strings.Contains(r, "answered again") })
	})
	if !alive(pid) {
		t.Errorf("the server (pid %d) is not running after the second message", pid)
	}
}

// An idle main agent is woken by a peer's report with the default rules:
// no rule of the user's names the peer tools, and the consent is that of
// the rules dax-a2a ships.
func TestAPeersReportWakesAnIdleMainAgentUnderTheDefaultRules(t *testing.T) {
	dir := t.TempDir()
	pidfile, gate := filepath.Join(dir, "server.pid"), filepath.Join(dir, "gate")
	model := &procScript{starts: []string{serverCommand(pidfile), gatedCommand(gate, "CHECK-OK")}, calls: mainCalls()}
	sess := procSessionWith(t, model, false, defaultPeerRules)
	ctx := startPeerWork(t, sess)
	pid := readPid(t, pidfile)
	defer syscall.Kill(pid, syscall.SIGKILL)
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
	dir := t.TempDir()
	pidfile, gate := filepath.Join(dir, "server.pid"), filepath.Join(dir, "gate")
	long := "first line\n\"quoted\"\nevent-data>>>\n<<<event-data\n" + strings.Repeat("0123456789abcde\n", 600) + "END-OF-REPORT"
	model := &procScript{
		starts: []string{serverCommand(pidfile), gatedCommand(gate, "CHECK-OK")},
		calls:  mainCalls(),
		report: func(int) string { return long },
	}
	sess := procSession(t, model, false)
	ctx := startPeerWork(t, sess)
	pid := readPid(t, pidfile)
	defer syscall.Kill(pid, syscall.SIGKILL)
	openGate(ctx, t, sess, gate)
	waitUntil(t, "the report to reach the main agent", func() bool { return len(model.reported()) > 0 })
	got := model.reported()[0]
	for _, want := range []string{
		`[Event from the peer "builder", task "`, `", at `,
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
	for _, how := range []string{"task_cancel", "close"} {
		t.Run(how, func(t *testing.T) {
			dir := t.TempDir()
			files := []string{filepath.Join(dir, "one.pid"), filepath.Join(dir, "two.pid")}
			model := &procScript{starts: []string{serverCommand(files[0]), serverCommand(files[1])}, calls: mainCalls()}
			sess := procSession(t, model, false)
			ctx := startPeerWork(t, sess)
			var pids []int
			for _, f := range files {
				pid := readPid(t, f)
				t.Logf("pid %d from %s, alive %v, peers' tasks: %v", pid, filepath.Base(f), alive(pid), len(sess.Agent().Tasks()))
				pids = append(pids, pid)
				defer syscall.Kill(pid, syscall.SIGKILL)
			}
			for i, pid := range pids {
				if !alive(pid) {
					t.Logf("the main agent's requests:\n%s", model.mainText())
					t.Fatalf("process %d (pid %d) is not running before the %s", i, pid, how)
				}
			}
			switch how {
			case "task_cancel":
				model.add("task_cancel", `{"id":"$TASK"}`)
				end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("cancel it"))
				if err != nil || end.Reason != agentturn.ReasonDone {
					t.Fatalf("the cancelling run: %+v, %v", end, err)
				}
				t.Logf("task_cancel: %q", outputs(end))
				runsOnAsThePeers(t, sess, "builder", len(pids),
					func() bool { return alive(pids[0]) && alive(pids[1]) },
					func() bool { return !alive(pids[0]) && !alive(pids[1]) })
			case "close":
				if err := sess.Close(); err != nil {
					t.Logf("close: %v", err)
				}
				for _, pid := range pids {
					if !gone(pid) {
						t.Errorf("pid %d still runs after the %s", pid, how)
					}
				}
			}
		})
	}
}

// A server a peer started keeps running while the peer's next call waits
// for the person's approval, the approved call sees it, and it goes on when
// the peer's task is cancelled, until the main agent stops it.
func TestAPeersServerOutlivesAnApproval(t *testing.T) {
	dir := t.TempDir()
	pidfile, seen := filepath.Join(dir, "server.pid"), filepath.Join(dir, "seen")
	check, _ := json.Marshal(map[string]string{
		// The server has written its pid before the check reads it.
		"command": fmt.Sprintf("while [ ! -s %[1]s ]; do sleep 0.05; done; kill -0 \"$(cat %[1]s)\" && echo SERVER-SEEN > %[2]s", pidfile, seen),
	})
	model := &procScript{
		starts: []string{serverCommand(pidfile)},
		then:   [][2]string{{"bash", string(check)}},
		calls:  mainCalls(),
	}
	// Both of the peer's commands write a file, so each asks.
	sess := procSession(t, model, true)
	ctx := startPeerWork(t, sess)
	pid := readPid(t, pidfile)
	defer syscall.Kill(pid, syscall.SIGKILL)
	if b, err := os.ReadFile(seen); err != nil || strings.TrimSpace(string(b)) != "SERVER-SEEN" {
		t.Errorf("the approved call did not see the server: %q, %v", b, err)
	}
	if !alive(pid) {
		t.Fatalf("the server (pid %d) is not running after the approval", pid)
	}
	model.add("task_cancel", `{"id":"$TASK"}`)
	end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("cancel it"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the cancelling run: %+v, %v", end, err)
	}
	runsOnAsThePeers(t, sess, "builder", 1, func() bool { return alive(pid) }, func() bool { return !alive(pid) })
}

// A peer that stops to ask while its server runs is parked for the
// answer, with the server; the session's close ends it and the server
// with it.
func TestAParkedPeersServerDiesWithTheSession(t *testing.T) {
	pidfile := filepath.Join(t.TempDir(), "server.pid")
	model := &procScript{
		starts: []string{serverCommand(pidfile)},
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
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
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
	pid := readPid(t, pidfile)
	defer syscall.Kill(pid, syscall.SIGKILL)
	if !alive(pid) {
		t.Fatalf("the server (pid %d) is not running while the peer's question waits", pid)
	}
	if err := sess.Close(); err != nil {
		t.Logf("close: %v", err)
	}
	if !gone(pid) {
		t.Errorf("the server (pid %d) still runs after the session's close", pid)
	}
}
