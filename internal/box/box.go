// Package box keeps a project's box: a long-lived container, run under
// a sandboxing runtime (runsc by default; any runtime docker has
// registered, Kata's among them), that a session's
// tools run in through `docker exec -i ... dax execute`. The project's
// directory is mounted at its own path, this machine's dax binary is
// mounted read-only as the box's dax, so the executor is always the
// session's version, and the container holds nothing else that
// survives it: its root file system is read-only and its home and /tmp
// are memory.
//
// A box has no route out. It sits alone on an internal network of its
// own with its sidecar, a second container that runs this dax's egress
// proxy (Proxy) and is the box's only way to the internet: HTTP and
// HTTPS, to the hosts its rules file takes (Rules), which a session
// writes and the proxy reads again, so the box's internet changes
// without making either container again.
//
// Beside the box, which is the workspace unit, a box host makes a
// container for each of a session's MCP units (EnsureUnit): the unit's
// own image, files, internet and secrets, on a network and behind a
// sidecar of its own, so no unit reaches another, or the box. The relay
// runs a unit's server in its container (StartProc) and answers that
// process's methods itself.
//
// Docker is driven through its command line (Runner), so the package
// needs nothing beyond the standard library, and it is meant to move to
// agentworkspace once a second product wants it.
package box

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	workspace "github.com/ChristopherDavenport/agentworkspace"
)

// The labels a box carries. Label marks a container as a box, so List
// and Remove touch no other; labelProxy marks a box's sidecar, and
// labelOwner a box's network, with the box's name.
const (
	Label        = "dax.box"
	labelDir     = "dax.box.dir"
	labelRuntime = "dax.box.runtime"
	labelSpec    = "dax.box.spec"
	labelBinary  = "dax.box.bin"
	labelProxy   = "dax.box.proxy"
	labelOwner   = "dax.box.owner"
	// labelOf marks an MCP unit's container with its box's name;
	// labelUnit names the unit a container is (the box's too), and
	// labelFiles says what it mounts.
	labelOf    = "dax.box.of"
	labelUnit  = "dax.box.unit"
	labelFiles = "dax.box.files"
	// labelGuard is a hash of the box's git guard, "none" without one,
	// so a refusal can say the guard is what differs.
	labelGuard = "dax.box.guard"
	// labelGuardFiles is guardFiles' hash of the guard's paths on this
	// machine, "" without a guard.
	labelGuardFiles = "dax.box.guardfiles"
)

// Binary is where the box's dax is mounted.
const Binary = "/usr/local/bin/dax"

// Home is the box's home directory, memory that any user may write.
const Home = "/home/dax"

// EgressNetwork is the ordinary docker network every box's sidecar
// reaches the internet through; the boxes are never on it.
const EgressNetwork = "dax-box-egress"

// ProxyRuntime is the sidecar's runtime. Under some sandboxing
// runtimes (gVisor's, verified) docker's own name server on a
// user-defined network does not answer, so the sidecar, which must
// resolve the hosts it is asked for, runs under runc; it runs only
// dax's proxy, never a command the model wrote.
const ProxyRuntime = "runc"

// Spec is what a box is made from.
type Spec struct {
	// Name is the container's name; NameFor gives a project's.
	Name string
	// Dir is the project's directory on this machine, mounted at the
	// same path and the box's working directory.
	Dir string
	// Image must have bash, sh and git, and a C library the host's dax
	// runs on (glibc) unless dax was built with CGO_ENABLED=0.
	Image string
	// Runtime is the OCI runtime docker runs the box with: runsc,
	// io.containerd.kata.v2, any docker has registered. It is never
	// replaced by another.
	Runtime string
	// Memory is the box's memory limit as docker takes it ("4g"), swap
	// included, so it has none beyond it.
	Memory string
	// CPUs and Pids bound the box's processors and processes.
	CPUs float64
	Pids int64
	// Binary is this machine's dax, mounted read-only at box.Binary.
	Binary string
	// UID and GID the box's processes run as, so the files they write
	// in Dir are the user's.
	UID, GID int
	// Rules are the box's internet. They are not what the box is made
	// from: each session writes them, for every session in the box.
	Rules Rules
	// Unit is the unit the container is, by its name in the box host's
	// config: the box's own, the workspace unit, or an MCP unit's.
	Unit string
	// Of is, for an MCP unit's container, the box it belongs to; empty
	// for the box itself.
	Of string
	// Files is what the container mounts: Dir at its own path, ro or rw
	// (the box: rw), and its state directory at StatePath.
	Files Files
	// Secrets are an MCP unit's variables, by name, as references
	// (env:, command:, file:), resolved when the container is made and
	// given to it through docker's own environment, never its arguments.
	Secrets map[string]string
	// SidecarImage is the image the sidecar runs dax's proxy in; empty is
	// Image. An MCP unit's own image may have no glibc for dax, so its
	// sidecar runs the box's.
	SidecarImage string
	// Build, when set, makes Image first, unless docker has it.
	Build *Build
	// Decl is a hash of the unit's declaration (Settings.Decl), in an MCP
	// unit's spec label.
	Decl string
	// Guard asks for the box's git guard (on by default; box.guard false):
	// Ensure computes GuardMounts for Dir on this machine and the box
	// mounts them read-only over the project. GuardState and GuardMounts
	// are what it found; both are in the spec label.
	Guard       bool
	GuardState  string
	GuardMounts []string
	// GuardFiles is what the guard's paths are on this machine (guardFiles),
	// set by Ensure and EnsureUnit and kept in a label: a guarded path
	// replaced on this machine since makes the box or unit again.
	GuardFiles string
}

// Box is a running box. Guard is its git guard's state when one was
// asked for (GuardOn, GuardNotRepo), "" otherwise.
type Box struct {
	Name, Dir string
	Guard     string
	// GuardMounts are the guard's paths Ensure found for this box, which
	// a read-write unit of the box is held with too.
	GuardMounts []string
	// Image is the digest of the image the box's container runs
	// (sha256:...), and ID the container's ID, as docker reports them
	// once the box is up; empty when docker did not say.
	Image, ID string
	// Where is what the box's place statements are made from: its
	// directory, its user, and the guard's mounts when the box has the
	// guard.
	Where Where
}

