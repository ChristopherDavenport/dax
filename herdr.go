package dax

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/internal/herdr"
)

// herdrGetenv is how dax reads the environment herdr gives a pane; the
// tests replace it, so a test run inside a herdr pane reports nothing.
var herdrGetenv = os.Getenv

// herdrRetryFirst is the wait before a report that failed is sent
// again; each further failure doubles it, up to herdrRetryMax. The
// tests shorten them.
var (
	herdrRetryFirst = time.Second
	herdrRetryMax   = 30 * time.Second
)

// herdrBackgroundEvery is how often the host counts what may start a
// run of the session's (agent.Session.Listening), since that starts and ends between
// the session's events; the tests shorten it.
var herdrBackgroundEvery = backgroundEvery

// herdrSession is what herdr is told of a session: its ID, name and
// transcript for the title, its events for the state, and what may
// start a run of its own for an idle state's message.
type herdrSession interface {
	ID() string
	Name() string
	State() agentturn.State
	Subscribe(fn func(context.Context, agentturn.Event) error) func()
	Listening() agent.Listening
}

// herdrHost reports an interactive front's session to herdr, when dax
// runs in a herdr pane: the agent's state (working while a run goes,
// blocked while a permission or a question waits on the person, idle
// otherwise, with "2 tasks, 1 source" while the session has open tasks,
// background processes run as no task, or watched sources with consent:
// what may start a run, agent.Session.Listening), the session's ID and the command that resumes it, so
// herdr reopens the session when it restores the pane after a restart,
// and the pane's title (the session's name, else its first prompt).
// It follows the front from session to session (/new, /resume), and
// releases the pane when the front ends.
//
// It is the front's, not an extension's: what it reports is the human
// plane (whether the person is waited on), the session the front is on
// as it moves, and the command line the process was started with,
// none of which an extension sees. The session's events only set what
// is wanted; one goroutine sends it, so a slow or missing socket never
// holds the session's event barrier.
type herdrHost struct {
	c *herdr.Client
	// resume is the command that resumes a session by its ID; nil when
	// dax is not on PATH by a plain name, or records no session.
	resume func(id string) []string

	mu        sync.Mutex
	sess      herdrSession
	unsub     func()
	state     herdr.State
	message   string
	questions int
	// notice is the body of a "dax needs input" notice the state's entry
	// into blocked owes, empty when none is owed; the sender sends it once.
	notice string
	// sent is what herdr was last told.
	sent struct {
		state         herdr.State
		message, id   string
		title         string
		reported, set bool
	}
	// listening is what may start a run as the last send read it; the
	// sender's own, so only its goroutine touches it.
	listening agent.Listening

	kick chan struct{}
	stop chan struct{}
	done chan struct{}
}

// startHerdr starts reporting sess to herdr through c.
func startHerdr(c *herdr.Client, resume func(string) []string, sess herdrSession) *herdrHost {
	h := &herdrHost{c: c, resume: resume, kick: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{})}
	h.mu.Lock()
	h.follow(sess)
	h.mu.Unlock()
	go h.run()
	h.poke()
	return h
}

// Move follows the front to n, the session it moved to.
func (h *herdrHost) Move(n herdrSession) {
	if h == nil {
		return
	}
	h.mu.Lock()
	if h.unsub != nil {
		h.unsub()
	}
	h.follow(n)
	h.mu.Unlock()
	h.poke()
}

// follow subscribes to sess, its state as it stands now; h.mu is held.
func (h *herdrHost) follow(sess herdrSession) {
	h.sess, h.questions, h.message = sess, 0, ""
	st := sess.State()
	switch {
	case st.Running:
		h.state = herdr.Working
	case len(st.Pending) > 0:
		h.state, h.message = herdr.Blocked, "a permission waits"
	default:
		h.state = herdr.Idle
	}
	h.unsub = sess.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		return h.event(sess, ev)
	})
}

