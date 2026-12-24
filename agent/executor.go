package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"sync"

	"github.com/ChristopherDavenport/agenttool"
	workspace "github.com/ChristopherDavenport/agentworkspace"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/tool"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/handshake"
)

// Executor is `dax execute` running elsewhere, connected: the
// extensions' tools served from a container or another host, where
// their calls run, their facts are read and their stamps are made and
// checked. A session given one (Options.Executor) builds no tool of an
// extension in this process; it decides each call under its own policy
// and sends it there. It is exported so that a program built on dax
// can start its session against a sandbox as dax's command line does
// with --executor. OpenWorkspace makes one; the caller closes it, after the
// session.
type Executor struct {
	r    *connect.Remote
	view *executorView
	// kind, once, made and hide are those of the Workspace it was opened by:
	// its kind, Once, Made and Hide.
	kind string
	once bool
	made bool
	hide []string
	// addr is the hash of the Workspace's Address, which the session's
	// header records (headerExecutor); empty when it has none.
	addr string
	// placeMode is what SetPlaceMode said.
	placeMode workspace.MakeMode
	// noted are the sets whose version mismatch unbound has already said, so a
	// session opened over this executor again (each A2A conversation) is not told twice.
	noted sync.Map
}

// SetPlaceMode says the mode the maker made the box place in, clone or rw,
// which a program that serves the place in process (Workspace.Made) knows once it
// is made and no statement says. The tools of such a place run unasked only
// when it is clone (policy.Settings.Box): unset, or any other, and they ask as
// the rules say. It is called before the session is built.
func (e *Executor) SetPlaceMode(mode workspace.MakeMode) { e.placeMode = mode }

// launcherEnv is base, this machine's environment, as the command that
// starts the executor gets it: without credentials but those PassEnv
// and LauncherEnv name, and without KeyEnv's variable or Secrets' even
// if PassEnv names them.
func launcherEnv(base []string, o LaunchOptions) ([]string, error) {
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
	// A workspace over ssh says its own.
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
// set's tools are reached this way (Workspace.Hide).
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
	// failure is Workspace.ServerFailure.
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
// (Workspace.ServerFailure).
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
