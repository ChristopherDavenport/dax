package dax

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentconsole/client"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

func TestAnswerLine(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		line        string
		allow, stop bool
		note        string
	}{
		{"y", true, false, ""},
		{"Yes", true, false, ""},
		{"y keep it short", true, false, "keep it short"},
		{"yes, keep it short", true, false, "keep it short"},
		{"", false, false, ""},
		{"n", false, false, ""},
		{"no: wrong file", false, false, "wrong file"},
		{"not that one", false, false, "not that one"},
		{"yesterday", false, false, "yesterday"},
		// s refuses and stops the run (#150).
		{"s", false, true, ""},
		{"S not now", false, true, "not now"},
		{"stop: leave build alone", false, true, "leave build alone"},
		{"stopping", false, false, "stopping"},
	} {
		allow, stop, note := answerLine(tc.line)
		if allow != tc.allow || stop != tc.stop || note != tc.note {
			t.Errorf("answerLine(%q) = %v %v %q, want %v %v %q", tc.line, allow, stop, note, tc.allow, tc.stop, tc.note)
		}
	}
}

// toldOfRefusal is what the model was told of the last call on sess's
// record.
func toldOfRefusal(t *testing.T, sess *agent.Session) string {
	t.Helper()
	r, err := client.RecordOf(sess.Recorder())
	if err != nil {
		t.Fatal(err)
	}
	rec, err := r.Read(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	var out string
	for _, e := range rec.Path(rec.Leaf()) {
		if it, ok := e.(*agentsession.ItemEntry); ok {
			if o, ok := it.Item.(*openresponses.FunctionCallOutput); ok {
				out = o.Output.Text
			}
		}
	}
	return out
}

// n refuses a call and the run goes on, and s refuses it and ends the
// run; the model is told the same words either way (#150). -p asks in
// line, so its answer is read only once the question is shown.
func TestARefusalGoesOnOrStops(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		line   string
		reason agentturn.Reason
		status int
	}{
		{"n not that\n", agentturn.ReasonDone, 0},
		{"s not that\n", agentturn.ReasonStopped, exitStopped},
	} {
		t.Run(tc.line[:1], func(t *testing.T) {
			ctx := context.Background()
			m := &steps{parent: [][2]string{{"bash", `{"command":"touch REFUSED"}`}}}
			sess, dir := printSession(t, ctx, m, asPrint)
			f := &printFront{info: frontInfo{Name: "dax", Prompt: "go"}, in: bufio.NewScanner(strings.NewReader(tc.line))}
			err := f.run(ctx, sess, sess)
			var ended *runEnded
			switch {
			case tc.status == 0 && err != nil:
				t.Fatalf("run: %v, want done", err)
			case tc.status != 0 && (!errors.As(err, &ended) || ended.status != tc.status):
				t.Fatalf("run: %v, want exit %d", err, tc.status)
			}
			if end := runEndOf(t, sess); end.Reason != string(tc.reason) {
				t.Errorf("the record ends %s, want %s", end.Reason, tc.reason)
			}
			if _, err := os.Stat(filepath.Join(dir, "REFUSED")); err == nil {
				t.Error("the refused call ran")
			}
			if out := toldOfRefusal(t, sess); !strings.Contains(out, "Do not get the same result another way") || !strings.HasSuffix(out, "Reason: not that") {
				t.Errorf("the model was told %q", out)
			}
		})
	}
}

