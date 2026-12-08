package tool

// The background tool: a server or a watcher the model starts in the
// workspace and comes back to, which bash, whose call ends with its
// command, cannot hold. Its processes are the session's tools': they
// end when the tools are closed, with the session (agentworkspace RFC
// 0001 §8 then ends what they started).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ChristopherDavenport/agenttool"
	workspace "github.com/ChristopherDavenport/agentworkspace"

	"github.com/ChristopherDavenport/dax/internal/taskref"
)

const (
	// maxProcesses is the most processes one session's tool holds
	// running at once.
	maxProcesses = 8
	// processKeep is the most of a process's output kept, its last
	// bytes; processShow the most one output call returns.
	processKeep = 256 << 10
	processShow = 16 << 10
)

// startSettle is how long start waits for a process's end before it
// answers.
var startSettle = time.Second

// stopWait is how long stop, and the tool's close, wait for a process
// they ended to be reported ended.
var stopWait = 5 * time.Second

// waitDefault is how long a wait call waits when it names no timeout,
// and waitMost the longest it may name: a call held much longer drops
// some transports (an MCP client's request timeout), and the end comes
// as a notice anyway.
const (
	waitDefault = 60
	waitMost    = 120
)

// ProcessArgs are the background tool's arguments.
type ProcessArgs struct {
	Action  string `json:"action" enum:"start,list,output,wait,stop" desc:"start a command in the background, list the processes, read a process's new output, wait for one to end, or stop one"`
	Command string `json:"command,omitempty" desc:"For start: the bash command line to run, decided as bash's would be"`
	ID      int    `json:"id,omitempty" desc:"For output, wait and stop: the process's id, as start and list give it"`
	Timeout int    `json:"timeout_seconds,omitempty" desc:"For wait: the most seconds to wait, 1 to 120 (default 60)"`
	// Stamp is set by dax when the policy allowed the command without
	// asking; a value that dax did not set makes the call fail.
	Stamp string `json:"dax_stamp,omitempty" desc:"Set by dax; leave it out"`
}

// ExitNotice is what the background tool says of a process that ended
// on its own, to the function WithExitNotice gives: everything the host
// needs to tell the session, and none of it framed, since the host
// frames it (a process's output is untrusted text).
type ExitNotice struct {
	// ID is the process's id, as start and list give it.
	ID int
	// Command is the command line the model started, whole.
	Command string
	// Status is the exit status, and Err what Wait said beside it, nil
	// for a plain exit.
	Status int
	Err    error
	// Duration is how long it ran.
	Duration time.Duration
	// Tail is the last bytes of the output the model has not read, at
	// most NoticeTail, with credentials in URLs removed where the call
	// was one the policy auto-allowed, as output calls remove them. Cut
	// is how many bytes of unread output were left out before it.
	Tail string
	Cut  int64
	// Call is the call_id of the start call that began the process, so a
	// front can link the notice to the call; "" when there was none.
	Call string
}

// NoticeTail is the most of a process's unread output an ExitNotice
// carries.
const NoticeTail = 4096

// ProcessOption configures the background tool.
type ProcessOption func(*processes)

// WithExitNotice calls fn, on its own goroutine's, once for each
// process that ends on its own: not one the model stopped, not one
// still running when the tool closes, and not one whose end a call
// already told the model (a process that ended within start's settle,
// or while a wait call waited on it). The model's own list and output calls do not change
// whether fn is called. fn must not block long: it runs where the
// process's wait ended, and the tool's close waits for it.
func WithExitNotice(fn func(ExitNotice)) ProcessOption {
	return func(p *processes) { p.notice = fn }
}

// WithList attaches l to the tool, so l reads the processes it holds.
// One list is attached to one tool; attaching it to a second moves it.
func WithList(l *ProcessList) ProcessOption {
	return func(p *processes) {
		l.mu.Lock()
		l.p = p
		l.mu.Unlock()
	}
}

// ProcessInfo is one background process as a ProcessList gives it.
type ProcessInfo struct {
	// ID is the process's id, as start and list give it.
	ID int
	// Command is the command line the model started, whole.
	Command string
	// Started is when it started.
	Started time.Time
}

