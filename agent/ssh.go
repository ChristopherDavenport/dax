package agent

// This file is the executor over ssh (--workspace ssh://): this program's
// own binary on another machine, serving its tool sets in a directory
// there, and the identity a directory there is known by.

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ChristopherDavenport/agentsession"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/workspace-mcp/connect"

	"github.com/ChristopherDavenport/dax/internal/config"
)

// sshRedial is how long a reconnection over ssh has: it may have to copy
// the program to the remote again.
const sshRedial = 5 * time.Minute

// DialSSH runs this program's tools in target, a directory on another
// machine reached over ssh, and connects to them: the local ssh, with your
// ssh configuration, keys and host keys, starts "workspace-mcp serve" of
// this program's own binary there, which is copied to the remote's cache
// when it is not there (a program of the same version on the remote's PATH
// stands for it when the remote is of another platform). It is exported so
// that a program built on dax can start its session in a directory over ssh
// as dax's command line does with --workspace ssh://. The program must
// have dax's hidden workspace-mcp command, as one run through dax.Main has.
//
// Of o, Name, Version, Secrets, KeyEnv, LauncherEnv, MaxReadBytes and Hide
// apply. LauncherEnv are variables of this machine given to the local ssh
// (a ProxyCommand's, a cloud profile), besides HOME, PATH, SSH_AUTH_SOCK,
// USER and the locale; none may be KeyEnv or one of Secrets. No variable is
// passed to the tools on the remote. A server over ssh reads at most
// tool.DefaultMaxRead bytes of a file: a larger MaxReadBytes is warned of.
//
// The executor's workspace is never taken for a directory of this
// machine's, however alike the paths: its descriptor's ref names the host
// and port (ssh://host:port, without the user), so the sessions, the
// memory, the saved grants and the trust of a project are one host's. A
// session recorded there is resumed only there. Its root is the one the
// remote reports, which must be an absolute, cleaned path; where it is not
// target's path, one line says both. A session built on it starts none of
// the MCP servers the remote declares in its servers.json.
//
// A call in flight when the connection drops fails, and the next connects
// again. The server on the remote, and what it runs, may go on until that
// machine's sshd notices the drop, which can take hours, while a new one
// starts beside it, so a command that was running may still finish.
func DialSSH(ctx context.Context, target connect.SSHTarget, o ExecutorOptions) (*Executor, error) {
	if err := checkHide(o.Hide); err != nil {
		return nil, err
	}
	if err := checkDialed(o); err != nil {
		return nil, err
	}
	name, err := programName(o.Name)
	if err != nil {
		return nil, err
	}
	env, err := sshLauncherEnv(os.Environ(), o)
	if err != nil {
		return nil, err
	}
	file, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("ssh: this program's binary, which the remote runs: %w", err)
	}
	if real, err := filepath.EvalSymlinks(file); err == nil {
		file = real
	}
	ref := config.SSHRef(target)
	dial := connect.SSH(target, connect.Provision{
		File: file, GOOS: runtime.GOOS, GOARCH: runtime.GOARCH,
		Name: name, Version: releasedVersion(o.Version), Prefix: []string{"workspace-mcp"},
	}, connect.SSHOptions{
		Env: env, Project: ref,
		Log: func(line string) { fmt.Fprintf(warnings{}, "dax: %s\n", line) },
	})
	ex, err := connectExecutor(ctx, dial, connect.ConnectOptions{
		Name: o.Name, Version: o.Version, MaxReadBytes: o.MaxReadBytes, RedialTimeout: sshRedial,
		Warn: func(line string) { fmt.Fprintf(warnings{}, "dax: %s\n", sshWarning(line)) },
	})
	if err != nil {
		return nil, err
	}
	// The identity is ours, not the remote's word: a remote that reported
	// no ref, or another machine's, would be taken for a directory of this
	// one, with its trust and its memory. The root is the remote's, and is
	// held to what a directory's path is.
	d := ex.view.descriptor()
	moved, err := checkRemoteRoot(target, d.Root)
	if err != nil {
		ex.Close()
		return nil, err
	}
	if moved != "" {
		fmt.Fprintf(warnings{}, "dax: %s\n", moved)
	}
	ex.view.setDescriptor(workspace.Descriptor{Kind: workspace.KindLocal, Ref: ref, Host: target.Host, Instance: d.Instance, Root: d.Root})
	ex.addr = sshID(target)
	ex.hide = o.Hide
	return ex, nil
}

// checkRemoteRoot holds root, what the remote reached at t reports as its
// directory, to an absolute, cleaned path of UTF-8 with no control
// character, since the session is recorded, trusted and remembered under
// it, and it is printed. A root that is not the URL's path, one a remote
// that resolves a link reports, is gone on with, and moved says both. A
// /~/ URL names no path to hold it to.
func checkRemoteRoot(t connect.SSHTarget, root string) (moved string, err error) {
	if !utf8.ValidString(root) || strings.ContainsFunc(root, unicode.IsControl) {
		return "", fmt.Errorf("ssh: the remote reports its directory as %q, which holds a control character or is not UTF-8", root)
	}
	if !path.IsAbs(root) || path.Clean(root) != root {
		return "", fmt.Errorf("ssh: the remote reports its directory as %q, which is not an absolute, clean path", root)
	}
	if !t.Home && root != path.Clean(t.Path) {
		moved = fmt.Sprintf("ssh: asked for %q, and the remote reports its directory as %q, which the session goes by", t.Path, root)
	}
	return moved, nil
}

