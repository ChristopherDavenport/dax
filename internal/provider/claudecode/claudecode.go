// Package claudecode is a model that is the user's own Claude Code: an
// openresponses.Streamer that runs the installed `claude` CLI as a
// child process, on whatever login that CLI has, and speaks its
// stream-json interface.
//
// The agent loop above stays in charge. The CLI is started with none of
// its own tools and one MCP server, the bridge, that offers the
// request's tools. When the model calls one, the CLI calls the bridge;
// the bridge holds the call, the response ends with the function call,
// the loop runs the tool under its own policy, and the next request's
// function_call_output releases the held call.
//
// What the loop gives up is the history: the CLI keeps the model's
// context in a session of its own, so a request is not answered from
// its input but from that session, and its input is only compared with
// what the session has seen. A request that continues a live session
// sends the new items alone. A request that continues a session whose
// process is gone (dax restarted, or the process was stopped to make
// room) resumes it with --resume: what each session has seen is kept
// in a file beside it. A history that is the start of a session the CLI
// has, up to the end of a turn (a fork, a head moved back), starts from
// that session cut there. One that continues no session (the history
// was compacted or edited, or the session began under another provider)
// has its earlier history written as a CLI session file, which the CLI
// resumes like its own (synth.go); only if the CLI refuses the file
// does its first message carry the history as plain text. See
// [Model.acquire].
//
// A request's settings are the request's (settings.go): a change of
// the model, the effort, thinking, the output limit, the instructions
// or the answer's schema keeps the CLI session, in the same process or
// a new one, and what the CLI has no setting for (temperature,
// tool_choice other than auto and the like) is refused by name.
//
// Compaction is the loop's: the CLI's own is turned off, and a fold's
// summary request is answered by a session of its own that is closed
// when it has answered.
//
// Much of this rests on behaviour of the CLI that is not documented
// (control requests, the session file's rows, --resume-session-at), so
// each has a fallback and a CLI update can break any of it.
package claudecode

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ChristopherDavenport/agentturn/compact"
	"github.com/ChristopherDavenport/agentturn/session"
	"github.com/ChristopherDavenport/openresponses"
)

// Slug prefixes the items this provider adds to a response: what the
// CLI reported that the loop must not act on.
const Slug = "claudecode."

// Options configures a Model.
type Options struct {
	// Command is the CLI and any leading arguments; empty is "claude"
	// from PATH.
	Command []string
	// Dir is the provider's own directory: cwd, the empty working
	// directory every CLI process runs in (the CLI files its sessions
	// by working directory, so one directory keeps them resumable and
	// in one place); run, each process's system prompt and bridge
	// address; and state, what each CLI session has seen. Empty is a
	// directory under the user's cache directory.
	Dir string
	// SessionsDir is where the CLI keeps the sessions of the working
	// directory Dir/cwd; empty is ~/.claude/projects/<the directory's
	// slug>, where it does.
	SessionsDir string
	// Keep is how long a session file, a state file or a process's
	// files are kept after they were last written; zero is seven days.
	// Nothing is lost with one: a history with no session file is
	// written as a new one.
	Keep time.Duration
	// Scrub names variables the CLI's environment loses, beside the
	// ones that would move it off the user's login.
	Scrub []string
	// Environ is the environment to start from; nil is os.Environ.
	Environ func() []string
	// Logf receives what happened that the user may want to know: a
	// session started, restarted or resumed. Nil discards it.
	Logf func(format string, args ...any)
	// MaxProcesses is how many CLI processes may run at once; the
	// least recently used idle one is stopped, and its session resumed
	// if its conversation comes back. Zero is 6.
	MaxProcesses int
}

// Model is the streamer. It keeps one CLI process for each conversation
// it is asked about: the main run's, each sub-agent's, and any side
// request's.
type Model struct {
	o Options

	mu     sync.Mutex
	convs  []*conv
	closed bool
	// refused is why no further request is answered: the CLI gave the
	// model a tool that is not the session's.
	refused string
	version string // the CLI's, for the session files written
	models  map[string]ModelInfo
}

// ModelInfo is what the CLI reported of a model after a turn on it.
type ModelInfo struct {
	Resolved        string `json:"resolved,omitempty"`
	ContextWindow   int64  `json:"context_window,omitempty"`
	MaxOutputTokens int64  `json:"max_output_tokens,omitempty"`
	// What Describe asked the CLI: the efforts the model takes and
	// whether its thinking can be turned off, when the CLI lists the
	// model (Listed), and the CLI version that said so.
	Efforts     []string `json:"efforts,omitempty"`
	ThinkingOff bool     `json:"thinking_off,omitempty"`
	Listed      bool     `json:"listed,omitempty"`
	Asked       string   `json:"asked,omitempty"`
}

// New returns a model. Nothing is started until the first request.
func New(o Options) (*Model, error) {
	if len(o.Command) == 0 {
		o.Command = []string{"claude"}
	}
	if o.Dir == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			return nil, fmt.Errorf("claudecode: %w", err)
		}
		o.Dir = filepath.Join(cache, "dax", "claudecode")
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	if o.MaxProcesses <= 0 {
		o.MaxProcesses = 6
	}
	if o.SessionsDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("claudecode: %w", err)
		}
		o.SessionsDir = filepath.Join(home, ".claude", "projects", slug(filepath.Join(o.Dir, "cwd")))
	}
	if o.Keep <= 0 {
		o.Keep = 7 * 24 * time.Hour
	}
	m := &Model{o: o, models: map[string]ModelInfo{}}
	if data, err := os.ReadFile(filepath.Join(o.Dir, "models.json")); err == nil {
		_ = json.Unmarshal(data, &m.models)
	}
	m.prune()
	return m, nil
}

// prune removes what was last written longer ago than Options.Keep: the
// CLI's session files for this provider's working directory (its own
// and the ones written here), the state files, and the files of
// processes that did not close. The working directory is this
// provider's alone, so no session of the user's own Claude Code is
// among them.
func (m *Model) prune() {
	cutoff := time.Now().Add(-m.o.Keep)
	for _, d := range []struct {
		dir, suffix string
	}{{m.o.SessionsDir, ".jsonl"}, {filepath.Join(m.o.Dir, "state"), ".json"}, {filepath.Join(m.o.Dir, "run"), ""}} {
		entries, err := os.ReadDir(d.dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			info, err := e.Info()
			if err != nil || !strings.HasSuffix(e.Name(), d.suffix) {
				continue
			}
			if info.ModTime().After(cutoff) && (d.suffix != "" || !orphaned(filepath.Join(d.dir, e.Name()))) {
				continue
			}
			_ = os.RemoveAll(filepath.Join(d.dir, e.Name()))
		}
	}
}

