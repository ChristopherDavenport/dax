package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/box"
	"github.com/ChristopherDavenport/dax/internal/executor"
	"github.com/ChristopherDavenport/dax/internal/render"
	"github.com/ChristopherDavenport/dax/tool"
)

// boxKeepAlive is how often a session behind a box host pings it. A
// box host's session is pinged so a dropped connection is found and
// dialled again, reattaching to a process box, before the box's
// daemon's grace runs out.
const boxKeepAlive = 15 * time.Second

// boxNS is the record namespace a box's finish result is annotated under.
const boxNS = "dax.box"

// maxBoxLine is the most bytes a box host's answer may take. A prepared
// fetch answers with each manifest's diff (up to 100 lines of 8 KiB), and a
// run answers with the download's output (up to 64 KiB) and the files brought
// back, so a MiB is too little for one answer.
const maxBoxLine = 4 << 20

// Executor is `dax execute` running elsewhere, connected: the
// extensions' tools served from a container or another host, where
// their calls run, their facts are read and their stamps are made and
// checked. A session given one (Options.Executor) builds no tool of an
// extension in this process; it decides each call under its own policy
// and sends it there. It is exported so that a program built on dax
// can start its session against a sandbox as dax's command line does
// with --executor. The caller closes it, after the session.
type Executor struct {
	r    *executor.Remote
	view *executorView
	// addr is the hash of the address it was reached by, which the
	// session's header records (headerExecutor); empty when it was not
	// reached by DialExecutor or DialExecutorURL.
	addr string
	// argv and env are the command DialExecutor started the executor with,
	// and its environment, which FinishBox starts the box host with; both
	// are nil for a URL executor.
	argv []string
	env  []string
	// finish makes FinishBox's work happen once; finished and finishErr
	// are its answer, which each later call returns.
	finish    sync.Once
	finished  json.RawMessage
	finishErr error
	tried     atomic.Bool // set once FinishBox has been called
}

// ExecutorOptions say how to start an executor and what to call the
// session to it.
type ExecutorOptions struct {
	// Name and Version are the program's, which the executor is told.
	Name, Version string
	// PassEnv and KeyEnv are Options' own: the command that starts the
	// executor (a docker exec, an ssh) gets this machine's environment
	// with credentials removed, except those PassEnv names, and never
	// KeyEnv's variable, whatever names it, so the model's key never
	// reaches the sandbox.
	PassEnv []string
	KeyEnv  string
	// Secrets name more variables that hold credentials (the
	// extensions' Secrets: extension.SecretsOf). Like KeyEnv's, the
	// command that starts the executor never gets them, whatever names
	// them.
	Secrets []string
	// LauncherEnv names more variables the command that starts the
	// executor is given, credentials included: ssh's SSH_AUTH_SOCK, the
	// token a kubectl credential plugin reads. They are that command's
	// alone; the session's tools and MCP servers run in the executor,
	// with its environment, and never see them. Naming KeyEnv is an
	// error.
	LauncherEnv []string
	// MaxReadBytes is the session's max_read_bytes, Options.MaxReadBytes
	// as the executor's tools are to take it: the most bytes of a file
	// they read, which the executor caps at its own --max-read-bytes.
	// Zero is tool.DefaultMaxRead. The executor's tools are built when
	// it is dialed, so it is given here, not in Options. When the
	// executor caps it lower, or is a dax execute older than the
	// setting and the setting is not the default, dax warns
	// (CaptureWarnings).
	MaxReadBytes int64
	// Box, when set, is what the session asks of a box host (`dax box
	// serve`, which makes the box the tools run in): a profile and its
	// tightenings, as JSON, sent on every connection. Any other
	// executor ignores it.
	Box json.RawMessage
}