// leaveOffered says which MCP servers sp, a directory over ssh at at,
// offers, and connects none. They are the ones the remote's
// ~/.config/workspace-mcp/servers.json declares, a file the model's own bash
// can write there, so what one session wrote would be a command the next
// runs unasked. Until an offered server needs trust, as a project's does,
// none is started.
func leaveOffered(ctx context.Context, sp workspace.ServerProvider, at string) error {
	list, err := sp.Servers(ctx)
	if err != nil {
		return fmt.Errorf("the workspace's MCP servers: %w", err)
	}
	if len(list) == 0 {
		return nil
	}
	names := make([]string, len(list))
	for i, u := range list {
		// The remote's word, and one line.
		if names[i] = u.Name; !workspace.ValidServerName(u.Name) {
			names[i] = strconv.Quote(u.Name)
		}
	}
	fmt.Fprintf(warnings{}, "dax: not starting the MCP servers %s declares in its ~/.config/workspace-mcp/servers.json (%s): they are not started over ssh yet\n", at, strings.Join(names, ", "))
	return nil
}

// sshLauncherEnv is what the local ssh is given besides what it always
// gets: the variables of base that o.LauncherEnv names, none of them the
// model's key or an extension's secret.
func sshLauncherEnv(base []string, o ExecutorOptions) ([]string, error) {
	for _, n := range o.LauncherEnv {
		if n == o.KeyEnv {
			return nil, fmt.Errorf("ssh: %s holds the model's key, which never leaves this process; take it out of workspace.ssh_env", n)
		}
		if slices.Contains(o.Secrets, n) {
			return nil, fmt.Errorf("ssh: %s holds an extension's credential (a peer's token_env), which ssh is never given; take it out of workspace.ssh_env", n)
		}
	}
	all, err := launcherEnv(base, o)
	if err != nil {
		return nil, err
	}
	var env []string
	for _, kv := range all {
		if name, _, ok := strings.Cut(kv, "="); ok && slices.Contains(o.LauncherEnv, name) {
			env = append(env, kv)
		}
	}
	return env, nil
}

var programNames = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// programName is name as the copy on the remote is called, and the word
// looked up on its PATH: a program that is not dax by name (dax.WithName)
// is provisioned under its own, which must be one a file and a shell word
// can be.
func programName(name string) (string, error) {
	switch {
	case name == "":
		return "dax", nil
	case !programNames.MatchString(name):
		return "", fmt.Errorf("ssh: the program's name %q (dax.WithName) cannot name its copy on the remote: it takes letters, digits, \".\", \"_\" and \"-\", starting with a letter or a digit", name)
	}
	return name, nil
}

var programVersion = regexp.MustCompile(`^[A-Za-z0-9._+-]+$`)

// develVersion is the version of a build from a working tree as
// connect.Provision reads it: its copy is named by its checksum alone, so
// two such builds are never taken for one another, and no program on the
// remote's PATH stands for it.
const develVersion = "(devel)"

// releasedVersion is version as the copy and a program on the remote's PATH
// are told of it: develVersion for the fallbacks of a build with no version
// of its own (Version and "devel"), for one with uncommitted changes, and
// for a version a shell could not be asked about.
func releasedVersion(version string) string {
	switch {
	case version == "devel", version == Version, strings.HasSuffix(version, "+dirty"), !programVersion.MatchString(version):
		return develVersion
	}
	return version
}

// sshWarning is a warning of the library's about an executor over ssh. A
// server started over ssh keeps its default read ceiling, so the advice to
// raise it is dropped.
func sshWarning(line string) string {
	const raise = "; to allow more, raise the server's read ceiling"
	if i := strings.Index(line, raise); i >= 0 {
		line = line[:i] + "; a server over ssh keeps its default ceiling"
	}
	return executorWarning(line)
}

// sshID identifies the address an executor over ssh was reached at, as the
// other two do theirs: the URL without its user, and without a slash at the
// path's end.
func sshID(t connect.SSHTarget) string {
	t.User = ""
	if p := strings.TrimRight(t.Path, "/"); p != "" || t.Home {
		t.Path = p
	}
	return addressID(struct {
		SSH string `json:"ssh"`
	}{t.String()})
}

// ListExecutorSSH is ListExecutor for a directory over ssh, as DialSSH
// reaches it: nothing is dialed.
func ListExecutorSSH(ctx context.Context, root string, target connect.SSHTarget) (workspace.Descriptor, []agentsession.Summary, error) {
	return listExecutor(ctx, root, sshID(target))
}

// acrossSSH refuses to continue, in now, a session recorded in was when
// one of the two is a directory over ssh and they are not one project. A
// session's grants and the checkouts it follows go on with it on a resume,
// and those of one machine are not another's: a "yes" for this machine's
// directory would be one for the remote's path, and the other way.
func acrossSSH(id string, was, now workspace.Descriptor) error {
	if sameProject(was, now) || !config.IsSSHRef(was.Ref) && !config.IsSSHRef(now.Ref) {
		return nil
	}
	return fmt.Errorf("session %s was recorded in %s, and is not continued in %s: a session recorded over ssh, or continued over it, stays in the directory it was recorded in (--workspace with that directory's URL, or none for this machine's)", id, where(was), where(now))
}