// orphaned reports whether a process's files were left by a dax that is
// gone: killed, or ended with no chance to close. They hold the token
// of a bridge that no longer listens.
func orphaned(dir string) bool {
	data, err := os.ReadFile(filepath.Join(dir, "pid"))
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 || pid == os.Getpid() {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return true
	}
	// Signal 0 asks only whether the process is there.
	return errors.Is(p.Signal(syscall.Signal(0)), os.ErrProcessDone) || errors.Is(p.Signal(syscall.Signal(0)), syscall.ESRCH)
}

// Info is what the CLI last reported of model, by the name a request
// gives it or the name the CLI resolved it to; ok is false for a model
// no turn has run on.
func (m *Model) Info(model string) (ModelInfo, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	info, ok := m.models[model]
	return info, ok
}

// note records what a result line said of the models it used.
func (m *Model) note(asked, resolved string, used map[string]ModelInfo) {
	m.mu.Lock()
	defer m.mu.Unlock()
	changed := false
	for name, info := range used {
		if info.ContextWindow == 0 {
			continue
		}
		for _, key := range []string{name, asked} {
			if key == "" || (key != name && name != resolved) {
				continue
			}
			old := m.models[key]
			if old.Resolved == name && old.ContextWindow == info.ContextWindow && old.MaxOutputTokens == info.MaxOutputTokens {
				continue
			}
			old.Resolved, old.ContextWindow, old.MaxOutputTokens = name, info.ContextWindow, info.MaxOutputTokens
			m.models[key] = old
			changed = true
		}
	}
	if changed {
		m.saveModels()
	}
}

// saveModels writes what is known of the models. The caller holds m.mu.
func (m *Model) saveModels() {
	if data, err := json.Marshal(m.models); err == nil && os.MkdirAll(m.o.Dir, 0o700) == nil {
		_ = os.WriteFile(filepath.Join(m.o.Dir, "models.json"), data, 0o600)
	}
}

// cliVersion is the CLI's version, which it writes on every row of a
// session file: asked of the CLI once.
func (m *Model) cliVersion() string {
	if m.version == "" {
		cmd := exec.Command(m.o.Command[0], append(slices.Clone(m.o.Command[1:]), "--version")...)
		cmd.Env = childEnv(m.o)
		out, _ := cmd.Output()
		if f := strings.Fields(string(out)); len(f) > 0 {
			m.version = f[0]
		} else {
			m.version = "0.0.0"
		}
	}
	return m.version
}

// Close stops every CLI process.
func (m *Model) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	for _, c := range m.convs {
		c.close()
	}
	m.convs = nil
	return nil
}

// conv is one conversation: a CLI process, its bridge, and what its
// session has seen.
type conv struct {
	id     string // directory name
	key    string // the dax session the requests are made for
	model  string
	instr  string // hash of the instructions
	effort string

	busy   sync.Mutex // held for the length of one CreateStream
	p      *proc
	bridge *bridge
	// seen is the fingerprints of the request items the CLI's session
	// accounts for: what it was sent and what it answered.
	seen []string
	// pending is the calls the model made that the loop has not
	// answered; the CLI is mid-turn while there are any.
	pending map[string]bool
	// alt is what the session had seen before the partial output of a
	// turn the caller cancelled: a loop may keep that output in the
	// history it replays, or leave it out, and either continues the
	// session.
	alt []string
	// preamble is earlier history as text, to go before the first
	// message.
	preamble string

	m *Model
	// how is how the session got its history: "" for one that began
	// with the conversation or was resumed, else "file", "file with
	// thinking" or "text". fallbacks is how many ways are left to try
	// if this one fails before the model answers.
	how       string
	fallbacks int
	// sessionFile is the session file written for the session; it is
	// removed with a session that failed or was only a fold's.
	sessionFile string
	// cuts is state.Cuts.
	cuts    map[int]string
	checked bool // the request the CLI recorded was compared with the bridge's tools
	// set is what the process runs with.
	set settings
	// stale says the CLI was seen without one of the session's tools:
	// its process is started again when next it is between turns.
	stale bool
	// limit is the CLI's last word on the subscription's limits.
	limit *rateLimit

	sessionID string // the CLI's session
	resolved  string // the model the CLI says it runs
	announced bool   // the claudecode.session item was emitted
	dead      bool
	used      time.Time
	stateDir  string
}

// state is what a CLI session has seen, kept in a file so that the
// session can be resumed by a process that did not start it. Idle says
// the CLI is between turns: a session stopped while it waited on tool
// results cannot be handed them later.
type state struct {
	SessionID string   `json:"session_id"`
	Key       string   `json:"key"`
	Model     string   `json:"model"`
	Resolved  string   `json:"resolved_model,omitempty"`
	Instr     string   `json:"instructions"`
	Effort    string   `json:"effort,omitempty"`
	Seen      []string `json:"seen"`
	Idle      bool     `json:"idle"`
	// Cuts is where the session can be cut: for a number of items
	// seen, the row of the CLI's session file that ends them, which is
	// the end of a turn of the model's.
	Cuts map[int]string `json:"cuts,omitempty"`
	// Pending is the calls the session waited on when it was last
	// saved. A process that resumes the session cannot answer them:
	// the CLI answers each itself, with a result that says the call
	// was interrupted.
	Pending []string `json:"pending,omitempty"`
	// PendingRow is the row of the CLI's session file that holds the
	// last of those calls. The session is resumed cut there: what the
	// CLI did after its caller went away (a call that failed on a
	// closed bridge, the model's answer to that) is not part of the
	// conversation the loop recorded.
	PendingRow string `json:"pending_row,omitempty"`

	// note is what a loop recorded of calls the session was left
	// waiting on, for the message that resumes it.
	note string
}

func statePath(dir, sessionID string) string {
	return filepath.Join(dir, "state", sessionID+".json")
}

// save writes c's state. A session that never answered has none.
func (c *conv) save() {
	if c.stateDir == "" || c.sessionID == "" || !c.announced {
		return
	}
	data, err := json.Marshal(state{SessionID: c.sessionID, Key: c.key, Model: c.model, Resolved: c.resolved, Instr: c.instr, Effort: c.effort, Seen: c.seen, Idle: len(c.pending) == 0 && !c.dead, Cuts: c.cuts, Pending: slices.Sorted(maps.Keys(c.pending)), PendingRow: c.pendingRow()})
	if err != nil {
		return
	}
	path := statePath(c.stateDir, c.sessionID)
	if os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return
	}
	tmp := path + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, path)
	}
}

// pendingRow is the session file's row of the calls c waits on.
func (c *conv) pendingRow() string {
	if len(c.pending) == 0 || c.p == nil {
		return ""
	}
	row, _ := c.p.row.Load().(string)
	return row
}

func (c *conv) close() {
	if len(c.pending) > 0 {
		// The state says which calls were left, before the process
		// that knows their row is gone.
		c.dead = true
		c.save()
	}
	if c.p != nil {
		if len(c.pending) > 0 {
			// A CLI held on calls is killed, not asked to finish: with
			// the bridge gone its calls would fail and the model
			// would answer that, in a session nobody reads.
			_ = c.p.cmd.Process.Kill()
		}
		c.p.stop()
		_ = os.RemoveAll(c.p.dir)
	}
	if c.bridge != nil {
		c.bridge.close()
	}
	c.dead = true
}