// HostedCommand is the program and its arguments that start `dax
// execute` in b, speaking MCP on its standard input and output, as the
// box host starts it for a session (agentworkspace RFC 0001 §12 for a
// container): the workspace's kind container, its ref the digest of
// the image the box runs, its instance the container's ID, its host
// host, the box host's machine, its root the project's directory, and
// the box's name as the project's identity (--project), which dax
// sessions list and memory go by and a rebuild does not change. The
// workspace unit's place statement is its made part (--place-json), and
// the box's dax observes the rest of it (--observe). A box
// whose image digest and container docker did not report has none: dax
// execute refuses a container named by anything but its image's
// digest, so the box host refuses it first, saying why.
func (b Box) HostedCommand(host string, place workspace.Place) ([]string, error) {
	if b.Image == "" || b.ID == "" {
		return nil, fmt.Errorf("docker did not report box %s's image digest and container ID, which its executor names (agentworkspace RFC 0001 §12); see docker container inspect %s", b.Name, b.Name)
	}
	data, err := json.Marshal(place)
	if err != nil {
		return nil, fmt.Errorf("box %s: its place statement: %w", b.Name, err)
	}
	argv := []string{"docker", "exec", "-i", b.Name, Binary, "execute", "--root", b.Dir, "--kind", "container", "--ref", b.Image, "--instance", b.ID, "--project", b.Name, "--place-json", string(data), "--observe"}
	if host != "" {
		argv = append(argv, "--host", host)
	}
	return argv, nil
}

// NameFor is the box name of the project in dir: dax-, the directory's
// base as a container name may spell it, and the first eight hex digits
// of the SHA-256 of dir, so two projects with one base differ.
func NameFor(dir string) string {
	sum := sha256.Sum256([]byte(dir))
	base := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		}
		return '-'
	}, filepath.Base(dir))
	if len(base) > 32 {
		base = base[:32]
	}
	base = strings.Trim(base, "-._")
	if base == "" {
		base = "root"
	}
	return "dax-" + base + "-" + hex.EncodeToString(sum[:4])
}

// UnitName is the container of box's MCP unit unit; its network and its
// sidecar are named from it, as a box's are.
func UnitName(box, unit string) string { return box + "-" + unit }

// ProxyName is box name's sidecar.
func ProxyName(name string) string { return name + "-proxy" }

// NetworkName is box name's internal network.
func NetworkName(name string) string { return name + "-net" }

// ProjectDir is dir as boxes name it: absolute with its links
// resolved, so a project reached through a link is one box.
func ProjectDir(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// Self is this program's executable with its links resolved, the dax
// a box mounts.
func Self() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}

// Runner runs docker with args and returns what it wrote on standard
// output; its error carries what it wrote on standard error.
type Runner interface {
	Docker(ctx context.Context, args ...string) ([]byte, error)
}

// Call is a docker command with more than arguments: variables for
// docker's own environment, beside this process's, which its arguments
// name without their values (a unit's secrets, `-e NAME`), and its
// standard input (a Dockerfile).
type Call struct {
	Args  []string
	Env   []string
	Stdin []byte
}

// CallRunner is a Runner that also runs a Call. CLI is one; a unit with
// secrets or a build needs one.
type CallRunner interface {
	Runner
	DockerCall(ctx context.Context, c Call) ([]byte, error)
}

// CLI is the docker command on PATH.
type CLI struct{}

// Docker runs docker.
func (c CLI) Docker(ctx context.Context, args ...string) ([]byte, error) {
	return c.DockerCall(ctx, Call{Args: args})
}

// DockerCall runs docker with c's environment and input. What docker
// says on standard error is the error's, and never a value from Env:
// docker does not print a variable `-e NAME` takes from its own.
func (CLI) DockerCall(ctx context.Context, c Call) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "docker", c.Args...)
	if len(c.Env) > 0 {
		cmd.Env = append(os.Environ(), c.Env...)
	}
	if c.Stdin != nil {
		cmd.Stdin = bytes.NewReader(c.Stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return out, fmt.Errorf("docker %s: %s", c.Args[0], tail(msg, 2000))
		}
		return out, fmt.Errorf("docker %s: %w", c.Args[0], err)
	}
	return out, nil
}

// tail is the last n bytes of s, a build's last lines.
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

// Client keeps boxes through a Runner. Warn, when set, is told what
// Ensure does that the caller did not ask for: making a box again, or
// changing the internet of a box other sessions share.
type Client struct {
	Runner Runner
	Warn   func(msg string)
	// Starting, when set, is told before a box is made, which may pull
	// its image first.
	Starting func(msg string)
	// Notice, when set, is told what a session should know of its box
	// each time: that it has no internet.
	Notice func(msg string)
	// StateDir is where each box's rules file is kept, in a directory
	// named for the box; empty is dax/box under the user's cache
	// directory.
	StateDir string
	// DataDir is where each unit's state directory is kept, named for
	// its container, apart from the rules a sidecar reads; empty is
	// dax/box-state under the user's cache directory. It outlives the
	// container: `dax box down --state` removes it.
	DataDir string
	// LookupEnv resolves an env: secret; nil is os.LookupEnv, the box
	// host's own environment.
	LookupEnv func(string) (string, bool)
	// CommandEnv is the environment a command: secret's line runs with; nil is
	// this process's. CommandDir is the directory it runs in; empty is this
	// process's.
	CommandEnv []string
	CommandDir string
	// DockerPath is the docker program StartProc runs a unit's server
	// with; empty is docker on PATH.
	DockerPath string

	// engineMu guards engine, the Docker Engine's server version, which
	// checkEngine asks once.
	engineMu sync.Mutex
	engine   string
	asked    bool
}

// Info is a box or a unit's container as List finds it: Unit is its
// unit, Of the box an MCP unit's belongs to.
type Info struct {
	Name, State, Dir, Runtime, Internet string
	Unit, Of, Files, Image              string
}

// ErrRuntime is a runtime docker does not know.
var ErrRuntime = errors.New("runtime not registered with docker")

// isUnknownRuntime reports whether docker refused a run for its
// runtime: docker says "unknown or invalid runtime name: X" whichever
// runtime was asked for, and some versions "unknown runtime".
func isUnknownRuntime(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unknown or invalid runtime") || strings.Contains(msg, "unknown runtime")
}

// errInUse is a box's name taken between looking for it and making it.
var errInUse = errors.New("name already in use")

// dataDir is the state directory of the unit whose container is name.
func (c *Client) dataDir(name string) (string, error) {
	root := c.DataDir
	if root == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			return "", fmt.Errorf("box: %w", err)
		}
		root = filepath.Join(cache, "dax", "box-state")
	}
	return filepath.Join(root, name), nil
}

// stateDir is the directory that holds box name's rules file.
func (c *Client) stateDir(name string) (string, error) {
	root := c.StateDir
	if root == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			return "", fmt.Errorf("box: %w", err)
		}
		root = filepath.Join(cache, "dax", "box")
	}
	return filepath.Join(root, name), nil
}

