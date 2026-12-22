package agent

import (
	"context"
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

	"github.com/ChristopherDavenport/agenttool"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/render"
	"github.com/ChristopherDavenport/dax/tool"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/handshake"
)

// ConnectExecutor is an executor over t, a transport already made: a
// program that serves its executor in process (a workspace-mcp box.Server)
// connects over one end of mcp.NewInMemoryTransports and serves the other.
// o is as DialExecutor takes it, except that PassEnv, KeyEnv, Secrets and
// LauncherEnv start nothing here and are not used. The transport is used
// once: when its connection is lost, the next request fails, as one to an
// executor that is gone does, and it is not dialed again. The caller
// closes the executor, after the session.
func ConnectExecutor(ctx context.Context, t mcp.Transport, o ExecutorOptions) (*Executor, error) {
	if err := checkHide(o.Hide); err != nil {
		return nil, err
	}
	ex, err := connectExecutor(ctx, dialOnce(t), connect.ConnectOptions{Name: o.Name, Version: o.Version, MaxReadBytes: o.MaxReadBytes, Sets: o.Sets})
	if err != nil {
		return nil, err
	}
	ex.hide, ex.trustPlace = o.Hide, o.TrustPlace
	ex.view.failure = o.ServerFailure
	// Its transport is dialed once: a connection lost is lost for good.
	ex.permanent = true
	return ex, nil
}

// dialOnce is a Dialer of t, once: a redial after t is lost fails, as one
// to an executor that is gone does.
func dialOnce(t mcp.Transport) connect.Dialer {
	var used atomic.Bool
	return func(context.Context) (mcp.Transport, error) {
		if used.Swap(true) {
			return nil, errors.New("the executor is gone, and its transport is not dialed again")
		}
		return t, nil
	}
}

// checkHide refuses an empty set ID in hide: no set has one, so it would
// hide nothing, and say so nowhere.
func checkHide(hide []string) error {
	for _, h := range hide {
		if h == "" {
			return errors.New("executor: an empty set ID cannot be hidden")
		}
	}
	return nil
}

// Executor is `dax execute` running elsewhere, connected: the
// extensions' tools served from a container or another host, where
// their calls run, their facts are read and their stamps are made and
// checked. A session given one (Options.Executor) builds no tool of an
// extension in this process; it decides each call under its own policy
// and sends it there. It is exported so that a program built on dax
// can start its session against a sandbox as dax's command line does
// with --executor. The caller closes it, after the session.
type Executor struct {
	// permanent says a connection lost is not made again (ConnectExecutor's
	// one transport), which the notice to the model says.
	permanent bool
	r         *connect.Remote
	view      *executorView
	// addr is the hash of the address it was reached by, which the
	// session's header records (headerExecutor); empty when it was not
	// reached by DialExecutor or DialExecutorURL.
	addr string
	// hide are ExecutorOptions.Hide, the sets the session keeps out of
	// its tools; trustPlace is ExecutorOptions.TrustPlace, set only by
	// ConnectExecutor.
	hide       []string
	trustPlace bool
	// placeMode is what SetPlaceMode said.
	placeMode workspace.MakeMode
	// noted are the sets whose version mismatch unbound has already said, so a
	// session opened over this executor again (each A2A conversation) is not told twice.
	noted sync.Map
}