// DialExecutor starts the program argv[0] with the arguments argv[1:],
// used exactly and with no shell, which runs `dax execute` where the
// tools are to act ({"docker", "exec", "-i", "box", "dax", "execute",
// "--root", "/work"}), and connects to it over its standard input and
// output. The pipe is the credential: there is no listener and no
// token. What it writes to standard error is cleaned and goes where
// dax warns at the time (CaptureWarnings). A program that is not a dax
// executor (one whose MCP server lacks the facts method or dax's
// capability, or lists tools the capability does not name) is refused
// and stopped.
//
// When the pipe breaks (the program exits, its container restarts),
// the next request starts the program again, as the first was started,
// and goes on over the new pipe if it is the same executor: the same
// workspace, extensions and tools. A call in flight when it broke fails
// and is not sent again; the processes started there (the session's MCP
// servers) end with the old pipe and are not started again. Another
// executor is refused, and every call after fails until dax restarts.
// Either is a warning (CaptureWarnings).
func DialExecutor(ctx context.Context, argv []string, o ExecutorOptions) (*Executor, error) {
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return nil, errors.New("executor: empty command")
	}
	env, err := launcherEnv(os.Environ(), o)
	if err != nil {
		return nil, err
	}
	// Each connection, the first and each one after the last was
	// lost, is the command started anew, with the environment the
	// first was given.
	dial := func(context.Context) (mcp.Transport, error) {
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Env = env
		// Its diagnostics are text from a program in the sandbox; they
		// get the same cleaning as a tool's output, and are held with
		// dax's warnings while a front has the screen.
		cmd.Stderr = render.CleanWriter(warnings{})
		return &mcp.CommandTransport{Command: cmd}, nil
	}
	co := executor.ConnectOptions{Name: o.Name, Version: o.Version, MaxReadBytes: o.MaxReadBytes, Box: o.Box}
	if len(o.Box) > 0 {
		co.KeepAlive = boxKeepAlive
	}
	ex, err := connectExecutor(ctx, dial, co)
	if err != nil {
		return nil, err
	}
	ex.addr = executorCommandID(argv)
	ex.argv, ex.env = slices.Clone(argv), env
	return ex, nil
}

// DialExecutorURL connects to `dax execute --listen` serving at
// endpoint, an http or https URL, over MCP's streamable HTTP transport,
// and refuses what is not a dax executor as DialExecutor does. Nothing
// here starts it, so of o only Name, Version and MaxReadBytes apply. It
// sends no credential: whoever can reach the endpoint can run its
// tools, which is why `dax execute` listens on loopback unless told
// otherwise, and a tunnel (ssh -L) reaches it from elsewhere. The
// client pings it every executor.KeepAlive so an idle session stays
// open. When the connection is lost (the server restarted or closed
// the session, the tunnel dropped), the next request connects again,
// as DialExecutor's does.
func DialExecutorURL(ctx context.Context, endpoint string, o ExecutorOptions) (*Executor, error) {
	dial := func(context.Context) (mcp.Transport, error) { return executor.HTTPTransport(endpoint), nil }
	ex, err := connectExecutor(ctx, dial, executor.ConnectOptions{Name: o.Name, Version: o.Version, KeepAlive: executor.KeepAlive, MaxReadBytes: o.MaxReadBytes, Box: o.Box})
	if err != nil {
		return nil, err
	}
	ex.addr = executorURLID(endpoint)
	return ex, nil
}

// launcherEnv is base, this machine's environment, as the command that
// starts the executor gets it: without credentials but those PassEnv
// and LauncherEnv name, and without KeyEnv's variable or Secrets' even
// if PassEnv names them.
func launcherEnv(base []string, o ExecutorOptions) ([]string, error) {
	if o.KeyEnv != "" && slices.Contains(o.LauncherEnv, o.KeyEnv) {
		return nil, fmt.Errorf("executor: %s holds the model's key, which never reaches the executor; take it out of executor.pass_env", o.KeyEnv)
	}
	for _, n := range o.Secrets {
		if slices.Contains(o.LauncherEnv, n) {
			return nil, fmt.Errorf("executor: %s holds an extension's credential (a peer's token_env), which never reaches the executor; take it out of executor.pass_env", n)
		}
	}
	never := slices.Concat(o.Secrets, []string{o.KeyEnv})
	env := tool.ChildEnv(base, slices.Concat(o.PassEnv, o.LauncherEnv), never...)
	return slices.DeleteFunc(env, func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return name != "" && slices.Contains(never, name)
	}), nil
}