// Ensure gives the box spec describes, running, with its sidecar and
// under spec's rules: the one there, started again if it stopped, or a
// new one. A box made from other settings is refused, since making it
// again would end every other session's tools in it; a box whose dax
// changed is made again, with a warning, since its mount holds the old
// binary and an executor of another version may not speak this
// session's protocol.
func (c *Client) Ensure(ctx context.Context, spec Spec) (Box, error) {
	b := Box{Name: spec.Name, Dir: spec.Dir, Where: Where{Dir: spec.Dir, UID: spec.UID, GID: spec.GID}}
	home, err := os.UserHomeDir()
	if err != nil {
		return b, fmt.Errorf("box: %w", err)
	}
	if h, err := filepath.EvalSymlinks(home); err == nil {
		home = h
	}
	if err := CheckMounts(spec, home); err != nil {
		return b, err
	}
	bin, err := binaryLabel(spec.Binary)
	if err != nil {
		return b, err
	}
	if err := c.prepare(ctx, &spec); err != nil {
		return b, err
	}
	if spec.Guard {
		// On this machine, where the user's git runs: what it trusts
		// in the project is held read-only in the box.
		mounts, state, err := GuardMounts(ctx, spec.Dir)
		if err != nil {
			return b, fmt.Errorf("box %s: %w", spec.Name, err)
		}
		spec.GuardMounts, spec.GuardState = mounts, state
		b.Guard, b.GuardMounts = state, mounts
		b.Where.Guard = mounts
		if err := checkKataFiles(spec); err != nil {
			return b, err
		}
		if spec.GuardFiles, err = guardFiles(spec); err != nil {
			return b, err
		}
	}
	if err := c.ensure(ctx, spec, bin, true); err != nil {
		return b, err
	}
	b.Image, b.ID = c.running(ctx, spec.Name)
	if spec.Rules.Internet == InternetOff {
		c.notice(fmt.Sprintf("box %s has no internet; a box host profile with internet (--box-profile) opens it", spec.Name))
	}
	switch {
	case !spec.Guard:
		c.notice(fmt.Sprintf("box %s: the repository's .git is writable in this box (box.guard false), so git you run on this machine may run what the box wrote there", spec.Name))
	case b.Guard == GuardOn:
		c.notice(fmt.Sprintf("box %s: the repository's .git is read-only in this box, so commit outside it; box.guard false in your config gives the box full access, as before", spec.Name))
	case b.Guard == GuardNotRepo:
		c.notice(fmt.Sprintf("box %s: the project is not a git repository, so nothing in it is held read-only, and the box can make the project itself a repository; a repository inside it is writable from the box, and git you run there may run what the box wrote", spec.Name))
	}
	return b, nil
}

// running is the digest of the image the container name runs and its
// ID, as docker inspect reports them; empty when it cannot say or says
// something else.
func (c *Client) running(ctx context.Context, name string) (image, id string) {
	out, err := c.Runner.Docker(ctx, "container", "inspect", "--format", "{{.Image}} {{.Id}}", name)
	if err != nil {
		return "", ""
	}
	f := strings.Fields(string(out))
	if len(f) != 2 || !digest.MatchString(f[0]) || !containerID.MatchString(f[1]) {
		return "", ""
	}
	return f[0], f[1]
}

// digest is an image's ID as docker writes it; containerID a
// container's.
var (
	digest      = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	containerID = regexp.MustCompile(`^[0-9a-f]{12,64}$`)
)

// Guarded reports whether the box name is there and was made behind
// the git guard, its repository read-only in it.
func (c *Client) Guarded(ctx context.Context, name string) (bool, error) {
	have, found, err := c.find(ctx, name)
	if err != nil || !found {
		return false, err
	}
	return have.guard != "none", nil
}

// prepare makes what a container of spec's needs before it is made:
// its image, when it is built, and its state directory.
func (c *Client) prepare(ctx context.Context, spec *Spec) error {
	if spec.Build != nil {
		if err := c.ensureImage(ctx, spec.Unit, *spec.Build, spec.Image); err != nil {
			return err
		}
	}
	if spec.Files.State != "" {
		dir, err := c.dataDir(spec.Name)
		if err != nil {
			return err
		}
		if strings.Contains(dir, ":") {
			return fmt.Errorf("box: %s: a path with a colon cannot be mounted", dir)
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("unit %s: state: %w", spec.Unit, err)
		}
	}
	return nil
}

// PrepareImage makes image ready to run: with build set, it is built from
// build unless docker has it (ensureImage); otherwise it is pulled unless
// docker has it. Starting is told before a pull or a build.
func (c *Client) PrepareImage(ctx context.Context, image string, build *Build) error {
	if build != nil {
		return c.ensureImage(ctx, "", *build, image)
	}
	if _, err := c.Runner.Docker(ctx, "image", "inspect", "--format", "{{.Id}}", image); err == nil {
		return nil
	}
	if c.Starting != nil {
		c.Starting(fmt.Sprintf("pulling %s", image))
	}
	if _, err := c.call(ctx, Call{Args: []string{"pull", image}}); err != nil {
		return fmt.Errorf("pull %s: %w", image, err)
	}
	return nil
}

// ensureImage builds tag from b for unit unless docker has it: the
// tag is a hash of the declaration, so an image docker has is this
// declaration's. A unit of "" (PrepareImage's) labels nothing.
func (c *Client) ensureImage(ctx context.Context, unit string, b Build, tag string) error {
	if _, err := c.Runner.Docker(ctx, "image", "inspect", "--format", "{{.Id}}", tag); err == nil {
		return nil
	}
	if c.Starting != nil {
		who := ""
		if unit != "" {
			who = " for unit " + unit
		}
		c.Starting(fmt.Sprintf("building %s%s from %s; it is built once", tag, who, b.Base))
	}
	args := []string{"build"}
	if unit != "" {
		args = append(args, "--label", labelUnit+"="+unit)
	}
	args = append(args, "-t", tag, "-")
	if _, err := c.call(ctx, Call{Args: args, Stdin: []byte(b.Dockerfile())}); err != nil {
		if unit == "" {
			return fmt.Errorf("build %s: %w", tag, err)
		}
		return fmt.Errorf("unit %s: build: %w", unit, err)
	}
	return nil
}

// call runs a Call through the Runner, which must be a CallRunner.
func (c *Client) call(ctx context.Context, call Call) ([]byte, error) {
	cr, ok := c.Runner.(CallRunner)
	if !ok {
		return nil, fmt.Errorf("docker %s: this runner gives docker no environment or input", call.Args[0])
	}
	return cr.DockerCall(ctx, call)
}

// guardRefusal refuses a box made with the git guard set otherwise than
// spec asks: one made without it, which the guard being on by default
// makes the common case, names the command that makes it again; one made
// with it, where the settings now turn it off, says so; the rest say
// that the guard's paths changed.
func guardRefusal(spec Spec, have string) error {
	switch {
	case have == "none" && spec.Guard:
		return fmt.Errorf("box %s was made without the git guard, which is now on by default; run `dax box down` in the project (on the box host, for an ssh box host) and start again, or set box.guard false in your config to keep full access", spec.Name)
	case have != "none" && !spec.Guard:
		return fmt.Errorf("box %s was made with the git guard, which these settings turn off (box.guard false); run `dax box down` in the project (on the box host, for an ssh box host) and start again, or leave box.guard on", spec.Name)
	}
	return fmt.Errorf("box %s was made with another git guard than these settings ask for (box.confine, or the repository's hooks, config, includes or submodules changed); run `dax box down` in the project (on the box host, for an ssh box host) and start again", spec.Name)
}