// SetPlaceMode says the mode the maker made the box place in, clone or rw,
// which a program that serves the place in process (TrustPlace) knows once it
// is made and no statement says. box.confine claims the workspace's tools of
// such a place only when it is clone: unset, or any other, claims none. It is
// called before the session is built.
func (e *Executor) SetPlaceMode(mode workspace.MakeMode) { e.placeMode = mode }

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
	// LanguageServers are the ecosystems whose language servers the server
	// over ssh may start (workspace-mcp's --language-servers), with
	// LanguageServersMax the most that run at once (0: its default). Only
	// DialSSH applies them; the other dialers' servers are started with
	// their own flags. A remote program that cannot serve them is an error of
	// the dial.
	LanguageServers    []string
	LanguageServersMax int
	// EcosystemChecks are the ecosystems whose checks the server over ssh
	// derives from the projects in its directory (workspace-mcp's
	// --ecosystem-checks: names, or all); none passes nothing. Only DialSSH
	// applies them. The remote's serve runs a derived check in place, and a
	// derived check whose program is not found on the remote's PATH is not
	// offered (workspace-mcp's check.resolvePrograms), its statement saying
	// `ecosystem checks: "go-test" is not offered: "go" was not found on this
	// machine's PATH`. A remote
	// program that cannot derive checks is an error of the dial.
	EcosystemChecks []string
	// Hide names sets whose tools the session keeps out of the model's
	// tools: the model never sees or calls them, and Executor.Call still
	// reaches them. A set an extension claims is refused by New; an
	// empty ID is refused here.
	Hide []string
	// Sets are the IDs of the harness sets the session asks the executor for
	// (workspace-mcp's handshake.Asked.Sets): a set marked for the harness is
	// served only to a session that names it. Only ConnectExecutor, the box
	// server this program runs, honours it; a set asked for belongs in Hide, so
	// that no model is shown it.
	Sets []string
	// TrustPlace says the executor's served place statement is the
	// session's place whole, its made members included, where otherwise
	// the session keeps only its toolchains and ecosystems. It is for an
	// executor the program serves itself in process, whose made part is
	// the maker's, so only ConnectExecutor honours it: DialExecutor and
	// DialExecutorURL refuse it. With no served statement the place is
	// as without it. box.confine reads it too: it judges the box by these
	// statements alone, the server's and each unit's, and the workspace's
	// only for a place said to be a clone (Executor.SetPlaceMode), whose
	// work comes back as git objects, so a program sets it only for a place
	// a maker made.
	TrustPlace bool
	// ServerFailure, when set, is why the executor's MCP server called name
	// last failed to start, nil when it did not, and takes it: the answer of
	// a failed start carries no cause, so a session asks here and says it.
	// Its text is shown to the model and the person, so it holds no secret.
	// With two starts of one server at once, the cause may be the other's.
	// It is for an executor the program serves itself in process, so only
	// ConnectExecutor honours it: DialExecutor and DialExecutorURL refuse it.
	ServerFailure func(name string) error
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
	if err := checkHide(o.Hide); err != nil {
		return nil, err
	}
	if err := checkDialed(o); err != nil {
		return nil, err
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
		cmd.Stderr = render.CleanWriter(warnings{label: "executor"})
		return &mcp.CommandTransport{Command: cmd}, nil
	}
	ex, err := connectExecutor(ctx, dial, connect.ConnectOptions{Name: o.Name, Version: o.Version, MaxReadBytes: o.MaxReadBytes})
	if err != nil {
		return nil, err
	}
	ex.addr = executorCommandID(argv)
	ex.hide, ex.trustPlace = o.Hide, o.TrustPlace
	return ex, nil
}

// DialExecutorURL connects to `dax execute --listen` serving at
// endpoint, an http or https URL, over MCP's streamable HTTP transport,
// and refuses what is not a dax executor as DialExecutor does. Nothing
// here starts it, so of o only Name, Version and MaxReadBytes apply. It
// sends no credential: whoever can reach the endpoint can run its
// tools, which is why `dax execute` listens on loopback unless told
// otherwise, and a tunnel (ssh -L) reaches it from elsewhere. The
// client pings it every connect.KeepAlive so an idle session stays
// open. When the connection is lost (the server restarted or closed
// the session, the tunnel dropped), the next request connects again,
// as DialExecutor's does.
func DialExecutorURL(ctx context.Context, endpoint string, o ExecutorOptions) (*Executor, error) {
	if err := checkHide(o.Hide); err != nil {
		return nil, err
	}
	if err := checkDialed(o); err != nil {
		return nil, err
	}
	dial := func(context.Context) (mcp.Transport, error) { return connect.HTTPTransport(endpoint), nil }
	ex, err := connectExecutor(ctx, dial, connect.ConnectOptions{Name: o.Name, Version: o.Version, KeepAlive: connect.KeepAlive, MaxReadBytes: o.MaxReadBytes})
	if err != nil {
		return nil, err
	}
	ex.addr = executorURLID(endpoint)
	ex.hide, ex.trustPlace = o.Hide, o.TrustPlace
	return ex, nil
}

