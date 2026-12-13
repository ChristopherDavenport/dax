package box

// This file is a process box's daemon: the owner of the box, which
// outlives the `dax box serve` runs that reach it. The first run starts
// it; its first session makes the box, and each session after relays to
// the same box, with the box's attachment (a token) in its handshake, so a
// dropped connection can reattach. The box is finished by a finish request,
// or when no session has been connected for the grace period. Its state
// directory, <StateRoot>/<box name>/, holds the lock the daemon holds, the
// socket it listens on, the token, its log and, once finished, the result.
// Standard library only.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The files of a process box's state directory.
const (
	lockName   = "lock"
	sockName   = "sock"
	tokenName  = "token"
	logName    = "daemon.log"
	resultName = "result.json"
)

// MethodFinish asks a process box's daemon to finish its box: remove it,
// write its result and end. The daemon answers it; it is not relayed.
const MethodFinish = AdminPrefix + "finish"

// The fetch methods a process box's daemon answers for box_fetch's host:
// prepare a fetch and answer what the person is asked, run a prepared fetch
// once, and drop one. Like the finish, the daemon answers them and they are
// not relayed.
const (
	MethodFetchPrepare = AdminPrefix + "fetch.prepare"
	MethodFetchRun     = AdminPrefix + "fetch.run"
	MethodFetchDrop    = AdminPrefix + "fetch.drop"
)

// DefaultProcessGrace is how long a process box's daemon waits with no
// session connected before it finishes the box, unless the box host
// config's process_grace says otherwise.
const DefaultProcessGrace = 30 * time.Minute

// fetchPrepareLimit and fetchRunLimit bound a fetch's prepare and run, so a
// fetch that hangs cannot hold the box's finish, which waits for it, for
// ever. A run that reaches the limit is cancelled and its containers removed.
const (
	fetchPrepareLimit = 2 * time.Minute
	fetchRunLimit     = 30 * time.Minute
)

// firstWait is how long a connection may take to send its first message.
const firstWait = 30 * time.Second

// boxNameRE is a box's name as NameFor spells it, with the dax- prefix:
// the characters a container name may hold, none of them a path's.
var boxNameRE = regexp.MustCompile(`^dax-[a-z0-9._-]+$`)

// validBoxName reports whether name is a box's name: NameFor's characters,
// and no "..", so it names a state directory and nothing above it.
func validBoxName(name string) bool {
	return boxNameRE.MatchString(name) && !strings.Contains(name, "..")
}

// Attachment names a process box and its reattach token: a handshake's
// attach, which the daemon's answer gains, and a finish request's params.
type Attachment struct {
	Box   string `json:"box"`
	Token string `json:"token"`
}

// FetchParams is a fetch request's params: the box and its token, the
// request a prepare makes (Request), and the prepared fetch a run or a drop
// names (ID).
type FetchParams struct {
	Box     string        `json:"box"`
	Token   string        `json:"token"`
	Request *FetchRequest `json:"request,omitempty"`
	ID      string        `json:"id,omitempty"`
}

// Attachment is the box and token a fetch request names.
func (p FetchParams) Attachment() Attachment { return Attachment{Box: p.Box, Token: p.Token} }

// First is a session's first message as the box host reads it: its id and
// method, the box request its handshake makes (nil for none), and the
// attachment it names, or a finish request's, or a fetch request's. BoxErr is
// set when the box request is not one: the relay refuses that, as it always
// has.
type First struct {
	ID     json.RawMessage
	Method string
	Box    *Request
	BoxErr error
	Attach *Attachment
	Finish *Attachment
	Fetch  *FetchParams
}