// ensure is Ensure once the spec is checked. Another session may make
// the same box between find and run; then docker refuses the name, and
// ensure looks again, once, and takes the box that session made.
func (c *Client) ensure(ctx context.Context, spec Spec, bin string, again bool) error {
	have, found, err := c.find(ctx, spec.Name)
	if err != nil {
		return err
	}
	if found && have.spec != specLabel(spec) {
		if have.guard != guardTag(spec) {
			return guardRefusal(spec, have.guard)
		}
		return fmt.Errorf("box %s was made with other settings (image, runtime, limits or user) than these; remove it with `dax box down %s` and start again", spec.Name, spec.Name)
	}
	if err := c.setRules(spec); err != nil {
		return err
	}
	switch {
	case !found:
		err := c.create(ctx, spec, bin)
		if again && errors.Is(err, errInUse) {
			return c.ensure(ctx, spec, bin, false)
		}
		return err
	case have.bin != bin:
		// The engine is checked first: an old Docker refuses before any other
		// session's tools in the box are ended.
		if err := c.checkEngine(ctx, spec.Name); err != nil {
			return err
		}
		c.warn(fmt.Sprintf("dax changed since box %s was made; making it again, which ends any other session's tools in it", spec.Name))
		if err := c.removeBox(ctx, spec.Name); err != nil {
			return err
		}
		// The network goes too: a box made before the gateway was checked keeps
		// its gateway on the network it was made with, and create would reuse it.
		if err := c.removeNetwork(ctx, NetworkName(spec.Name)); err != nil {
			return err
		}
		return c.create(ctx, spec, bin)
	case have.files != spec.GuardFiles:
		// A guarded path was replaced on this machine: the box mounts the
		// old one, which the box would write through.
		c.notice(fmt.Sprintf("box %s: a guarded path changed on this machine, so the box is made again, which ends any other session's tools in it", spec.Name))
		if err := c.removeBox(ctx, spec.Name); err != nil {
			return err
		}
		return c.create(ctx, spec, bin)
	case have.state != "running":
		ip, err := c.proxyIP(ctx, spec.Name)
		if err != nil {
			return err
		}
		if err := c.checkIsolated(ctx, NetworkName(spec.Name), spec.Name); err != nil {
			return err
		}
		if err := c.upSidecar(ctx, spec, bin, ip); err != nil {
			return err
		}
		if _, err := c.Runner.Docker(ctx, "start", spec.Name); err != nil {
			return err
		}
		return c.check(ctx, spec, ip)
	}
	// Running, on a network that must be isolated as a new box's is: one made
	// before dax checked the gateway reaches this machine's services.
	if err := c.checkIsolated(ctx, NetworkName(spec.Name), spec.Name); err != nil {
		return err
	}
	// Its sidecar may have stopped, or been removed, on its own.
	state, sbin, err := c.sidecar(ctx, spec.Name)
	if err != nil {
		return err
	}
	if state == "running" && sbin == bin {
		return nil
	}
	ip, err := c.proxyIP(ctx, spec.Name)
	if err != nil {
		return err
	}
	if err := c.upSidecar(ctx, spec, bin, ip); err != nil {
		return err
	}
	return c.checkProxy(ctx, spec, ip)
}

// removeBox removes the box's container and its sidecar, to make them
// again.
func (c *Client) removeBox(ctx context.Context, name string) error {
	for _, n := range []string{name, ProxyName(name)} {
		if _, err := c.Runner.Docker(ctx, "rm", "-f", n); err != nil {
			return err
		}
	}
	return nil
}

// setRules writes spec's rules to the box's rules file, warning when
// they change those of a box other sessions may share.
func (c *Client) setRules(spec Spec) error {
	dir, err := c.stateDir(spec.Name)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, RulesFile)
	if old, err := ReadRules(path); err == nil && !old.Same(spec.Rules) {
		c.warn(fmt.Sprintf("box %s internet: %s -> %s; applies to every session in the box", spec.Name, old, spec.Rules))
	}
	if err := WriteRules(path, spec.Rules); err != nil {
		return fmt.Errorf("box %s: rules: %w", spec.Name, err)
	}
	return nil
}

// CheckMounts refuses a spec whose mounts would defeat the box or that
// docker would misread: a project at the root, at home or above it,
// whose mount would hand the tools every key and config there (dax's
// own among them), and a path with a colon, where docker's -v splits.
func CheckMounts(spec Spec, home string) error {
	for _, p := range []string{spec.Dir, spec.Binary} {
		if strings.Contains(p, ":") {
			return fmt.Errorf("box: %s: a path with a colon cannot be mounted", p)
		}
	}
	dir := filepath.Clean(spec.Dir)
	if dir == "/" || (home != "" && (dir == home || strings.HasPrefix(home, dir+"/"))) {
		return fmt.Errorf("box: %s holds your home directory, which the box would mount with every key and config in it; start dax in the project's directory", spec.Dir)
	}
	return nil
}

// List is every box and every MCP unit's container, running or not: a
// box, then its units.
func (c *Client) List(ctx context.Context) ([]Info, error) {
	out, err := c.Runner.Docker(ctx, "ps", "-a", "--filter", "label="+Label+"=1", "--format",
		`{{.Names}}\t{{.State}}\t{{.Label "`+labelDir+`"}}\t{{.Label "`+labelRuntime+`"}}\t{{.Label "`+labelUnit+`"}}\t{{.Label "`+labelFiles+`"}}\t{{.Image}}`)
	if err != nil {
		return nil, err
	}
	units, err := c.listUnits(ctx)
	if err != nil {
		return nil, err
	}
	var all []Info
	for _, line := range lines(out) {
		f := strings.Split(line, "\t")
		for len(f) < 7 {
			f = append(f, "")
		}
		info := Info{Name: f[0], State: f[1], Dir: f[2], Runtime: f[3], Unit: f[4], Files: f[5], Image: f[6], Internet: "?"}
		if info.Unit == "" {
			// A box made before units were.
			info.Unit, info.Files = DefaultUnit, Files{Project: FilesRW}.String()
		}
		if dir, err := c.stateDir(info.Name); err == nil {
			if r, err := ReadRules(filepath.Join(dir, RulesFile)); err == nil {
				info.Internet = r.String()
			}
		}
		all = append(all, info)
		for _, u := range units {
			if u.Of == info.Name {
				all = append(all, u)
			}
		}
	}
	// Units whose box is gone, which down removes too.
	for _, u := range units {
		if !slices.ContainsFunc(all, func(i Info) bool { return i.Name == u.Name }) {
			all = append(all, u)
		}
	}
	return all, nil
}