// The REPL's own n and s, typed once the question is shown: n refuses
// and the run goes on, s refuses and ends it (#150).
func TestTheREPLRefusesAndGoesOnOrStops(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		line   string
		reason agentturn.Reason
	}{
		{"n not that\n", agentturn.ReasonDone},
		{"s not that\n", agentturn.ReasonStopped},
	} {
		t.Run(tc.line[:1], func(t *testing.T) {
			ctx := context.Background()
			m := &steps{parent: [][2]string{{"bash", `{"command":"touch REFUSED"}`}}}
			sess, dir := printSession(t, ctx, m)
			pr, pw := io.Pipe()
			out := &syncBuf{}
			f := &replFront{info: frontInfo{Name: "dax"}, in: bufio.NewScanner(pr), out: out}
			done := make(chan error, 1)
			go func() { done <- f.Run(ctx, sess) }()
			pw.Write([]byte("go\n"))
			waitIn(t, out, "? allow bash")
			pw.Write([]byte(tc.line))
			deadline := time.Now().Add(patience)
			for !strings.Contains(out.String(), "["+string(tc.reason)) {
				if time.Now().After(deadline) {
					t.Fatalf("the run never ended %s:\n%s", tc.reason, out.String())
				}
				time.Sleep(10 * time.Millisecond)
			}
			pw.Close()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if end := runEndOf(t, sess); end.Reason != string(tc.reason) {
				t.Errorf("the record ends %s, want %s", end.Reason, tc.reason)
			}
			if _, err := os.Stat(filepath.Join(dir, "REFUSED")); err == nil {
				t.Error("the refused call ran")
			}
			if out := toldOfRefusal(t, sess); !strings.HasSuffix(out, "Reason: not that") {
				t.Errorf("the model was told %q", out)
			}
		})
	}
}

// The REPL answers a question asked while a call runs from a line of
// standard input, and what the user says after the y reaches the
// sub-agent with the result.
func TestTheREPLAnswersAQuestionWithANote(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := &steps{
		parent: askPeer("write the file"),
		child:  [][2]string{{"write", `{"path":"FROM_REPL","content":"x"}`}},
	}
	base := t.TempDir()
	o := agent.Options{
		Model: "scripted", Streamer: m, Dir: filepath.Join(base, "project"), Root: filepath.Join(base, "sessions"),
		UserDir:    filepath.Join(base, "user"),
		Extensions: []extension.Extension{coding.New(0), peerTools()},
		Policy:     &policy.Settings{Builtin: true, Fallback: "ask"},
	}
	if err := os.MkdirAll(o.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	sess, err := agent.New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	ended := make(chan *agentturn.RunEnd, 4)
	defer sess.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		if e, ok := ev.(*agentturn.RunEnd); ok {
			ended <- e
		}
		return nil
	})()
	pr, pw := io.Pipe()
	out := &syncBuf{}
	f := &replFront{info: frontInfo{Name: "dax"}, in: bufio.NewScanner(pr), out: out}
	done := make(chan error, 1)
	go func() { done <- f.Run(ctx, sess) }()

	// The answer is typed once the question is shown: a line typed
	// before it would not answer it.
	pw.Write([]byte("go\n"))
	asked := make(chan *agentturn.Question, 1)
	defer sess.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		if e, ok := ev.(*agentturn.Question); ok {
			asked <- e
		}
		return nil
	})()
	select {
	case q := <-asked:
		if q.Call == nil || q.Call.Name != "write" || !strings.Contains(q.Elicitation.Message, "the worker sub-agent asks") {
			t.Fatalf("asked %+v", q)
		}
	case <-time.After(patience):
		t.Fatal("no question was asked")
	}
	waitIn(t, out, "? allow write")
	pw.Write([]byte("y keep it short\n"))
	// The run that sent the message ends at once: the peer's answer comes
	// later, and starts a run of its own.
	deadline := time.After(patience)
	for answered := false; !answered; {
		select {
		case end := <-ended:
			if end.Reason != agentturn.ReasonDone {
				t.Fatalf("the run ended %s", end.Reason)
			}
			answered = len(sendAnswers(sess.State().Transcript)) > 0
		case <-deadline:
			t.Fatal("the message was not answered")
		}
	}
	pw.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(o.Dir, "FROM_REPL")); err != nil {
		t.Errorf("the allowed call did not run: %v", err)
	}
	// The note is the person's own message, not a line of the policy's.
	if saw := m.sawInChild(); !strings.Contains(saw, "keep it short") || strings.Contains(saw, "The user said") {
		t.Errorf("the sub-agent saw %q, want the user's note as theirs", saw)
	}
	checkRecordedQuestion(t, sess, "the worker sub-agent asks", "write", "accept", "keep it short", atTerminal)
}