// checkDialed refuses TrustPlace on an executor a dialer starts or reaches:
// a served place statement is trusted only from a server this program
// serves in process (ConnectExecutor).
func checkDialed(o ExecutorOptions) error {
	if o.TrustPlace {
		return errors.New("executor: TrustPlace is for a server this program serves in process (ConnectExecutor)")
	}
	if o.ServerFailure != nil {
		return errors.New("executor: ServerFailure is for a server this program serves in process (ConnectExecutor)")
	}
	return nil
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

// executorWarning is a line the library warns of, as dax says it. A
// read-ceiling cap names the server's ceiling, which for dax execute is
// its flag, so dax names the flag. A reconnect that reached another
// executor (connect.ErrChanged) cannot be resumed in this session, so
// dax says to restart and resume, in place of the library's "start the
// session again to resume it", which says the same to a person who has
// no session to start. Any other line is said as it is; in particular
// the changed ceiling in a reconnect refusal gets no flag.
func executorWarning(line string) string {
	const restart = "restart dax and resume it (--resume)"
	if strings.Contains(line, "raise the server's read ceiling to") {
		line += " (for dax execute, its read ceiling is --max-read-bytes)"
	}
	if strings.Contains(line, connect.ErrChanged.Error()) {
		const library = "start the session again to resume it"
		if strings.Contains(line, library) {
			line = strings.Replace(line, library, restart, 1)
		} else {
			line += "; " + restart
		}
	}
	return line
}

// connectExecutor connects to an executor over what dial makes, and
// again when the connection is lost: a reconnection, and an executor
// refused on one, are dax's warnings.
func connectExecutor(ctx context.Context, dial connect.Dialer, o connect.ConnectOptions) (*Executor, error) {
	// DialSSH says its own.
	if o.Warn == nil {
		o.Warn = func(line string) {
			fmt.Fprintf(warnings{}, "dax: %s\n", executorWarning(line))
		}
	}
	r, err := connect.Dial(ctx, dial, o)
	if err != nil {
		return nil, err
	}
	// The view is the project's identity, which the header, dax sessions list,
	// memory, trust and grants go by: the ref, or the project the
	// executor names beside it (a box's name beside its image's
	// digest). The env entry records the descriptor as served.
	d := named(r.Descriptor(), r.Project())
	return &Executor{r: r, view: &executorView{d: d, fsys: r.FS(), r: r}}, nil
}

// named is d with project as its ref when project is set: the project is the
// identity beside the image digest a container's ref holds. connectExecutor
// names the served descriptor so, and Adopt names the place's.
func named(d workspace.Descriptor, project string) workspace.Descriptor {
	if project != "" {
		d.Ref = project
	}
	return d
}

// Server is the name and version the executor gave, its program's.
func (e *Executor) Server() (name, version string) { return e.r.Server() }

// Workspace is the executor's workspace as this machine sees it: its
// root and descriptor, the executor's word for where its tools act,
// and its files, read-only, through the executor, which serves them
// confined to its workspace as its tools' reads are. The session reads
// the project's AGENTS.md and .dax/skills through it, and a program
// reads the project's .dax/config.json through it as dax's command
// line does. It cannot write or remove; a command runs in the executor
// through Exec, which the harness's own git reads (snapshots, the
// status line, checkouts) and a "!" line the person types use, and the
// tools run theirs there. It is a workspace.Starter whose Start starts
// the process in the executor (`dax execute`'s process methods), so
// the session's MCP servers run there, where the tools act; an
// executor that cannot start one (an older dax execute) refuses, and
// nothing starts on this machine in its place.
func (e *Executor) Workspace() workspace.Workspace { return e.view }

// Adopt sets the descriptor the executor's workspace reports from now on, and
// project beside it as its ref (named, as connectExecutor names the served
// one). It is for an executor whose server makes its place after connecting:
// a box names only a fixed "box" descriptor until it has made one. Call it
// after the place is made and before the session is built, which records the
// descriptor when it starts; the lock makes a read from another goroutine
// safe, but a session built before the call keeps the descriptor it read.
func (e *Executor) Adopt(d workspace.Descriptor, project string) {
	e.view.setDescriptor(named(d, project))
}

// Backend is the connection the session's calls go through, as the session routes
// a peer's calls to the place of its own (route.go).
func (e *Executor) Backend() connect.Executor { return e.r }

// Serves says whether the executor offers the tool set id (workspace-mcp/language,
// say), as its offering lists its sets now.
func (e *Executor) Serves(id string) bool {
	return slices.ContainsFunc(e.r.Sets(), func(s handshake.SetID) bool { return s.ID == id })
}

// Close ends the calls in flight and the connection, which stops the
// executor's process.
func (e *Executor) Close() error { return e.r.Close() }

// Call is the program's own call of one of the executor's tools, by the
// tool's own name, outside the model, the policy and the record: a
// harness's calls of a box's tools (its make and return, say). The call
// runs in the executor as a session's call does, and its result is the
// executor's. A caller that wants the call inline, not as a task, sets
// agenttool.ContextWithTasks(ctx, nil), as connect.Maker does. A hidden
// set's tools are reached this way (ExecutorOptions.Hide).
func (e *Executor) Call(ctx context.Context, c connect.Call) (agenttool.Result, error) {
	return e.r.Call(ctx, c)
}

// String names the executor and where it acts, for a banner.
func (e *Executor) String() string {
	name, version := e.Server()
	// The project's identity: a box by its name, not its image's digest.
	d := e.view.descriptor()
	where := d.Kind
	if d.Ref != "" {
		where += " " + d.Ref
	}
	return fmt.Sprintf("%s %s · %s · %s", name, version, where, d.Root)
}

// errViewOnly is what the executor's view says to anything that would
// act through it.
var errViewOnly = fmt.Errorf("the tools act in the executor, not through this view: %w", errors.ErrUnsupported)

// executorView is an executor's workspace as the session holds it:
// the root and descriptor it records and tells the model, the files it
// reads through the executor, the commands it runs there (Exec) and the
// processes it starts there; nothing it can write.
type executorView struct {
	// mu guards d, which Executor.Adopt sets once a box has made its place.
	mu   sync.Mutex
	d    workspace.Descriptor
	fsys fs.FS
	r    *connect.Remote
	// failure is ExecutorOptions.ServerFailure.
	failure func(string) error
}

var (
	_ workspace.Starter        = (*executorView)(nil)
	_ workspace.Connector      = (*executorView)(nil)
	_ workspace.ServerProvider = (*executorView)(nil)
)

// descriptor is the descriptor the view reports now.
func (v *executorView) descriptor() workspace.Descriptor {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.d
}

// setDescriptor sets the descriptor the view reports from now on.
func (v *executorView) setDescriptor(d workspace.Descriptor) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.d = d
}

