package dax

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentconsole/client"
	"github.com/ChristopherDavenport/agentconsole/console"
	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/charmbracelet/x/ansi"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/ext/memory"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// steps is a model that makes one call per step of a run (the number of
// tool outputs since the last user message), then answers. A task's
// child is told by its instructions and has steps of its own; what it
// was shown is kept.
type steps struct {
	parent, child [][2]string
	mu            sync.Mutex
	childSaw      map[string]string
	childAsked    int // the requests a child made
}

func (m *steps) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	calls := m.parent
	isChild := strings.Contains(req.Instructions, "You are a sub-agent of dax")
	if isChild {
		calls = m.child
	}
	step := 0
	m.mu.Lock()
	if m.childSaw == nil {
		m.childSaw = map[string]string{}
	}
	if isChild {
		m.childAsked++
	}
	m.mu.Unlock()
	// A user message right after the outputs is a note a person gave
	// with an answer, said after the batch (agentturn v0.0.24), not a
	// new prompt.
	afterOutput := false
	for _, it := range req.Input {
		switch v := it.(type) {
		case *openresponses.Message:
			switch {
			case v.Role == openresponses.RoleAssistant:
				afterOutput = false
			case v.Role == openresponses.RoleUser && !afterOutput:
				step = 0
			case isChild:
				// A note given with an approval comes after the
				// batch's outputs: the person's as a user message, a
				// policy's as a developer one.
				m.mu.Lock()
				m.childSaw[string(v.Role)+": "+v.Text()] = v.Text()
				m.mu.Unlock()
			}
		case *openresponses.FunctionCallOutput:
			step++
			afterOutput = true
			if isChild {
				m.mu.Lock()
				m.childSaw[v.CallID] = v.Output.Text
				m.mu.Unlock()
			}
		default:
			afterOutput = false
		}
	}
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	if step < len(calls) {
		call, err := em.FunctionCall("", calls[step][0])
		if err != nil {
			return err
		}
		if err := call.Arguments(calls[step][1]); err != nil {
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
	if err := msg.Text("all done"); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

func (m *steps) sawInChild() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []string
	for _, v := range m.childSaw {
		all = append(all, v)
	}
	return strings.Join(all, "\n")
}

// tuiRig is dax's terminal client over a scripted model, on a pipe.
type tuiRig struct {
	f    *tuiFront
	t    testing.TB
	dir  string
	in   *io.PipeWriter
	out  *syncBuf
	pre  *syncBuf // the start lines
	done chan error
	sess *agent.Session
	o    agent.Options
	// typeWait bounds how long type_ waits for the client to take its
	// keys; 0 is typeWait's default.
	typeWait time.Duration
}

func startTUI(t *testing.T, m *steps, rules policy.Rules, tweak func(*agent.Options)) *tuiRig {
	return startRig(t, m, rules, tweak, nil, true)
}

// startFront builds the front and its session without running it.
func startFront(t *testing.T, m *steps, tweak func(*tuiFront)) *tuiRig {
	return startRig(t, m, policy.Rules{}, nil, tweak, false)
}

// preparing is held by a rig from when it takes the process's warnings until it
// gives them back.
var preparing sync.Mutex

// holdWarnings, called by a rig's tweak, has the front hold the process's
// warnings until its client has returned, as a person's does. A test that asks
// for it is not parallel.
func holdWarnings(f *tuiFront) { f.restore = func() {} }

func startRig(t *testing.T, m *steps, rules policy.Rules, tweak func(*agent.Options), tweakFront func(*tuiFront), run bool) *tuiRig {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	base := t.TempDir()
	dir := filepath.Join(base, "project")
	o := agent.Options{
		Model: "scripted", Streamer: m, Dir: dir, Root: filepath.Join(base, "sessions"),
		UserDir:    filepath.Join(base, "user"),
		Extensions: []extension.Extension{coding.New(0), peerTools(), memory.New(filepath.Join(base, "user", "memory"))},
	}
	if err := os.MkdirAll(o.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(o.Dir, ".env"), []byte("SECRET_TOKEN=abc123\n"), 0o644)
	os.WriteFile(filepath.Join(o.Dir, "main.go"), []byte("package main\n"), 0o644)
	o.Policy = &policy.Settings{Builtin: true, Fallback: "ask", User: rules}
	if tweak != nil {
		tweak(&o)
	}
	renderers, err := extension.Renderers(o.Dir, o.Extensions)
	if err != nil {
		t.Fatal(err)
	}
	pr, pw := io.Pipe()
	t.Cleanup(func() { pw.Close() })
	r := &tuiRig{t: t, dir: o.Dir, in: pw, out: &syncBuf{}, pre: &syncBuf{}, done: make(chan error, 1)}
	f := &tuiFront{
		info:    frontInfo{Name: "dax", Renderers: renderers, Provider: "test", Model: "scripted", Dir: o.Dir, Policy: policySummary(policy.Settings{Builtin: true, Fallback: "ask"}, o.Extensions)},
		out:     r.pre,
		console: []console.Option{console.WithInput(pr), console.WithOutput(r.out), console.WithoutSignalHandler(), console.WithWindowSize(220, 50)},
	}
	r.f = f
	if tweakFront != nil {
		tweakFront(f)
	}
	// Prepare takes the warnings of the whole process, which others share, so
	// they are given back at once but for a test that asked to hold them. One
	// rig at a time: were a second to take them before the first gave them back,
	// its own giving back would leave them with the first.
	hold := f.restore != nil
	preparing.Lock()
	f.Prepare(&o)
	if !hold {
		f.restore()
		f.restore = nil
		f.warnings.take() // what another test's session said meanwhile
	}
	preparing.Unlock()
	sess, err := agent.New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	r.sess, r.o = sess, o
	t.Cleanup(func() { sess.Close() })
	if run {
		go func() { r.done <- f.Run(ctx, sess) }()
	}
	return r
}

// typeWait is how long type_ waits, by default, for the client to take
// its keys.
const typeWait = patience

// type_ writes s to the client's input. The pipe blocks until the client
// reads, so the write races a deadline: a client that stopped reading
// fails the test with the screen as it stuck, rather than holding the
// test, and quit's own deadline with it, until the package's timeout. A
// write left waiting ends when the rig's cleanup closes the pipe.
func (r *tuiRig) type_(s string) {
	r.t.Helper()
	wait := r.typeWait
	if wait == 0 {
		wait = typeWait
	}
	wrote := make(chan error, 1)
	go func() {
		_, err := r.in.Write([]byte(s))
		wrote <- err
	}()
	select {
	case err := <-wrote:
		if err != nil {
			r.t.Fatal(err)
		}
	case <-time.After(wait):
		r.t.Fatalf("the client took no input for %v (typing %q); output:\n%q", wait, s, r.out.String())
	}
}

// stuckTB stands in for a test where a fatal ends the goroutine and
// keeps the message.
type stuckTB struct {
	testing.TB
	mu  sync.Mutex
	msg string
}

func (f *stuckTB) Helper() {}

func (f *stuckTB) Fatalf(format string, a ...any) {
	f.mu.Lock()
	f.msg = fmt.Sprintf(format, a...)
	f.mu.Unlock()
	runtime.Goexit()
}

func (f *stuckTB) Fatal(a ...any) { f.Fatalf("%s", fmt.Sprint(a...)) }

// A client that stops reading its input fails the test, with the
// screen, rather than blocking the rig until the package's timeout
// (#88): quit's own deadline is never reached while a key waits.
func TestTypeFailsWhenTheClientStopsReading(t *testing.T) {
	t.Parallel()
	pr, pw := io.Pipe()
	t.Cleanup(func() { pr.Close() })
	tb := &stuckTB{}
	r := &tuiRig{t: tb, in: pw, out: &syncBuf{}, typeWait: 100 * time.Millisecond}
	r.out.Write([]byte("the screen as it stuck"))
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		r.type_("n")
	}()
	select {
	case <-returned:
	case <-time.After(patience):
		t.Fatal("type_ blocked on a client that does not read")
	}
	tb.mu.Lock()
	defer tb.mu.Unlock()
	if !strings.Contains(tb.msg, "the screen as it stuck") {
		t.Errorf("the failure %q does not show the screen", tb.msg)
	}
}