// event sets the state an event says; it never waits on herdr. An event
// of a session the front has moved off is ignored: Subscribe's cancel
// does not stop a delivery already under way, so one can arrive after
// the move, and it says nothing of the session the front is on now.
func (h *herdrHost) event(sess herdrSession, ev agentturn.Event) error {
	h.mu.Lock()
	if sess != h.sess {
		h.mu.Unlock()
		return nil
	}
	prev, why := h.state, ""
	switch e := ev.(type) {
	case *agentturn.RunStart:
		h.state, h.message, h.questions = herdr.Working, "", 0
	case *agentturn.TurnStart:
		// The title may come from the prompt the turn carries.
	case *agentturn.Question:
		h.questions++
		h.state, h.message = herdr.Blocked, "a question waits"
		why = e.Elicitation.Message
	case *agentturn.QuestionClosed:
		if h.questions > 0 {
			h.questions--
		}
		if h.questions == 0 && h.state == herdr.Blocked {
			h.state, h.message = herdr.Working, ""
		}
	case *agentturn.RunEnd:
		h.questions = 0
		h.state, h.message = herdr.Idle, ""
		if e.Reason == agentturn.ReasonInputRequired {
			h.state, h.message = herdr.Blocked, "a permission waits"
			if len(e.Pending) > 0 && e.Pending[0].Call != nil {
				why = e.Pending[0].Call.Name
			}
		}
	default:
		h.mu.Unlock()
		return nil
	}
	// Entering blocked from another state owes the person a notice; staying
	// blocked, or starting in it at follow, does not.
	if h.state == herdr.Blocked && prev != herdr.Blocked {
		h.notice = noticeBody(why, h.message)
	}
	h.mu.Unlock()
	h.poke()
	return nil
}

// poke asks the sender to send what changed, dropped when one is
// already waiting.
func (h *herdrHost) poke() {
	select {
	case h.kick <- struct{}{}:
	default:
	}
}

// run sends what changed on each poke until Close. A report that failed
// is sent again once its wait is up; the wait starts at herdrRetryFirst,
// doubles on each failure to herdrRetryMax, and starts over on a poke or
// once a send goes through. Nothing else reports a failure, so without
// this the pane keeps herdr's last state, which may be the one that
// failed, until the next change. Every herdrBackgroundEvery it counts
// what may start a run (agent.Session.Listening), and sends when the
// count changed since the last send read it: a task or a source ends on
// its own, between the session's events.
func (h *herdrHost) run() {
	defer close(h.done)
	var retry *time.Timer
	var due <-chan time.Time
	wait := herdrRetryFirst
	cancel := func() {
		if retry != nil {
			retry.Stop()
			retry = nil
		}
		due = nil
	}
	tick := time.NewTicker(herdrBackgroundEvery)
	defer tick.Stop()
	for {
		select {
		case <-h.stop:
			cancel()
			return
		case <-h.kick:
			wait = herdrRetryFirst
		case <-due:
		case <-tick.C:
			h.mu.Lock()
			sess := h.sess
			h.mu.Unlock()
			if sess.Listening() == h.listening {
				continue
			}
		}
		cancel()
		if h.send() {
			wait = herdrRetryFirst
			continue
		}
		retry = time.NewTimer(wait)
		due = retry.C
		wait = min(2*wait, herdrRetryMax)
	}
}

// send tells herdr the state, its message and the title, each only when
// it changed since it was last told. It reports whether everything it
// tried went through; what failed is tried again by the next send.
func (h *herdrHost) send() bool {
	h.mu.Lock()
	sess, state, message, notice := h.sess, h.state, h.message, h.notice
	h.notice = ""
	h.mu.Unlock()
	h.listening = sess.Listening()
	message = herdrMessage(state, message, h.listening)
	ctx := context.Background()
	id := sess.ID()
	ok := true
	if !h.sent.reported || state != h.sent.state || message != h.sent.message || id != h.sent.id {
		a := herdr.Agent{State: state, Message: message, SessionID: id}
		if h.resume != nil && id != "" {
			a.Resume = h.resume(id)
		}
		if h.c.ReportAgent(ctx, a) == nil {
			h.sent.reported, h.sent.state, h.sent.message, h.sent.id = true, state, message, id
		} else {
			ok = false
		}
	}
	title := sessionTitle(sess)
	if !h.sent.set || title != h.sent.title {
		if h.c.ReportTitle(ctx, title) == nil {
			h.sent.set, h.sent.title = true, title
		} else {
			ok = false
		}
	}
	if notice != "" {
		h.Notify("dax needs input", notice)
	}
	return ok
}

// herdrMessage is the message herdr is told with state: the state's own,
// else, idle with something that may start a run, what ("2 tasks,
// 1 source", each kind only when there is one), so herdr shows that the
// pane is not done though the agent waits for nothing. Working and
// blocked keep their own.
func herdrMessage(state herdr.State, message string, l agent.Listening) string {
	if state != herdr.Idle || message != "" || l.Total() == 0 {
		return message
	}
	var parts []string
	for _, k := range []struct {
		n    int
		word string
	}{{l.Tasks, "task"}, {l.Processes, "process"}, {l.Sources, "source"}} {
		switch {
		case k.n == 1:
			parts = append(parts, "1 "+k.word)
		case k.n > 1 && k.word == "process":
			parts = append(parts, strconv.Itoa(k.n)+" processes")
		case k.n > 1:
			parts = append(parts, strconv.Itoa(k.n)+" "+k.word+"s")
		}
	}
	return strings.Join(parts, ", ")
}