// The REPL shows what a sub-agent's question is about from the asked
// call's decision, once, beside the question's own text.
func TestTheREPLShowsWhatAQuestionIsAbout(t *testing.T) {
	t.Parallel()
	call := func(subject string) *agentturn.AskedCall {
		return &agentturn.AskedCall{CallID: "c1", Name: "bash", Args: json.RawMessage(`{"command":"touch CHILD"}`),
			Decision: &agentturn.ToolDecision{Action: agentturn.Defer, Subject: subject}}
	}
	cases := []struct {
		name, message, subject, want string
	}{
		{"a subject", "the worker sub-agent asks: approval required by default", "touch CHILD", "(the worker sub-agent asks: approval required by default; about: touch CHILD)"},
		{"no subject", "the worker sub-agent asks: approval required by default", "", "(the worker sub-agent asks: approval required by default)"},
		{"named already", "the worker sub-agent asks: touch CHILD needs approval", "touch CHILD", "(the worker sub-agent asks: touch CHILD needs approval)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := questionText(agentturn.Question{ID: "q1", Call: call(tc.subject), Elicitation: agenttool.Elicitation{Message: tc.message}})
			if !strings.Contains(got, tc.want) {
				t.Errorf("questionText = %q, want it to hold %q", got, tc.want)
			}
		})
	}
}

// asPrint makes a session as -p makes its own: a peer's permission waits for
// nobody.
func asPrint(o *agent.Options) { o.OneShot = true }

// printSession is a recorded session with dax-coding and created peers
// under the shipped policy, on m, for -p's tests.
func printSession(t *testing.T, ctx context.Context, m *steps, edit ...func(*agent.Options)) (*agent.Session, string) {
	t.Helper()
	base := t.TempDir()
	o := agent.Options{
		Model: "scripted", Streamer: m, Dir: filepath.Join(base, "project"), Root: filepath.Join(base, "sessions"),
		UserDir:    filepath.Join(base, "user"),
		Extensions: []extension.Extension{coding.New(0), peerTools()},
		Policy:     &policy.Settings{Builtin: true, Fallback: "ask"},
	}
	for _, e := range edit {
		e(&o)
	}
	if err := os.MkdirAll(o.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	sess, err := agent.New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess, o.Dir
}

// -p with its input at an end declines a sub-agent's question itself:
// nobody answered, so the record names nobody, not the person at the
// terminal.
func TestPrintAtTheEndOfItsInputAnswersForNobody(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	m := &steps{
		parent: askPeer("write the file"),
		child:  [][2]string{{"write", `{"path":"NEVER","content":"x"}`}},
	}
	sess, dir := printSession(t, ctx, m, asPrint)
	f := &printFront{info: frontInfo{Name: "dax", Prompt: "go"}, in: bufio.NewScanner(strings.NewReader(""))}
	if err := f.run(ctx, sess, sess); err != nil {
		t.Fatal(err)
	}
	checkRecordedQuestion(t, sess, "the worker sub-agent asks", "write", "cancel", "", agentsession.Trigger{})
	// Nobody answered, so the sub-agent is not told the user denied
	// its call: its call stays deferred and the call that sent it the work fails
	// input-required (#163).
	m.mu.Lock()
	saw := strings.Join(slices.Collect(maps.Values(m.childSaw)), "\n")
	m.mu.Unlock()
	if strings.Contains(saw, "user denied") {
		t.Errorf("the sub-agent was told %q", saw)
	}
	if _, err := os.Stat(filepath.Join(dir, "NEVER")); err == nil {
		t.Error("the unanswered write ran")
	}
}

// ordered is a model that sets when a peer asks: the peer's requests wait for
// peer, and the main agent's, its message sent, for main. A nil channel is
// waited on until the request is cut.
type ordered struct {
	*steps
	peer, main chan struct{}
}

func (m ordered) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	gate := m.peer
	if !strings.Contains(req.Instructions, "You are a sub-agent of dax") {
		gate = m.main
		o, ok := req.Input[len(req.Input)-1].(*openresponses.FunctionCallOutput)
		if !ok || !strings.Contains(o.Output.Text, "The answer follows when the task ends or waits.") {
			gate = opened
		}
	}
	select {
	case <-gate:
		return m.steps.CreateStream(ctx, req, sink)
	case <-ctx.Done():
		return ctx.Err()
	}
}