// ProcessList reads, and only reads, the processes a background tool
// holds (WithList), for the host that tells the model, request by
// request, what it still has running, and for a status line: the
// call that started a process scrolls back, or is compacted away, while
// it runs. The zero value lists nothing until it is attached.
type ProcessList struct {
	mu sync.Mutex
	p  *processes
}

// Running is the processes still running, by id: not one that ended,
// was stopped or was ended by the tool's close.
func (l *ProcessList) Running() []ProcessInfo {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	p := l.p
	l.mu.Unlock()
	if p == nil {
		return nil
	}
	p.mu.Lock()
	var out []ProcessInfo
	for _, r := range p.byID {
		if !r.exited() {
			out = append(out, ProcessInfo{ID: r.id, Command: r.command, Started: r.started})
		}
	}
	p.mu.Unlock()
	slices.SortFunc(out, func(a, b ProcessInfo) int { return a.ID - b.ID })
	return out
}

// Process returns the background tool over f's workspace, which must be a
// workspace.Starter for start. A start is decided as a bash call of its
// command (the same analysis, the same rules and the same stamp), and
// list, output, wait and stop touch only the processes this tool started;
// its facts claim says so. Closing the tool stops every process it
// holds.
func Process(f *Files, maxFile int64, opts ...ProcessOption) agenttool.Tool {
	p := &processes{f: f, an: &Analyzer{Files: f, MaxFile: maxFile}, byID: map[int]*proc{}}
	for _, o := range opts {
		o(p)
	}
	p.ctx, p.cancel = context.WithCancel(context.Background())
	desc := "Run a long-lived command in the background in the working directory: a dev server, a watcher, or a long build, test run or release. " +
		"Start it, list the processes, read a process's new output, wait for one to end, and stop it when done. Use it instead of `cmd &` in bash. " +
		"wait returns when the process ends, with its exit status and new output, or when its timeout passes. " +
		"Processes end with the session: after a resume, list them before you rely on one."
	if p.notice != nil {
		desc += " When a process ends on its own you are told, as a message framed as untrusted data, with its exit status and the tail of its output you have not read; " +
			"a process whose end a wait call returned is not told again. " +
			"To wait for one, end your turn when you have nothing else to do (the message starts your next one), or call wait when your next step needs it; " +
			"never sleep in bash to poll it. Stopping one yourself reports nothing further."
	}
	t := agenttool.New("background", desc,
		p.run, agenttool.WithFacts(p.facts), agenttool.WithBarrier(), agenttool.WithCloser(p.close))
	return exactArgs[ProcessArgs](t)
}

type processes struct {
	f      *Files
	an     *Analyzer
	ctx    context.Context
	cancel context.CancelFunc

	// notice is told of a process that ended on its own, or nil.
	notice func(ExitNotice)

	mu     sync.Mutex
	next   int
	byID   map[int]*proc
	closed bool
	// noticing counts the notices in flight, which close waits for
	// (never the processes themselves, which it lets go after stopWait).
	noticing sync.WaitGroup
}

// proc is one started process and what it printed.
type proc struct {
	id      int
	command string
	// call is the start call's call_id, which the exit notice carries;
	// "" when the start had no call on its context.
	call    string
	started time.Time
	p       workspace.Process

	// rec is the start call's context without its cancellation, which
	// keeps the recorder and the call, so the ended record is filed
	// beside the call that started it (agenttool.Background).
	rec context.Context
	// endOnce writes the ended record once, by whichever path the
	// process ends; endReason is what stop or close say ended it, ""
	// for an end of its own.
	endOnce   sync.Once
	endReason string

	// redact says it runs an auto-allowed plan, whose output loses a
	// URL's credentials, as bash's does.
	redact bool

	mu      sync.Mutex
	out     []byte // the last processKeep bytes of its output
	total   int64  // every byte it printed
	read    int64  // what output calls have returned, by total
	done    chan struct{}
	status  int
	waitErr error
	// holds counts the calls waiting on the process's end, start's
	// settle and each wait: an end while one waits is reported by its
	// call's result, not by a notice. stopped is set by stop and close,
	// whose results say the end. finished is set with the status, under
	// mu, so a waiting call can tell an end that came as it gave up.
	holds             int
	stopped, finished bool
	ended             time.Time
}