// noticeRunes bounds the body of a notice.
const noticeRunes = 80

// noticeBody is the body of a "dax needs input" notice: why, the question's
// text or the held call's name, as one clean line clipped to noticeRunes;
// fallback (what the state says) when why is empty.
func noticeBody(why, fallback string) string {
	s := strings.TrimSpace(view.CleanLine(why))
	if s == "" {
		return fallback
	}
	if r := []rune(s); len(r) > noticeRunes {
		return string(r[:noticeRunes-1]) + "…"
	}
	return s
}

// Notify raises a notice in herdr, for what the person should see while
// they look at another pane, such as a prompt cache about to expire.
// It does not wait on herdr.
func (h *herdrHost) Notify(title, body string) {
	if h == nil {
		return
	}
	go h.c.Notify(context.Background(), title, body, herdr.SoundRequest)
}

// Close stops reporting and releases the pane, waiting at most herdr's
// timeout for it.
func (h *herdrHost) Close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	if h.unsub != nil {
		h.unsub()
		h.unsub = nil
	}
	h.mu.Unlock()
	close(h.stop)
	<-h.done
	ctx, cancel := context.WithTimeout(context.Background(), herdr.Timeout)
	defer cancel()
	h.c.Release(ctx)
}

// titleRunes bounds the pane's title.
const titleRunes = 60

// sessionTitle is the pane's title for sess: its name (/name), else the
// first line of the first prompt its transcript holds, clipped; empty
// before either.
func sessionTitle(sess herdrSession) string {
	if n := sess.Name(); n != "" {
		return clipTitle(n)
	}
	for _, it := range sess.State().Transcript {
		if m, ok := it.(*openresponses.Message); ok && m.Role == openresponses.RoleUser {
			if t := strings.TrimSpace(m.Text()); t != "" {
				return clipTitle(t)
			}
		}
	}
	return ""
}

// clipTitle is the first line of s, its control characters dropped, at
// most titleRunes runes with an ellipsis where it was cut.
func clipTitle(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if r := []rune(s); len(r) > titleRunes {
		return string(r[:titleRunes-1]) + "…"
	}
	return s
}

// herdrResume is the command that resumes a session by its ID after
// herdr restarts the pane: the program by a plain name that PATH finds
// as this executable (name, else the executable's base name), then the
// process's own arguments (config, workspace, model and the like, so the
// session reopens as it was run) without --resume and --trust-mcp, then
// --resume and the ID. Herdr restores the pane's directory, which is
// where the session's project is. It is nil when PATH finds neither
// name as this executable (a go run binary, say): herdr then restarts
// the pane as it would any other.
func herdrResume(name string, args []string, lookPath func(string) (string, error), executable func() (string, error)) func(id string) []string {
	exe, err := executable()
	if err != nil {
		return nil
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	cmd := ""
	for _, c := range []string{name, filepath.Base(exe)} {
		if c == "" || strings.ContainsRune(c, filepath.Separator) {
			continue
		}
		p, err := lookPath(c)
		if err != nil {
			continue
		}
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		if p == exe {
			cmd = c
			break
		}
	}
	if cmd == "" {
		return nil
	}
	kept := []string{cmd}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--resume":
			i++
			continue
		case strings.HasPrefix(a, "--resume="), a == "--trust-mcp", strings.HasPrefix(a, "--trust-mcp="):
			continue
		}
		kept = append(kept, a)
	}
	return func(id string) []string {
		return append(append([]string(nil), kept...), "--resume", id)
	}
}

// herdrFor is the herdr host for an interactive front's session, nil
// outside a herdr pane or unless setting is "auto" (the resolved
// default; a front built without the setting reports nothing).
func herdrFor(setting, name string, args []string, recording bool, sess herdrSession) *herdrHost {
	if setting != "auto" {
		return nil
	}
	warn := func(err error) {
		fmt.Fprintf(agent.Warnings(), "dax: %v (said once; herdr may show less of this session)\n", err)
	}
	c := herdr.FromEnv(herdrGetenv, name, warn)
	if c == nil {
		return nil
	}
	var resume func(string) []string
	if recording {
		resume = herdrResume(name, args, exec.LookPath, os.Executable)
	}
	return startHerdr(c, resume, sess)
}