// CreateStream answers req from the CLI session that matches it,
// starting one if none does.
func (m *Model) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	want, err := settingsOf(req)
	if err != nil {
		return err
	}
	items := significant(req.Input)
	for attempt := 0; ; attempt++ {
		c, tail, err := m.acquire(ctx, req, items, attempt, want)
		if err != nil {
			return err
		}
		counted := &countingSink{next: sink}
		err = c.turn(ctx, req, tail, counted, m.o.Logf)
		c.used = time.Now()
		c.save()
		// A session given its history in a way the CLI or the API
		// refused, before anything of a response was sent, is tried
		// again the next way.
		retry := err != nil && counted.n == 0 && ctx.Err() == nil && c.fallbacks > 0 && m.refusal() == ""
		// A fold's summary is one request of a session nothing
		// continues.
		once := compact.IsFold(ctx)
		if retry || once {
			c.dead = true
			if c.sessionID != "" {
				_ = os.Remove(filepath.Join(m.o.SessionsDir, c.sessionID+".jsonl"))
				_ = os.Remove(statePath(m.o.Dir, c.sessionID))
			}
		}
		if c.dead {
			m.drop(c)
		}
		c.busy.Unlock()
		if !retry {
			return err
		}
		m.o.Logf("claudecode: the CLI did not take the history as %s (%v); trying the next way", c.how, err)
	}
}

func (m *Model) refusal() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.refused
}

// countingSink counts the events of a response that reached the
// caller.
type countingSink struct {
	next openresponses.EventSink
	n    int
}

func (s *countingSink) Send(ev openresponses.StreamEvent) error {
	s.n++
	return s.next.Send(ev)
}

// acquire returns the conversation req continues, locked, and the
// items of req it has not seen.
func (m *Model) acquire(ctx context.Context, req openresponses.Request, items []sigItem, attempt int, want settings) (*conv, []sigItem, error) {
	key := session.SessionIDFromContext(ctx)
	instr := want.instr
	effort := want.effort
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, nil, openresponses.ServerError("claudecode_closed", "the claudecode model is closed")
	}
	if m.refused != "" {
		return nil, nil, openresponses.ServerError("claudecode_tools", m.refused)
	}
	// A fold's summary request is a conversation of its own: it
	// continues no session, and the session it summarises is left as
	// it is, waiting calls and all, for the fold may come to nothing.
	fold := compact.IsFold(ctx)
	var stale []*conv
	for _, c := range m.convs {
		if fold || c.key != key || !c.busy.TryLock() {
			continue
		}
		if !c.dead && c.p.alive() {
			if tail, ok := c.continues(items); ok {
				// The session goes on under what this request asks:
				// in the same process where the CLI takes the change,
				// else in a new one on the same session.
				restart, _ := c.adopt(ctx, want, systemPrompt(m.o, req.Instructions))
				restart = restart || (c.stale && len(c.pending) == 0)
				if !restart {
					return c, tail, nil
				}
				if len(c.pending) == 0 {
					if err := m.relaunch(c, req, want); err == nil {
						m.o.Logf("claudecode: the request's settings changed; CLI session %s goes on in a new process", c.sessionID)
						return c, tail, nil
					} else {
						m.o.Logf("claudecode: restarting CLI session %s: %v", c.sessionID, err)
					}
				}
				// A process held on calls cannot be started again
				// without losing them: the history, the calls and
				// their results with it, starts a session of its own.
				c.dead = true
			}
		}
		// A session left waiting on calls that this request does not
		// answer will never be continued.
		if c.dead || !c.p.alive() || len(c.pending) > 0 {
			stale = append(stale, c)
		}
		c.busy.Unlock()
	}
	for _, c := range stale {
		c.close()
		m.convs = slices.DeleteFunc(m.convs, func(o *conv) bool { return o == c })
	}
	m.evict()

	// A session whose process is gone, and which this request
	// continues, is resumed: the CLI has its history on disk.
	if st, tail := m.resumable(key, req, instr, items); st != nil && !fold {
		if st.Cuts == nil {
			st.Cuts = map[int]string{}
		}
		c := &conv{m: m, id: newUUID(), key: key, model: want.model, instr: instr, effort: effort, set: want, seen: st.Seen, cuts: st.Cuts, pending: map[string]bool{}, sessionID: st.SessionID, resolved: st.Resolved, announced: true, stateDir: m.o.Dir}
		if st.Model != want.model {
			c.resolved = ""
		}
		c.preamble = st.note
		resume := []string{"--resume", st.SessionID}
		if !st.Idle && st.PendingRow != "" {
			// Cut at the abandoned calls, as a session of its own.
			c.sessionID, c.announced, c.how = newUUID(), false, "cut of "+st.SessionID
			resume = append(resume, "--resume-session-at", st.PendingRow, "--fork-session", "--session-id", c.sessionID)
		}
		if err := m.launch(c, req, resume); err == nil {
			m.o.Logf("claudecode: resuming CLI session %s (named by an item in the input: %v)", st.SessionID, pointed(req.Input, st.SessionID))
			c.busy.Lock()
			m.convs = append(m.convs, c)
			return c, tail, nil
		} else {
			m.o.Logf("claudecode: resume %s: %v; starting a new session", st.SessionID, err)
		}
	}

	// A new session. Its first message is the trailing input; anything
	// before that is history the CLI has never seen, which it is given
	// as a session file to resume, and failing that as text.
	split := len(items)
	for split > 0 && items[split-1].kind == kindInput {
		split--
	}
	history, tail := items[:split], items[split:]
	if fold {
		key = "" // nothing continues it
	}
	c := &conv{m: m, id: newUUID(), key: key, model: req.Model, instr: instr, effort: effort, set: want, pending: map[string]bool{}, cuts: map[int]string{}, stateDir: m.o.Dir}
	c.sessionID = newUUID()
	sessionArgs := []string{"--session-id", c.sessionID}
	if len(history) > 0 {
		prior := req.Input
		if len(tail) > 0 {
			prior = req.Input[:tail[0].idx]
		}
		ways := []string{"file", "text"}
		if len(thinkable(prior, req.Model)) > 0 {
			ways = []string{"file with thinking", "file", "text"}
		}
		// A history that is the start of a session the CLI has, up to
		// the end of a turn, is that session cut there: the request
		// the CLI then sends begins as the session's own did, so the
		// provider's cache of it is read, where a written file's
		// request is new from its first message.
		donor, at := m.cut(history)
		if donor != nil {
			ways = append([]string{"cut"}, ways...)
		}
		if attempt >= len(ways) {
			attempt = len(ways) - 1
		}
		c.how, c.fallbacks = ways[attempt], len(ways)-1-attempt
		c.seen = fingerprints(history)
		switch c.how {
		case "cut":
			sessionArgs = []string{"--resume", donor.SessionID, "--resume-session-at", at, "--fork-session", "--session-id", c.sessionID}
			for n, row := range donor.Cuts {
				if n <= len(history) {
					c.cuts[n] = row
				}
			}
			c.how = "cut of " + donor.SessionID
		case "text":
			c.preamble = render(history)
		default:
			data, rows := synthesize(prior, synthOptions{sessionID: c.sessionID, cwd: filepath.Join(m.o.Dir, "cwd"), version: m.cliVersion(), model: req.Model, resolved: cmp.Or(m.models[req.Model].Resolved, resolvedIn(prior, req.Model)), thinking: c.how == "file with thinking", now: time.Now()})
			c.sessionFile = filepath.Join(m.o.SessionsDir, c.sessionID+".jsonl")
			err := os.MkdirAll(m.o.SessionsDir, 0o700)
			if err == nil {
				err = os.WriteFile(c.sessionFile, data, 0o600)
			}
			if err != nil || rows == 0 {
				m.o.Logf("claudecode: writing a session file: %v (%d rows); the history goes as text", err, rows)
				c.how, c.fallbacks, c.sessionFile = "text", 0, ""
				c.preamble = render(history)
			} else {
				sessionArgs = []string{"--resume", c.sessionID}
			}
		}
		m.o.Logf("claudecode: no CLI session continues this request; starting one with %d earlier items as %s", len(history), c.how)
	}
	if err := m.launch(c, req, sessionArgs); err != nil {
		return nil, nil, openresponses.ServerError("claudecode_start", err.Error())
	}
	c.busy.Lock()
	m.convs = append(m.convs, c)
	return c, tail, nil
}