func (r *proc) Write(b []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.out = append(r.out, b...)
	if len(r.out) > processKeep {
		r.out = slices.Clone(r.out[len(r.out)-processKeep:])
	}
	r.total += int64(len(b))
	return len(b), nil
}

// facts claims a start as bash's calls for its command, and its stamp
// for the arguments; list, output, wait and stop as the call itself, which
// the process rules match by action.
func (p *processes) facts(ctx context.Context, args json.RawMessage) (agenttool.Facts, error) {
	if err := exactKeys(args, "action", "command", "id", "timeout_seconds", "dax_stamp"); err != nil {
		return agenttool.Facts{}, err
	}
	var in ProcessArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return agenttool.Facts{}, err
	}
	if in.Action != "start" {
		return agenttool.Facts{}, nil
	}
	bargs, err := json.Marshal(map[string]string{"command": in.Command})
	if err != nil {
		return agenttool.Facts{}, err
	}
	calls, rewrite, err := bashFacts(ctx, p.an, bargs, true)
	if err != nil {
		return agenttool.Facts{}, err
	}
	// Stages bash's claim gives as the claiming tool's are bash's here,
	// so bash's rules decide the line.
	for i := range calls {
		if calls[i].Tool == "" {
			calls[i].Tool = "bash"
		}
	}
	var stamped struct {
		Stamp string `json:"dax_stamp"`
	}
	if rewrite == nil || json.Unmarshal(rewrite, &stamped) != nil || stamped.Stamp == "" {
		return agenttool.Facts{Calls: calls}, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(args, &m); err != nil {
		return agenttool.Facts{}, err
	}
	s, _ := json.Marshal(stamped.Stamp)
	m["dax_stamp"] = s
	out, err := json.Marshal(m)
	return agenttool.Facts{Calls: calls, Rewrite: out}, err
}

func (p *processes) run(ctx context.Context, in ProcessArgs) (string, error) {
	switch in.Action {
	case "start":
		return p.start(ctx, in)
	case "list":
		return p.list(), nil
	case "output":
		r, err := p.get(in.ID)
		if err != nil {
			return "", err
		}
		return r.report(true), nil
	case "wait":
		r, err := p.get(in.ID)
		if err != nil {
			return "", err
		}
		return r.wait(ctx, in.Timeout)
	case "stop":
		r, err := p.get(in.ID)
		if err != nil {
			return "", err
		}
		r.mu.Lock()
		r.stopped = true
		if r.endReason == "" {
			r.endReason = "stopped"
		}
		r.mu.Unlock()
		r.p.Close()
		select {
		case <-r.done:
		case <-time.After(stopWait):
			// The model stopped it: its row ends here, whatever the
			// workspace says later.
			r.end("stopped")
			return r.report(true) + "\n[stopped, but the workspace did not say it ended]", nil
		}
		return r.report(true), nil
	}
	return "", fmt.Errorf("action %q: want start, list, output, wait or stop", in.Action)
}

