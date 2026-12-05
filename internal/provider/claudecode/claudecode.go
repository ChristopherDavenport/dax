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
// sends the new items alone. One that does not (the history was
// compacted, forked or edited, or the instructions or the model
// changed) starts a new CLI session whose first message carries the
// earlier history as plain text. A request that continues a session
// whose process is gone (dax restarted, or the process was stopped to
// make room) resumes it with --resume: what each session has seen is
// kept in a file beside it. See [Model.acquire].
//
// SPIKE: this package is an experiment. It ignores what the CLI offers
// no flag for (max_output_tokens, tool_choice, structured output,
// temperature) and says so nowhere but here.
package claudecode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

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
	return &Model{o: o}, nil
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
}

func statePath(dir, sessionID string) string {
	return filepath.Join(dir, "state", sessionID+".json")
}

// save writes c's state. A session that never answered has none.
func (c *conv) save() {
	if c.stateDir == "" || c.sessionID == "" || !c.announced {
		return
	}
	data, err := json.Marshal(state{SessionID: c.sessionID, Key: c.key, Model: c.model, Resolved: c.resolved, Instr: c.instr, Effort: c.effort, Seen: c.seen, Idle: len(c.pending) == 0 && !c.dead})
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

func (c *conv) close() {
	if c.bridge != nil {
		c.bridge.close()
	}
	if c.p != nil {
		c.p.stop()
		_ = os.RemoveAll(c.p.dir)
	}
	if len(c.pending) > 0 {
		c.dead = true
		c.save()
	}
	c.dead = true
}

// CreateStream answers req from the CLI session that matches it,
// starting one if none does.
func (m *Model) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	items := significant(req.Input)
	c, tail, err := m.acquire(ctx, req, items)
	if err != nil {
		return err
	}
	defer c.busy.Unlock()
	err = c.turn(ctx, req, tail, sink, m.o.Logf)
	c.used = time.Now()
	c.save()
	if c.dead {
		m.drop(c)
	}
	return err
}