// connectExecutor connects to an executor over what dial makes, and
// again when the connection is lost: a reconnection, and an executor
// refused on one, are dax's warnings.
func connectExecutor(ctx context.Context, dial executor.Dialer, o executor.ConnectOptions) (*Executor, error) {
	o.Warn = func(line string) { fmt.Fprintf(warnings{}, "dax: %s\n", line) }
	r, err := executor.Dial(ctx, dial, o)
	if err != nil {
		return nil, err
	}
	// The view is the project's identity, which the header, dax sessions list,
	// memory, trust and grants go by: the ref, or the project the
	// executor names beside it (a box's name beside its image's
	// digest). The env entry records the descriptor as served.
	d := r.Descriptor()
	if p := r.Project(); p != "" {
		d.Ref = p
	}
	return &Executor{r: r, view: &executorView{d: d, fsys: r.FS(), r: r}}, nil
}

// Server is the name and version the executor gave, its program's.
func (e *Executor) Server() (name, version string) { return e.r.Server() }

// Workspace is the executor's workspace as this machine sees it: its
// root and descriptor, the executor's word for where its tools act,
// and its files, read-only, through the executor, which serves them
// confined to its workspace as its tools' reads are. The session reads
// the project's AGENTS.md and .dax/skills through it, and a program
// reads the project's .dax/config.json through it as dax's command
// line does. It cannot write, remove or run a command; the tools do
// that in the executor. It is a workspace.Starter whose Start starts
// the process in the executor (`dax execute`'s process methods), so
// the session's MCP servers run there, where the tools act; an
// executor that cannot start one (an older dax execute) refuses, and
// nothing starts on this machine in its place.
func (e *Executor) Workspace() workspace.Workspace { return e.view }

// Close ends the calls in flight and the connection, which stops the
// executor's process.
func (e *Executor) Close() error { return e.r.Close() }

// Box is what the box host in front of the executor resolved for the
// session, as JSON ({"profile", "units"}); nil when no box host is.
func (e *Executor) Box() json.RawMessage { return e.r.Box() }

// FinishBox finishes the process box the executor is in, and returns the
// box host's answer, a box Result, as JSON. Finishing a process box
// removes it and, in later parts, brings its branches back. It is done
// once, at dax's exit, before the session closes, so the result can be
// recorded (RecordBox). It returns nil and no error when the executor is
// not in a process box. A lost connection is not made again from here
// on: the session is ending. Only the first call finishes; each later one
// returns the first's answer, so a caller may finish again on every way
// out without finishing twice.
func (e *Executor) FinishBox(ctx context.Context) (json.RawMessage, error) {
	e.finish.Do(func() {
		e.tried.Store(true)
		e.finished, e.finishErr = e.finishBox(ctx)
	})
	return e.finished, e.finishErr
}

// BoxFinishTried reports whether FinishBox has been called.
func (e *Executor) BoxFinishTried() bool { return e.tried.Load() }

func (e *Executor) finishBox(ctx context.Context) (json.RawMessage, error) {
	att := e.r.Attach()
	if att == nil {
		return nil, nil
	}
	e.r.NoRedial()
	if len(e.argv) == 0 {
		return nil, errors.New("box: finishing a box needs the box host's command, which a URL executor does not have")
	}
	cmd := exec.CommandContext(ctx, e.argv[0], e.argv[1:]...)
	cmd.Env = e.env
	cmd.Stderr = render.CleanWriter(warnings{})
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("box: %w", err)
	}
	res, err := finishOver(stdin, stdout, att)
	// The answer is the box's result even when the box host then exits
	// badly, so both come back.
	if werr := cmd.Wait(); werr != nil && err == nil {
		return res, fmt.Errorf("box: the box host: %w", werr)
	}
	return res, err
}

// finishOver writes a box host's finish request for attach to w, reads
// its one answer line from r, and closes w, which ends the box host.
// w stays open until the answer is read: the daemon may take time to
// remove the containers. It returns the answer's result as JSON; an
// answer that is an error, a stream that closed with no answer and a
// line over maxBoxLine are errors.
func finishOver(w io.WriteCloser, r io.Reader, attach json.RawMessage) (json.RawMessage, error) {
	return requestOver(w, r, box.MethodFinish, attach)
}