func (p *processes) start(ctx context.Context, in ProcessArgs) (string, error) {
	if strings.TrimSpace(in.Command) == "" {
		return "", errors.New("command is required to start a process")
	}
	st, ok := p.f.Workspace().(workspace.Starter)
	if !ok {
		return "", errors.New("this workspace cannot run a process in the background; run the command with bash")
	}
	cmd, plan, err := command(ctx, p.an, BashArgs{Command: in.Command, Stamp: in.Stamp})
	if err != nil {
		return "", err
	}
	p.mu.Lock()
	running := 0
	for _, r := range p.byID {
		if !r.exited() {
			running++
		}
	}
	switch {
	case p.closed:
		p.mu.Unlock()
		return "", errors.New("the session's tools are closed")
	case running >= maxProcesses:
		p.mu.Unlock()
		return "", fmt.Errorf("%d processes are running; stop one first", running)
	}
	p.next++
	r := &proc{id: p.next, command: in.Command, started: time.Now(), done: make(chan struct{}), redact: plan, holds: 1}
	if c, ok := agenttool.CallFrom(ctx); ok {
		r.call = c.ID
	}
	p.byID[r.id] = r
	p.mu.Unlock()

	cmd.Stream = r
	// It outlives the call that started it: it ends with stop, or the
	// tool's close.
	proc, err := st.Start(p.ctx, cmd)
	if err != nil {
		p.mu.Lock()
		delete(p.byID, r.id)
		p.mu.Unlock()
		return "", err
	}
	r.p = proc
	proc.Stdin().Close()
	// The call's row shows it running until the ended record, which the
	// goroutine below writes however it ends.
	r.rec = context.WithoutCancel(ctx)
	// Round 12 (Q4): the started record carries the process's ref, what
	// a later dax needs to end it if this one dies without closing it.
	var ref any
	if pr, ok := processRef(p.f.Workspace(), proc); ok {
		ref = pr
	}
	_ = taskref.Start(ctx, "process", strconv.Itoa(r.id), ref)
	go func() {
		io.Copy(r, proc.Stdout())
		status, err := proc.Wait()
		r.mu.Lock()
		r.status, r.waitErr, r.finished, r.ended = status, err, true, time.Now()
		notify := p.notice != nil && r.holds == 0 && !r.stopped
		if notify {
			// Counted under the lock close takes to set stopped, so
			// close's wait sees it.
			p.noticing.Add(1)
		}
		reason := r.endReason
		r.mu.Unlock()
		if reason == "" {
			reason = exitReason(status, err)
		}
		// Before done, so close's wait for it covers the write.
		r.end(reason)
		close(r.done)
		if notify {
			p.notice(r.exitNotice())
			p.noticing.Done()
		}
	}()
	select {
	case <-r.done:
	case <-time.After(startSettle):
	case <-ctx.Done():
	}
	if r.release() {
		// It ended as the wait gave up, with no notice: say so here.
		<-r.done
	}
	return r.report(true), nil
}

// release ends one call's hold on the process's end, and says whether
// it had ended by then, when the call's result, not a notice, must
// report it.
func (r *proc) release() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.holds--
	return r.finished
}

