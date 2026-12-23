package agent

// This file is the workspace a session works in: what dax itself knows of it
// (reached), how a session opens it and its tools, and how a workspace that is
// not reached in this process is connected to: one entry, Workspace, and one
// function over it, OpenWorkspace. A box this program serves, a directory over
// ssh, an executor a command starts and one at a URL differ in what their
// entries say.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/internal/config"
	"github.com/ChristopherDavenport/dax/internal/render"
	"github.com/ChristopherDavenport/dax/tool"
)

// reached is what dax itself knows of the workspace a session works in,
// whatever that workspace says of itself. It is zero for one reached in this
// process: the program's (Options.Workspace) or the local directory.
type reached struct {
	// connected says an executor reaches the workspace over a connection.
	connected bool
	// addr is the hash of the address it was reached at, "" for none.
	addr string
	// kind is Workspace's: kindSSH, or "".
	kind string
	// made, once and hide are Workspace's Made, Once and Hide.
	made, once bool
	hide       []string
	// placeMode is what Executor.SetPlaceMode said.
	placeMode workspace.MakeMode
}

// reached is what dax knows of the workspace a session under o works in.
func (o Options) reached() reached {
	x := o.Executor
	if x == nil {
		return reached{}
	}
	return reached{connected: true, addr: x.addr, kind: x.kind, made: x.made, once: x.once, hide: x.hide, placeMode: x.placeMode}
}

// here says the workspace whose descriptor is d is a directory of this
// machine: an executor's is somewhere else, whatever its descriptor says.
func (r reached) here(d workspace.Descriptor) bool {
	return !r.connected && d.Kind == workspace.KindLocal && d.Ref == ""
}

// givenWorkspace is the workspace o names, the executor's or the program's
// own, nil when the session works in the local directory.
func (o Options) givenWorkspace() workspace.Workspace {
	if o.Executor != nil {
		return o.Executor.Workspace()
	}
	return o.Workspace
}

// localWorkspace opens the local directory; the caller closes it.
func (o Options) localWorkspace() (workspace.Workspace, error) {
	local, err := workspace.NewLocal(o.Dir, tool.DefaultEnv(o.PassEnv, o.secrets()...), o.localOptions()...)
	if err != nil {
		return nil, fmt.Errorf("workspace: %w", err)
	}
	return local, nil
}

// openWorkspace is the workspace a session under o works in, and whether the
// session opened it and so closes it.
func (o Options) openWorkspace() (ws workspace.Workspace, own bool, err error) {
	ws = o.givenWorkspace()
	if o.Executor != nil {
		if o.Workspace != nil {
			return nil, false, errors.New("both an executor and a workspace: the executor's tools act in its own")
		}
		// The project's files are read through the executor. One
		// whose files cannot be read (gone, or too slow) fails the
		// session here, with that said, rather than as one part of
		// the prompt or another.
		if _, err := fs.Stat(ws.FS(), "."); err != nil {
			return nil, false, fmt.Errorf("the executor's workspace cannot be read: %w", err)
		}
	}
	if err := checkSecretEnv(o); err != nil {
		return nil, false, err
	}
	if ws != nil {
		return ws, false, nil
	}
	if ws, err = o.localWorkspace(); err != nil {
		return nil, false, err
	}
	return ws, true, nil
}

// openTools is what runs the extensions' tools of a session under o over ws,
// and the extensions whose tools are not bound: the executor's connection,
// which the session does not close, else one served in this process on files.
func (o Options) openTools(ctx context.Context, ws workspace.Workspace, files *tool.Files) (connect.Executor, map[string]bool, error) {
	switch {
	case o.executor != nil:
		return o.executor, nil, nil
	case o.Executor == nil:
		x, err := inProcess(ctx, o.Extensions, ws, o.MaxReadBytes, files)
		return x, nil, err
	}
	if err := o.Executor.runs(o.Extensions); err != nil {
		return nil, nil, err
	}
	// A claim-only extension's set at another version is not bound.
	skip, notes := o.Executor.unbound(o.Extensions)
	for _, n := range notes {
		fmt.Fprintln(LabelledWarnings("dax"), n)
	}
	return keepOpen{o.Executor.r}, skip, nil
}