// Remove stops and removes the box name, its MCP units, and each one's
// sidecar, network and rules; a container that is not a box is refused.
// What a box left behind without itself (a sidecar, a network, a unit)
// is removed too. The units' state directories (and the box's) are kept
// unless state, since a unit's state, an index, outlives its container.
func (c *Client) Remove(ctx context.Context, name string, state bool) error {
	_, found, err := c.find(ctx, name)
	if err != nil {
		return err
	}
	units, err := c.listUnits(ctx)
	if err != nil {
		return err
	}
	left := false
	for _, u := range units {
		if u.Of != name {
			continue
		}
		left = true
		if _, err := c.removeContainer(ctx, u.Name, true); err != nil {
			return err
		}
	}
	there, err := c.removeContainer(ctx, name, found)
	if err != nil {
		return err
	}
	if state {
		// The box's and its units' state directories, those of units
		// removed before too: each is named for its container, the box's
		// name or that and a unit's.
		dirs, err := c.dataDirs(name)
		if err != nil {
			return err
		}
		for _, d := range dirs {
			left = true
			if err := os.RemoveAll(d); err != nil {
				return fmt.Errorf("box: state of %s: %w", filepath.Base(d), err)
			}
		}
	}
	if !there && !left {
		return fmt.Errorf("no box %s", name)
	}
	return nil
}

// dataDirs are the state directories there are of box name: its own,
// and its units', named for their containers (UnitName).
func (c *Client) dataDirs(name string) ([]string, error) {
	own, err := c.dataDir(name)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Dir(own))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("box: state: %w", err)
	}
	var dirs []string
	for _, e := range entries {
		if n := e.Name(); e.IsDir() && (n == name || strings.HasPrefix(n, name+"-")) {
			dirs = append(dirs, filepath.Join(filepath.Dir(own), n))
		}
	}
	return dirs, nil
}

// RunArgs are docker's arguments that make the box: no capabilities
// and no way to gain any, a read-only root file system with memory for
// /tmp and the home, the limits, two mounts, the project at its own
// path and dax read-only, its state directory (stateDir) when its unit
// keeps one, and its internal network alone, with its sidecar at
// proxyIP as the proxy every command is told of. Its process does
// nothing but keep it up; the tools run in the executors docker exec
// starts.
func RunArgs(spec Spec, bin, proxyIP, stateDir string) []string {
	proxy := "http://" + proxyIP + ":" + ProxyPort
	args := []string{
		"run", "-d", "--init",
		"--name", spec.Name,
		"--label", Label + "=1",
		"--label", labelDir + "=" + spec.Dir,
		"--label", labelRuntime + "=" + spec.Runtime,
		"--label", labelSpec + "=" + specLabel(spec),
		"--label", labelBinary + "=" + bin,
		"--label", labelUnit + "=" + spec.unit(),
		"--label", labelFiles + "=" + Files{Project: FilesRW, State: spec.Files.State}.String(),
		"--label", labelGuard + "=" + guardTag(spec),
		"--label", labelGuardFiles + "=" + spec.GuardFiles,
		"--runtime", spec.Runtime,
		"--user", strconv.Itoa(spec.UID) + ":" + strconv.Itoa(spec.GID),
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
		"--read-only",
		"--tmpfs", "/tmp:exec",
		"--tmpfs", Home + ":exec,mode=1777",
		"-e", "HOME=" + Home,
		// The Go image's GOPATH, /go, is on the read-only root: its
		// module cache goes in the home with the build cache.
		"-e", "GOPATH=" + Home + "/go",
		"-e", "HTTP_PROXY=" + proxy, "-e", "HTTPS_PROXY=" + proxy,
		"-e", "http_proxy=" + proxy, "-e", "https_proxy=" + proxy,
		"-e", "NO_PROXY=localhost,127.0.0.1", "-e", "no_proxy=localhost,127.0.0.1",
		"--memory", spec.Memory, "--memory-swap", spec.Memory,
		"--cpus", strconv.FormatFloat(spec.CPUs, 'f', -1, 64),
		"--pids-limit", strconv.FormatInt(spec.Pids, 10),
		"--network", NetworkName(spec.Name),
		"-v", spec.Dir + ":" + spec.Dir,
		"-w", spec.Dir,
		"-v", spec.Binary + ":" + Binary + ":ro",
	}
	// Over the read-write project, after it: what git on this machine
	// trusts and runs, which nothing in the box may change (guardArgs).
	args = append(args, guardArgs(spec)...)
	args = append(args, guardedEnvArgs(spec)...)
	args = append(args, stateArgs(spec, stateDir)...)
	if !hostKernel(spec.Runtime) {
		// A sandbox's processes are not this machine's: gVisor's and
		// Kata's are counted by their own kernel, so --pids-limit, a
		// cgroup on this machine, does not reach them. A process limit
		// for the box's user does, enforced by that kernel.
		pids := strconv.FormatInt(spec.Pids, 10)
		args = append(args, "--ulimit", "nproc="+pids+":"+pids)
	}
	return append(args, spec.Image, "sleep", "infinity")
}

// unit is the spec's unit's name: DefaultUnit for a box made with none.
func (s Spec) unit() string {
	if s.Unit == "" {
		return DefaultUnit
	}
	return s.Unit
}

// stateArgs mount a unit's state directory, when it keeps one.
func stateArgs(spec Spec, stateDir string) []string {
	if spec.Files.State == "" {
		return nil
	}
	return []string{"-v", stateDir + ":" + StatePath, "-e", "DAX_UNIT_STATE=" + StatePath}
}