var opened = func() chan struct{} { c := make(chan struct{}); close(c); return c }()

// -p asks about a peer's call after the run that sent the message ended too,
// and what the person types answers it; with nobody answering, --timeout ends -p
// where it waits, aborted though its own run was done, and the call does not run.
func TestPrintAsksAfterItsRunEnded(t *testing.T) {
	t.Parallel()
	t.Run("answered true", func(t *testing.T) {
		if asked, err := asksAfterItsRun(t, true, 0); !asked || err != nil {
			t.Errorf("asked %v, and -p ended %v", asked, err)
		}
	})
	t.Run("answered false", func(t *testing.T) {
		outlasted(t, func(timeout time.Duration) bool {
			asked, err := asksAfterItsRun(t, false, timeout)
			var ended *runEnded
			if asked && (!errors.As(err, &ended) || ended.status != exitAborted) {
				t.Errorf("-p ended %v, want exit %d", err, exitAborted)
			}
			return asked
		})
	})
}

// asksAfterItsRun is whether -p asked about a peer's call before it ended, and how
// it ended: the question is held until -p's own run is over.
func asksAfterItsRun(t *testing.T, answers bool, timeout time.Duration) (asked bool, err error) {
	ctx := t.Context()
	m := ordered{main: opened, peer: make(chan struct{}), steps: &steps{
		parent: askPeer("write the file"),
		child:  [][2]string{{"write", `{"path":"ASKED","content":"x"}`}},
	}}
	sess, dir := printSession(t, ctx, m.steps, asPrint, func(o *agent.Options) { o.Streamer = m })
	var ended sync.Once
	var question, early atomic.Bool
	pr, pw := io.Pipe()
	defer pw.Close()
	defer sess.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		switch ev.(type) {
		case *agentturn.RunEnd:
			// The run is over, and Drive has returned, before the peer goes on.
			ended.Do(func() {
				go func() {
					for sess.State().Running {
						time.Sleep(time.Millisecond)
					}
					time.Sleep(50 * time.Millisecond)
					close(m.peer)
				}()
			})
		case *agentturn.Question:
			early.Store(sess.State().Running)
			question.Store(true)
			if answers {
				go io.WriteString(pw, "y\n")
			}
		}
		return nil
	})()
	f := &printFront{info: frontInfo{Name: "dax", Prompt: "go", Timeout: timeout}, in: bufio.NewScanner(pr)}
	err = overPrint(t, f, sess)
	if early.Load() {
		t.Error("the question was asked while the run went")
	}
	if _, serr := os.Stat(filepath.Join(dir, "ASKED")); question.Load() && (serr == nil) != answers {
		t.Errorf("the call ran: %v, want %v", serr == nil, answers)
	}
	return question.Load(), err
}