// Workspace says how one workspace is reached and what dax itself knows of it.
// A box, a directory over ssh and an executor are each one of these; what
// differs is what the fields say. CommandWorkspace, URLWorkspace and
// SSHWorkspace make the ones for a command, a URL and ssh; a program that
// serves its own place (a workspace-mcp box.Server over one end of
// mcp.NewInMemoryTransports) writes its own. OpenWorkspace connects to it.
type Workspace struct {
	// Dial makes the connection, and again when it is lost: the next request
	// dials, and goes on if it reaches the same executor (the same
	// workspace, extensions and tools). A call in flight when the connection
	// broke fails and is not sent again; the processes started there (the
	// session's MCP servers) end with the old connection and are not started
	// again. Another executor is refused, and every call after fails until
	// the program is restarted. Either is a warning (CaptureWarnings). It is
	// required.
	Dial func(context.Context) (mcp.Transport, error)
	// Once says Dial makes one connection only, as of a transport already
	// made: a connection lost is lost for good, so the next request fails,
	// the model is told the workspace is gone rather than not answering, and
	// Dial is not called again.
	Once bool
	// Address identifies where the workspace is reached: a text that tells it
	// apart from every other. The session's header records its SHA-256, never
	// the text, which may hold a credential, and a resume, ListExecutor and
	// the saved trust of a served list go by that hash. CommandWorkspace,
	// URLWorkspace and SSHWorkspace set it to a canonical form of the command
	// line, the URL and the ssh target without its user. "" is for a server
	// the program serves itself: for any other, it means a resume cannot find
	// the session by it, and the saved trust of served lists has no address
	// to go by.
	Address string
	// Made is the program's own word that it made this place, which nothing
	// checks. With it the executor's served place statement is the session's
	// place whole, its made members included, where otherwise the session
	// keeps only its toolchains and ecosystems.
	// With no served statement the place is as without it. box.confine reads
	// it too: it judges the box by these statements alone, the server's and
	// each unit's, and the workspace's only for a place said to be a clone
	// (Executor.SetPlaceMode), whose work comes back as git objects, so a
	// program sets it only for a place a maker made. It is refused with an
	// Address, only as a guard against a mistake: what is reached somewhere
	// is not the program's own place.
	Made bool
	// Ask are the IDs of the harness sets the session asks the executor for
	// (workspace-mcp's handshake.Asked.Sets): a set marked for the harness is
	// served only to a session that names it. Each must be in Hide too, so
	// that no model is shown it: OpenWorkspace refuses one that is not.
	Ask []string
	// Hide names sets whose tools the session keeps out of the model's
	// tools: the model never sees or calls them, and Executor.Call still
	// reaches them. A set an extension claims is refused by New; an empty ID
	// is refused by OpenWorkspace.
	Hide []string
	// ServerFailure, when set, is why the executor's MCP server called name
	// last failed to start, nil when it did not, and takes it: the answer of
	// a failed start carries no cause, so a session asks here and says it.
	// Its text is shown to the model and the person, so it holds no secret.
	// With two starts of one server at once, the cause may be the other's.
	// It is for a server the program serves itself, so it is refused with an
	// Address.
	ServerFailure func(name string) error

	// kind is dax's own word for a kind of workspace, kindSSH, or "": a
	// directory over ssh goes by the identity of target, the directory asked
	// for, not by what the remote says of itself, and its files are known to
	// be apart from this machine's.
	kind   string
	target connect.SSHTarget
	// keepAlive and redialTimeout are connect.ConnectOptions', zero for the
	// library's own.
	keepAlive, redialTimeout time.Duration
	// warn says a line the library warns of, nil for dax's own words
	// (executorWarning).
	warn func(line string)
}

// kindSSH is the kind of a directory over ssh.
const kindSSH = "ssh"

// Client is what a session is to the workspace it opens.
type Client struct {
	// Name and Version are the program's, which the executor is told.
	Name, Version string
	// MaxReadBytes is the session's max_read_bytes, Options.MaxReadBytes
	// as the executor's tools are to take it: the most bytes of a file
	// they read, which the executor caps at its own --max-read-bytes.
	// Zero is tool.DefaultMaxRead. The executor's tools are built when
	// it is opened, so it is given here, not in Options. When the
	// executor caps it lower, or is a dax execute older than the
	// setting and the setting is not the default, dax warns
	// (CaptureWarnings).
	MaxReadBytes int64
}