// acquire returns the conversation req continues, locked, and the
// items of req it has not seen.
func (m *Model) acquire(ctx context.Context, req openresponses.Request, items []sigItem) (*conv, []sigItem, error) {
	key := session.SessionIDFromContext(ctx)
	instr := hash(req.Instructions)
	effort := effortFlag(req.Reasoning)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, nil, openresponses.ServerError("claudecode_closed", "the claudecode model is closed")
	}
	var stale []*conv
	for _, c := range m.convs {
		if c.key != key || !c.busy.TryLock() {
			continue
		}
		if !c.dead && c.model == req.Model && c.instr == instr && c.p.alive() {
			if tail, ok := c.continues(items); ok {
				if c.effort != effort {
					m.o.Logf("claudecode: effort %q asked of a CLI session started at %q; it keeps its own", effort, c.effort)
				}
				return c, tail, nil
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
	if st, tail := m.resumable(key, req, instr, items); st != nil {
		c := &conv{id: newUUID(), key: key, model: st.Model, instr: instr, effort: st.Effort, seen: st.Seen, pending: map[string]bool{}, sessionID: st.SessionID, resolved: st.Resolved, announced: true, stateDir: m.o.Dir}
		if err := m.launch(c, req, []string{"--resume", st.SessionID}); err == nil {
			m.o.Logf("claudecode: resuming CLI session %s (named by an item in the input: %v)", st.SessionID, pointed(req.Input, st.SessionID))
			c.busy.Lock()
			m.convs = append(m.convs, c)
			return c, tail, nil
		} else {
			m.o.Logf("claudecode: resume %s: %v; starting a new session", st.SessionID, err)
		}
	}

	// A new session. Its first message is the trailing input; anything
	// before that is history the CLI has never seen.
	//
	// SEAM: a request that branches from the middle of a CLI session
	// (a fork, a head moved back) could resume it at that point with
	// --resume and --fork-session, if the CLI can be told where to cut;
	// until then such a request, like one whose history was compacted
	// or edited, replays the history as text.
	split := len(items)
	for split > 0 && items[split-1].kind == kindInput {
		split--
	}
	history, tail := items[:split], items[split:]
	c := &conv{id: newUUID(), key: key, model: req.Model, instr: instr, effort: effort, pending: map[string]bool{}, stateDir: m.o.Dir}
	c.sessionID = newUUID()
	if len(history) > 0 {
		c.preamble = render(history)
		c.seen = fingerprints(history)
		m.o.Logf("claudecode: no live CLI session continues this request; starting one with %d earlier items as text", len(history))
	}
	if err := m.launch(c, req, []string{"--session-id", c.sessionID}); err != nil {
		return nil, nil, openresponses.ServerError("claudecode_start", err.Error())
	}
	c.busy.Lock()
	m.convs = append(m.convs, c)
	return c, tail, nil
}

// launch starts c's bridge and process.
func (m *Model) launch(c *conv, req openresponses.Request, sessionArgs []string) error {
	var cfg []byte
	if len(req.Tools) > 0 {
		b, err := newBridge()
		if err != nil {
			return err
		}
		c.bridge = b
		b.setTools(req.Tools)
		if cfg, err = b.config(); err != nil {
			b.close()
			return err
		}
	}
	args := slices.Clone(sessionArgs)
	if c.model != "" {
		args = append(args, "--model", c.model)
	}
	if c.effort != "" {
		args = append(args, "--effort", c.effort)
	}
	p, err := start(m.o, c.id, args, req.Instructions, cfg)
	if err != nil {
		if c.bridge != nil {
			c.bridge.close()
		}
		return err
	}
	c.p = p
	c.used = time.Now()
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
		if json.Unmarshal(data, st) != nil || st.SessionID != id || !st.Idle || st.Model != req.Model || st.Instr != instr {
			continue
		}
		if st.Key != key && !pointed(req.Input, id) {
			continue
		}
		if len(items) <= len(st.Seen) || !prefix(st.Seen, items) || !allInput(items[len(st.Seen):]) {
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
	return best, items[len(best.Seen):]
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

	if c.bridge != nil && c.bridge.setTools(req.Tools) {
		logf("claudecode: the tool list changed; the bridge told the CLI")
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

	msg  *openresponses.MessageWriter
	fc   *openresponses.FunctionCallWriter
	rs   *openresponses.ReasoningWriter
	sig  strings.Builder
	kind string // the open content block's type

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
		var info struct {
			Status string `json:"status"`
		}
		_ = json.Unmarshal(l.RateLimit, &info)
		if info.Status != "" && info.Status != "allowed" {
			return false, t.em.Item(extension("rate_limit", map[string]any{"rate_limit_info": l.RateLimit}))
		}
	case "stream_event":
		if l.Event != nil {
			return t.event(l.Event)
		}
	case "result":
		if l.IsError {
			return false, resultError(l)
		}
		if l.QueuedTurns > 0 {
			// A message sent with the tools' results starts a turn
			// of its own; its answer belongs to this response.
			return false, nil
		}
		return true, t.finish()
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
		c.resolved = l.Model
	}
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
			return openresponses.ServerError("claudecode_bridge", fmt.Sprintf("the claude CLI did not connect to dax's tool bridge: %s", l.MCPServers))
		}
	}
	if c.announced {
		return nil
	}
	c.announced = true
	if t.em.Response().Model == c.model && c.resolved != "" {
		t.em.Response().Model = c.resolved
	}
	t.logf("claudecode: CLI session %s (claude %s, model %s, login %s, %d tools, memory %s)", c.sessionID, l.Version, l.Model, l.APIKeySource, len(l.Tools), l.MemoryPaths)
	return t.em.Item(extension("session", map[string]any{
		"session_id":          c.sessionID,
		"claude_code_version": l.Version,
		"model":               l.Model,
	}))
}

func (t *turnState) event(e *streamEvent) (bool, error) {
	switch e.Type {
	case "message_start":
		t.stop = ""
		t.start = nil
		if e.Message != nil {
			t.start = e.Message.Usage
		}
	case "content_block_start":
		if e.ContentBlock == nil {
			return false, nil
		}
		t.kind = e.ContentBlock.Type
		var err error
		switch t.kind {
		case "text":
			if t.msg, err = t.em.Message(""); err == nil && e.ContentBlock.Text != "" {
				err = t.msg.Text(e.ContentBlock.Text)
			}
		case "thinking":
			t.sig.Reset()
			if t.rs, err = t.em.Reasoning(); err == nil {
				t.rs.Item().SetIssuer("anthropic")
			}
		case "tool_use":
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
			if t.fc != nil && e.Delta.PartialJSON != "" {
				return false, t.fc.Arguments(e.Delta.PartialJSON)
			}
		case "thinking_delta":
			// The CLI sends the thinking's size, not its text; this
			// is for the day it sends the text.
			if t.rs != nil && e.Delta.Thinking != "" {
				return false, t.rs.Text(e.Delta.Thinking)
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

// finish completes the response and counts its output as seen.
func (t *turnState) finish() error {
	if t.used {
		u := t.total
		t.em.Response().Usage = &u
	}
	t.c.record(t.em.Response().Output)
	if t.stop == "max_tokens" {
		return t.em.Incomplete(openresponses.IncompleteReasonMaxOutputTokens)
	}
	return t.em.Complete()
}

// resultError is the error a result line reports.
func resultError(l *line) error {
	msg := strings.TrimSpace(l.Result)
	if msg == "" {
		msg = l.Subtype
		if l.TerminalReason != "" {
			msg += " (" + l.TerminalReason + ")"
		}
	}
	msg = "claude CLI: " + msg
	if l.APIErrorStatus != nil {
		switch *l.APIErrorStatus {
		case 429:
			return openresponses.TooManyRequests("rate_limit_exceeded", msg)
		case 400, 413:
			if strings.Contains(strings.ToLower(msg), "too long") || strings.Contains(strings.ToLower(msg), "context") {
				return openresponses.ContextLengthExceeded(msg)
			}
			return openresponses.InvalidRequest("claudecode_"+l.Subtype, msg, "")
		}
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