// launch starts c's bridge, if its request has tools, and its process.
func (m *Model) launch(c *conv, req openresponses.Request, sessionArgs []string) error {
	var cfg []byte
	if c.set.bridge {
		if c.bridge == nil {
			b, err := newBridge()
			if err != nil {
				return err
			}
			c.bridge = b
		}
		_, _ = c.bridge.setTools(req.Tools)
		var err error
		if cfg, err = c.bridge.config(); err != nil {
			c.bridge.close()
			c.bridge = nil
			return err
		}
	}
	flags, env := c.set.flags()
	p, err := start(m.o, c.id, append(slices.Clone(sessionArgs), flags...), req.Instructions, cfg, env)
	if err != nil {
		if c.bridge != nil {
			c.bridge.close()
			c.bridge = nil
		}
		return err
	}
	c.p = p
	c.used = time.Now()
	return nil
}

// relaunch stops c's process and starts one on the same CLI session
// with what the request asks. The session must not be waiting on
// calls. The bridge stays, so its address and token do.
func (m *Model) relaunch(c *conv, req openresponses.Request, want settings) error {
	if c.p != nil {
		c.p.stop()
		_ = os.RemoveAll(c.p.dir)
	}
	if c.bridge != nil {
		c.bridge.forget()
	}
	c.set, c.model, c.instr, c.effort = want, want.model, want.instr, want.effort
	c.checked, c.stale = false, false
	c.id = newUUID()
	if err := m.launch(c, req, []string{"--resume", c.sessionID}); err != nil {
		c.dead = true
		return err
	}
	return nil
}

// resumable finds the stored session that req continues: one the
// input points at with a claudecode.session item, or one of the same
// dax session, that is idle, was started with the same model and
// instructions, and has seen exactly the input but its trailing
// messages. It returns the longest such, and the tail it has not seen.
func (m *Model) resumable(key string, req openresponses.Request, instr string, items []sigItem) (*state, []sigItem) {
	var ids []string
	for _, it := range req.Input {
		if u, ok := it.(*openresponses.UnknownItem); ok && u.Type == Slug+"session" {
			var p struct {
				SessionID string `json:"session_id"`
			}
			if json.Unmarshal(u.Raw, &p) == nil && p.SessionID != "" {
				ids = append(ids, p.SessionID)
			}
		}
	}
	if key != "" {
		entries, _ := os.ReadDir(filepath.Join(m.o.Dir, "state"))
		for _, e := range entries {
			if id, ok := strings.CutSuffix(e.Name(), ".json"); ok && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	var best *state
	for _, id := range ids {
		if strings.ContainsAny(id, "/\\.") {
			continue
		}
		data, err := os.ReadFile(statePath(m.o.Dir, id))
		if err != nil {
			continue
		}
		st := &state{}
		if json.Unmarshal(data, st) != nil || st.SessionID != id {
			continue
		}
		if st.Key != key && (key != "" || !pointed(req.Input, id)) {
			// Another dax session's: a fork of it is cut from it
			// (see cut), so the two do not write one CLI session.
			continue
		}
		if !st.Idle && !abandoned(st, items) {
			continue
		}
		if len(items) <= len(st.Seen) || !prefix(st.Seen, items) || (st.Idle && !allInput(items[len(st.Seen):])) {
			continue
		}
		if m.running(id) {
			continue
		}
		if best == nil || len(st.Seen) > len(best.Seen) {
			best = st
		}
	}
	if best == nil {
		return nil, nil
	}
	tail := items[len(best.Seen):]
	if !best.Idle {
		// The CLI answers the abandoned calls itself, in its own
		// words. The loop's notes for them are accounted for, and
		// what they say goes with the next message, so that nothing
		// the loop knew of the calls is lost (best.note).
		var note strings.Builder
		for len(tail) > 0 && tail[0].kind == kindOutput {
			out := tail[0].item.(*openresponses.FunctionCallOutput)
			if text := strings.TrimSpace(out.Output.String()); text != "" {
				fmt.Fprintf(&note, "[The call %s did not finish. What was recorded of it: %s]\n", out.CallID, text)
			}
			best.Seen = append(best.Seen, tail[0].fp)
			tail = tail[1:]
		}
		best.note = note.String()
	}
	return best, tail
}

// cut finds a CLI session that history is the start of, up to the end
// of a turn: one that is live, or one whose state is kept. The model
// and the instructions may differ: the new process says its own, and
// the cache is lost only as far as they change the request. It returns the session's state and
// the row to cut it at. The caller holds m.mu.
func (m *Model) cut(history []sigItem) (*state, string) {
	fits := func(st *state) (string, bool) {
		if len(st.Seen) < len(history) || !prefix(st.Seen[:len(history)], history) {
			return "", false
		}
		at, ok := st.Cuts[len(history)]
		if !ok || at == "" {
			return "", false
		}
		if _, err := os.Stat(filepath.Join(m.o.SessionsDir, st.SessionID+".jsonl")); err != nil {
			return "", false
		}
		return at, true
	}
	for _, c := range m.convs {
		// A live session's seen and cuts are its own while it is
		// busy; one in a turn is passed over.
		if !c.busy.TryLock() {
			continue
		}
		st := &state{SessionID: c.sessionID, Model: c.model, Instr: c.instr, Effort: c.effort, Seen: slices.Clone(c.seen), Cuts: maps.Clone(c.cuts)}
		c.busy.Unlock()
		if at, ok := fits(st); ok {
			return st, at
		}
	}
	entries, _ := os.ReadDir(filepath.Join(m.o.Dir, "state"))
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue
		}
		data, err := os.ReadFile(statePath(m.o.Dir, id))
		if err != nil {
			continue
		}
		st := &state{}
		if json.Unmarshal(data, st) != nil || st.SessionID != id {
			continue
		}
		if at, ok := fits(st); ok {
			return st, at
		}
	}
	return nil, ""
}