// OpenWorkspace connects to the workspace w says how to reach, and refuses
// what is not a dax executor (a program whose MCP server lacks the facts
// method or dax's capability, or lists tools the capability does not name),
// stopping it. The caller closes the executor, after the session.
func OpenWorkspace(ctx context.Context, w Workspace, c Client) (*Executor, error) {
	switch {
	case w.Dial == nil:
		return nil, errors.New("executor: a workspace with no Dial cannot be reached")
	case w.Made && w.Address != "":
		return nil, errors.New("executor: Made is for a place this program made, which has no Address")
	case w.ServerFailure != nil && w.Address != "":
		return nil, errors.New("executor: ServerFailure is for a server this program serves itself, which has no Address")
	}
	// The entry's own, so that a caller's later write changes neither what is
	// hidden nor what a redial asks for.
	w.Hide, w.Ask = slices.Clone(w.Hide), slices.Clone(w.Ask)
	if err := checkHide(w.Hide); err != nil {
		return nil, err
	}
	for _, id := range w.Ask {
		if !slices.Contains(w.Hide, id) {
			return nil, fmt.Errorf("executor: the harness set %q is asked for and not hidden, so a model would be shown it", id)
		}
	}
	dial := connect.Dialer(w.Dial)
	if w.Once {
		dial = onceDial(dial)
	}
	ex, err := connectExecutor(ctx, dial, connect.ConnectOptions{
		Name: c.Name, Version: c.Version, MaxReadBytes: c.MaxReadBytes, Sets: w.Ask,
		KeepAlive: w.keepAlive, RedialTimeout: w.redialTimeout, Warn: w.warn,
	})
	if err != nil {
		return nil, err
	}
	if w.kind == kindSSH {
		// The identity is ours, not the remote's word: a remote that reported
		// no ref, or another machine's, would be taken for a directory of this
		// one, with its trust and its memory. The root is the remote's, and is
		// held to what a directory's path is.
		d := ex.view.descriptor()
		moved, err := checkRemoteRoot(w.target, d.Root)
		if err != nil {
			ex.Close()
			return nil, err
		}
		if moved != "" {
			fmt.Fprintf(warnings{}, "dax: %s\n", moved)
		}
		ex.view.setDescriptor(workspace.Descriptor{Kind: workspace.KindLocal, Ref: config.SSHRef(w.target), Host: w.target.Host, Instance: d.Instance, Root: d.Root})
	}
	ex.addr = hashAddress(w.Address)
	ex.kind = w.kind
	ex.once, ex.made, ex.hide = w.Once, w.Made, w.Hide
	ex.view.failure = w.ServerFailure
	return ex, nil
}