// A line answers what it was typed under: while -p asks about a call of the
// run's own, a peer's question waits its turn.
// Serial: the peer's question has 100 ms to be shown wrongly, which under
// load it might not reach.
func TestPrintAsksOneQuestionAtATime(t *testing.T) {
	ctx := context.Background()
	m := ordered{main: opened, peer: make(chan struct{}), steps: &steps{
		parent: append(askPeer("write the file"), [2]string{"write", `{"path":"MAIN","content":"x"}`}),
		child:  [][2]string{{"write", `{"path":"PEER","content":"x"}`}},
	}}
	sess, dir := printSession(t, ctx, m.steps, asPrint, func(o *agent.Options) { o.Streamer = m })
	asked := make(chan struct{})
	var once sync.Once
	defer sess.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		switch ev := ev.(type) {
		case *agentturn.RunEnd:
			if ev.Reason == agentturn.ReasonInputRequired {
				once.Do(func() { time.AfterFunc(100*time.Millisecond, func() { close(m.peer) }) })
			}
		case *agentturn.Question:
			close(asked)
		}
		return nil
	})()
	pr, pw := io.Pipe()
	f := &printFront{info: frontInfo{Name: "dax", Prompt: "go"}, in: bufio.NewScanner(pr)}
	done := make(chan error, 1)
	go func() { done <- f.run(ctx, sess, sess) }()
	select {
	case <-asked:
	case <-time.After(patience):
		t.Fatal("the peer's question was not asked beside the run's own")
	}
	time.Sleep(100 * time.Millisecond)
	// The first line is the run's own call's, the end of the input the peer's.
	if _, err := io.WriteString(pw, "y\n"); err != nil {
		t.Fatal(err)
	}
	pw.Close()
	select {
	case <-done:
	case <-time.After(patience):
		t.Fatal("-p did not end")
	}
	if _, err := os.Stat(filepath.Join(dir, "MAIN")); err != nil {
		t.Errorf("the call the line answered did not run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "PEER")); err == nil {
		t.Error("the peer's call ran on a line typed for another")
	}
}

// An interrupt stops a -p run while a question waits on a line: the
// rules wait off the question's delivery, so the abort is not held
// behind them.
func TestPrintStopsWhileAQuestionWaitsOnALine(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// The run that sent the message is still going when the peer asks.
	m := ordered{peer: opened, steps: &steps{
		parent: askPeer("write the file"),
		child:  [][2]string{{"write", `{"path":"NEVER","content":"x"}`}},
	}}
	sess, dir := printSession(t, ctx, m.steps, asPrint, func(o *agent.Options) { o.Streamer = m })
	pr, pw := io.Pipe()
	defer pw.Close()
	defer sess.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		if _, ok := ev.(*agentturn.Question); ok {
			go sess.Abort()
		}
		return nil
	})()
	f := &printFront{info: frontInfo{Name: "dax", Prompt: "go"}, in: bufio.NewScanner(pr)}
	done := make(chan error, 1)
	go func() { done <- f.run(ctx, sess, sess) }()
	select {
	case <-done:
	case <-time.After(patience):
		t.Fatal("the run did not stop while the question waited on a line")
	}
	if _, err := os.Stat(filepath.Join(dir, "NEVER")); err == nil {
		t.Error("the call the question was about ran")
	}
}