// abandoned reports whether items continues a session that was left
// waiting on calls (dax exited, or was killed, while it ran them) in a
// way the CLI's own resume serves: the history after what the session
// saw holds no result of those calls that says anything, only what a
// loop writes for a call it never finished, and then input. The CLI
// answers such calls itself when it resumes, saying they were
// interrupted, which is what happened. A real result that was recorded
// but never delivered is not abandoned: that history is written as a
// file, so the model sees the result.
func abandoned(st *state, items []sigItem) bool {
	if len(st.Pending) == 0 || len(items) <= len(st.Seen) || !prefix(st.Seen, items) {
		return false
	}
	input := false
	for _, it := range items[len(st.Seen):] {
		switch it.kind {
		case kindOutput:
			out := it.item.(*openresponses.FunctionCallOutput)
			if input || !slices.Contains(st.Pending, out.CallID) || !unfinished(out.Output.String()) {
				return false
			}
		case kindInput:
			input = true
		default:
			return false
		}
	}
	return input
}

// unfinished reports whether a call's output is a loop's note that the
// call did not finish, not a result.
func unfinished(out string) bool {
	out = strings.ToLower(strings.TrimSpace(out))
	if len(out) > 300 {
		return false
	}
	for _, mark := range []string{"cut off", "interrupted", "aborted", "abandoned", "cancelled", "canceled", "did not finish", "not completed", "no result", "no output"} {
		if strings.Contains(out, mark) {
			return true
		}
	}
	return out == ""
}

// pointed reports whether in holds a claudecode.session item for id.
func pointed(in openresponses.Items, id string) bool {
	for _, it := range in {
		if u, ok := it.(*openresponses.UnknownItem); ok && u.Type == Slug+"session" && strings.Contains(string(u.Raw), `"`+id+`"`) {
			return true
		}
	}
	return false
}

// running reports whether a live process has the CLI session id.
func (m *Model) running(id string) bool {
	for _, c := range m.convs {
		if c.sessionID == id && !c.dead {
			return true
		}
	}
	return false
}

// evict stops the least recently used idle conversations beyond the
// limit; their sessions stay resumable. m.mu is held.
func (m *Model) evict() {
	for len(m.convs) >= m.o.MaxProcesses {
		var lru *conv
		for _, c := range m.convs {
			if len(c.pending) > 0 || (lru != nil && !c.used.Before(lru.used)) {
				continue
			}
			lru = c
		}
		if lru == nil || !lru.busy.TryLock() {
			return
		}
		lru.close()
		lru.busy.Unlock()
		m.convs = slices.DeleteFunc(m.convs, func(o *conv) bool { return o == lru })
	}
}

func (m *Model) drop(c *conv) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c.close()
	m.convs = slices.DeleteFunc(m.convs, func(o *conv) bool { return o == c })
}

func (p *proc) alive() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

// continues reports whether items is what c's session has seen plus
// something it can take next, and returns that tail: the outputs of
// every pending call, then any messages; or, with no call pending, at
// least one message.
func (c *conv) continues(items []sigItem) ([]sigItem, bool) {
	if tail, ok := c.continuesFrom(c.seen, items); ok {
		c.alt = nil
		return tail, true
	}
	if c.alt == nil {
		return nil, false
	}
	tail, ok := c.continuesFrom(c.alt, items)
	if ok {
		c.seen, c.alt = c.alt, nil
	}
	return tail, ok
}

func (c *conv) continuesFrom(seen []string, items []sigItem) ([]sigItem, bool) {
	if len(items) < len(seen) || !prefix(seen, items) {
		return nil, false
	}
	tail := items[len(seen):]
	i := 0
	answered := 0
	for ; i < len(tail) && tail[i].kind == kindOutput; i++ {
		if !c.pending[tail[i].callID] {
			return nil, false
		}
		answered++
	}
	if answered != len(c.pending) || !allInput(tail[i:]) {
		return nil, false
	}
	if len(c.pending) == 0 && len(tail) == 0 {
		return nil, false
	}
	return tail, true
}

// turn delivers tail to the CLI and streams what the model says next,
// up to the tool calls it makes or the end of its turn.
func (c *conv) turn(ctx context.Context, req openresponses.Request, tail []sigItem, sink openresponses.EventSink, logf func(string, ...any)) (err error) {
	before := len(c.seen)
	released := false
	defer func() {
		if err == nil || c.dead {
			return
		}
		// A turn that failed before anything was answered can be
		// asked again of the same session; one that failed after its
		// tool results went in cannot be told apart from one that
		// took them.
		if released || !c.p.alive() {
			c.dead = true
			return
		}
		if c.alt != nil {
			return // cancelled; abort left the session in step
		}
		c.seen = c.seen[:before]
	}()

	if c.bridge != nil {
		// The bridge tells the CLI of a change, and the results that
		// start the model's next request are held back until the CLI
		// has read the new list.
		if changed, mark := c.bridge.setTools(req.Tools); changed {
			read := c.bridge.awaitList(mark, 5*time.Second)
			if read {
				time.Sleep(50 * time.Millisecond) // the CLI's own bookkeeping
			} else {
				c.stale = true
			}
			c.checked = false
			logf("claudecode: the tool list changed; the bridge told the CLI (read again: %v)", read)
		}
	}
	var blocks []map[string]any
	if c.preamble != "" {
		blocks = append(blocks, textBlock(c.preamble))
		c.preamble = ""
	}
	for _, it := range tail {
		switch it.kind {
		case kindOutput:
			out := it.item.(*openresponses.FunctionCallOutput)
			c.bridge.release(out.CallID, out.Output)
			delete(c.pending, out.CallID)
			released = true
		case kindInput:
			blocks = append(blocks, messageBlocks(it.item.(*openresponses.Message))...)
		}
	}
	if len(blocks) > 0 && allText(blocks) && strings.TrimSpace(joinText(blocks)) == "" {
		blocks = nil
	}
	if len(tail) == 0 || (len(blocks) == 0 && !released) {
		// History that ends on the tools' results, or an empty
		// message: the CLI still needs a message to start a turn on.
		blocks = append(blocks, textBlock("Continue."))
	}
	c.seen = append(c.seen, fingerprints(tail)...)
	if len(blocks) > 0 {
		if err := c.p.say(blocks); err != nil {
			return openresponses.ServerError("claudecode_write", "claude CLI: "+err.Error())
		}
	}

	resp := openresponses.NewResponse(req)
	if c.resolved != "" {
		// The request names the CLI's alias; the response names the
		// model that answered.
		resp.Model = c.resolved
	}
	t := &turnState{c: c, em: openresponses.NewEmitter(sink, resp), logf: logf}
	for {
		l, err := c.p.next(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return c.abort(ctx, t)
			}
			return openresponses.ServerError("claudecode_exit", err.Error())
		}
		done, err := t.handle(l)
		if err != nil {
			if ctx.Err() != nil {
				// The sink refused the event because the caller is
				// gone.
				return c.abort(ctx, t)
			}
			return err
		}
		if done {
			return nil
		}
	}
}