// UnitRunArgs are docker's arguments that make an MCP unit's
// container: hardened as the box is, its own image, the project at its
// own path only when the unit has it (ro or rw), its state directory,
// its secrets named and valued in docker's own environment alone, its
// own internal network with its sidecar at proxyIP, and no dax. Its
// process does nothing but keep it up; the unit's server runs in it by
// docker exec (StartProc).
func UnitRunArgs(spec Spec, proxyIP, stateDir string) []string {
	proxy := "http://" + proxyIP + ":" + ProxyPort
	args := []string{
		"run", "-d", "--init",
		"--name", spec.Name,
		"--label", labelOf + "=" + spec.Of,
		"--label", labelUnit + "=" + spec.Unit,
		"--label", labelFiles + "=" + spec.Files.String(),
		"--label", labelDir + "=" + spec.Dir,
		"--label", labelRuntime + "=" + spec.Runtime,
		"--label", labelSpec + "=" + unitSpecLabel(spec),
		"--label", labelGuard + "=" + guardTag(spec),
		"--label", labelGuardFiles + "=" + spec.GuardFiles,
		"--runtime", spec.Runtime,
		"--user", strconv.Itoa(spec.UID) + ":" + strconv.Itoa(spec.GID),
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
		"--read-only",
		"--tmpfs", "/tmp:exec",
		"--tmpfs", Home + ":exec,mode=1777",
		"-e", "HOME=" + Home,
		"-e", "HTTP_PROXY=" + proxy, "-e", "HTTPS_PROXY=" + proxy,
		"-e", "http_proxy=" + proxy, "-e", "https_proxy=" + proxy,
		"-e", "NO_PROXY=localhost,127.0.0.1", "-e", "no_proxy=localhost,127.0.0.1",
		// Node's own fetch reads the proxy variables only when told to.
		"-e", "NODE_USE_ENV_PROXY=1",
		"--memory", spec.Memory, "--memory-swap", spec.Memory,
		"--cpus", strconv.FormatFloat(spec.CPUs, 'f', -1, 64),
		"--pids-limit", strconv.FormatInt(spec.Pids, 10),
		"--network", NetworkName(spec.Name),
	}
	switch spec.Files.Project {
	case FilesRO:
		args = append(args, "-v", spec.Dir+":"+spec.Dir+":ro", "-w", spec.Dir)
	case FilesRW:
		// Held as the box is, when the box is guarded (unitSpec).
		args = append(args, "-v", spec.Dir+":"+spec.Dir, "-w", spec.Dir)
		args = append(args, guardArgs(spec)...)
		args = append(args, guardedEnvArgs(spec)...)
	}
	args = append(args, stateArgs(spec, stateDir)...)
	for _, name := range sortedNames(spec.Secrets) {
		// The name alone: docker takes the value from its own
		// environment (Call.Env), so it is in no argument and no label.
		args = append(args, "-e", name)
	}
	if !hostKernel(spec.Runtime) {
		pids := strconv.FormatInt(spec.Pids, 10)
		args = append(args, "--ulimit", "nproc="+pids+":"+pids)
	}
	return append(args, spec.Image, "sleep", "infinity")
}

// hostKernel reports whether runtime runs a container's processes on
// this machine's kernel, as runc does, where --pids-limit holds and a
// user's process limit would count the user's every process here.
func hostKernel(runtime string) bool {
	return runtime == "runc" || runtime == "io.containerd.runc.v2"
}

// SidecarArgs are docker's arguments that make box spec's sidecar: the
// box's image and dax under runc, as hardened as the box and smaller,
// on the egress network and on the box's network at ip, with the box's
// rules directory read-only, running dax's proxy, which listens on its
// address on the box's network alone: the egress network, which every
// box's sidecar shares, never reaches it.
func SidecarArgs(spec Spec, bin, ip, rulesDir string) []string {
	image := spec.SidecarImage
	if image == "" {
		image = spec.Image
	}
	return []string{
		"run", "-d", "--init",
		"--name", ProxyName(spec.Name),
		"--label", labelProxy + "=" + spec.Name,
		"--label", labelBinary + "=" + bin,
		"--runtime", ProxyRuntime,
		"--user", strconv.Itoa(spec.UID) + ":" + strconv.Itoa(spec.GID),
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
		"--read-only",
		"--memory", "128m", "--memory-swap", "128m",
		"--pids-limit", "64",
		"--network", "name=" + EgressNetwork,
		"--network", "name=" + NetworkName(spec.Name) + ",ip=" + ip,
		"-v", spec.Binary + ":" + Binary + ":ro",
		"-v", rulesDir + ":" + RulesMount + ":ro",
		image,
		Binary, "box", "proxy", "--listen", ip + ":" + ProxyPort, "--rules", RulesMount + "/" + RulesFile,
	}
}

func (c *Client) create(ctx context.Context, spec Spec, bin string) error {
	if c.Starting != nil {
		c.Starting(fmt.Sprintf("starting box %s (%s under %s); a first start pulls the image", spec.Name, spec.Image, spec.Runtime))
	}
	ip, err := c.boxNetwork(ctx, spec.Name)
	if err != nil {
		return err
	}
	if err := c.upSidecar(ctx, spec, bin, ip); err != nil {
		return err
	}
	data, err := c.dataDir(spec.Name)
	if err != nil {
		return err
	}
	if _, err := c.Runner.Docker(ctx, RunArgs(spec, bin, ip, data)...); err != nil {
		if isUnknownRuntime(err) {
			return fmt.Errorf("box %s: %w: %s; register it with docker (docs/sandbox.md, \"Runtimes\") or name another in the box host's config", spec.Name, ErrRuntime, spec.Runtime)
		}
		if strings.Contains(err.Error(), "is already in use") {
			return fmt.Errorf("box %s: %w", spec.Name, errInUse)
		}
		return fmt.Errorf("box %s: %w", spec.Name, err)
	}
	return c.check(ctx, spec, ip)
}

// egressNetwork makes the network sidecars reach the internet through,
// unless it is there.
func (c *Client) egressNetwork(ctx context.Context) error {
	if _, err := c.Runner.Docker(ctx, "network", "inspect", "-f", "{{.Name}}", EgressNetwork); err == nil {
		return nil
	}
	if _, err := c.Runner.Docker(ctx, "network", "create", "--label", Label+"=1", EgressNetwork); err != nil && !strings.Contains(err.Error(), "already exists") {
		return fmt.Errorf("box: network %s: %w", EgressNetwork, err)
	}
	return nil
}

// isolatedGateway is the bridge option that gives an internal network no
// gateway address on this machine. An internal network otherwise keeps one,
// and a container on it reaches every service this machine listens on at
// all its addresses through it, verified under runsc and runc with Docker
// 29: a box or an MCP unit running a registry's code could talk to a
// development server or a database here. It needs Docker 28 or newer.
const isolatedGateway = "com.docker.network.bridge.gateway_mode_ipv4=isolated"

