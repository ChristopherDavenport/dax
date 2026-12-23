package agent

// This file holds what only a workspace over ssh has (--workspace ssh://,
// SSHWorkspace): the checks of what it is given and reports, and the
// identity a directory there is known by.

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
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

// sshLauncherEnv is what the local ssh is given besides what it always
// gets: the variables of base that o.LauncherEnv names, none of them the
// model's key or an extension's secret.
func sshLauncherEnv(base []string, o LaunchOptions) ([]string, error) {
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

// sshAddress is the Workspace.Address of the directory over ssh t: the URL
// without its user, and without a slash at the path's end.
func sshAddress(t connect.SSHTarget) string {
	t.User = ""
	if p := strings.TrimRight(t.Path, "/"); p != "" || t.Home {
		t.Path = p
	}
	return addressText(struct {
		SSH string `json:"ssh"`
	}{t.String()})
}

// sshID identifies the address a directory over ssh is reached at, as the
// header marks it.
func sshID(t connect.SSHTarget) string { return hashAddress(sshAddress(t)) }

// ListExecutorSSH is ListExecutor for a directory over ssh, as SSHWorkspace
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