// requestOver writes a box host's request method, with params, to w, reads
// its one answer line from r, and closes w, which ends the box host. It
// returns the answer's result as JSON; an answer that is an error, a
// stream that closed with no answer and a line over maxBoxLine are errors,
// which name the request (a finish is "finish", any other its method).
func requestOver(w io.WriteCloser, r io.Reader, method string, params json.RawMessage) (json.RawMessage, error) {
	defer w.Close()
	name := requestName(method)
	req, err := json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      int             `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}{"2.0", 1, method, params})
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(append(req, '\n')); err != nil {
		return nil, fmt.Errorf("box: sending the %s request: %w", name, err)
	}
	line, err := readBoxLine(bufio.NewReader(r), name)
	if err != nil {
		return nil, err
	}
	var a struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(line, &a); err != nil {
		return nil, fmt.Errorf("box: the box host's answer to the %s request is not JSON-RPC: %w", name, err)
	}
	if a.Error != nil {
		return nil, fmt.Errorf("box: the %s request failed: %s", name, a.Error.Message)
	}
	if len(a.Result) == 0 {
		return nil, fmt.Errorf("box: the box host's answer to the %s request has no result", name)
	}
	return a.Result, nil
}

// requestName is a box host request's method in its error texts: a finish
// is "finish", and any other request is named by its method.
func requestName(method string) string {
	if method == box.MethodFinish {
		return "finish"
	}
	return method
}

// readBoxLine reads one line from br, without its newline, of at most
// maxBoxLine bytes. A stream that ends with no line is an answer that
// never came; name says which request it was, for the errors.
func readBoxLine(br *bufio.Reader, name string) ([]byte, error) {
	var line []byte
	for {
		part, err := br.ReadSlice('\n')
		line = append(line, part...)
		if len(line) > maxBoxLine {
			return nil, fmt.Errorf("box: the box host's answer to the %s request is over %d bytes", name, maxBoxLine)
		}
		switch {
		case err == nil:
			return bytes.TrimSpace(line), nil
		case errors.Is(err, bufio.ErrBufferFull):
		case errors.Is(err, io.EOF):
			if len(bytes.TrimSpace(line)) == 0 {
				return nil, fmt.Errorf("box: the box host closed without answering the %s request", name)
			}
			return bytes.TrimSpace(line), nil
		default:
			return nil, fmt.Errorf("box: reading the box host's answer to the %s request: %w", name, err)
		}
	}
}

// fetchReady is the error a box request needs cleared before the box host is
// started: the executor's attachment, which exists only for a process box made
// for this dax run, and the box host's command, which a URL executor lacks.
func fetchReady(attach json.RawMessage, argv []string) error {
	if attach == nil {
		return errors.New("box: box_fetch needs a box made for this dax run (a process box)")
	}
	if len(argv) == 0 {
		return errors.New("box: box_fetch needs the box host's command, which a URL executor does not have")
	}
	return nil
}

// boxRequest sends the box host a request method with params for the process
// box the executor is in, and returns the answer's result. Unlike the finish
// it is not once, and it does not stop the redial: a run has many fetches, and
// the executor stays usable after each.
func (e *Executor) boxRequest(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if err := fetchReady(e.r.Attach(), e.argv); err != nil {
		return nil, err
	}
	p, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, e.argv[0], e.argv[1:]...)
	cmd.Env = e.env
	cmd.Stderr = render.CleanWriter(warnings{})
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("box: %w", err)
	}
	res, err := requestOver(stdin, stdout, method, p)
	if werr := cmd.Wait(); werr != nil && err == nil {
		return res, fmt.Errorf("box: the box host: %w", werr)
	}
	return res, err
}

// boxFetchParams is the box and token of the executor's process box, as a
// fetch request's params carry them.
func (e *Executor) boxFetchParams() (box.FetchParams, error) {
	raw := e.r.Attach()
	if err := fetchReady(raw, e.argv); err != nil {
		return box.FetchParams{}, err
	}
	var a box.Attachment
	if err := json.Unmarshal(raw, &a); err != nil {
		return box.FetchParams{}, fmt.Errorf("box: the box's attachment: %w", err)
	}
	return box.FetchParams{Box: a.Box, Token: a.Token}, nil
}

// CanFetch reports whether box_fetch can reach the box the executor is in: a
// process box made for this dax run, with the box host's command.
func (e *Executor) CanFetch() bool { return fetchReady(e.r.Attach(), e.argv) == nil }

// FetchPrepare asks the box host to prepare req for the process box the
// executor is in: it copies the manifests and diffs them, and returns the
// question the person is asked, under the id a run or a drop names.
func (e *Executor) FetchPrepare(ctx context.Context, req box.FetchRequest) (box.FetchPrepared, error) {
	p, err := e.boxFetchParams()
	if err != nil {
		return box.FetchPrepared{}, err
	}
	p.Request = &req
	res, err := e.boxRequest(ctx, box.MethodFetchPrepare, p)
	if err != nil {
		return box.FetchPrepared{}, err
	}
	var out box.FetchPrepared
	if err := json.Unmarshal(res, &out); err != nil {
		return box.FetchPrepared{}, fmt.Errorf("box: the box host's prepared fetch: %w", err)
	}
	return out, nil
}

// FetchRun asks the box host to run the prepared fetch id once: the download,
// then the bring-back and the ingest when every command ran. Its outcome is
// returned whether or not the download failed.
func (e *Executor) FetchRun(ctx context.Context, id string) (box.FetchOutcome, error) {
	p, err := e.boxFetchParams()
	if err != nil {
		return box.FetchOutcome{}, err
	}
	p.ID = id
	res, err := e.boxRequest(ctx, box.MethodFetchRun, p)
	if err != nil {
		return box.FetchOutcome{}, err
	}
	var out box.FetchOutcome
	if err := json.Unmarshal(res, &out); err != nil {
		return box.FetchOutcome{}, fmt.Errorf("box: the box host's fetch outcome: %w", err)
	}
	return out, nil
}

// FetchDrop asks the box host to drop the prepared fetch id, which a run that
// did not happen leaves prepared. A fetch that is gone is no error.
func (e *Executor) FetchDrop(ctx context.Context, id string) error {
	p, err := e.boxFetchParams()
	if err != nil {
		return err
	}
	p.ID = id
	_, err = e.boxRequest(ctx, box.MethodFetchDrop, p)
	return err
}

// RecordBox annotates the session's record with a process box's finish
// result, as FinishBox returns it, under dax.box. A write that fails is
// lost, as a verdict's is.
func (s *Session) RecordBox(ctx context.Context, result json.RawMessage) {
	if s.Kit == nil {
		return
	}
	if rec := s.Kit.Recorder(); rec != nil {
		_, _ = rec.Annotate(ctx, boxNS, result)
	}
}

// String names the executor and where it acts, for a banner.
func (e *Executor) String() string {
	name, version := e.Server()
	// The project's identity: a box by its name, not its image's digest.
	d := e.view.d
	where := d.Kind
	if d.Ref != "" {
		where += " " + d.Ref
	}
	line := fmt.Sprintf("%s %s · %s · %s", name, version, where, d.Root)
	// Behind a box host: the profile it made, and the session's MCP
	// units beside the workspace.
	var info struct {
		Profile  string `json:"profile"`
		Checkout *struct {
			URL  string `json:"url"`
			Ref  string `json:"ref"`
			Head string `json:"head"`
		} `json:"checkout"`
	}
	if raw := e.r.Box(); len(raw) > 0 && json.Unmarshal(raw, &info) == nil && info.Profile != "" {
		line += " · profile " + info.Profile
		if units := boxUnits(raw); len(units) > 0 {
			line += ", units " + strings.Join(units, ", ")
		}
		// A checkout the box host keeps: its repository and the head the
		// session starts on.
		if c := info.Checkout; c != nil && c.URL != "" {
			line += " · checkout " + c.URL
			if c.Ref != "" {
				line += " " + c.Ref
			}
			if len(c.Head) >= 12 {
				line += " at " + c.Head[:12]
			}
		}
	}
	return line
}

// errViewOnly is what the executor's view says to anything that would
// act through it.
var errViewOnly = fmt.Errorf("the tools act in the executor, not through this view: %w", errors.ErrUnsupported)

// executorView is an executor's workspace as the session holds it:
// the root and descriptor it records and tells the model, the files it
// reads through the executor, and processes it starts there; nothing
// else to act with.
type executorView struct {
	d    workspace.Descriptor
	fsys fs.FS
	r    *executor.Remote
}

var (
	_ workspace.Starter        = (*executorView)(nil)
	_ workspace.Connector      = (*executorView)(nil)
	_ workspace.ServerProvider = (*executorView)(nil)
)

func (v *executorView) Root() string                     { return v.d.Root }
func (v *executorView) FS() fs.FS                        { return v.fsys }
func (v *executorView) Env() []string                    { return nil }
func (v *executorView) Descriptor() workspace.Descriptor { return v.d }
func (v *executorView) Close() error                     { return nil }

func (v *executorView) WriteFile(context.Context, string, []byte, fs.FileMode) error {
	return errViewOnly
}

func (v *executorView) Remove(context.Context, string) error { return errViewOnly }

func (v *executorView) Exec(context.Context, workspace.Command) (*workspace.Output, error) {
	return nil, errViewOnly
}

// Start starts cmd in the executor, at its root, with its environment
// and cmd's: an MCP server the user configured or added. An executor
// without the process methods refuses it, as unsupported, with what to
// do; it is never started here instead.
func (v *executorView) Start(ctx context.Context, cmd workspace.Command) (workspace.Process, error) {
	return v.r.Start(ctx, cmd)
}

// Connect opens a stream to port on the executor's loopback, over the
// connection (agentworkspace's Connector), so the session forwards a
// server started where the tools act; an executor without the process
// methods refuses it as unsupported.
func (v *executorView) Connect(ctx context.Context, port int) (workspace.PortConn, error) {
	return v.r.Connect(ctx, port)
}

// Servers lists the MCP servers the executor's workspace offers: a box
// host's units for the session, or none.
func (v *executorView) Servers(ctx context.Context) ([]workspace.Server, error) {
	return v.r.Servers(ctx)
}

// StartServer starts one of them in the executor, or wherever its
// workspace runs it (a unit's container), over the connection.
func (v *executorView) StartServer(ctx context.Context, name string, stderr io.Writer) (workspace.Process, error) {
	return v.r.StartServer(ctx, name, stderr)
}

// keepOpen is an executor the session runs its tools through and does
// not close: the caller's Executor, which reads a model response's
// facts in one request (executor.Batcher).
type keepOpen struct{ *executor.Remote }

func (keepOpen) Close() error { return nil }

// runs refuses an extension with Tools that the executor does not run:
// its tools would be offered nowhere, and a session of a program built
// with it would run without them unsaid.
func (e *Executor) runs(exts []extension.Extension) error {
	served := e.r.Extensions()
	for _, x := range exts {
		if x.Tools != nil && !slices.Contains(served, x.Name) {
			name, version := e.Server()
			return fmt.Errorf("the executor (%s %s) does not run %s", name, version, x.Name)
		}
	}
	return nil
}

// boxUnits names the MCP units in raw, what a box host resolved, for
// the banner; the servers themselves are what the box host offers
// (executorView.Servers).
func boxUnits(raw json.RawMessage) []string {
	var info struct {
		Units []struct {
			Name string `json:"name"`
			Kind string `json:"kind"`
		} `json:"units"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &info) != nil {
		return nil
	}
	var out []string
	for _, u := range info.Units {
		if u.Kind == "mcp" {
			out = append(out, u.Name)
		}
	}
	return out
}

// collidesWithOffered reports whether a server called name would offer
// tools named as the offered server's are, mcp__<offered>__<tool>: name
// is the offered server's, or it and one underscore, whose tools
// mcp__<offered>___<tool> start as its do. An offered server's name has
// no underscore (workspace.ValidServerName), and no configured server's
// has a double one, so no other name does.
func collidesWithOffered(name, offered string) bool {
	return name == offered || name == offered+"_"
}