// boxNetwork makes box name's internal network, unless it is there, and
// gives the address its sidecar has on it. The network's bridge has no
// address on this machine (isolatedGateway), so nothing on it reaches this
// machine's own services; its containers reach each other, and the sidecar
// the internet through the egress network. docker gives a fixed address
// only on a network made with a subnet, so the network is made once to
// learn a subnet docker has free, and again with it.
func (c *Client) boxNetwork(ctx context.Context, name string) (string, error) {
	if err := c.checkEngine(ctx, name); err != nil {
		return "", err
	}
	if ip, err := c.proxyIP(ctx, name); err == nil {
		if err := c.checkIsolated(ctx, NetworkName(name), name); err != nil {
			return "", err
		}
		return ip, nil
	}
	nw := NetworkName(name)
	labels := []string{"--label", Label + "=1", "--label", labelOwner + "=" + name}
	if _, err := c.Runner.Docker(ctx, append(append([]string{"network", "create", "--internal", "-o", isolatedGateway}, labels...), nw)...); err != nil {
		return "", fmt.Errorf("box %s: network: %w", name, err)
	}
	subnet, err := c.subnet(ctx, nw)
	if _, rmErr := c.Runner.Docker(ctx, "network", "rm", nw); rmErr != nil && err == nil {
		err = rmErr
	}
	if err != nil {
		return "", fmt.Errorf("box %s: network: %w", name, err)
	}
	if _, err := c.Runner.Docker(ctx, append(append([]string{"network", "create", "--internal", "-o", isolatedGateway, "--subnet", subnet.String()}, labels...), nw)...); err != nil {
		return "", fmt.Errorf("box %s: network: %w", name, err)
	}
	// The read-back catches a network the option did not reach. A docker
	// that echoes the option without honouring it is refused by checkEngine
	// before anything is made; a network found not isolated is removed
	// rather than used.
	ok, err := c.isolatedNetwork(ctx, nw)
	if err != nil {
		err = fmt.Errorf("box %s: network: %w", name, err)
	} else if !ok {
		err = fmt.Errorf("box %s: network %s: docker did not isolate its gateway, so the box's network would reach this machine's services; it is removed", name, nw)
	}
	if err != nil {
		if _, rmErr := c.Runner.Docker(ctx, "network", "rm", nw); rmErr != nil {
			err = errors.Join(err, rmErr)
		}
		return "", err
	}
	return sidecarIP(subnet)
}

// engineVersion is a Docker Engine server version as `docker version` prints
// it, read for its major number alone: the digits before the first dot
// (28.1.1-rc1 is 28).
var engineVersion = regexp.MustCompile(`^(\d+)\.`)

// checkEngine is an error unless the Docker Engine is 28 or newer, the
// version an isolated gateway needs. Docker 27 and older may read the option
// back as set and keep a gateway anyway; 27 is not checked, so the read-back
// alone cannot tell. The version is asked once per Client; a version that
// cannot be read, or is not a version, is refused.
func (c *Client) checkEngine(ctx context.Context, box string) error {
	c.engineMu.Lock()
	defer c.engineMu.Unlock()
	if !c.asked {
		out, err := c.Runner.Docker(ctx, "version", "--format", "{{.Server.Version}}")
		if err != nil {
			return fmt.Errorf("box %s: Docker Engine version: %w", box, err)
		}
		c.engine, c.asked = strings.TrimSpace(string(out)), true
	}
	if m := engineVersion.FindStringSubmatch(c.engine); m != nil {
		if major, err := strconv.Atoi(m[1]); err == nil && major >= 28 {
			return nil
		}
	}
	return fmt.Errorf("box %s: Docker Engine %q is not known to be 28 or newer, which a box's network needs to have no gateway on this machine; update Docker", box, c.engine)
}

// isolatedNetwork reports whether network nw has the gateway option the box
// needs (isolatedGateway's value): an answer of any other value, empty
// included, is not isolated.
func (c *Client) isolatedNetwork(ctx context.Context, nw string) (bool, error) {
	out, err := c.Runner.Docker(ctx, "network", "inspect", "-f", `{{index .Options "com.docker.network.bridge.gateway_mode_ipv4"}}`, nw)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) == "isolated", nil
}

// checkIsolated is an error unless the Docker Engine is 28 or newer
// (checkEngine) and network nw, the box's, is isolated. A network made
// before the option was checked keeps a gateway on this machine, and a box
// whose network is there cannot have it swapped under it: the person
// removes the box and starts again.
func (c *Client) checkIsolated(ctx context.Context, nw, box string) error {
	if err := c.checkEngine(ctx, box); err != nil {
		return err
	}
	ok, err := c.isolatedNetwork(ctx, nw)
	if err != nil {
		return fmt.Errorf("box %s: network %s: %w", box, nw, err)
	}
	if !ok {
		return fmt.Errorf("box %s: network %s does not isolate its gateway (it was made before dax checked that), so a box on it would reach this machine's services; run `dax box down %s` and start again", box, nw, box)
	}
	return nil
}

// removeNetwork removes network nw when it is there: one that is gone is no
// error.
func (c *Client) removeNetwork(ctx context.Context, nw string) error {
	if _, err := c.Runner.Docker(ctx, "network", "rm", nw); err != nil && !strings.Contains(err.Error(), "not found") && !strings.Contains(err.Error(), "No such network") {
		return err
	}
	return nil
}

// proxyIP is the address box name's sidecar has on the box's network,
// which must be there.
func (c *Client) proxyIP(ctx context.Context, name string) (string, error) {
	subnet, err := c.subnet(ctx, NetworkName(name))
	if err != nil {
		return "", fmt.Errorf("box %s: its network is gone (%w); remove it with `dax box down %s` and start again", name, err, name)
	}
	return sidecarIP(subnet)
}

// subnet is network nw's first IPv4 subnet.
func (c *Client) subnet(ctx context.Context, nw string) (netip.Prefix, error) {
	out, err := c.Runner.Docker(ctx, "network", "inspect", "-f", "{{range .IPAM.Config}}{{.Subnet}} {{end}}", nw)
	if err != nil {
		return netip.Prefix{}, err
	}
	for _, f := range strings.Fields(string(out)) {
		if p, err := netip.ParsePrefix(f); err == nil && p.Addr().Is4() {
			return p.Masked(), nil
		}
	}
	return netip.Prefix{}, fmt.Errorf("network %s has no IPv4 subnet", nw)
}

// sidecarIP is the sidecar's address in subnet: the second address after
// the network's first. An isolated network has no gateway, so docker gives
// the box the first (.1) and the sidecar the one after it (.2).
func sidecarIP(subnet netip.Prefix) (string, error) {
	ip := subnet.Addr().Next().Next()
	if !subnet.Contains(ip) {
		return "", fmt.Errorf("subnet %s is too small for a sidecar", subnet)
	}
	return ip.String(), nil
}

// sidecar is the state of box name's sidecar and the dax it was made
// with; "" when it is gone.
func (c *Client) sidecar(ctx context.Context, name string) (state, bin string, err error) {
	out, err := c.Runner.Docker(ctx, "ps", "-a", "--filter", "label="+labelProxy+"="+name, "--format", `{{.State}}\t{{.Label "`+labelBinary+`"}}`)
	if err != nil {
		return "", "", err
	}
	ls := lines(out)
	if len(ls) == 0 {
		return "", "", nil
	}
	state, bin, _ = strings.Cut(ls[0], "\t")
	return state, bin, nil
}