// waitAfter waits for sub in what w holds after the last mark: the
// REPL's prompt after a run's end line, say, which it prints only once
// it is idle.
func waitAfter(t *testing.T, w *syncBuf, mark, sub string) {
	t.Helper()
	deadline := time.Now().Add(patience)
	for {
		s := w.String()
		if i := strings.LastIndex(s, mark); i >= 0 && strings.Contains(s[i+len(mark):], sub) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%q never shown after %q:\n%s", sub, mark, s)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitIn waits for sub in what w holds.
func waitIn(t *testing.T, w *syncBuf, sub string) {
	t.Helper()
	deadline := time.Now().Add(patience)
	for !strings.Contains(w.String(), sub) {
		if time.Now().After(deadline) {
			t.Fatalf("%q never shown:\n%s", sub, w.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A line typed before a question was there to read is no answer to it: a yes
// meant for something else must not approve a call nobody saw. It goes on as a
// message, and the question waits for a line typed after it. The line comes
// while the REPL is busy, with a ! command, as the question arrives; or while it
// writes the question.
func TestALineTypedBeforeAQuestionDoesNotAnswerIt(t *testing.T) {
	t.Parallel()
	const early = "yes, also fix the tests\n"
	for name, busy := range map[string]bool{"while the REPL is busy": true, "while the question is written": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			sess, dir := printSession(t, ctx, &steps{
				parent: askPeer("write the file"),
				child:  [][2]string{{"write", `{"path":"NEVER","content":"x"}`}},
			})
			pr, pw := io.Pipe()
			out := &syncBuf{}
			f := &replFront{info: frontInfo{Name: "dax"}, in: bufio.NewScanner(pr), out: out}
			_, read := f.readLines()
			// typed has the line read before it returns.
			typed := func() {
				was := read.Load()
				_, _ = pw.Write([]byte(early))
				comesTrue(t, "the line to be read", func() bool { return read.Load() > was })
			}
			began, gate := filepath.Join(dir, "began"), filepath.Join(dir, "gate")
			if !busy {
				f.out = &onceWriting{Writer: out, text: "? allow write", then: typed}
			}
			done := make(chan error, 1)
			go func() { done <- f.Run(ctx, sess) }()
			waitIn(t, out, "> ")
			// Subscribed after the REPL, which has taken an event in, and not acted
			// on it, when this is given it.
			var once, asked sync.Once
			defer sess.Subscribe(func(_ context.Context, ev agentturn.Event) error {
				switch e := ev.(type) {
				case *agentturn.ToolStart:
					if busy && e.Name == daxa2a.AgentSendTool {
						once.Do(func() {
							_, _ = pw.Write([]byte("!touch began; while [ ! -e gate ]; do sleep 0.02; done\n"))
							comesTrue(t, "the command", func() bool { _, err := os.Stat(began); return err == nil })
						})
					}
				case *agentturn.Question:
					if busy {
						asked.Do(func() {
							typed()
							if err := os.WriteFile(gate, nil, 0o600); err != nil {
								t.Error(err)
							}
						})
					}
				}
				return nil
			})()
			_, _ = pw.Write([]byte("go\n"))
			waitIn(t, out, "[typed before the question: ")
			waitIn(t, out, "? allow write")
			pw.Close()
			select {
			case <-done:
			case <-time.After(patience):
				t.Fatal("the REPL did not end")
			}
			if _, err := os.Stat(filepath.Join(dir, "NEVER")); err == nil {
				t.Fatalf("a line typed before the question approved the call:\n%s", out.String())
			}
		})
	}
}

// comesTrue waits for ok, on any goroutine.
func comesTrue(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(patience); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Errorf("waited too long for %s", what)
			return
		}
	}
}

// onceWriting runs then, once, before it writes what holds text.
type onceWriting struct {
	io.Writer
	text string
	then func()
	once sync.Once
}

func (w *onceWriting) Write(b []byte) (int, error) {
	if strings.Contains(string(b), w.text) {
		w.once.Do(w.then)
	}
	return w.Writer.Write(b)
}

// What the person types at the REPL is recorded as their words (format
// 0.21's trigger kind human); the output of a command they ran with !
// is not (#183).
func TestTheREPLRecordsTypedInputAsThePersons(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sess, _ := printSession(t, ctx, &steps{})
	pr, pw := io.Pipe()
	out := &syncBuf{}
	f := &replFront{info: frontInfo{Name: "dax"}, in: bufio.NewScanner(pr), out: out}
	done := make(chan error, 1)
	go func() { done <- f.Run(ctx, sess) }()
	pw.Write([]byte("!echo from-a-command\n"))
	waitIn(t, out, "[exit 0")
	pw.Write([]byte("hello\n"))
	waitIn(t, out, "all done")
	pw.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	words := wordsOf(t, sess)
	if got, ok := words["hello"]; !ok || got != agentsession.WordsPerson {
		t.Errorf("the typed prompt is recorded as %v (found %v), want the person's: %v", got, ok, words)
	}
	ran := false
	for text, w := range words {
		if strings.Contains(text, "from-a-command") {
			ran = true
			if w == agentsession.WordsPerson {
				t.Errorf("a command's output is recorded as the person's words: %q", text)
			}
		}
	}
	if !ran {
		t.Errorf("the record holds no command's output: %v", words)
	}
}