// ParseFirst reads line, a session's first message, under the capability
// key. It errors when the line is not JSON-RPC, or its attachment, finish or
// fetch request is not one; the returned First still has its id, so the
// error can be answered.
func ParseFirst(line []byte, key string) (First, error) {
	var m struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(line, &m); err != nil {
		return First{}, fmt.Errorf("box host: the session's first message is not JSON-RPC: %w", err)
	}
	f := First{ID: m.ID, Method: m.Method}
	switch m.Method {
	case MethodFinish:
		var p Attachment
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return f, fmt.Errorf("box host: %s: %w", m.Method, err)
		}
		f.Finish = &p
		return f, nil
	case MethodFetchPrepare, MethodFetchRun, MethodFetchDrop:
		var p FetchParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return f, fmt.Errorf("box host: %s: %w", m.Method, err)
		}
		if m.Method == MethodFetchPrepare && p.Request == nil {
			return f, fmt.Errorf("box host: %s: the request is missing", m.Method)
		}
		if m.Method != MethodFetchPrepare && p.ID == "" {
			return f, fmt.Errorf("box host: %s: the fetch's id is missing", m.Method)
		}
		f.Fetch = &p
		return f, nil
	case "initialize", "server/discover":
	default:
		return f, nil
	}
	var p struct {
		Capabilities *capabilities              `json:"capabilities"`
		Meta         map[string]json.RawMessage `json:"_meta"`
	}
	if len(m.Params) > 0 {
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return f, fmt.Errorf("box host: the session's first message is not JSON-RPC: %w", err)
		}
	}
	caps := p.Capabilities
	if m.Method == "server/discover" {
		caps = nil
		if raw := p.Meta[clientCapabilitiesMeta]; len(raw) > 0 {
			caps = new(capabilities)
			if err := json.Unmarshal(raw, caps); err != nil {
				return f, fmt.Errorf("box host: the session's capabilities: %w", err)
			}
		}
	}
	if caps == nil || len(caps.Experimental[key]) == 0 {
		return f, nil
	}
	raw := caps.Experimental[key]
	var bx struct {
		Box *Request `json:"box"`
	}
	if err := json.Unmarshal(raw, &bx); err != nil {
		f.BoxErr = fmt.Errorf("box host: the session's box request: %w", err)
	} else {
		f.Box = bx.Box
	}
	var at struct {
		Attach *Attachment `json:"attach"`
	}
	if err := json.Unmarshal(raw, &at); err != nil {
		return f, fmt.Errorf("box host: the session's attachment: %w", err)
	}
	f.Attach = at.Attach
	return f, nil
}

// ReadFirstLine reads a session's first message from br, at most
// maxFirstLine bytes, with its newline.
func ReadFirstLine(br *bufio.Reader) ([]byte, error) { return readLine(br, maxFirstLine) }

// Refuse answers the request id with err, as a JSON-RPC error. With no id
// (a notification) it answers nothing.
func Refuse(w io.Writer, id json.RawMessage, err error) { refuse(plainWriter{w}, id, err) }

// writeResult writes the JSON-RPC result res, a JSON object, as the answer to
// request id.
func writeResult(w io.Writer, id json.RawMessage, res []byte) error {
	if len(id) == 0 {
		return nil
	}
	b, err := json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  json.RawMessage `json:"result"`
	}{"2.0", id, res})
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// Result is a finished box's result: what its result.json holds, and what
// its finish request is answered with.
type Result struct {
	Box      string   `json:"box"`
	Finished string   `json:"finished"`
	Removed  bool     `json:"removed"`
	Branches []string `json:"branches"`
	// Brought is the branches the finish brought back, as structured
	// values; Branches says the same as lines, with the lost worktrees.
	Brought []Brought `json:"brought,omitempty"`
	// Discarded is the paths the box wrote outside every repository, which
	// the finish discarded (the first MaxDiscarded); DiscardedTotal counts
	// them all.
	Discarded      []string `json:"discarded,omitempty"`
	DiscardedTotal int      `json:"discarded_total,omitempty"`
	Error          string   `json:"error,omitempty"`
}

// stateRoot is where process boxes' state directories are kept: StateRoot
// when set, else dax's box directory under the user's state directory.
func (c *Client) stateRoot() (string, error) {
	if c.StateRoot != "" {
		return c.StateRoot, nil
	}
	if x := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(x) {
		return filepath.Join(x, "dax", "box"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("box: %w", err)
	}
	return filepath.Join(home, ".local", "state", "dax", "box"), nil
}

// boxDir is box name's state directory, its name checked first.
func (c *Client) boxDir(name string) (string, error) {
	if !validBoxName(name) {
		return "", fmt.Errorf("box host: %q is not a box's name", name)
	}
	root, err := c.stateRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, name), nil
}

