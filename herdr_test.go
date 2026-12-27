package dax

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/internal/herdr"
)

// herdrRequest is one request the fake herdr took.
type herdrRequest struct {
	Method string         `json:"method"`
	Params map[string]any `json:"params"`
}

// fakeHerdrSocket answers one request a connection, as herdr does, and
// keeps what it was sent.
type fakeHerdrSocket struct {
	path string
	mu   sync.Mutex
	got  []herdrRequest
	// failing is how many more requests of each method answer an error.
	failing map[string]int
}

// failNext makes the next n requests of method answer herdr's error.
func (f *fakeHerdrSocket) failNext(method string, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failing == nil {
		f.failing = map[string]int{}
	}
	f.failing[method] += n
}

// count is how many requests satisfy ok.
func (f *fakeHerdrSocket) count(ok func(herdrRequest) bool) int {
	n := 0
	for _, r := range f.requests() {
		if ok(r) {
			n++
		}
	}
	return n
}

func newFakeHerdrSocket(t *testing.T) *fakeHerdrSocket {
	t.Helper()
	f := &fakeHerdrSocket{path: filepath.Join(t.TempDir(), "h.sock")}
	l, err := net.Listen("unix", f.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				line, err := bufio.NewReader(c).ReadBytes('\n')
				if err != nil {
					return
				}
				var r struct {
					ID string `json:"id"`
					herdrRequest
				}
				if json.Unmarshal(line, &r) != nil {
					return
				}
				f.mu.Lock()
				f.got = append(f.got, r.herdrRequest)
				refuse := f.failing[r.Method] > 0
				if refuse {
					f.failing[r.Method]--
				}
				f.mu.Unlock()
				if refuse {
					c.Write([]byte(`{"id":"` + r.ID + `","error":{"code":"busy","message":"try later"}}` + "\n"))
					return
				}
				c.Write([]byte(`{"id":"` + r.ID + `","result":{"type":"ok"}}` + "\n"))
			}()
		}
	}()
	return f
}

// requests is what it was sent so far.
func (f *fakeHerdrSocket) requests() []herdrRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]herdrRequest(nil), f.got...)
}