// onceDial is dial, called once: a redial after its connection is lost
// fails, as one to an executor that is gone does.
func onceDial(dial connect.Dialer) connect.Dialer {
	var used atomic.Bool
	return func(ctx context.Context) (mcp.Transport, error) {
		if used.Swap(true) {
			return nil, errors.New("the executor is gone, and its transport is not dialed again")
		}
		return dial(ctx)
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

// LaunchOptions say what the command of this machine that reaches a workspace
// (a docker exec, the local ssh) is given of this machine's environment. That
// environment is read when the entry is made (CommandWorkspace,
// SSHWorkspace), not at each dial.
type LaunchOptions struct {
	// PassEnv and KeyEnv are Options' own: the command gets this machine's
	// environment with credentials removed, except those PassEnv names, and
	// never KeyEnv's variable, whatever names it, so the model's key never
	// reaches the sandbox.
	PassEnv []string
	KeyEnv  string
	// Secrets name more variables that hold credentials (the extensions'
	// Secrets: extension.SecretsOf). Like KeyEnv's, the command never gets
	// them, whatever names them.
	Secrets []string
	// LauncherEnv names more variables the command is given, credentials
	// included: ssh's SSH_AUTH_SOCK, the token a kubectl credential plugin
	// reads. They are that command's alone; the session's tools and MCP
	// servers run in the executor, with its environment, and never see
	// them. Naming KeyEnv is an error.
	LauncherEnv []string
}

// CommandWorkspace is the workspace the program argv[0] serves, started with
// the arguments argv[1:], used exactly and with no shell, which runs `dax
// execute` where the tools are to act ({"docker", "exec", "-i", "box", "dax",
// "execute", "--root", "/work"}), and reached over its standard input and
// output. The pipe is the credential: there is no listener and no token. What
// it writes to standard error is cleaned and goes where dax warns at the time
// (CaptureWarnings). Each connection, the first and each one after the last
// was lost (the program exits, its container restarts), starts the program
// anew, as the first was started (Workspace.Dial). Nothing is started here.
func CommandWorkspace(argv []string, o LaunchOptions) (Workspace, error) {
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return Workspace{}, errors.New("executor: empty command")
	}
	env, err := launcherEnv(os.Environ(), o)
	if err != nil {
		return Workspace{}, err
	}
	argv = slices.Clone(argv)
	dial := func(context.Context) (mcp.Transport, error) {
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Env = env
		// Its diagnostics are text from a program in the sandbox; they
		// get the same cleaning as a tool's output, and are held with
		// dax's warnings while a front has the screen.
		cmd.Stderr = render.CleanWriter(warnings{label: "executor"})
		return &mcp.CommandTransport{Command: cmd}, nil
	}
	return Workspace{Dial: dial, Address: commandAddress(argv)}, nil
}

// URLWorkspace is the workspace `dax execute --listen` serves at endpoint, an
// http or https URL, over MCP's streamable HTTP transport. Nothing here starts
// it. It sends no credential: whoever can reach the endpoint can run its
// tools, which is why `dax execute` listens on loopback unless told otherwise,
// and a tunnel (ssh -L) reaches it from elsewhere. The client pings it every
// connect.KeepAlive so an idle session stays open. When the connection is lost
// (the server restarted or closed the session, the tunnel dropped), the next
// request connects again (Workspace.Dial).
func URLWorkspace(endpoint string) Workspace {
	return Workspace{
		Dial:      func(context.Context) (mcp.Transport, error) { return connect.HTTPTransport(endpoint), nil },
		Address:   urlAddress(endpoint),
		keepAlive: connect.KeepAlive,
	}
}

// SSHOptions say how a directory over ssh is reached and what the server
// there is started with.
type SSHOptions struct {
	// LaunchOptions say what the local ssh is given: besides HOME, PATH,
	// SSH_AUTH_SOCK, USER and the locale, the variables LauncherEnv names (a
	// ProxyCommand's, a cloud profile), none of which may be KeyEnv or one
	// of Secrets. PassEnv's are not given, and no variable is passed to the
	// tools on the remote.
	LaunchOptions
	// Name and Version are the program's, and are to be the Client's the
	// workspace is opened with: the name of its copy on the remote, "dax"
	// when empty, and the release a program on the remote's PATH must be to
	// stand for it.
	Name, Version string
	// LanguageServers are the ecosystems whose language servers the server
	// over ssh may start (workspace-mcp's --language-servers), with
	// LanguageServersMax the most that run at once (0: its default). A
	// remote program that cannot serve them is an error of the dial.
	LanguageServers    []string
	LanguageServersMax int
	// EcosystemChecks are the ecosystems whose checks the server over ssh
	// derives from the projects in its directory (workspace-mcp's
	// --ecosystem-checks: names, or all); none passes nothing. The remote's
	// serve runs a derived check in place, and a derived check whose program
	// is not found on the remote's PATH is not offered (workspace-mcp's
	// check.resolvePrograms), its statement saying `ecosystem checks:
	// "go-test" is not offered: "go" was not found on this machine's PATH`. A
	// remote program that cannot derive checks is an error of the dial.
	EcosystemChecks []string
}

// SSHWorkspace is target, a directory on another machine reached over ssh, with
// this program's tools run there: the local ssh, with your ssh configuration,
// keys and host keys, starts "workspace-mcp serve" of this program's own
// binary there, which is copied to the remote's cache when it is not there (a
// program of the same version on the remote's PATH stands for it when the
// remote is of another platform). The program must have dax's hidden
// workspace-mcp command, as one run through dax.Main has. A server over ssh
// reads at most tool.DefaultMaxRead bytes of a file: a larger
// Client.MaxReadBytes is warned of.
//
// The executor's workspace is never taken for a directory of this machine's,
// however alike the paths: its descriptor's ref names the host and port
// (ssh://host:port, without the user), so the sessions, the memory, the saved
// grants and the trust of a project are one host's. A session recorded there
// is resumed only there. Its root is the one the remote reports, which must be
// an absolute, cleaned path; where it is not target's path, one line says
// both. The MCP servers the remote declares in its servers.json start only
// once that list is trusted (Options.TrustMCP): the model's own bash can write
// the file.
//
// A call in flight when the connection drops fails, and the next connects
// again. The server on the remote, and what it runs, may go on until that
// machine's sshd notices the drop, which can take hours, while a new one
// starts beside it, so a command that was running may still finish.
func SSHWorkspace(target connect.SSHTarget, o SSHOptions) (Workspace, error) {
	name, err := programName(o.Name)
	if err != nil {
		return Workspace{}, err
	}
	env, err := sshLauncherEnv(os.Environ(), o.LaunchOptions)
	if err != nil {
		return Workspace{}, err
	}
	file, err := os.Executable()
	if err != nil {
		return Workspace{}, fmt.Errorf("ssh: this program's binary, which the remote runs: %w", err)
	}
	if real, err := filepath.EvalSymlinks(file); err == nil {
		file = real
	}
	dial := connect.SSH(target, connect.Provision{
		File: file, GOOS: runtime.GOOS, GOARCH: runtime.GOARCH,
		Name: name, Version: releasedVersion(o.Version), Prefix: []string{"workspace-mcp"},
	}, connect.SSHOptions{
		Env: env, Project: config.SSHRef(target), LanguageServers: o.LanguageServers, LanguageServersMax: o.LanguageServersMax,
		EcosystemChecks: o.EcosystemChecks,
		Log:             func(line string) { fmt.Fprintf(warnings{}, "dax: %s\n", line) },
	})
	return Workspace{
		Dial: dial, Address: sshAddress(target),
		kind: kindSSH, target: target, redialTimeout: sshRedial,
		warn: func(line string) { fmt.Fprintf(warnings{}, "dax: %s\n", sshWarning(line)) },
	}, nil
}