// next is the CLI's next line, the error it exited with, or ctx's.
func (p *proc) next(ctx context.Context) (*line, error) {
	// A model that writes without pause must not outrun a cancel.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case l := <-p.lines:
		return l, nil
	default:
	}
	select {
	case l := <-p.lines:
		return l, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.done:
		select {
		case l := <-p.lines:
			return l, nil
		default:
			return nil, p.err
		}
	}
}

// abort stops the CLI's turn because the caller went away, and leaves
// the session usable: the CLI answers every outstanding call itself
// and ends the turn. What was emitted so far counts as seen.
func (c *conv) abort(ctx context.Context, t *turnState) error {
	c.alt = slices.Clone(c.seen)
	c.record(t.em.Response().Output)
	if err := c.p.interrupt(); err != nil {
		c.dead = true
		return ctx.Err()
	}
	deadline := time.After(15 * time.Second)
	for {
		select {
		case l := <-c.p.lines:
			if l.Type != "result" {
				continue
			}
			c.pending = map[string]bool{}
			if c.bridge != nil {
				c.bridge.forget()
			}
			return ctx.Err()
		case <-c.p.done:
			c.dead = true
			return ctx.Err()
		case <-deadline:
			c.dead = true
			return ctx.Err()
		}
	}
}

// record adds a response's output to what the session has seen, and
// its calls to those pending.
func (c *conv) record(out openresponses.Items) {
	for _, it := range significant(out) {
		c.seen = append(c.seen, it.fp)
		if it.kind == kindCall && !c.pending[it.callID] {
			c.pending[it.callID] = true
			if c.bridge != nil {
				c.bridge.expectCall(it.callID, it.item.(*openresponses.FunctionCall).Name)
			}
		}
	}
}

// turnState is one response being made from the CLI's lines.
type turnState struct {
	c    *conv
	em   *openresponses.Emitter
	logf func(string, ...any)

	msg *openresponses.MessageWriter
	// structured is the message a schema's answer is written to.
	structured *openresponses.MessageWriter
	fc         *openresponses.FunctionCallWriter
	rs         *openresponses.ReasoningWriter
	sig        strings.Builder
	kind       string // the open content block's type

	version string // the CLI's, from the init line
	tools   int    // how many tools the init line listed

	start *usage // the open message's, from message_start
	stop  string
	calls int
	total openresponses.Usage
	used  bool
}

// handle takes one line and reports whether the response is complete.
func (t *turnState) handle(l *line) (bool, error) {
	if l.ParentToolUseID != nil && *l.ParentToolUseID != "" {
		return false, nil // a sub-agent's; the CLI has none here
	}
	switch l.Type {
	case "system":
		switch l.Subtype {
		case "init":
			return false, t.init(l)
		case "compact_boundary":
			// The CLI summarised its own context: the model no
			// longer sees what the record above this item holds.
			return false, t.em.Item(extension("compact_boundary", map[string]any{"metadata": l.Compact}))
		}
	case "rate_limit_event":
		info := &rateLimit{}
		if json.Unmarshal(l.RateLimit, info) == nil && info.Status != "" {
			t.c.limit = info
		}
		if info.Status != "" && info.Status != "allowed" {
			return false, t.em.Item(extension("rate_limit", map[string]any{"rate_limit_info": l.RateLimit}))
		}
	case "stream_event":
		if l.Event != nil {
			return t.event(l.Event)
		}
	case "result":
		if t.c.m != nil && len(l.ModelUsage) > 0 {
			used := map[string]ModelInfo{}
			for name, u := range l.ModelUsage {
				used[name] = ModelInfo{ContextWindow: u.ContextWindow, MaxOutputTokens: u.MaxOutputTokens}
			}
			t.c.m.note(t.c.model, t.c.resolved, used)
		}
		if l.IsError && l.APIError == "max_output_tokens" {
			// The CLI asked again after the limit cut the answer and
			// gave up; what was said stands, cut short.
			t.stop = "max_tokens"
			t.c.record(t.em.Response().Output)
			return true, t.em.Incomplete(openresponses.IncompleteReasonMaxOutputTokens)
		}
		if l.IsError {
			return false, resultError(l, t.c.limit)
		}
		if t.structured != nil && len(l.Structured) > 0 && t.structured.Item().Text() == "" {
			if err := t.structured.Text(string(l.Structured)); err != nil {
				return false, err
			}
		}
		if l.QueuedTurns > 0 {
			// A message sent with the tools' results starts a turn
			// of its own; its answer belongs to this response.
			return false, nil
		}
		if err := t.finish(); err != nil {
			return false, err
		}
		if c := t.c; c.p != nil && c.cuts != nil && len(c.pending) == 0 {
			// The model's turn is over: the session can be cut here.
			if row, _ := c.p.row.Load().(string); row != "" {
				c.cuts[len(c.seen)] = row
			}
		}
		return true, nil
	}
	// user lines (the CLI's echo of tool results), control responses
	// and anything unknown are not the model's.
	return false, nil
}

func (t *turnState) init(l *line) error {
	c := t.c
	if l.SessionID != "" {
		c.sessionID = l.SessionID
	}
	if l.Model != "" {
		// A turn's init line names the model it runs, which a change
		// of the request's model changes.
		if t.em.Response().Model == c.resolved || t.em.Response().Model == c.model {
			t.em.Response().Model = l.Model
		}
		c.resolved = l.Model
	}
	if l.Version != "" {
		t.version = l.Version
	}
	t.tools = len(l.Tools)
	if l.APIKeySource != "" && l.APIKeySource != "none" {
		t.logf("claudecode: the CLI is not on its own login (apiKeySource %q)", l.APIKeySource)
	}
	if c.bridge != nil {
		ok := false
		for _, s := range l.MCPServers {
			if s.Name == serverName && s.Status == "connected" {
				ok = true
			}
		}
		if !ok {
			return openresponses.ServerError("claudecode_bridge", fmt.Sprintf("the claude CLI did not connect to dax's tool bridge: %v", l.MCPServers))
		}
	}
	// The model is to have the session's tools and no other. This is
	// what the CLI says it offers; what it sent is checked after the
	// first answer (checkRequest).
	if extra := c.extraTools(l.Tools); len(extra) > 0 {
		return c.refuse(fmt.Sprintf("the claude CLI offers the model tools that are not this session's: %s", strings.Join(extra, ", ")))
	}
	if missing := c.missingTools(l.Tools); len(missing) > 0 {
		c.stale = true
		t.logf("claudecode: the claude CLI does not offer the model %s; its process is started again after this turn", strings.Join(missing, ", "))
	}
	return nil
}