func (v *executorView) Root() string                     { return v.descriptor().Root }
func (v *executorView) FS() fs.FS                        { return v.fsys }
func (v *executorView) Env() []string                    { return nil }
func (v *executorView) Descriptor() workspace.Descriptor { return v.descriptor() }
func (v *executorView) Close() error                     { return nil }

func (v *executorView) WriteFile(context.Context, string, []byte, fs.FileMode) error {
	return errViewOnly
}

func (v *executorView) Remove(context.Context, string) error { return errViewOnly }

// Exec runs cmd in the executor's workspace, over the connection
// (connect.Remote.Exec), at the start capability's bounds. An executor
// without the process methods refuses it as unsupported, and nothing is
// run on this machine in its place.
func (v *executorView) Exec(ctx context.Context, cmd workspace.Command) (*workspace.Output, error) {
	return v.r.Exec(ctx, cmd)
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

// ServersDigest is the digest of the declaration of those servers, ""
// when the executor gives none.
func (v *executorView) ServersDigest() string { return v.r.ServersDigest() }

// Servers lists the MCP servers the executor's workspace offers: a box
// place's units for the session, those of another executor's, or none.
func (v *executorView) Servers(ctx context.Context) ([]workspace.Server, error) {
	return v.r.Servers(ctx)
}

// StartServer starts one of them in the executor, or wherever its
// workspace runs it (a unit's container), over the connection. A start that
// fails says why when the executor, served in process, has it
// (ExecutorOptions.ServerFailure).
func (v *executorView) StartServer(ctx context.Context, name string, stderr io.Writer) (workspace.Process, error) {
	if v.failure != nil {
		// A cause left by a start that was not asked about, one given up
		// before the server answered it, is not this start's.
		v.failure(name)
	}
	p, err := v.r.StartServer(ctx, name, stderr)
	if err != nil && v.failure != nil {
		if cause := v.failure(name); cause != nil {
			return nil, fmt.Errorf("executor: start server %s: %w", name, cause)
		}
	}
	return p, err
}

// keepOpen is an executor the session runs its tools through and does
// not close: the caller's Executor, which reads a model response's
// facts in one request (connect.Batcher).
type keepOpen struct{ *connect.Remote }

func (keepOpen) Close() error { return nil }

// runs refuses an extension with Tools that the executor does not run:
// its tools would be offered nowhere, and a session of a program built
// with it would run without them unsaid.
func (e *Executor) runs(exts []extension.Extension) error {
	served := e.r.Sets()
	for _, x := range exts {
		if x.Tools == nil {
			continue
		}
		id, version := setID(x), setVersionOf(x)
		if slices.ContainsFunc(served, func(s handshake.SetID) bool { return s.ID == id && s.Version == version }) {
			continue
		}
		name, ver := e.Server()
		if i := slices.IndexFunc(served, func(s handshake.SetID) bool { return s.ID == id }); i >= 0 {
			return fmt.Errorf("the executor (%s %s) serves %s at version %s, and this dax runs %s at version %s", name, ver, id, served[i].Version, x.Name, version)
		}
		return fmt.Errorf("the executor (%s %s) does not run %s", name, ver, x.Name)
	}
	return nil
}

// unbound are the claim-only extensions (a Set and no Tools) whose set the
// executor serves at another version than this dax runs: such a set is not
// bound, so the session has none of its tools and none of its instructions. A
// claim-only extension whose set is not served at all is not listed: it binds
// nothing without being told. notes say each, one line apiece, once for the
// life of the executor (skip has them all), since the
// session goes on without it (runs refuses the same for an extension with Tools).
func (e *Executor) unbound(exts []extension.Extension) (skip map[string]bool, notes []string) {
	served := e.r.Sets()
	for _, x := range exts {
		if x.Tools != nil || x.Set.ID == "" {
			continue
		}
		id, version := setID(x), setVersionOf(x)
		i := slices.IndexFunc(served, func(s handshake.SetID) bool { return s.ID == id })
		if i < 0 || served[i].Version == version {
			continue
		}
		if skip == nil {
			skip = map[string]bool{}
		}
		skip[id] = true
		if _, again := e.noted.LoadOrStore(id, true); again {
			continue
		}
		name, ver := e.Server()
		notes = append(notes, fmt.Sprintf("the executor (%s %s) serves %s at version %s, and this dax runs %s at version %s: the session goes on without it", name, ver, id, served[i].Version, x.Name, version))
	}
	return skip, notes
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