// wait waits for the process to end, at most secs seconds (waitDefault
// when zero), and reports it as output does. An end it sees is its to
// report, so no notice follows; when the time passes first it says the
// process still runs, and the notice will come.
func (r *proc) wait(ctx context.Context, secs int) (string, error) {
	switch {
	case secs == 0:
		secs = waitDefault
	case secs < 0 || secs > waitMost:
		return "", fmt.Errorf("timeout_seconds %d: want 1 to %d", secs, waitMost)
	}
	r.mu.Lock()
	ended := r.finished
	if !ended {
		r.holds++
	}
	r.mu.Unlock()
	if ended {
		// It ended before this call: its end was the start's, a stop's or
		// a notice's to tell, so this reports what is left unread.
		<-r.done
		return r.report(true), nil
	}
	t := time.NewTimer(time.Duration(secs) * time.Second)
	defer t.Stop()
	select {
	case <-r.done:
	case <-t.C:
	case <-ctx.Done():
	}
	if r.release() {
		<-r.done
		return r.report(true), nil
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return r.report(true) + fmt.Sprintf("\n[still running after %ds; its end comes to you as a message, or wait again]", secs), nil
}

// end writes the process's ended record, once, with reason.
func (r *proc) end(reason string) {
	r.endOnce.Do(func() {
		if r.rec != nil {
			_ = agenttool.BackgroundEnd(r.rec, "process", strconv.Itoa(r.id), reason)
		}
	})
}

// exitReason says how a process ended on its own, for its ended record.
func exitReason(status int, err error) string {
	switch {
	case err != nil:
		return "ended: " + err.Error()
	case status < 0:
		return "killed by signal"
	}
	return "exited " + strconv.Itoa(status)
}

func (p *processes) get(id int) (*proc, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r, ok := p.byID[id]
	if !ok {
		return nil, fmt.Errorf("no process %d; list them with action list", id)
	}
	return r, nil
}

func (p *processes) list() string {
	p.mu.Lock()
	ids := make([]int, 0, len(p.byID))
	for id := range p.byID {
		ids = append(ids, id)
	}
	p.mu.Unlock()
	if len(ids) == 0 {
		return "no processes"
	}
	slices.Sort(ids)
	var b strings.Builder
	for _, id := range ids {
		r, _ := p.get(id)
		fmt.Fprintf(&b, "%s\n", r.line())
	}
	return strings.TrimRight(b.String(), "\n")
}

func (r *proc) exited() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

// line is the process's one-line state.
func (r *proc) line() string {
	state := "running for " + time.Since(r.started).Round(time.Second).String()
	if r.exited() {
		r.mu.Lock()
		state = "exited " + strconv.Itoa(r.status)
		r.mu.Unlock()
	}
	return fmt.Sprintf("[%d] %s: %s", r.id, state, oneLineCommand(r.command))
}

// report is the process's state and the output printed since the last
// report, its last processShow bytes when there is more.
func (r *proc) report(advance bool) string {
	head := r.line()
	r.mu.Lock()
	defer r.mu.Unlock()
	fresh := r.total - r.read
	if fresh > int64(len(r.out)) {
		fresh = int64(len(r.out))
	}
	text := r.out[int64(len(r.out))-fresh:]
	cut := 0
	if len(text) > processShow {
		cut = len(text) - processShow
		text = text[cut:]
	}
	if advance {
		r.read = r.total
	}
	if r.redact {
		text = []byte(redactUserinfo(string(text)))
	}
	var b strings.Builder
	b.WriteString(head)
	switch {
	case cut > 0:
		fmt.Fprintf(&b, "\n[%d bytes of new output left out; the last %d follow]\n", cut, len(text))
	case len(text) > 0:
		b.WriteByte('\n')
	default:
		b.WriteString("\n[no new output]")
	}
	b.Write(text)
	return strings.TrimRight(b.String(), "\n")
}

func oneLineCommand(c string) string {
	c = strings.Join(strings.Fields(c), " ")
	if len(c) > 120 {
		c = c[:120] + "…"
	}
	return c
}

// close stops every process the tool holds, and refuses later starts.
func (p *processes) close() error {
	p.mu.Lock()
	p.closed = true
	all := make([]*proc, 0, len(p.byID))
	for _, r := range p.byID {
		all = append(all, r)
	}
	p.mu.Unlock()
	for _, r := range all {
		if r.p == nil {
			continue
		}
		r.mu.Lock()
		r.stopped = true
		if r.endReason == "" {
			r.endReason = "session closed"
		}
		r.mu.Unlock()
		r.p.Close()
		// Its output drained and its status read, so a list after the
		// close says it ended; a wire that never says so is let go, its
		// record ended here.
		select {
		case <-r.done:
		case <-time.After(stopWait):
			r.end("session closed")
		}
	}
	p.cancel()
	p.noticing.Wait()
	return nil
}

// exitNotice is the process's end as the host is told of it: its
// unread output's tail, marked read.
func (r *proc) exitNotice() ExitNotice {
	r.mu.Lock()
	defer r.mu.Unlock()
	fresh := min(r.total-r.read, int64(len(r.out)))
	text := r.out[int64(len(r.out))-fresh:]
	cut := r.total - r.read - int64(len(text))
	if len(text) > NoticeTail {
		cut += int64(len(text) - NoticeTail)
		text = text[len(text)-NoticeTail:]
	}
	for len(text) > 0 && !utf8.RuneStart(text[0]) {
		text = text[1:]
	}
	r.read = r.total
	tail := string(text)
	if r.redact {
		tail = redactUserinfo(tail)
	}
	return ExitNotice{ID: r.id, Command: r.command, Status: r.status, Err: r.waitErr,
		Duration: r.ended.Sub(r.started), Tail: tail, Cut: cut, Call: r.call}
}