// missingTools is the session's tools that offered lacks.
func (c *conv) missingTools(offered []string) []string {
	if c.bridge == nil {
		return nil
	}
	var missing []string
	for _, name := range c.bridge.names() {
		if !slices.Contains(offered, toolPrefix+name) {
			missing = append(missing, name)
		}
	}
	return missing
}

// announce emits the item that names the CLI session, once, when the
// model first answers in it: a session that fails before that leaves
// nothing in the response.
func (t *turnState) announce() error {
	c := t.c
	if c.announced {
		return nil
	}
	c.announced = true
	if t.em.Response().Model == c.model && c.resolved != "" {
		t.em.Response().Model = c.resolved
	}
	how := c.how
	if how == "" {
		how = "new"
	}
	t.logf("claudecode: CLI session %s (claude %s, model %s, %d tools, history: %s)", c.sessionID, t.version, c.resolved, t.tools, how)
	return t.em.Item(extension("session", map[string]any{
		"session_id":          c.sessionID,
		"claude_code_version": t.version,
		"model":               c.resolved,
		"requested_model":     c.model,
		"history":             how,
	}))
}

// extraTools is the names among offered that are not the bridge's.
func (c *conv) extraTools(offered []string) []string {
	var extra []string
	have := map[string]bool{}
	if c.bridge != nil {
		c.bridge.mu.Lock()
		for name := range c.bridge.tools {
			have[toolPrefix+name] = true
		}
		c.bridge.mu.Unlock()
	}
	if c.set.schema != "" {
		have[structuredTool] = true
	}
	for _, name := range offered {
		if !have[name] {
			extra = append(extra, name)
		}
	}
	return extra
}

// refuse ends this session and every later request: the model was, or
// would be, given a tool the loop does not run and its policy never
// sees.
func (c *conv) refuse(msg string) error {
	c.dead = true
	if c.m != nil {
		c.m.mu.Lock()
		c.m.refused = "claudecode: " + msg
		c.m.mu.Unlock()
		c.m.o.Logf("claudecode: REFUSED: %s", msg)
	}
	return openresponses.ServerError("claudecode_tools", "claudecode: "+msg)
}

// checkRequest compares the tools of the last request the CLI recorded
// in its session file with the bridge's, once for each process, after
// its first answer. The init line lists what the CLI offers by name; it
// does not list what the CLI adds to a request beside that (a
// placeholder for deferred tools, a tool the provider runs), and the
// recorded request does.
func (c *conv) checkRequest() error {
	if c.checked || c.m == nil || c.sessionID == "" {
		return nil
	}
	c.checked = true
	f, err := os.Open(filepath.Join(c.m.o.SessionsDir, c.sessionID+".jsonl"))
	if err != nil {
		c.m.o.Logf("claudecode: the CLI's session file is not where expected, so the request it sent was not checked: %v", err)
		return nil
	}
	defer f.Close()
	var sent []string
	found := false
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<28)
	for sc.Scan() {
		if !bytes.Contains(sc.Bytes(), []byte(`"api-request-shape"`)) {
			continue
		}
		var row struct {
			Type  string `json:"type"`
			Shape struct {
				Tools []struct {
					Name string `json:"name"`
				} `json:"tools"`
			} `json:"shape"`
		}
		if json.Unmarshal(sc.Bytes(), &row) != nil || row.Type != "api-request-shape" {
			continue
		}
		found = true
		sent = sent[:0]
		for _, t := range row.Shape.Tools {
			sent = append(sent, t.Name)
		}
	}
	if !found {
		c.m.o.Logf("claudecode: the CLI's session file records no request, so the request it sent was not checked")
		return nil
	}
	if extra := c.extraTools(sent); len(extra) > 0 {
		return c.refuse(fmt.Sprintf("the claude CLI sent the model tools that are not this session's: %s", strings.Join(extra, ", ")))
	}
	if missing := c.missingTools(sent); len(missing) > 0 {
		c.stale = true
		c.m.o.Logf("claudecode: the claude CLI's last request did not offer the model %s; its process is started again when the turn is over", strings.Join(missing, ", "))
	}
	return nil
}

func (t *turnState) event(e *streamEvent) (bool, error) {
	switch e.Type {
	case "message_start":
		t.stop = ""
		t.start = nil
		if e.Message != nil {
			t.start = e.Message.Usage
		}
		return false, t.announce()
	case "content_block_start":
		if e.ContentBlock == nil {
			return false, nil
		}
		t.kind = e.ContentBlock.Type
		var err error
		switch t.kind {
		case "text":
			if t.structured != nil {
				// Whatever the model says beside the structured
				// answer is not the answer.
				t.kind = ""
				break
			}
			if t.msg, err = t.em.Message(""); err == nil && e.ContentBlock.Text != "" {
				err = t.msg.Text(e.ContentBlock.Text)
			}
		case "thinking":
			t.sig.Reset()
			if t.rs, err = t.em.Reasoning(); err == nil {
				t.rs.Item().SetIssuer("anthropic")
			}
		case "tool_use":
			if e.ContentBlock.Name == structuredTool && t.c.set.schema != "" {
				// The CLI's tool for an answer that must match a
				// schema: its input is the answer.
				t.kind = "structured"
				if t.structured == nil {
					t.structured, err = t.em.Message("")
				}
				break
			}
			t.calls++
			t.fc, err = t.em.FunctionCall(e.ContentBlock.ID, strings.TrimPrefix(e.ContentBlock.Name, toolPrefix))
		}
		return false, err
	case "content_block_delta":
		if e.Delta == nil {
			return false, nil
		}
		switch e.Delta.Type {
		case "text_delta":
			if t.msg != nil && e.Delta.Text != "" {
				return false, t.msg.Text(e.Delta.Text)
			}
		case "input_json_delta":
			if t.kind == "structured" && t.structured != nil && e.Delta.PartialJSON != "" {
				return false, t.structured.Text(e.Delta.PartialJSON)
			}
			if t.fc != nil && e.Delta.PartialJSON != "" {
				return false, t.fc.Arguments(e.Delta.PartialJSON)
			}
		case "thinking_delta":
			// The provider's summary of the thinking, which the CLI
			// is asked for (--thinking-display summarized).
			if t.rs != nil && e.Delta.Thinking != "" {
				return false, t.rs.Summary(e.Delta.Thinking)
			}
		case "signature_delta":
			t.sig.WriteString(e.Delta.Signature)
		}
	case "content_block_stop":
		var err error
		switch t.kind {
		case "text":
			if t.msg != nil {
				err = t.msg.Close()
				t.msg = nil
			}
		case "thinking":
			if t.rs != nil {
				t.rs.EncryptedContent(t.sig.String())
				err = t.rs.Close()
				t.rs = nil
			}
		case "tool_use":
			if t.fc != nil {
				if t.fc.Item().Arguments == "" {
					err = t.fc.Arguments("{}")
				}
				if err == nil {
					err = t.fc.Close()
				}
				t.fc = nil
			}
		}
		t.kind = ""
		return false, err
	case "message_delta":
		if e.Delta != nil && e.Delta.StopReason != "" {
			t.stop = e.Delta.StopReason
		}
		t.count(e.Usage)
	case "message_stop":
		if t.stop == "tool_use" && t.calls > 0 {
			return true, t.finish()
		}
		if t.stop == "max_tokens" {
			// The CLI would ask the model to go on, up to three
			// times, so the limit would not hold: it is stopped
			// here, and the response is incomplete.
			return true, t.cutShort()
		}
		// Any other stop ends the CLI's turn, which its result line
		// says; the response ends there.
	}
	return false, nil
}

