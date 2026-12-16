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
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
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

	mu       sync.Mutex
	calls    [][2]string
	mainReqs []string
	// wakes is, for each of the peer's requests, how many messages about
	// a process's end it had read.
	wakes []int
	// peerUsers is the user messages the peer's last request held.
	peerUsers []string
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
	for _, it := range req.Input {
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
	if wakes == 0 {
		return say(em, "started")
	}
	return say(em, fmt.Sprintf("woken %d", wakes))
}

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
	o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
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

// startPeerWork drives the main agent through its create and send, which
// leaves the peer's task held.
func startPeerWork(t *testing.T, sess *agent.Session) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	out := outputs(end)
	if len(out) != 2 || !strings.HasPrefix(out[1], "started") || !strings.Contains(out[1], "is still working") {
		t.Fatalf("outputs %q, want the peer's answer so far and that it is still working", out)
	}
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
	if text := model.mainText(); strings.Contains(text, "woken 1") || strings.Contains(text, "END-ONE") || strings.Contains(text, "END-TWO") {
		t.Errorf("a request of the main agent's mentions a process's end or the peer's answer after the first:\n%s", text)
	}
}

// (c) A server that never ends and a check that ends: the peer is woken
// for the check. What the main agent sees of its second answer is
// logged.
func TestAPeerIsWokenForACheckWhileItsServerRuns(t *testing.T) {
	pidfile := filepath.Join(t.TempDir(), "server.pid")
	model := &procScript{starts: []string{serverCommand(pidfile), "sleep 3; echo CHECK-OK"}, calls: mainCalls()}
	sess := procSession(t, model, false)
	startPeerWork(t, sess)
	pid := readPid(t, pidfile)
	defer syscall.Kill(pid, syscall.SIGKILL)
	waitUntil(t, "the peer to be woken for the check", func() bool { return model.maxWakes() >= 1 })
	if !alive(pid) {
		t.Errorf("the server (pid %d) is not running after the check ended", pid)
	}
	time.Sleep(500 * time.Millisecond)
	t.Logf("the main agent's last answer: %q", lastAnswer(sess))
	t.Logf("what the main agent has read:\n%s", model.mainText())
}

// (d) task_cancel of the peer's task kills every process the peer
// started; (e) so does closing the session.
func TestAPeersProcessesDieWithItsTask(t *testing.T) {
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
			case "close":
				if err := sess.Close(); err != nil {
					t.Logf("close: %v", err)
				}
			}
			for _, pid := range pids {
				if !gone(pid) {
					t.Errorf("pid %d still runs after the %s", pid, how)
				}
			}
		})
	}
}

// OBSERVATION, asserting little: a call of the peer's that the policy
// asked the caller about, whose process is a server, followed by a
// second call the policy asks about. The server is logged as it ends.
func TestObservingAServerStartedByAnApprovedCall(t *testing.T) {
	dir := t.TempDir()
	files := []string{filepath.Join(dir, "one.pid"), filepath.Join(dir, "two.pid")}
	model := &procScript{starts: []string{serverCommand(files[0]), serverCommand(files[1])}, calls: mainCalls()}
	sess := procSession(t, model, true)
	t0 := time.Now()
	died := make(chan struct{})
	go func() {
		defer close(died)
		pid := readPid(t, files[0])
		for alive(pid) && time.Since(t0) < 8*time.Second {
			time.Sleep(10 * time.Millisecond)
		}
		t.Logf("%v after the start, the first server (pid %d) running: %v", time.Since(t0).Round(time.Millisecond), pid, alive(pid))
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("go"))
	t.Logf("%v the run ended: %v, %v", time.Since(t0).Round(time.Millisecond), end.Reason, err)
	<-died
}