// waitFor waits until a request satisfies ok, and returns it.
func (f *fakeHerdrSocket) waitFor(t *testing.T, what string, ok func(herdrRequest) bool) herdrRequest {
	t.Helper()
	deadline := time.Now().Add(patience)
	for time.Now().Before(deadline) {
		for _, r := range f.requests() {
			if ok(r) {
				return r
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("herdr never got %s; got %+v", what, f.requests())
	return herdrRequest{}
}

// fakeHerdrSession is a session the herdr host follows: its events
// are what the test emits.
type fakeHerdrSession struct {
	id, name string
	mu       sync.Mutex
	state    agentturn.State
	subs     map[int]func(context.Context, agentturn.Event) error
	next     int
	// background is how many tasks are open, what may start a run.
	background int
}

func (s *fakeHerdrSession) Listening() agent.Listening {
	s.mu.Lock()
	defer s.mu.Unlock()
	return agent.Listening{Tasks: s.background}
}

func (s *fakeHerdrSession) setBackground(n int) {
	s.mu.Lock()
	s.background = n
	s.mu.Unlock()
}

func (s *fakeHerdrSession) ID() string   { return s.id }
func (s *fakeHerdrSession) Name() string { s.mu.Lock(); defer s.mu.Unlock(); return s.name }
func (s *fakeHerdrSession) State() agentturn.State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

func (s *fakeHerdrSession) Subscribe(fn func(context.Context, agentturn.Event) error) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.subs == nil {
		s.subs = map[int]func(context.Context, agentturn.Event) error{}
	}
	n := s.next
	s.next++
	s.subs[n] = fn
	return func() { s.mu.Lock(); delete(s.subs, n); s.mu.Unlock() }
}

func (s *fakeHerdrSession) emit(ev agentturn.Event) {
	s.mu.Lock()
	var fns []func(context.Context, agentturn.Event) error
	for _, fn := range s.subs {
		fns = append(fns, fn)
	}
	s.mu.Unlock()
	for _, fn := range fns {
		fn(context.Background(), ev)
	}
}

func (s *fakeHerdrSession) prompt(text string) {
	s.mu.Lock()
	s.state.Transcript = append(s.state.Transcript, openresponses.UserMessage(&openresponses.InputText{Text: text}))
	s.mu.Unlock()
}

func reportOf(method, state, session string) func(herdrRequest) bool {
	return func(r herdrRequest) bool {
		return r.Method == method && r.Params["state"] == state && r.Params["agent_session_id"] == session
	}
}

// The host reports the session's state as its events move it, the
// pane's title from the first prompt and then the session's name, the
// session and the command that resumes it (again after /new or
// /resume moves the front), and releases the pane on Close.
func TestHerdrReportsTheSessionsLifecycle(t *testing.T) {
	t.Parallel()
	sock := newFakeHerdrSocket(t)
	c := herdr.New("w1:p1", sock.path, "dax", func(err error) { t.Errorf("warned: %v", err) })
	resume := func(id string) []string { return []string{"dax", "--model", "m", "--resume", id} }
	s1 := &fakeHerdrSession{id: "s1"}
	h := startHerdr(c, resume, s1)

	idle := sock.waitFor(t, "idle for s1", reportOf("pane.report_agent", "idle", "s1"))
	if got := idle.Params["resume_argv"]; !reflect.DeepEqual(got, []any{"dax", "--model", "m", "--resume", "s1"}) {
		t.Errorf("resume_argv %v", got)
	}
	if idle.Params["source"] != herdr.Source || idle.Params["agent"] != "dax" || idle.Params["pane_id"] != "w1:p1" {
		t.Errorf("report %v", idle.Params)
	}
	sock.waitFor(t, "no title yet", func(r herdrRequest) bool {
		return r.Method == "pane.report_metadata" && r.Params["clear_title"] == true
	})

	s1.emit(&agentturn.RunStart{})
	s1.prompt("fix the flaky test\nin package foo")
	s1.emit(&agentturn.TurnStart{})
	sock.waitFor(t, "working", reportOf("pane.report_agent", "working", "s1"))
	sock.waitFor(t, "the prompt's title", func(r herdrRequest) bool {
		return r.Method == "pane.report_metadata" && r.Params["title"] == "fix the flaky test"
	})

	s1.emit(&agentturn.Question{})
	sock.waitFor(t, "blocked on a question", func(r herdrRequest) bool {
		return reportOf("pane.report_agent", "blocked", "s1")(r) && r.Params["message"] == "a question waits"
	})
	s1.emit(&agentturn.QuestionClosed{})
	s1.emit(&agentturn.RunEnd{Reason: agentturn.ReasonInputRequired})
	sock.waitFor(t, "blocked on a permission", func(r herdrRequest) bool {
		return reportOf("pane.report_agent", "blocked", "s1")(r) && r.Params["message"] == "a permission waits"
	})

	s1.mu.Lock()
	s1.name = "flaky test"
	s1.mu.Unlock()
	s1.emit(&agentturn.RunStart{})
	s1.emit(&agentturn.RunEnd{Reason: agentturn.ReasonDone})
	sock.waitFor(t, "the name's title", func(r herdrRequest) bool {
		return r.Method == "pane.report_metadata" && r.Params["title"] == "flaky test"
	})

	// /new: the front moves; s1's events no longer count.
	s2 := &fakeHerdrSession{id: "s2"}
	h.Move(s2)
	s2r := sock.waitFor(t, "idle for s2", reportOf("pane.report_agent", "idle", "s2"))
	if got := s2r.Params["resume_argv"]; !reflect.DeepEqual(got, []any{"dax", "--model", "m", "--resume", "s2"}) {
		t.Errorf("resume_argv after the move %v", got)
	}
	s1.emit(&agentturn.RunStart{})
	s2.emit(&agentturn.RunStart{})
	sock.waitFor(t, "working for s2", reportOf("pane.report_agent", "working", "s2"))

	h.Close()
	reqs := sock.requests()
	if last := reqs[len(reqs)-1]; last.Method != "pane.release_agent" || last.Params["agent"] != "dax" {
		t.Errorf("last request %+v, want the release", last)
	}
	for _, r := range reqs {
		if reportOf("pane.report_agent", "working", "s1")(r) && r.Params["seq"] == nil {
			t.Errorf("report without seq: %v", r.Params)
		}
	}
	var seqs []float64
	for _, r := range reqs {
		if r.Method == "notification.show" {
			// A notice carries no seq: it is not a report.
			continue
		}
		seqs = append(seqs, r.Params["seq"].(float64))
	}
	for i := 1; i < len(seqs); i++ {
		if seqs[i] <= seqs[i-1] {
			// Sent from one goroutine in order, so they rise.
			t.Errorf("seq %v does not rise", seqs)
			break
		}
	}
}

// herdrMessage says what may start a run, each kind there is, only
// beside an idle state with no message of its own.
func TestHerdrMessageCountsWhatMayStartARunWhenIdle(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		state   herdr.State
		message string
		l       agent.Listening
		want    string
	}{
		{herdr.Idle, "", agent.Listening{}, ""},
		{herdr.Idle, "", agent.Listening{Tasks: 1}, "1 task"},
		{herdr.Idle, "", agent.Listening{Tasks: 2, Sources: 1}, "2 tasks, 1 source"},
		{herdr.Idle, "", agent.Listening{Sources: 3}, "3 sources"},
		{herdr.Idle, "", agent.Listening{Tasks: 1, Sources: 1}, "1 task, 1 source"},
		{herdr.Working, "", agent.Listening{Tasks: 2}, ""},
		{herdr.Blocked, "a permission waits", agent.Listening{Tasks: 2}, "a permission waits"},
		{herdr.Blocked, "a question waits", agent.Listening{}, "a question waits"},
	} {
		if got := herdrMessage(c.state, c.message, c.l); got != c.want {
			t.Errorf("herdrMessage(%s, %q, %+v) = %q, want %q", c.state, c.message, c.l, got, c.want)
		}
	}
}

// Idle with something that may start a run, the host reports idle with
// what ("2 tasks"), again as the count changes between events,
// and plain idle once none is; working and blocked keep their own
// message whatever the count, and an unchanged count reports nothing.
// Serial: it sets herdrBackgroundEvery.
func TestHerdrReportsWhatMayStartARunWhileIdle(t *testing.T) {
	every := herdrBackgroundEvery
	herdrBackgroundEvery = time.Millisecond
	t.Cleanup(func() { herdrBackgroundEvery = every })
	sock := newFakeHerdrSocket(t)
	c := herdr.New("w1:p1", sock.path, "dax", func(err error) { t.Errorf("warned: %v", err) })
	s := &fakeHerdrSession{id: "s1", background: 2}
	h := startHerdr(c, nil, s)
	defer h.Close()

	idleWith := func(msg string) func(herdrRequest) bool {
		return func(r herdrRequest) bool {
			got, _ := r.Params["message"].(string)
			return reportOf("pane.report_agent", "idle", "s1")(r) && got == msg
		}
	}
	working := reportOf("pane.report_agent", "working", "s1")
	sock.waitFor(t, "idle with 2 tasks", idleWith("2 tasks"))

	s.emit(&agentturn.RunStart{})
	sock.waitFor(t, "working", working)
	s.setBackground(1)
	time.Sleep(20 * time.Millisecond)
	if n := sock.count(working); n != 1 {
		t.Errorf("working reported %d times as the count changed, want once", n)
	}
	for _, r := range sock.requests() {
		if working(r) && r.Params["message"] != nil {
			t.Errorf("working reported with message %v", r.Params["message"])
		}
	}

	s.emit(&agentturn.RunEnd{Reason: agentturn.ReasonInputRequired})
	sock.waitFor(t, "blocked on a permission", func(r herdrRequest) bool {
		return reportOf("pane.report_agent", "blocked", "s1")(r) && r.Params["message"] == "a permission waits"
	})

	s.emit(&agentturn.RunStart{})
	s.emit(&agentturn.RunEnd{Reason: agentturn.ReasonDone})
	sock.waitFor(t, "idle with 1 task", idleWith("1 task"))
	time.Sleep(20 * time.Millisecond)
	if n := sock.count(idleWith("1 task")); n != 1 {
		t.Errorf("idle with 1 task reported %d times, want once", n)
	}

	before := sock.count(idleWith(""))
	s.setBackground(0)
	waitUntil(t, "plain idle once the work ended", func() bool { return sock.count(idleWith("")) > before })
}

// A missing socket, or herdr off, or no pane changes nothing: the host
// runs, its sends fail quietly but for one warning, and Close returns.
// Serial: it sets herdrGetenv.
func TestHerdrMissingOrOffChangesNothing(t *testing.T) {
	sess := &fakeHerdrSession{id: "s"}
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	defer func(g func(string) string) { herdrGetenv = g }(herdrGetenv)

	herdrGetenv = env(map[string]string{"HERDR_PANE_ID": "p", "HERDR_SOCKET_PATH": "/x"})
	if h := herdrFor("off", "dax", nil, true, sess); h != nil {
		t.Error("herdr off still reports")
	}
	if h := herdrFor("", "dax", nil, true, sess); h != nil {
		t.Error("a front without the setting reports")
	}
	herdrGetenv = env(map[string]string{"HERDR_SOCKET_PATH": "/x"})
	if h := herdrFor("auto", "dax", nil, true, sess); h != nil {
		t.Error("reports outside a herdr pane")
	}

	var warns []error
	var mu sync.Mutex
	c := herdr.New("p", filepath.Join(t.TempDir(), "missing.sock"), "dax", func(err error) {
		mu.Lock()
		warns = append(warns, err)
		mu.Unlock()
	})
	h := startHerdr(c, nil, sess)
	for range 5 {
		sess.emit(&agentturn.RunStart{})
		sess.emit(&agentturn.RunEnd{})
	}
	done := make(chan struct{})
	go func() { h.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(patience):
		t.Fatal("Close waits on a missing herdr")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(warns) != 1 {
		t.Errorf("warned %d times, want once: %v", len(warns), warns)
	}
	var nilHost *herdrHost
	nilHost.Move(sess)
	nilHost.Notify("t", "b")
	nilHost.Close()
}

// The command that resumes a session names the program as PATH finds
// it, keeps the flags it was run with but --resume and --trust-mcp, and
// is nil when PATH does not find this executable by a plain name.
func TestHerdrResumeCommand(t *testing.T) {
	t.Parallel()
	exe := func() (string, error) { return "/opt/bin/dax", nil }
	path := map[string]string{"dax": "/opt/bin/dax", "other": "/usr/bin/other"}
	look := func(n string) (string, error) {
		if p, ok := path[n]; ok {
			return p, nil
		}
		return "", errors.New("not found")
	}
	args := []string{"--model", "m", "--resume", "old", "--trust-mcp", "--resume=older", "--config", "c.json", "--trust-mcp=true"}
	for _, tc := range []struct {
		name string
		prog string
		exe  func() (string, error)
		want []string
	}{
		{"by name", "dax", exe, []string{"dax", "--model", "m", "--config", "c.json", "--resume", "id"}},
		{"by the executable's base name", "acme", exe, []string{"dax", "--model", "m", "--config", "c.json", "--resume", "id"}},
		{"another program on PATH by the name", "other", func() (string, error) { return "/tmp/go-build/other", nil }, nil},
		{"no executable", "dax", func() (string, error) { return "", errors.New("no") }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := herdrResume(tc.prog, args, look, tc.exe)
			if tc.want == nil {
				if r != nil {
					t.Fatalf("resume %v, want none", r("id"))
				}
				return
			}
			if r == nil {
				t.Fatal("no resume command")
			}
			if got := r("id"); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("resume %v, want %v", got, tc.want)
			}
		})
	}
}

func TestHerdrTitleIsClipped(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("é", titleRunes+10)
	for _, tc := range []struct{ in, want string }{
		{"  hello\nworld", "hello"},
		{"a\x1b[31mb\tc", "a[31mbc"},
		{long, strings.Repeat("é", titleRunes-1) + "…"},
	} {
		if got := clipTitle(tc.in); got != tc.want {
			t.Errorf("clipTitle(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