// upSidecar gives box spec's sidecar running with this dax: the one
// there, started if it stopped, or a new one when it is gone or holds
// another dax. One another session makes meanwhile is taken as it is.
func (c *Client) upSidecar(ctx context.Context, spec Spec, bin, ip string) error {
	state, sbin, err := c.sidecar(ctx, spec.Name)
	if err != nil {
		return err
	}
	switch {
	case state == "running" && sbin == bin:
		return nil
	case state != "" && sbin == bin:
		if _, err := c.Runner.Docker(ctx, "start", ProxyName(spec.Name)); err != nil {
			return fmt.Errorf("box %s: sidecar: %w", spec.Name, err)
		}
		return nil
	case state != "":
		if _, err := c.Runner.Docker(ctx, "rm", "-f", ProxyName(spec.Name)); err != nil {
			return fmt.Errorf("box %s: sidecar: %w", spec.Name, err)
		}
	}
	if err := c.egressNetwork(ctx); err != nil {
		return err
	}
	dir, err := c.stateDir(spec.Name)
	if err != nil {
		return err
	}
	if strings.Contains(dir, ":") {
		return fmt.Errorf("box: %s: a path with a colon cannot be mounted", dir)
	}
	if _, err := c.Runner.Docker(ctx, SidecarArgs(spec, bin, ip, dir)...); err != nil && !strings.Contains(err.Error(), "is already in use") {
		return fmt.Errorf("box %s: sidecar: %w", spec.Name, err)
	}
	return nil
}

// check makes sure the box stayed up, its dax runs there and its proxy
// answers it.
func (c *Client) check(ctx context.Context, spec Spec, ip string) error {
	have, found, err := c.find(ctx, spec.Name)
	if err != nil {
		return err
	}
	if !found || have.state != "running" {
		logs, _ := c.Runner.Docker(ctx, "logs", "--tail", "20", spec.Name)
		return fmt.Errorf("box %s did not stay up (its image needs sleep): %s", spec.Name, strings.TrimSpace(string(logs)))
	}
	if _, err := c.Runner.Docker(ctx, "exec", spec.Name, Binary, "execute", "--help"); err != nil {
		return fmt.Errorf("box %s cannot run dax (%w): its image needs bash, sh, git and a glibc at least as new as the one dax was built against; an image without glibc (alpine) needs a dax built with CGO_ENABLED=0", spec.Name, err)
	}
	return c.checkProxy(ctx, spec, ip)
}

// checkProxy asks, from inside the box, whether its sidecar answers.
func (c *Client) checkProxy(ctx context.Context, spec Spec, ip string) error {
	if _, err := c.Runner.Docker(ctx, "exec", spec.Name, Binary, "box", "proxy", "--check", ip+":"+ProxyPort); err != nil {
		logs, _ := c.Runner.Docker(ctx, "logs", "--tail", "20", ProxyName(spec.Name))
		return fmt.Errorf("box %s: its sidecar %s does not answer (%w): %s", spec.Name, ProxyName(spec.Name), err, strings.TrimSpace(string(logs)))
	}
	return nil
}

// found is a container's state and labels: its spec, dax, guard tag and
// the guard's files (guardFiles).
type found struct{ state, spec, bin, guard, files string }

// find is the box name's state and labels; false when there is none.
func (c *Client) find(ctx context.Context, name string) (found, bool, error) {
	out, err := c.Runner.Docker(ctx, "ps", "-a", "--filter", "label="+Label+"=1", "--filter", "name=^"+name+"$", "--format",
		`{{.State}}\t{{.Label "`+labelSpec+`"}}\t{{.Label "`+labelBinary+`"}}\t{{.Label "`+labelGuard+`"}}\t{{.Label "`+labelGuardFiles+`"}}`)
	if err != nil {
		return found{}, false, err
	}
	ls := lines(out)
	if len(ls) == 0 {
		return found{}, false, nil
	}
	f := strings.Split(ls[0], "\t")
	for len(f) < 5 {
		f = append(f, "")
	}
	return found{state: f[0], spec: f[1], bin: f[2], guard: guardOf(f[3]), files: f[4]}, true, nil
}

// guardOf is a container's guard tag label as found: "none" when it has
// none, as a box made before the guard was has.
func guardOf(label string) string {
	if label == "" {
		return "none"
	}
	return label
}

func (c *Client) warn(msg string) {
	if c.Warn != nil {
		c.Warn(msg)
	}
}

func (c *Client) notice(msg string) {
	if c.Notice != nil {
		c.Notice(msg)
	}
}

// specLabel is a hash of what the box was made from, but its dax and
// its rules: a box made from other settings is another box. "egress"
// marks a box made behind a sidecar, so one made before is refused.
func specLabel(s Spec) string {
	h := sha256.New()
	words := []string{s.Dir, s.Image, s.Runtime, s.Memory, strconv.FormatFloat(s.CPUs, 'f', -1, 64), strconv.FormatInt(s.Pids, 10), strconv.Itoa(s.UID), strconv.Itoa(s.GID), "egress"}
	if s.Files.State != "" {
		// Only when it keeps one, so a box made before state was is the
		// same box.
		words = append(words, "state")
	}
	if g := guardLabel(s); g != "" {
		// Likewise only with a guard: the state and every mount, so a
		// repository whose hooks, config or submodules changed is another
		// box.
		words = append(words, "guard", g)
	}
	for _, v := range words {
		h.Write([]byte(v))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// unitSpecLabel is a hash of what an MCP unit's container was made
// from: its declaration (its secrets by reference, never by value), the
// project it mounts and its user. Its git guard is not in it: guardTag
// and guardFiles are kept apart, so a guard that changed makes the unit
// again (ensureUnit), where a declaration that changed is refused.
func unitSpecLabel(s Spec) string {
	h := sha256.New()
	words := []string{s.Of, s.Unit, s.Decl, s.Dir, s.Image, strconv.Itoa(s.UID), strconv.Itoa(s.GID)}
	for _, v := range words {
		h.Write([]byte(v))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// binaryLabel names the dax at path as it is now: its path, size and
// modification time. `go install` writes a new file, which a box's
// mount does not see, so a label that differs is a box to make again.
func binaryLabel(path string) (string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("box: dax binary: %w", err)
	}
	sum := sha256.Sum256([]byte(path))
	return fmt.Sprintf("%s-%d-%d", hex.EncodeToString(sum[:4]), fi.Size(), fi.ModTime().UnixNano()), nil
}

func lines(b []byte) []string {
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// Quote is argv as a command line cmdline.Split reads back, for
// printing: a word with anything but letters, digits and -_./:=@,+ is
// single-quoted.
func Quote(argv []string) string {
	words := make([]string, len(argv))
	for i, w := range argv {
		safe := w != ""
		for _, r := range w {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:=@,+", r)) {
				safe = false
				break
			}
		}
		if safe {
			words[i] = w
		} else {
			words[i] = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
		}
	}
	return strings.Join(words, " ")
}