// count adds one message's tokens: the input side from message_start,
// the output side from message_delta, which repeats the input side on
// the versions that send it.
func (t *turnState) count(end *usage) {
	u := usage{}
	if t.start != nil {
		u = *t.start
	}
	if end != nil {
		u.OutputTokens = end.OutputTokens
		u.OutputDetails = end.OutputDetails
		if end.InputTokens+end.CacheReadTokens+end.CacheCreationTokens > 0 {
			u.InputTokens, u.CacheReadTokens, u.CacheCreationTokens = end.InputTokens, end.CacheReadTokens, end.CacheCreationTokens
		}
	}
	t.start = nil
	t.used = true
	t.total.InputTokens += u.InputTokens + u.CacheReadTokens + u.CacheCreationTokens
	t.total.OutputTokens += u.OutputTokens
	t.total.InputTokensDetails.CachedTokens += u.CacheReadTokens
	if u.OutputDetails != nil {
		t.total.OutputTokensDetails.ReasoningTokens += u.OutputDetails.ThinkingTokens
	}
	if u.CacheCreationTokens > 0 {
		prev, _ := t.total.InputTokensDetails.CacheWriteTokens()
		byTTL, _ := t.total.InputTokensDetails.CacheWriteTokensByTTL()
		split := u.CacheCreation
		if split != nil && split.Ephemeral5m+split.Ephemeral1h == u.CacheCreationTokens && (prev == 0 || byTTL != nil) {
			if byTTL == nil {
				byTTL = map[string]int{}
			}
			if split.Ephemeral5m > 0 {
				byTTL["5m"] += split.Ephemeral5m
			}
			if split.Ephemeral1h > 0 {
				byTTL["1h"] += split.Ephemeral1h
			}
			t.total.InputTokensDetails.SetCacheWriteTokensByTTL(byTTL)
		} else {
			t.total.InputTokensDetails.SetCacheWriteTokens(prev + u.CacheCreationTokens)
		}
	}
	t.total.TotalTokens = t.total.InputTokens + t.total.OutputTokens
}

// cutShort ends a response the output limit cut: the CLI's turn is
// interrupted, as a cancelled one is, and the response is incomplete.
func (t *turnState) cutShort() error {
	c := t.c
	if t.used {
		u := t.total
		t.em.Response().Usage = &u
	}
	c.record(t.em.Response().Output)
	if c.p == nil || c.p.interrupt() != nil {
		c.dead = true
		return t.em.Incomplete(openresponses.IncompleteReasonMaxOutputTokens)
	}
	deadline := time.After(15 * time.Second)
	for done := false; !done; {
		select {
		case l := <-c.p.lines:
			done = l.Type == "result"
		case <-c.p.done:
			c.dead, done = true, true
		case <-deadline:
			c.dead, done = true, true
		}
	}
	c.pending = map[string]bool{}
	if c.bridge != nil {
		c.bridge.forget()
	}
	return t.em.Incomplete(openresponses.IncompleteReasonMaxOutputTokens)
}

// finish completes the response and counts its output as seen.
func (t *turnState) finish() error {
	if t.structured != nil {
		if err := t.structured.Close(); err != nil {
			return err
		}
	}
	if t.used {
		u := t.total
		t.em.Response().Usage = &u
	}
	t.c.record(t.em.Response().Output)
	if err := t.c.checkRequest(); err != nil {
		return err
	}
	if t.stop == "max_tokens" {
		return t.em.Incomplete(openresponses.IncompleteReasonMaxOutputTokens)
	}
	return t.em.Complete()
}

// resultError is the error a result line reports. limit is the CLI's
// last word on the subscription's limits.
func resultError(l *line, limit *rateLimit) error {
	msg := strings.TrimSpace(l.Result)
	if msg == "" {
		msg = l.Subtype
		if l.TerminalReason != "" {
			msg += " (" + l.TerminalReason + ")"
		}
	}
	msg = "claude CLI: " + msg
	low := strings.ToLower(msg)
	status := 0
	if l.APIErrorStatus != nil {
		status = *l.APIErrorStatus
	}
	limited := limit != nil && limit.Status == "rejected"
	switch {
	case status == 429, limited && status == 0,
		strings.Contains(low, "usage limit"), strings.Contains(low, "hit your"), strings.Contains(low, "reached your"), strings.Contains(low, "out of usage"), strings.Contains(low, "rate limited"):
		return limitError(limit, msg, time.Now())
	case status == 400, status == 413:
		if strings.Contains(low, "too long") || strings.Contains(low, "context") {
			return openresponses.ContextLengthExceeded(msg)
		}
		return openresponses.InvalidRequest("claudecode_"+l.Subtype, msg, "")
	case status == 401, status == 403:
		return openresponses.NewError(openresponses.ErrorTypeInvalidRequest, "claudecode_login", msg+"; run `claude` and log in")
	}
	return openresponses.ServerError("claudecode_"+l.Subtype, msg)
}

// extension is an item under this provider's slug.
func extension(name string, members map[string]any) openresponses.Item {
	typ := Slug + name
	members["type"] = typ
	members["id"] = openresponses.NewID("cc")
	members["status"] = "completed"
	raw, err := json.Marshal(members)
	if err != nil {
		raw = nil
	}
	return &openresponses.UnknownItem{Type: typ, ID: members["id"].(string), Status: openresponses.StatusCompleted, Raw: raw}
}

// effortFlag is the request's reasoning effort as --effort takes it,
// empty for none asked.
func effortFlag(r openresponses.ReasoningConfig) string {
	if r.ExtendedEffort() == openresponses.EffortMax {
		return "max"
	}
	switch r.Effort {
	case openresponses.ReasoningEffortNone, openresponses.ReasoningEffortMinimal, openresponses.ReasoningEffortLow:
		return "low"
	case openresponses.ReasoningEffortMedium:
		return "medium"
	case openresponses.ReasoningEffortHigh:
		return "high"
	case openresponses.ReasoningEffortXHigh:
		return "xhigh"
	}
	return ""
}

func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}