// BoxDir is box name's state directory on the box host, for the root
// package to keep a process box's clones and overlays in.
func (c *Client) BoxDir(name string) (string, error) {
	return c.boxDir(name)
}

// sockPath is box name's socket.
func (c *Client) sockPath(name string) (string, error) {
	dir, err := c.boxDir(name)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, sockName), nil
}

// PrepareDaemon makes box name's state directory, mode 0700, and its
// reattach token: 32 random bytes in hex, mode 0600. A box serve makes them
// before it starts the box's daemon.
func (c *Client) PrepareDaemon(name string) error {
	dir, err := c.boxDir(name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("box %s: %w", name, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("box %s: %w", name, err)
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Errorf("box %s: %w", name, err)
	}
	if err := os.WriteFile(filepath.Join(dir, tokenName), []byte(hex.EncodeToString(raw[:])), 0o600); err != nil {
		return fmt.Errorf("box %s: %w", name, err)
	}
	return nil
}

// DaemonLog is the path of box name's daemon log.
func (c *Client) DaemonLog(name string) (string, error) {
	dir, err := c.boxDir(name)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, logName), nil
}

// DaemonLogTail is the last n lines of box name's daemon log, for a box
// serve that could not reach the daemon to say why.
func (c *Client) DaemonLogTail(name string, n int) []string {
	path, err := c.DaemonLog(name)
	if err != nil {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out
}

// WaitDaemon waits, up to within, for box name's daemon to accept on its
// socket. Its probe connections send nothing and close, which the daemon
// takes for no session.
func (c *Client) WaitDaemon(ctx context.Context, name string, within time.Duration) error {
	sock, err := c.sockPath(name)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(within)
	for {
		conn, err := net.Dial("unix", sock)
		if err == nil {
			conn.Close()
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("its socket did not accept within %s: %w", within, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// Connect dials box name's daemon, sends it line, a session's first message,
// and pipes in to it and its answers to out, until either side closes.
func (c *Client) Connect(name string, line []byte, in *bufio.Reader, out io.Writer) error {
	sock, err := c.sockPath(name)
	if err != nil {
		return err
	}
	conn, err := net.Dial("unix", sock)
	if err != nil {
		return fmt.Errorf("box host: box %s's daemon: %w", name, err)
	}
	return pipe(conn, line, in, out)
}

// pipe sends line to conn, then passes in to it and its answers to out,
// until conn closes. When in ends, conn's write side is closed, so the
// daemon ends the session and the box stays.
func pipe(conn net.Conn, line []byte, in io.Reader, out io.Writer) error {
	defer conn.Close()
	if _, err := conn.Write(line); err != nil {
		return fmt.Errorf("box host: the box's daemon: %w", err)
	}
	go func() {
		io.Copy(conn, in)
		if uc, ok := conn.(*net.UnixConn); ok {
			uc.CloseWrite()
		}
	}()
	_, err := io.Copy(out, conn)
	return err
}

// Reattach answers a first message that names a process box's daemon: an
// attachment, a finish request or a fetch request. With the daemon there, the
// message goes to it. With none, a finish is answered with the box's result
// when one was written, and anything else is refused, saying the box was
// finished (and when) or is gone. A fetch is never answered with the result:
// the box is finished, and the fetch is refused as any other request would be.
func (c *Client) Reattach(first First, line []byte, in *bufio.Reader, out io.Writer) error {
	var a *Attachment
	finish := false
	switch {
	case first.Finish != nil:
		a, finish = first.Finish, true
	case first.Fetch != nil:
		fa := first.Fetch.Attachment()
		a = &fa
	default:
		a = first.Attach
	}
	if a == nil {
		return errors.New("box host: the session names no box")
	}
	dir, err := c.boxDir(a.Box)
	if err != nil {
		Refuse(out, first.ID, err)
		return err
	}
	if conn, err := net.Dial("unix", filepath.Join(dir, sockName)); err == nil {
		return pipe(conn, line, in, out)
	}
	res, err := os.ReadFile(filepath.Join(dir, resultName))
	switch {
	case err == nil && finish:
		return writeResult(out, first.ID, res)
	case err == nil:
		err = fmt.Errorf("box host: box %s was finished (%s); start dax again for a new box", a.Box, finishedAt(res))
	default:
		err = fmt.Errorf("box host: box %s is gone", a.Box)
	}
	Refuse(out, first.ID, err)
	return err
}

// finishedAt is when a result says its box was finished.
func finishedAt(res []byte) string {
	var r Result
	if json.Unmarshal(res, &r) != nil || r.Finished == "" {
		return "when unknown"
	}
	return r.Finished
}

// maxAnswerLine bounds the one answer a finish request is read back with.
const maxAnswerLine = 1 << 20

// FinishDaemon asks box name's process daemon to finish the box: its
// daemon removes the box and writes its result, rather than the box being
// pulled from under a daemon that is alive. `dax box down` uses it for a
// process box. live is false when there is no daemon to ask (no state
// directory, no token, or a socket nobody accepts on), and then err is nil
// and the caller removes the box itself. Once a daemon is asked, live is
// true, and err is its refusal or a failure of the exchange. ctx's deadline
// bounds the exchange.
func (c *Client) FinishDaemon(ctx context.Context, name string) (res Result, live bool, err error) {
	dir, err := c.boxDir(name)
	if err != nil {
		return Result{}, false, err
	}
	raw, err := os.ReadFile(filepath.Join(dir, tokenName))
	if errors.Is(err, os.ErrNotExist) {
		return Result{}, false, nil
	}
	if err != nil {
		return Result{}, false, fmt.Errorf("box %s: its token: %w", name, err)
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return Result{}, false, nil
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", filepath.Join(dir, sockName))
	if err != nil {
		if ctx.Err() != nil {
			return Result{}, false, ctx.Err()
		}
		return Result{}, false, nil
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Now()) })
	defer stop()
	req, err := json.Marshal(struct {
		JSONRPC string     `json:"jsonrpc"`
		ID      int        `json:"id"`
		Method  string     `json:"method"`
		Params  Attachment `json:"params"`
	}{"2.0", 1, MethodFinish, Attachment{Box: name, Token: token}})
	if err != nil {
		return Result{}, true, fmt.Errorf("box %s: %w", name, err)
	}
	if _, err := conn.Write(append(req, '\n')); err != nil {
		return Result{}, true, fmt.Errorf("box %s: its daemon: %w", name, err)
	}
	line, err := readLine(bufio.NewReader(conn), maxAnswerLine)
	if err != nil {
		return Result{}, true, fmt.Errorf("box %s: its daemon's answer: %w", name, err)
	}
	var ans struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(line, &ans); err != nil {
		return Result{}, true, fmt.Errorf("box %s: its daemon's answer: %w", name, err)
	}
	if ans.Error != nil {
		return Result{}, true, fmt.Errorf("box %s: its daemon refused the finish: %s", name, ans.Error.Message)
	}
	if len(ans.Result) == 0 || string(ans.Result) == "null" {
		return Result{}, true, fmt.Errorf("box %s: its daemon's answer has no result", name)
	}
	if err := json.Unmarshal(ans.Result, &res); err != nil {
		return Result{}, true, fmt.Errorf("box %s: its daemon's result: %w", name, err)
	}
	return res, true, nil
}

// Daemon is what RunDaemon owns: the process box Name, the capability key
// sessions name it under, the grace a daemon waits with no session before
// it finishes the box, Start, which makes the box on the first session's
// start and starts each session's executor, Log, where the daemon says what
// it does, and Ecosystems, which a fetch runs from.
type Daemon struct {
	Name  string
	Key   string
	Grace time.Duration
	Start Start
	Log   func(string)
	// Ecosystems are the box host config's merged ecosystems, which a fetch
	// runs from. Nil when they did not load, and then every fetch is refused.
	Ecosystems map[string]Ecosystem
}

// RunDaemon is the daemon of process box d.Name. It takes the box's lock,
// listens on its socket and relays each session that connects to the box:
// the first session, which the box serve that started the daemon is, needs
// no token; each later one carries the box's attachment, in its handshake
// or in a finish request. It finishes the box when a finish request comes,
// or when no session has been connected for d.Grace, and then returns.
// Another daemon holding the box's lock is an error.
func (c *Client) RunDaemon(ctx context.Context, d Daemon) error {
	dir, err := c.boxDir(d.Name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("box %s: %w", d.Name, err)
	}
	lock, err := os.OpenFile(filepath.Join(dir, lockName), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("box %s: %w", d.Name, err)
	}
	defer lock.Close()
	if !lockNow(lock) {
		return fmt.Errorf("box %s: another daemon holds its lock", d.Name)
	}
	raw, err := os.ReadFile(filepath.Join(dir, tokenName))
	if err != nil {
		return fmt.Errorf("box %s: its token: %w", d.Name, err)
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return fmt.Errorf("box %s: its token is empty", d.Name)
	}
	sock := filepath.Join(dir, sockName)
	os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return fmt.Errorf("box %s: %w", d.Name, err)
	}
	if err := os.Chmod(sock, 0o600); err != nil {
		ln.Close()
		return fmt.Errorf("box %s: %w", d.Name, err)
	}
	if d.Log == nil {
		d.Log = func(string) {}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	o := &owner{
		c: c, d: d, ctx: ctx, cancel: cancel, dir: dir, token: token, ln: ln,
		conns:    map[net.Conn]bool{},
		expired:  make(chan int),
		finishes: make(chan finishReq, 1),
		stopped:  make(chan struct{}),
	}
	o.mu.Lock()
	o.armLocked()
	o.mu.Unlock()
	go o.accept()
	for {
		select {
		case gen := <-o.expired:
			o.mu.Lock()
			idle := gen == o.gen && len(o.conns) == 0
			o.mu.Unlock()
			if idle {
				o.finish(nil)
				return nil
			}
		case req := <-o.finishes:
			o.finish(&req)
			return nil
		}
	}
}

// lockNow takes f's exclusive lock if nothing holds it, without waiting;
// the lock lasts until f is closed.
func lockNow(f *os.File) bool {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
}

// finishReq is a finish request waiting for the daemon to finish: its id,
// and the connection its answer goes to.
type finishReq struct {
	id   json.RawMessage
	conn net.Conn
}

// owner is a running daemon: its box, its listener, and its sessions.
type owner struct {
	c      *Client
	d      Daemon
	ctx    context.Context
	cancel context.CancelFunc
	dir    string
	token  string
	ln     net.Listener

	mu          sync.Mutex
	conns       map[net.Conn]bool
	gen         int  // bumped by every connection and grace; an expiry of an older one is stale
	accepted    bool // a first message has come: the box serve that started the daemon
	swept       bool // the sweep has started, once the box is made
	finishing   bool
	fetchesLive int // the fetch requests running, which finish says it waits for

	expired  chan int       // a grace period's generation, when it expires
	finishes chan finishReq // a finish request
	stopped  chan struct{}  // closed when the box is finished
	sweeps   sync.WaitGroup // the sweep, which finish waits for
	fetching sync.WaitGroup // the fetch requests running, which finish waits for
}

// log says a line of the daemon's log.
func (o *owner) log(format string, a ...any) { o.d.Log(fmt.Sprintf(format, a...)) }

// timed is the owner's client for a finish, with each phase's time written
// to the daemon log. It is a copy, so the client the daemon was run with is
// not changed.
func (o *owner) timed() *Client {
	c := *o.c
	c.Timing = func(phase string, d time.Duration) {
		o.log("box %s: finish %s took %s", o.d.Name, phase, d.Round(time.Millisecond))
	}
	return &c
}

// armLocked starts the grace period: when it expires with no session
// connected, the daemon finishes. A later call makes an older expiry stale.
// mu held.
func (o *owner) armLocked() {
	o.gen++
	gen := o.gen
	time.AfterFunc(o.d.Grace, func() {
		select {
		case o.expired <- gen:
		case <-o.stopped:
		}
	})
}

// accept takes connections until the listener closes.
func (o *owner) accept() {
	for {
		conn, err := o.ln.Accept()
		if err != nil {
			return
		}
		go o.serve(conn)
	}
}

// serve handles one connection, whose first message decides what it is.
func (o *owner) serve(conn net.Conn) {
	o.mu.Lock()
	if o.finishing {
		o.mu.Unlock()
		conn.Close()
		return
	}
	o.conns[conn] = true
	o.gen++ // a connection cancels the grace period
	o.mu.Unlock()
	defer o.release(conn)
	br := bufio.NewReaderSize(conn, 64<<10)
	conn.SetReadDeadline(time.Now().Add(firstWait))
	line, err := ReadFirstLine(br)
	conn.SetReadDeadline(time.Time{})
	if err != nil {
		return
	}
	first, err := ParseFirst(line, o.d.Key)
	if err != nil {
		Refuse(conn, first.ID, err)
		return
	}
	if first.Finish != nil {
		o.finishRequest(conn, first)
		return
	}
	if first.Fetch != nil {
		o.fetchRequest(conn, first)
		return
	}
	if !o.admit(first) {
		Refuse(conn, first.ID, fmt.Errorf("box host: box %s: the token is not the box's", o.d.Name))
		return
	}
	o.relay(conn, line, br)
}

// release ends a connection; when none is left, the grace period starts.
func (o *owner) release(conn net.Conn) {
	conn.Close()
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.conns, conn)
	if len(o.conns) == 0 && !o.finishing {
		o.armLocked()
	}
}

// admit reports whether a session's first message may use the box: the
// first to send one, the box serve that started the daemon, may; each later
// one must carry the box's attachment.
func (o *owner) admit(first First) bool {
	o.mu.Lock()
	firstSession := !o.accepted
	o.accepted = true
	o.mu.Unlock()
	return firstSession || o.tokenOK(first.Attach)
}

// tokenOK reports whether a names this box and carries its token.
func (o *owner) tokenOK(a *Attachment) bool {
	return a != nil && a.Box == o.d.Name && subtle.ConstantTimeCompare([]byte(a.Token), []byte(o.token)) == 1
}

// finishRequest takes a finish request on conn. Its token must be the
// box's. The finish answers it and closes it, so this waits for that.
func (o *owner) finishRequest(conn net.Conn, first First) {
	if !o.tokenOK(first.Finish) {
		Refuse(conn, first.ID, fmt.Errorf("box host: box %s: the token is not the box's", o.d.Name))
		return
	}
	o.mu.Lock()
	busy := o.finishing
	o.mu.Unlock()
	if busy {
		Refuse(conn, first.ID, fmt.Errorf("box host: box %s is already being finished", o.d.Name))
		return
	}
	select {
	case o.finishes <- finishReq{id: first.ID, conn: conn}:
		<-o.stopped
	default:
		Refuse(conn, first.ID, fmt.Errorf("box host: box %s is already being finished", o.d.Name))
	}
}

// fetchRequest takes a fetch request on conn, prepare, run or drop, and
// answers it. Its token must be the box's, and a box being finished takes no
// fetch; a fetch that runs is one the finish waits for. A run whose download
// or ingest fails after the download is answered with its error, and its
// outcome is lost: the person is told the fetch failed, which is what it did
// to the box's caches.
func (o *owner) fetchRequest(conn net.Conn, first First) {
	a := first.Fetch.Attachment()
	if !o.tokenOK(&a) {
		Refuse(conn, first.ID, fmt.Errorf("box host: box %s: the token is not the box's", o.d.Name))
		return
	}
	o.mu.Lock()
	if o.finishing {
		o.mu.Unlock()
		Refuse(conn, first.ID, fmt.Errorf("box host: box %s is being finished", o.d.Name))
		return
	}
	o.fetching.Add(1)
	o.fetchesLive++
	o.mu.Unlock()
	defer func() {
		o.mu.Lock()
		o.fetchesLive--
		o.mu.Unlock()
		o.fetching.Done()
	}()
	if o.d.Ecosystems == nil {
		Refuse(conn, first.ID, fmt.Errorf("box host: box %s: the box host's ecosystems did not load", o.d.Name))
		return
	}
	// A requester that goes away cancels its fetch: the containers stop, and
	// the fetch's clean-up removes them.
	ctx, cancel := context.WithCancel(o.ctx)
	defer cancel()
	cancelOnClose(conn, cancel)
	res, err := o.runFetch(ctx, first)
	if err != nil {
		Refuse(conn, first.ID, err)
		return
	}
	b, err := json.Marshal(res)
	if err != nil {
		Refuse(conn, first.ID, err)
		return
	}
	writeResult(conn, first.ID, b)
}

// cancelOnClose cancels a fetch request's context once its connection is
// closed by the requester. A fetch request sends nothing after its first
// message, so a read on conn returns only when the requester closes it, or
// the connection fails. The read is left to end with the connection, which
// serve closes once the request is answered.
func cancelOnClose(conn net.Conn, cancel context.CancelFunc) {
	go func() {
		var b [1]byte
		_, _ = conn.Read(b[:])
		cancel()
	}()
}

// runFetch does the fetch request first names, under ctx, and returns its
// answer: the prepared fetch, the outcome of a run, or an empty object for a
// drop. ctx ends with the request's connection, and with the box.
func (o *owner) runFetch(ctx context.Context, first First) (any, error) {
	p := first.Fetch
	switch first.Method {
	case MethodFetchPrepare:
		ctx, cancel := context.WithTimeout(ctx, fetchPrepareLimit)
		defer cancel()
		pr, err := o.c.PrepareFetch(ctx, o.dir, o.d.Ecosystems, *p.Request)
		if err != nil {
			o.log("box %s: fetch %s failed: %v", o.d.Name, p.Request.Ecosystem, err)
			return nil, err
		}
		o.log("box %s: fetch %s prepared %s", o.d.Name, pr.Ecosystem, pr.ID)
		return pr, nil
	case MethodFetchRun:
		start := time.Now()
		ctx, cancel := context.WithTimeout(ctx, fetchRunLimit)
		defer cancel()
		out, err := o.c.RunPreparedFetch(ctx, o.dir, o.d.Ecosystems, p.ID)
		if err != nil {
			o.log("box %s: fetch %s failed: %v", o.d.Name, p.ID, err)
			return nil, err
		}
		o.log("box %s: fetch %s ran in %s", o.d.Name, p.ID, time.Since(start).Round(time.Millisecond))
		return out, nil
	default:
		if err := DropFetch(o.dir, p.ID); err != nil {
			return nil, err
		}
		return struct{}{}, nil
	}
}

// relay runs the session on conn through the box until the session ends.
// The box's start attaches the box's attachment to the handshake's answer,
// and starts the sweep once the box is made.
func (o *owner) relay(conn net.Conn, line []byte, br *bufio.Reader) {
	start := func(ctx context.Context, r Request) (Hosted, error) {
		h, err := o.d.Start(ctx, r)
		if err != nil {
			return h, err
		}
		h.Attach = Attachment{Box: o.d.Name, Token: o.token}
		o.mu.Lock()
		if !o.swept && !o.finishing {
			o.swept = true
			o.sweeps.Add(1)
			go o.sweep()
		}
		o.mu.Unlock()
		return h, nil
	}
	if err := Relay(o.ctx, io.MultiReader(bytes.NewReader(line), br), conn, o.d.Key, start); err != nil {
		o.log("box %s: a session ended: %v", o.d.Name, err)
	}
}

// finish finishes the box: it stops accepting, removes the box with its
// units, sidecars and networks, writes the result, answers the finish
// request (req, or the one waiting), and cuts the sessions still connected.
func (o *owner) finish(req *finishReq) {
	o.mu.Lock()
	o.finishing = true
	o.gen++
	o.mu.Unlock()
	select {
	case r := <-o.finishes:
		if req == nil {
			req = &r
		}
	default:
	}
	o.ln.Close()
	os.Remove(filepath.Join(o.dir, sockName))
	// A fetch that runs ends before the box is removed: it works in the box's
	// clones and containers, which FinishClones takes away.
	o.mu.Lock()
	waiting := o.fetchesLive > 0
	o.mu.Unlock()
	if waiting {
		o.log("box %s: waiting for a fetch to end", o.d.Name)
	}
	o.fetching.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	fin, err := o.timed().FinishClones(ctx, o.d.Name, o.dir, true)
	cancel()
	branches := fin.Branches
	if branches == nil {
		branches = []string{}
	}
	// A failure after the box's removal (branch-back, its fetches, the
	// clean-up) leaves the box removed: the error says what is kept.
	var after afterRemoveError
	removed := err == nil || errors.Is(err, ErrNoBox) || errors.As(err, &after)
	res := Result{Box: o.d.Name, Finished: time.Now().UTC().Format(time.RFC3339), Removed: removed, Branches: branches,
		Brought: fin.Brought, Discarded: fin.Discarded, DiscardedTotal: fin.DiscardedTotal}
	if err != nil && !errors.Is(err, ErrNoBox) {
		res.Error = err.Error()
	}
	b, merr := json.Marshal(res)
	if merr != nil {
		b = []byte(`{"box":"` + o.d.Name + `","removed":false}`)
	}
	if werr := writeFileAtomic(filepath.Join(o.dir, resultName), b); werr != nil {
		o.log("box %s: its result is not written: %v", o.d.Name, werr)
	}
	if res.Removed {
		o.log("box %s removed", o.d.Name)
	} else {
		o.log("box %s not removed: %s", o.d.Name, res.Error)
	}
	if req != nil {
		writeResult(req.conn, req.id, b)
		req.conn.Close()
	}
	o.cancel()
	o.mu.Lock()
	for conn := range o.conns {
		conn.Close()
	}
	o.mu.Unlock()
	o.sweeps.Wait()
	close(o.stopped)
}

// sweep finishes what dead daemons left in the state root: each other state
// directory whose lock is free is a daemon that is gone. Its box is removed;
// its directory goes, except its result, which stays alone so a late
// reattach is told what happened. A directory whose box cannot be removed
// stays for the next sweep. A held lock is a live daemon's, untouched.
func (o *owner) sweep() {
	defer o.sweeps.Done()
	root := filepath.Dir(o.dir)
	entries, err := os.ReadDir(root)
	if err != nil {
		o.log("sweep: %v", err)
		return
	}
	own := filepath.Base(o.dir)
	for _, e := range entries {
		if !e.IsDir() || e.Name() == own || !validBoxName(e.Name()) {
			continue
		}
		o.sweepOne(filepath.Join(root, e.Name()))
	}
}

// sweepOne sweeps the state directory dir, as sweep describes.
func (o *owner) sweepOne(dir string) {
	name := filepath.Base(dir)
	lock, err := os.OpenFile(filepath.Join(dir, lockName), os.O_RDWR, 0)
	if err != nil {
		return
	}
	defer lock.Close()
	if !lockNow(lock) {
		return
	}
	// The directory stays when the finish fails, so the next sweep runs it
	// again; the clones and the manifest are in it until the finish succeeds.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	fin, err := o.timed().FinishClones(ctx, name, dir, false)
	cancel()
	for _, b := range fin.Branches {
		o.log("sweep %s: %s", name, b)
	}
	if err != nil && !errors.Is(err, ErrNoBox) {
		o.log("sweep %s: its finish failed, so its directory stays for the next sweep: %v", name, err)
		return
	}
	if _, err := os.Stat(filepath.Join(dir, resultName)); err == nil {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if e.Name() != resultName {
				os.RemoveAll(filepath.Join(dir, e.Name()))
			}
		}
	} else {
		os.RemoveAll(dir)
	}
	o.log("sweep %s: its daemon is gone; its box is removed", name)
}

// writeFileAtomic writes data to path through a file beside it, renamed
// over path: a reader sees the old file or the new one. Its mode is 0600.
func writeFileAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(data)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp, path)
	}
	if werr != nil {
		os.Remove(tmp)
	}
	return werr
}