// waitOutput waits for sub on the screen. The match is against the
// output with its escape sequences removed: the renderer may draw a
// line in pieces, as "a" then insert mode then "ll done".
func (r *tuiRig) waitOutput(sub string) {
	r.t.Helper()
	deadline := time.Now().Add(patience)
	for !strings.Contains(ansi.Strip(r.out.String()), sub) {
		if time.Now().After(deadline) {
			r.t.Fatalf("%q never shown; output:\n%q", sub, r.out.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// mark is where the screen's output ends now, for waitOutputSince.
func (r *tuiRig) mark() int { return len(r.out.String()) }

// waitOutputSince waits for sub on the screen in what was drawn after
// mark. The renderer redraws only what differs, so a line the screen
// showed before (the run line's "idle") is drawn again only once it
// changed and changed back: what was on the screen at mark does not
// count.
func (r *tuiRig) waitOutputSince(mark int, sub string) {
	r.t.Helper()
	deadline := time.Now().Add(patience)
	for !strings.Contains(ansi.Strip(r.out.String()[mark:]), sub) {
		if time.Now().After(deadline) {
			r.t.Fatalf("%q never shown after the mark; output since:\n%q", sub, r.out.String()[mark:])
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (r *tuiRig) waitFile(name string, want bool) {
	r.t.Helper()
	deadline := time.Now().Add(patience)
	for {
		_, err := os.Stat(filepath.Join(r.dir, name))
		if (err == nil) == want {
			return
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("file %s: exists=%v, want %v", name, err == nil, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// quit presses ctrl+c until the client returns. A run can still be
// ending after the output a test waited for is on the screen, and ctrl+c
// during a run aborts it rather than quitting, so one press is not
// always enough; the next press, after the abort, quits. A client can also
// be on its way out for longer than that, and then takes no more keys, so a
// press waits for its return too.
func (r *tuiRig) quit() {
	r.t.Helper()
	deadline := time.After(typeWait)
	press, wrote := time.After(0), make(chan error, 1)
	for {
		select {
		case <-press:
			go func() {
				_, err := r.in.Write([]byte("\x03"))
				wrote <- err
			}()
		case err := <-wrote:
			if err != nil {
				r.t.Fatal(err)
			}
			press = time.After(500 * time.Millisecond)
		case err := <-r.done:
			if err != nil {
				r.t.Errorf("Run: %v", err)
			}
			return
		case <-deadline:
			r.t.Fatalf("the client did not return; output:\n%q", r.out.String())
		}
	}
}

// waitPanel waits for the permission panel. A call's row shows the
// policy's reason as soon as the record has it, which can be before the
// live permission reaches the panel, and a key pressed before the panel
// is up goes to the prompt instead.
func (r *tuiRig) waitPanel() {
	r.t.Helper()
	r.waitOutput("[y] approve")
	settle()
}

// waitAsked waits for sub, a question's panel, and for the panel to
// take an answer.
func (r *tuiRig) waitAsked(sub string) {
	r.t.Helper()
	r.waitOutput(sub)
	settle()
}

// settle outlasts agentconsole's panel settle: a panel takes no answer
// for half a second after it opens, so a key typed in the middle of a
// line is not taken as one (agentconsole v0.0.15).
func settle() { time.Sleep(700 * time.Millisecond) }

// With -v the start lines are printed before the client takes the
// screen; without it, the client leaves only the command that resumes
// the session.
// Serial: it takes the process's warnings.
func TestTheTUIShowsTheStartLinesOnlyWhenVerbose(t *testing.T) {
	for _, verbose := range []bool{true, false} {
		r := startRig(t, &steps{}, policy.Rules{}, nil, func(f *tuiFront) { f.info.Verbose = verbose; holdWarnings(f) }, true)
		r.quit()
		pre := r.pre.String()
		for _, want := range []string{"dax · test scripted · ", "session ", "policy: ", "rule(s) from extension:dax-coding", "tools: read, write, edit, glob, grep, ls, bash", "memory_save [WithMemory]"} {
			if verbose != strings.Contains(pre, want) {
				t.Errorf("verbose=%v: start lines have %q: %v\n%s", verbose, want, !verbose, pre)
			}
		}
		resume := "To resume this session: dax --resume " + r.sess.ID() + "\n"
		if !strings.HasSuffix(pre, resume) {
			t.Errorf("verbose=%v: the output does not end with %q:\n%s", verbose, resume, pre)
		}
		if !verbose && pre != resume {
			t.Errorf("without -v the output is %q, want only %q", pre, resume)
		}
	}
}

func TestAPolicyAskIsAnsweredOnTheScreen(t *testing.T) {
	t.Parallel()
	m := &steps{parent: [][2]string{{"read", `{"path":"main.go"}`}, {"bash", `{"command":"touch APPROVED"}`}}}
	r := startTUI(t, m, policy.Rules{}, nil)
	r.type_("go\r")
	// The read is allowed and shown; the touch is a permission, with the
	// policy's reason.
	r.waitOutput("touch APPROVED")
	r.waitOutput("no rule allows bash")
	r.waitPanel()
	r.waitFile("APPROVED", false)
	r.type_("y")
	r.waitFile("APPROVED", true)
	r.waitOutput("all done")
	r.quit()

	// Refused, it does not run.
	m2 := &steps{parent: [][2]string{{"bash", `{"command":"touch REFUSED"}`}}}
	r2 := startTUI(t, m2, policy.Rules{}, nil)
	r2.type_("go\r")
	r2.waitOutput("no rule allows bash")
	r2.waitPanel()
	r2.type_("n")
	r2.waitOutput("Reason for refusing")
	r2.type_("not now\r")
	// An ended call's row hides its output, the refusal text with it;
	// the policy's verdict stays on the row. The renderer writes only the
	// cells that change, so "policy: hold" becomes "policy: reject" by
	// "reject" written over "hold"; nothing else on the screen says reject.
	r2.waitOutput("policy: hold")
	r2.waitOutput("reject")
	r2.waitOutput("all done") // the model has read how the call ended
	if _, err := os.Stat(filepath.Join(r2.dir, "REFUSED")); err == nil {
		t.Error("a refused call ran")
	}
	r2.quit()
}

// The client draws dax's calls with dax's renderers: an edit's row
// counts the lines it adds and removes, "−" being a minus sign that
// neither the arguments nor the permission panel holds.
func TestTheTUIDrawsDaxsToolsWithItsRenderers(t *testing.T) {
	t.Parallel()
	m := &steps{parent: [][2]string{{"edit", `{"path":"main.go","old_string":"package main","new_string":"package main\n\nfunc helper() {}"}`}}}
	r := startTUI(t, m, policy.Rules{}, nil)
	r.type_("go\r")
	r.waitOutput("−0")
	r.quit()
}

// An extension's summarizer reaches the client: a run of quiet bash
// calls is drawn with the summarizer's line, not the client's counts.
func TestTheTUISumsUpAQuietRunWithAnExtensionsSummarizer(t *testing.T) {
	t.Parallel()
	m := &steps{parent: [][2]string{{"bash", `{"command":"echo one"}`}, {"bash", `{"command":"echo two"}`}}}
	ext := extension.Extension{Name: "acme-sum", Summarizers: func(string) toolview.Summarizers {
		return toolview.Summarizers{"bash": acmeSummarizer{}}
	}}
	r := startRig(t, m, policy.Rules{Allow: []string{"bash(echo:*)"}}, nil, func(f *tuiFront) {
		s, err := extension.Summarizers(f.info.Dir, []extension.Extension{ext})
		if err != nil {
			t.Fatal(err)
		}
		f.info.Summarizers = s
	}, true)
	r.type_("go\r")
	// The run's line is drawn for the first call and redrawn for both,
	// and the renderer writes only the cells that change: the two lines
	// share no cell, so the second is written whole.
	r.waitOutput("TWO CALLS")
	r.quit()
}

type acmeSummarizer struct{}

func (acmeSummarizer) Summarize(cs []view.Call) (toolview.Line, bool) {
	if len(cs) == 2 {
		return toolview.Line{toolview.S(toolview.Plain, "TWO CALLS")}, true
	}
	return toolview.Line{toolview.S(toolview.Plain, fmt.Sprintf("%d-call", len(cs)))}, true
}

func TestASecretPathAskNamesTheRuleAndTheFile(t *testing.T) {
	t.Parallel()
	m := &steps{parent: [][2]string{{"bash", `{"command":"cat .ENV"}`}}}
	r := startTUI(t, m, policy.Rules{}, func(o *agent.Options) {
		os.WriteFile(filepath.Join(o.Dir, ".ENV"), []byte("SECRET_TOKEN=upper\n"), 0o644)
	})
	r.type_("go\r")
	r.waitOutput("cat .ENV")
	// The question says what is being asked about, from the read rule.
	r.waitOutput("reads .ENV")
	r.waitPanel()
	r.type_("n")
	r.waitOutput("Reason for refusing")
	r.type_("\r")
	r.waitOutput("all done") // the model has read how the call ended
	if strings.Contains(r.out.String(), "SECRET_TOKEN=upper") {
		t.Error("the secret was shown after the user refused")
	}
	r.quit()
}

func TestATUISessionShowsTheGitConfigKeyInTheQuestion(t *testing.T) {
	t.Parallel()
	m := &steps{parent: [][2]string{{"bash", `{"command":"git status && echo hi"}`}}}
	r := startTUI(t, m, policy.Rules{Allow: []string{"bash(echo:*)"}}, func(o *agent.Options) {
		for _, args := range [][]string{{"init", "-q"}, {"config", "core.fsmonitor", "/bin/true-not-bool"}} {
			if err := gitIn(o.Dir, args...); err != nil {
				t.Skip("no git")
			}
		}
	})
	r.type_("go\r")
	r.waitOutput("core.fsmonitor")
	r.waitPanel()
	r.type_("n")
	r.waitOutput("Reason for refusing")
	r.type_("\r")
	r.quit()
	// The record keeps the policy's reason as it gave it, and what the
	// question was about with the verdict, not appended to the reason.
	reasons, subjects := recordedDecisions(t, r.sess)
	for _, why := range reasons {
		if strings.Contains(why, "; about: ") {
			t.Errorf("a recorded decision's reason has the subject appended: %q", why)
		}
	}
	if !slices.ContainsFunc(subjects, func(s string) bool { return strings.Contains(s, "core.fsmonitor") }) {
		t.Errorf("no recorded verdict is about the config key; subjects %q", subjects)
	}
}

// recordedDecisions reads the session's record: the reasons of its
// decision entries, and the subjects of the policy's verdicts.
func recordedDecisions(t *testing.T, sess *agent.Session) (reasons, subjects []string) {
	t.Helper()
	rec, err := client.RecordOf(sess.Recorder())
	if err != nil {
		t.Fatal(err)
	}
	s, err := rec.Read(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range s.Entries() {
		switch e := e.(type) {
		case *agentsession.DecisionEntry:
			reasons = append(reasons, e.Reason)
		case *agentsession.CustomEntry:
			if e.NS != agentpolicy.VerdictNS {
				continue
			}
			var v struct {
				Subject string `json:"subject"`
			}
			if err := json.Unmarshal(e.Data, &v); err != nil {
				t.Fatal(err)
			}
			if v.Subject != "" {
				subjects = append(subjects, v.Subject)
			}
		}
	}
	return reasons, subjects
}

// A peer's held calls are questions on the screen, one at a
// time, while the run goes; refused, nothing runs and the peer is told
// so. They were refused unasked before the client could ask a running
// call's question.
func TestAPeersHeldCallsAreAskedOnTheScreen(t *testing.T) {
	t.Parallel()
	m := &steps{
		parent: askPeer("look"),
		child:  [][2]string{{"bash", `{"command":"touch CHILD"}`}, {"read", `{"path":".env"}`}},
	}
	r := startTUI(t, m, policy.Rules{}, nil)
	r.type_("go\r")
	r.waitAsked("Question (1/1): bash")
	r.waitOutput("the worker sub-agent asks")
	// The call is shown with its arguments. The decision's subject, shown
	// beside a question as "about:", does not come with a call a peer
	// escalates.
	r.waitOutput(`bash {"command":"touch CHILD"}`)
	if strings.Contains(r.out.String(), "about: touch CHILD") {
		t.Error("a peer's question now carries its subject: expect it")
	}
	r.type_("n")
	r.waitOutput("Reason for refusing")
	r.type_("\r")
	// The second question replaces the first in one frame when the
	// first closes and the second opens between two renders, and the
	// renderer then writes only the cells that changed: "read …" after
	// the "Question (1/1): " already on the screen. Wait for that part.
	r.waitAsked(`read {"path":".env"}`)
	r.type_("n\r")
	r.waitOutput("all done")
	waitAnswered(t, r.sess)
	r.quit()
	if _, err := os.Stat(filepath.Join(r.dir, "CHILD")); err == nil {
		t.Error("the child's touch ran")
	}
	saw := m.sawInChild()
	if strings.Count(saw, "declined when asked") != 2 {
		t.Errorf("the child saw %q, want both calls denied", saw)
	}
	if strings.Contains(saw, "abc123") {
		t.Error("the child read .env")
	}
	// The child's session records the policy's verdict, with what it was
	// about, beside the call's decision.
	if subjects := recordedSubjects(t, r.sess); !slices.Contains(subjects, "touch CHILD") {
		t.Errorf("no recorded verdict is about the child's command; subjects %q", subjects)
	}
}

// checkRecordedQuestion checks the record holds a sub-agent's question,
// asked about a call to tool with a message starting want, and its
// answer, action and note, by the human, under the same call.
// atTerminal is agent.AtTerminal as the record writes it.
var atTerminal = agentsession.Trigger{Kind: "human", Source: "terminal"}

func checkRecordedQuestion(t *testing.T, sess *agent.Session, want, tool, action, note string, who agentsession.Trigger) {
	t.Helper()
	// An answer someone gave is a person's; one nobody gave is dax's
	// rule's (agenttool.ByPolicy), never the person's.
	by := "human"
	if who.Kind == "" && who.Ref == "" && who.Source == "" {
		by = "policy"
	}
	var asked, answered *session.Elicitation
	for _, e := range recordedCustom(t, sess, session.ElicitationNS) {
		var q session.Elicitation
		if err := json.Unmarshal(e, &q); err != nil {
			t.Fatal(err)
		}
		switch {
		// agentturn.Ask frames a sub-agent's question ("Allow write
		// with arguments …?") before dax's text, on the record (#163).
		case q.Phase == session.ElicitationAsk && strings.Contains(q.Message, want):
			asked = &q
		case q.Phase == session.ElicitationAnswer && asked != nil && q.Call == asked.Call:
			answered = &q
		}
	}
	switch {
	case asked == nil:
		t.Fatalf("no recorded question holds %q", want)
	case asked.Tool != tool || asked.Call == "":
		t.Errorf("the recorded question is about %q (call %q), want a call to %s", asked.Tool, asked.Call, tool)
	case answered == nil:
		t.Fatal("the question's answer is not on the record")
	case answered.Action != action || answered.Note != note || answered.By != by:
		t.Errorf("recorded answer %q, note %q, by %q; want %q, %q, by %s", answered.Action, answered.Note, answered.By, action, note, by)
	case who.Kind == "" && who.Ref == "" && who.Source == "" && answered.Source != nil:
		// An answer nobody gave names nobody.
		t.Errorf("recorded answerer %+v, want none", answered.Source)
	case (who.Kind != "" || who.Ref != "" || who.Source != "") && (answered.Source == nil || answered.Source.Kind != who.Kind || answered.Source.Ref != who.Ref || answered.Source.Source != who.Source):
		// Who answered is the person the front took the answer from.
		t.Errorf("recorded answerer %+v, want %+v", answered.Source, who)
	}
}

// recordedCustom reads every session the store holds, sub-agents'
// included, for the data of its custom entries under ns.
func recordedCustom(t *testing.T, sess *agent.Session, ns string) []json.RawMessage {
	t.Helper()
	st := sess.Recorder().Store()
	rd, ok := st.(agentsession.Reader)
	if !ok {
		t.Fatalf("the store %T cannot be read without a hold", st)
	}
	var out []json.RawMessage
	for sum, err := range st.List(t.Context(), agentsession.ListFilter{}) {
		if err != nil {
			t.Fatal(err)
		}
		s, err := rd.Read(t.Context(), sum.Header.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range s.Entries() {
			if c, ok := e.(*agentsession.CustomEntry); ok && c.NS == ns {
				out = append(out, c.Data)
			}
		}
	}
	return out
}

// recordedSubjects reads every session the store holds, sub-agents'
// included, for the subjects of the policy's verdicts.
func recordedSubjects(t *testing.T, sess *agent.Session) (subjects []string) {
	t.Helper()
	for _, data := range recordedCustom(t, sess, agentpolicy.VerdictNS) {
		var v struct {
			Subject string `json:"subject"`
		}
		if err := json.Unmarshal(data, &v); err != nil {
			t.Fatal(err)
		}
		if v.Subject != "" {
			subjects = append(subjects, v.Subject)
		}
	}
	return subjects
}

func TestANoteDaxMakesWhileTheClientHasTheScreenIsShownAfter(t *testing.T) {
	t.Parallel()
	r := startTUI(t, &steps{}, policy.Rules{}, func(o *agent.Options) {
		o.Compact = 1
	})
	r.quit()
	// Nothing was written to the terminal during the run through dax's
	// own Log; what was noted is printed once the client lets go.
	if strings.Contains(r.out.String(), "compacted") {
		t.Error("a log line reached the screen")
	}
}

func gitIn(dir string, args ...string) error {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	return cmd.Run()
}

// A panic in the client does not lose the resume command, nor with -v
// what dax noted, and the panic goes on. Without -v the notes (a skill's
// grants, say) are not printed.
func TestTheBufferedNotesAreFlushedEvenOnAPanic(t *testing.T) {
	t.Parallel()
	for _, verbose := range []bool{true, false} {
		for _, panics := range []bool{false, true} {
			out := &syncBuf{}
			r := startFront(t, &steps{}, func(f *tuiFront) {
				f.out = out
				f.info.Verbose = verbose
				f.run = func(context.Context, client.Record, client.Source, client.Controller, ...console.Option) error {
					f.log = append(f.log, "[compaction failed after 2 call(s): boom]")
					if panics {
						panic("the client fell over")
					}
					return nil
				}
			})
			func() {
				defer func() {
					got := recover()
					if panics != (got != nil) {
						t.Errorf("panics=%v but recovered %v", panics, got)
					}
				}()
				r.f.Run(context.Background(), r.sess)
			}()
			got := out.String()
			if verbose != strings.Contains(got, "compaction failed after 2 call(s): boom") {
				t.Errorf("verbose=%v panics=%v: the notes printed: %v\n%s", verbose, panics, !verbose, got)
			}
			if !strings.HasSuffix(got, "To resume this session: dax --resume "+r.sess.ID()+"\n") {
				t.Errorf("verbose=%v panics=%v: no resume command at the end:\n%s", verbose, panics, got)
			}
		}
	}
}

// Where the tools act is on the terminal without -v: the executor's line
// is printed before the client takes the screen, and only it.
// Serial: it takes the process's warnings.
func TestTheTUIShowsTheExecutorWithoutVerbose(t *testing.T) {
	r := startRig(t, &steps{}, policy.Rules{}, nil, func(f *tuiFront) { f.info.Executor = "dax v1 · container box · /work"; holdWarnings(f) }, true)
	r.quit()
	want := "executor: dax v1 · container box · /work\nTo resume this session: dax --resume " + r.sess.ID() + "\n"
	if pre := r.pre.String(); pre != want {
		t.Errorf("the output is %q, want %q", pre, want)
	}
}

// The executor's launcher is started before the terminal client takes
// the screen, and writes to standard error whenever it likes (ssh's
// warnings, a kubectl exec that lost its pod). While the client has the
// screen that is held, cleaned, with dax's other warnings, and printed
// when it exits, above the resume command; it never draws over the
// client.
// Serial: it takes the process's warnings.
func TestTheTUIHoldsTheLaunchersStderrWhileItHasTheScreen(t *testing.T) {
	home(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	dir := t.TempDir()
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	script := `(read line < "$1"; printf 'launcher: \033[31m%s\n' "$line" >&2) &
exec "$0" '` + testExecutorArg + `' "$2"`
	ex, err := openCommand(ctx, []string{"sh", "-c", script, os.Args[0], fifo, t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer ex.Close()
	defer func() {
		// However the test went, let the launcher's reader go: Close
		// waits for the standard error it holds open.
		if f, err := os.OpenFile(fifo, os.O_RDWR, 0); err == nil {
			f.WriteString("done\n")
			f.Close()
		}
	}()
	out := &syncBuf{}
	var shown string
	r := startFront(t, &steps{}, func(f *tuiFront) {
		holdWarnings(f)
		f.out = out
		f.run = func(context.Context, client.Record, client.Source, client.Controller, ...console.Option) error {
			if err := os.WriteFile(fifo, []byte("connection lost\n"), 0o600); err != nil {
				return err
			}
			deadline := time.Now().Add(patience)
			for !strings.Contains(f.warnings.peek(), "connection lost") && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			shown = out.String()
			return nil
		}
	})
	if err := r.f.Run(context.Background(), r.sess); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(shown, "connection lost") {
		t.Errorf("printed while the client had the screen: %q", shown)
	}
	want := "executor: launcher: [31mconnection lost\nTo resume this session: dax --resume " + r.sess.ID() + "\n"
	if got := out.String(); got != want {
		t.Errorf("after the client: %q, want %q", got, want)
	}
	// The capture is undone with the client.
	if r.f.warnings.peek() != "" {
		t.Errorf("still held: %q", r.f.warnings.peek())
	}
}

// peek is what is held, as written.
func (h *heldOutput) peek() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return string(h.b)
}

// A launcher that writes without end keeps the last of it, from the
// start of a line, and says the rest was dropped.
func TestHeldOutputIsBounded(t *testing.T) {
	t.Parallel()
	var h heldOutput
	line := strings.Repeat("x", 99) + "\n"
	for range 2 * maxHeld / len(line) {
		h.Write([]byte(line))
	}
	h.Write([]byte("last \x1b[2Kline\n"))
	got := h.take()
	if !strings.HasPrefix(got, "[earlier output dropped]\n"+line) || !strings.HasSuffix(got, "last [2Kline\n") || len(got) > maxHeld+100 {
		t.Errorf("held %d bytes: %q...%q", len(got), got[:min(len(got), 140)], got[max(len(got)-40, 0):])
	}
	if h.take() != "" {
		t.Error("take did not empty it")
	}
}

// If the session cannot be opened after the front held warnings back, they
// are shown before the error.
// Serial: it takes the process's warnings.
func TestWarningsHeldBackAreShownWhenTheSessionCannotOpen(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "sessions")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	os.Chmod(root, 0o755)
	var errOut syncBuf
	f := &tuiFront{errOut: &errOut}
	o := agent.Options{Model: "x", Streamer: &steps{}, Dir: filepath.Join(base, "does-not-exist"), Root: root, UserDir: base}
	f.Prepare(&o)
	_, err := agent.New(context.Background(), o)
	if err == nil {
		t.Fatal("opening a session in a missing directory should fail")
	}
	f.Abandon()
	if !strings.Contains(errOut.String(), "was readable by other users") {
		t.Errorf("the held-back warning was dropped: %q", errOut.String())
	}
	// The capture is undone: later warnings go to standard error again.
	var w syncBuf
	undo := agent.CaptureWarnings(&w)
	undo()
}

// A sub-agent's call the policy asks about is asked on the screen while
// the run goes, and the answer reaches the call: it was refused, with a
// reason telling the model to make the call itself, before the client
// could ask a running call's question.
func TestASubagentsAskIsAnsweredOnTheScreen(t *testing.T) {
	t.Parallel()
	m := &steps{
		parent: askPeer("write the file"),
		child:  [][2]string{{"write", `{"path":"FROM_TASK","content":"x"}`}},
	}
	r := startTUI(t, m, policy.Rules{}, nil)
	r.type_("go\r")
	r.waitAsked("Question (1/1): write")
	r.waitOutput("the worker sub-agent asks")
	r.waitFile("FROM_TASK", false)
	r.type_("y")
	r.waitFile("FROM_TASK", true)
	r.waitOutput("all done")
	waitAnswered(t, r.sess)
	r.quit()
}

func TestRefusingASubagentsAskOnTheScreenTellsItWhy(t *testing.T) {
	t.Parallel()
	m := &steps{
		parent: askPeer("write the file"),
		child:  [][2]string{{"write", `{"path":"REFUSED","content":"x"}`}},
	}
	r := startTUI(t, m, policy.Rules{}, nil)
	r.type_("go\r")
	r.waitAsked("Question (1/1): write")
	r.type_("n")
	r.waitOutput("Reason for refusing")
	r.type_("wrong file\r")
	r.waitOutput("all done")
	waitAnswered(t, r.sess)
	if _, err := os.Stat(filepath.Join(r.dir, "REFUSED")); err == nil {
		t.Error("a refused call ran")
	}
	m.mu.Lock()
	saw := strings.Join(slices.Collect(maps.Values(m.childSaw)), "\n")
	m.mu.Unlock()
	// dax's words for the decline (the deferral's DeclineText,
	// agentturn#304), with what the user said after them (#150), which
	// reaches a peer as what its caller said (front/a2a's words), where a
	// task read "the user said".
	if !strings.Contains(saw, "declined when asked") || !strings.Contains(saw, policy.NoWorkAround[:40]) || !strings.Contains(saw, "the caller session said: wrong file") {
		t.Errorf("the peer saw %q, want dax's refusal and the user's reason", saw)
	}
	// Told as a sub-agent, which has no user of its own to let decide:
	// its result goes to the agent that gave it the task.
	if strings.Contains(saw, "sub-agent asks:") || strings.Contains(saw, "let the user decide") || !strings.Contains(saw, "say so in your result") {
		t.Errorf("the sub-agent saw %q, want the refusal in a sub-agent's terms", saw)
	}
	checkRecordedQuestion(t, r.sess, "the worker sub-agent asks", "write", "decline", "wrong file", atTerminal)
	r.quit()
}

// Allowing a sub-agent's ask with a note (a) runs the call, and the note
// reaches the sub-agent beside the result.
func TestAllowingASubagentsAskWithANoteTellsIt(t *testing.T) {
	t.Parallel()
	m := &steps{
		parent: askPeer("write the file"),
		child:  [][2]string{{"write", `{"path":"NOTED","content":"x"}`}},
	}
	r := startTUI(t, m, policy.Rules{}, nil)
	r.type_("go\r")
	r.waitAsked("Question (1/1): write")
	r.type_("a")
	r.waitOutput("A note with the answer")
	r.type_("keep it short\r")
	r.waitFile("NOTED", true)
	r.waitOutput("all done")
	waitAnswered(t, r.sess)
	// The note reaches a peer as what its caller said, not as the
	// person's own message, which a task read.
	if saw := m.sawInChild(); !strings.Contains(saw, "The caller session said: keep it short") {
		t.Errorf("the peer saw %q, want the user's note as its caller's", saw)
	}
	checkRecordedQuestion(t, r.sess, "the worker sub-agent asks", "write", "accept", "keep it short", atTerminal)
	r.quit()
}

// A session that stopped with a call held for approval is resumed in
// the terminal client with the call on the permission panel, from the
// record: the session refuses a prompt until it is answered (ErrHeld,
// the controller's refusal), and approving it runs it.
func TestAResumedHeldCallIsAskedOnTheScreen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	m := &steps{parent: [][2]string{{"bash", `{"command":"touch HELD"}`}}}
	r := startFront(t, m, nil)
	end, err := r.sess.Prompt(ctx, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonInputRequired {
		t.Fatalf("first run: %v, %v; want it to stop for input", end, err)
	}
	id := r.sess.Info().ID
	r.sess.Close()
	sess, err := agent.Resume(ctx, r.o, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	if err := client.Direct(sess)(ctx, client.Prompt{Items: []openresponses.Item{openresponses.UserText("again")}}); !errors.Is(err, agent.ErrHeld) {
		t.Fatalf("a prompt while the call is held: %v, want ErrHeld", err)
	}
	r.sess = sess
	go func() { r.done <- r.f.Run(ctx, sess) }()
	r.waitPanel()
	r.waitOutput("bash")
	r.waitFile("HELD", false)
	r.type_("y")
	r.waitFile("HELD", true)
	r.waitOutput("all done")
	r.quit()
}

// TestASlashLineInTheTUIIsDaxsCommand: the terminal client hands each
// line to dax, which runs a slash line as the REPL does and shows what it
// says over the input (/tools, /mcp's listing); the model never sees it.
// /quit leaves without an error.
func TestASlashLineInTheTUIIsDaxsCommand(t *testing.T) {
	t.Parallel()
	m := &steps{}
	r := startTUI(t, m, policy.Rules{}, nil)
	r.type_("/tools\r")
	r.waitOutput("tools: read, write, edit")
	r.type_("/mcp\r")
	r.waitOutput("mcp servers: none")
	r.type_("/nope\r")
	r.waitOutput("submit: unknown command /nope; /help lists them")
	r.type_("\x15/think on\r") // ctrl+u clears the line given back
	// No leading "[": the renderer sends only changed cells, so a "[" already
	// in that cell is not sent again.
	r.waitOutput("reasoning on from the next request]")
	if n := len(r.sess.State().Transcript); n != 0 {
		t.Fatalf("a command reached the model: %d transcript items", n)
	}
	r.type_("hello\r")
	r.waitOutput("all done")
	r.type_("/quit\r")
	select {
	case err := <-r.done:
		if err != nil {
			t.Fatalf("Run after /quit: %v", err)
		}
	case <-time.After(patience):
		t.Fatal("/quit did not end the client")
	}
}

// TestASlashInTheTUIListsTheCommands: a slash that starts the input
// opens the list of commands over it, Down chooses, and Tab puts the
// chosen one in the input, ready for its arguments. The keys are sent
// once the list is drawn and none of them changes the word, so the
// list they act on is the one waited for: /help, /model, then /think.
func TestASlashInTheTUIListsTheCommands(t *testing.T) {
	t.Parallel()
	r := startTUI(t, &steps{}, policy.Rules{}, nil)
	r.type_("/")
	r.waitOutput("on|off  reasoning from the next request")
	r.waitOutput("tab: complete, esc: close")
	r.type_("\x1b[B\x1b[B\t")
	r.type_("on\r")
	// No leading "[": the renderer sends only changed cells, so a "[" already
	// in that cell is not sent again.
	r.waitOutput("reasoning on from the next request]")
	r.type_("/quit\r")
	select {
	case err := <-r.done:
		if err != nil {
			t.Fatalf("Run after /quit: %v", err)
		}
	case <-time.After(patience):
		t.Fatal("/quit did not end the client")
	}
}

// wordsOf is whose words each user message on sess's path is, by its
// text, as the record says (agentsession.WordsOf).
func wordsOf(t *testing.T, sess *agent.Session) map[string]agentsession.Words {
	t.Helper()
	r, err := client.RecordOf(sess.Recorder())
	if err != nil {
		t.Fatal(err)
	}
	rec, err := r.Read(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]agentsession.Words{}
	for _, e := range rec.Path(rec.Leaf()) {
		if it, ok := e.(*agentsession.ItemEntry); ok {
			if m, ok := it.Item.(*openresponses.Message); ok && m.Role == openresponses.RoleUser {
				out[m.Text()] = agentsession.WordsOf(e)
			}
		}
	}
	return out
}

// What the person types in the terminal client is recorded as their
// words (format 0.21's trigger kind human), a prompt and a steer alike;
// the output of a command they ran with ! is not (#183).
func TestTheTUIRecordsTypedInputAsThePersons(t *testing.T) {
	t.Parallel()
	m := &steps{}
	r := startTUI(t, m, policy.Rules{}, nil)
	r.type_("!echo from-a-command\r")
	r.waitOutput("[exit 0]")
	r.type_("hello\r")
	r.waitOutput("all done")
	words := wordsOf(t, r.sess)
	if got, ok := words["hello"]; !ok || got != agentsession.WordsPerson {
		t.Errorf("the typed prompt is recorded as %v (found %v), want the person's: %v", got, ok, words)
	}
	for text, w := range words {
		if strings.Contains(text, "from-a-command") && w == agentsession.WordsPerson {
			t.Errorf("a command's output is recorded as the person's words: %q", text)
		}
	}
	r.quit()
}

// fixedSource is a client.Source that hands one event to each
// subscriber.
type fixedSource struct{ ev agentturn.Event }

func (f fixedSource) Subscribe(fn func(context.Context, agentturn.Event) error) func() {
	fn(context.Background(), f.ev)
	return func() {}
}

func (fixedSource) State() agentturn.State { return agentturn.State{} }

// The terminal client shows a run's error as dax explains it: a request
// the key's credit cannot cover in words, not the provider's raw JSON,
// still the same error underneath (dax#15).
func TestTheTUIShowsAQuotaRefusalInWords(t *testing.T) {
	t.Parallel()
	quota := &openresponses.Error{StatusCode: 402, Type: openresponses.ErrorTypeInvalidRequest, Code: openresponses.CodeInsufficientQuota,
		Message: `{"error":{"message":"Prompt tokens limit exceeded: 162733 > 121537","code":402,"metadata":{"limit_source":"openrouter_key_limit"}}}`}
	var got *agentturn.RunEnd
	explained{fixedSource{&agentturn.RunEnd{Reason: agentturn.ReasonError, Err: quota}}}.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		got, _ = ev.(*agentturn.RunEnd)
		return nil
	})()
	if got == nil || !strings.Contains(got.Err.Error(), "OpenRouter key's spend limit") || strings.Contains(got.Err.Error(), `"metadata"`) {
		t.Fatalf("the client is shown %v", got.Err)
	}
	if !openresponses.IsInsufficientQuota(got.Err) {
		t.Error("the explained error lost the original")
	}
}

// The permission panel's refusals are dax's words, the same as the
// REPL's (agent.Refusal), through client.WithAnswers: n refuses and the
// run goes on, and the model is told not to work around it, with the
// reason typed (#150).
func TestTheTUIRefusesInDaxsWords(t *testing.T) {
	t.Parallel()
	m := &steps{parent: [][2]string{{"bash", `{"command":"touch REFUSED"}`}}}
	r := startTUI(t, m, policy.Rules{}, nil)
	r.type_("go\r")
	r.waitPanel()
	r.type_("n")
	r.waitOutput("Reason for refusing")
	r.type_("not that\r")
	r.waitOutput("all done")
	if _, err := os.Stat(filepath.Join(r.dir, "REFUSED")); err == nil {
		t.Error("the refused call ran")
	}
	want := agent.Refusal("x", "not that", false).Output.Output.Text
	if got := toldOfRefusal(t, r.sess); got != want {
		t.Errorf("the model was told %q, want the REPL's %q", got, want)
	}
	r.quit()
}
