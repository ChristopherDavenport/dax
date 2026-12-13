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
	"errors"
	"fmt"
	"math"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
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
	// labelLifetime is the box's lifetime, kept or process; labelID and
	// labelProject are a process box's per-run id and its project's name,
	// which `dax box down` and `status` find its project's boxes by.
	labelLifetime = "dax.box.lifetime"
	labelID       = "dax.box.id"
	labelProject  = "dax.box.project"
	// labelFetch names the box a fetch's containers and networks are for:
	// a fetch has its own network and sidecar, made for it and removed
	// after it.
	labelFetch = "dax.box.fetch"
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
	// (the box: rw), and its state directory at StatePath. A clone box
	// (Files.Project clone) mounts Mounts instead, and Dir not at all.
	Files Files
	// Mounts are a clone box's mounts, in order (see Prepared); Workdir is
	// where the box starts, Dir when empty.
	Mounts  []Mount
	Workdir string
	// Env are variables the box sets, "NAME=value": the ecosystems' offline
	// settings (CacheSet.Env). A clone box gets them, after the default
	// variables, so these win (docker takes the last value of a name).
	Env []string
	// Tmpfs are directories a clone box makes tmpfs, each owned by the box's
	// user (CacheSet.Tmpfs), where its caches' parents are.
	Tmpfs []string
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
	// Guard asks for the box's git guard (box.confine "workspace"):
	// Ensure computes GuardMounts for Dir on this machine and the box
	// mounts them read-only over the project. GuardState and GuardMounts
	// are what it found; both are in the spec label.
	Guard       bool
	GuardState  string
	GuardMounts []string
	// Project is the project's name, NameFor(Dir), which is the box's name
	// for a kept box and not for a process box, whose name has the ID. It
	// is what HostedCommand names the project by (--project), and what
	// `dax box down` and `status` find a project's boxes by.
	Project string
	// Lifetime is LifetimeKept or LifetimeProcess; "" is kept. A process
	// box is made by its box daemon, and with no internet it has no
	// network at all (offline).
	Lifetime string
	// ID is a process box's per-run id, eight hex digits, in its name and
	// its labels; empty for a kept box.
	ID string
	// StateKey, when set, is the name a unit's state directory is kept
	// under in place of Name, so a process box's units keep their state
	// across runs: the project's, not the container's.
	StateKey string
}

// Mount is a mount of a clone-mode box, in order: a bind of a host
// directory or a named volume.
type Mount struct {
	Volume   bool   `json:"volume,omitempty"` // Source is a docker volume's name
	Source   string `json:"source"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"ro,omitempty"`
}

// Box is a running box. Guard is its git guard's state when one was
// asked for (GuardOn, GuardNotRepo, GuardClones), "" otherwise.
type Box struct {
	Name, Dir string
	// Project is the name --project gives the box, as Spec.Project; empty
	// is Name.
	Project string
	// Mounts and Workdir are the box's, as its Spec: a clone box's clones
	// and overlays, and where it starts. An MCP unit of the box mounts the
	// same (see UnitRunArgs).
	Mounts  []Mount
	Workdir string
	// Env and Tmpfs are the box's, as its Spec: the variables it sets and
	// the directories it makes tmpfs.
	Env   []string
	Tmpfs []string
	Guard string
	// Image is the digest of the image the box's container runs
	// (sha256:...), and ID the container's ID, as docker reports them
	// once the box is up; empty when docker did not say.
	Image, ID string
}

// HostedCommand is the program and its arguments that start `dax
// execute` in b, speaking MCP on its standard input and output, as the
// box host starts it for a session (agentworkspace RFC 0001 §12 for a
// container): the workspace's kind container, its ref the digest of
// the image the box runs, its instance the container's ID, its host
// host, the box host's machine, its root the project's directory, and
// the project's name as the project's identity (--project, Project, or
// the box's name when it has none), which dax
// sessions list and memory go by and a rebuild does not change. A box
// whose image digest and container docker did not report has none: dax
// execute refuses a container named by anything but its image's
// digest, so the box host refuses it first, saying why.
func (b Box) HostedCommand(host string) ([]string, error) {
	if b.Image == "" || b.ID == "" {
		return nil, fmt.Errorf("docker did not report box %s's image digest and container ID, which its executor names (agentworkspace RFC 0001 §12); see docker container inspect %s", b.Name, b.Name)
	}
	project := b.Project
	if project == "" {
		project = b.Name
	}
	argv := []string{"docker", "exec", "-i", b.Name, Binary, "execute", "--root", b.Dir, "--kind", "container", "--ref", b.Image, "--instance", b.ID, "--project", project}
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
	// StateRoot is where each process box's state directory is kept: its
	// lock, socket, token, daemon log and result. Empty is dax/box under
	// $XDG_STATE_HOME, else under ~/.local/state.
	StateRoot string
	// LookupEnv resolves an env: secret; nil is os.LookupEnv, the box
	// host's own environment.
	LookupEnv func(string) (string, bool)
	// DockerPath is the docker program StartProc runs a unit's server
	// with; empty is docker on PATH.
	DockerPath string
	// Timing, when set, is told how long each phase of a clone box's finish
	// took, by the phase's name, once that phase finished without an error.
	// It does not change what the finish does.
	Timing func(phase string, d time.Duration)
	// runBack, when set, runs a clone box's throwaway branch-back container
	// in place of docker run with argv; tests set it.
	runBack func(ctx context.Context, argv []string) error
	// runFetch, when set, runs a fetch's download or ingest container with
	// argv and returns its stdout in place of docker run; tests set it.
	runFetch func(ctx context.Context, argv []string) ([]byte, error)
	// dockerOK is set once checkDockerVersion found the docker server new
	// enough, so each Client asks once; a refusal is asked again. It is a
	// pointer, which a copy of the Client shares, and it is made by
	// dockerFlag; a nil one is not yet made.
	dockerOK *atomic.Bool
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

// stateKey is the name the spec's state directory is kept under: its
// StateKey, else its container's name.
func (s Spec) stateKey() string {
	if s.StateKey != "" {
		return s.StateKey
	}
	return s.Name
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
	b := Box{Name: spec.Name, Dir: spec.Dir, Project: spec.Project, Mounts: spec.Mounts, Workdir: spec.Workdir, Env: spec.Env, Tmpfs: spec.Tmpfs}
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
		if spec.Files.Project == FilesClone {
			// The clones are the guard: the host's .git is not in the box
			// at all, so there is nothing to mount read-only.
			spec.GuardState = GuardClones
		} else {
			// On this machine, where the user's git runs: what it trusts
			// in the project is held read-only in the box.
			mounts, state, err := GuardMounts(ctx, spec.Dir)
			if err != nil {
				return b, fmt.Errorf("box %s: %w", spec.Name, err)
			}
			spec.GuardMounts, spec.GuardState = mounts, state
		}
		b.Guard = spec.GuardState
	}
	if err := c.ensure(ctx, spec, bin, true); err != nil {
		return b, err
	}
	b.Image, b.ID = c.running(ctx, spec.Name)
	if spec.Rules.Internet == InternetOff {
		c.notice(fmt.Sprintf("box %s has no internet; a box host profile with internet (--box-profile) opens it", spec.Name))
	}
	if b.Guard == GuardOn {
		c.notice(fmt.Sprintf("box %s: the repository is read-only in this box (box.confine workspace); commit outside it", spec.Name))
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
		dir, err := c.dataDir(spec.stateKey())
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

// ensureImage builds tag from b for unit unless docker has it: the
// tag is a hash of the declaration, so an image docker has is this
// declaration's.
func (c *Client) ensureImage(ctx context.Context, unit string, b Build, tag string) error {
	if _, err := c.Runner.Docker(ctx, "image", "inspect", "--format", "{{.Id}}", tag); err == nil {
		return nil
	}
	if c.Starting != nil {
		c.Starting(fmt.Sprintf("building %s for unit %s from %s; it is built once", tag, unit, b.Base))
	}
	if _, err := c.call(ctx, Call{Args: []string{"build", "--label", labelUnit + "=" + unit, "-t", tag, "-"}, Stdin: []byte(b.Dockerfile())}); err != nil {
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
			return fmt.Errorf("box %s was made with another git guard than these settings ask for (box.confine workspace, or the repository's hooks, config or submodules changed); remove it with `dax box down %s` and start again", spec.Name, spec.Name)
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
		c.warn(fmt.Sprintf("dax changed since box %s was made; making it again, which ends any other session's tools in it", spec.Name))
		for _, n := range []string{spec.Name, ProxyName(spec.Name)} {
			if _, err := c.Runner.Docker(ctx, "rm", "-f", n); err != nil {
				return err
			}
		}
		// The network goes too: a box made before the gateway was checked keeps
		// its gateway on the network it was made with, and create would reuse it.
		if err := c.removeNetwork(ctx, NetworkName(spec.Name)); err != nil {
			return err
		}
		return c.create(ctx, spec, bin)
	case have.state != "running":
		var ip string
		if !spec.offline() {
			var err error
			if ip, err = c.proxyIP(ctx, spec.Name); err != nil {
				return err
			}
			if err := c.checkIsolated(ctx, NetworkName(spec.Name), spec.Name); err != nil {
				return err
			}
			if err := c.upSidecar(ctx, spec, bin, ip); err != nil {
				return err
			}
		}
		if _, err := c.Runner.Docker(ctx, "start", spec.Name); err != nil {
			return err
		}
		return c.check(ctx, spec, ip)
	}
	if spec.offline() {
		// No sidecar to have stopped: its box is as it was made.
		return nil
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

// Boxes are the names of project's boxes: its kept box, named for the
// project, when it is there, and then each process box that carries the
// project's name (labelProject).
func (c *Client) Boxes(ctx context.Context, project string) ([]string, error) {
	var names []string
	if _, found, err := c.find(ctx, project); err != nil {
		return nil, err
	} else if found {
		names = append(names, project)
	}
	out, err := c.Runner.Docker(ctx, "ps", "-a", "--filter", "label="+labelProject+"="+project, "--format", "{{.Names}}")
	if err != nil {
		return nil, err
	}
	return append(names, lines(out)...), nil
}

// Remove stops and removes the box name, its MCP units, and each one's
// sidecar, network and rules; a container that is not a box is refused.
// What a box left behind without itself (a sidecar, a network, a unit)
// is removed too. The units' state directories (and the box's) are kept
// unless state, since a unit's state, an index, outlives its container.
func (c *Client) Remove(ctx context.Context, name string, state bool) error {
	have, found, err := c.find(ctx, name)
	if err != nil {
		return err
	}
	units, err := c.listUnits(ctx)
	if err != nil {
		return err
	}
	left := false
	var keys []string
	for _, u := range units {
		if u.Of != name {
			continue
		}
		left = true
		keys = append(keys, unitStateKey(have.project, u))
		if _, err := c.removeContainer(ctx, u.Name, true); err != nil {
			return err
		}
	}
	there, err := c.removeContainer(ctx, name, found)
	if err != nil {
		return err
	}
	if state {
		// The box's and its units' state directories: each named exactly,
		// by the box's name and the units' keys, and those of units whose
		// containers are gone too (orphanDirs).
		dirs, err := c.dataDirs(append([]string{name}, keys...)...)
		if err != nil {
			return err
		}
		orphans, err := c.orphanDirs(name)
		if err != nil {
			return err
		}
		all := append(dirs, orphans...)
		slices.Sort(all)
		for _, d := range slices.Compact(all) {
			left = true
			if err := os.RemoveAll(d); err != nil {
				return fmt.Errorf("box: state of %s: %w", filepath.Base(d), err)
			}
		}
	}
	if !there && !left {
		return fmt.Errorf("%w %s", ErrNoBox, name)
	}
	return nil
}

// ErrNoBox is Remove's answer for a name that is no box of this machine's.
var ErrNoBox = errors.New("no box")

// unitStateKey is the name unit u's state directory is kept under, for a
// box of project (the project's, for a process box, whose container
// name has its id; the container's name otherwise).
func unitStateKey(project string, u Info) string {
	if project != "" {
		return UnitName(project, u.Unit)
	}
	return u.Name
}

// dataDirs are the state directories there are among names: each name
// exactly, never by a prefix, so box dax-a-1 takes no dax-a-10's.
func (c *Client) dataDirs(names ...string) ([]string, error) {
	var dirs []string
	for _, n := range names {
		d, err := c.dataDir(n)
		if err != nil {
			return nil, err
		}
		switch _, err := os.Stat(d); {
		case err == nil:
			dirs = append(dirs, d)
		case !os.IsNotExist(err):
			return nil, fmt.Errorf("box: state: %w", err)
		}
	}
	return dirs, nil
}

// orphanDirs are the state directories of box name's units whose
// containers are gone (a box removed without its state, then --state):
// named name-UNIT, the UNIT a unit name. A process box's id is eight
// hex digits, which a unit's name may also be; such a directory is
// never taken, so a live process box's own state is kept.
func (c *Client) orphanDirs(name string) ([]string, error) {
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
		unit, ok := strings.CutPrefix(e.Name(), name+"-")
		if !ok || !e.IsDir() || !unitName.MatchString(unit) || processID.MatchString(unit) {
			continue
		}
		dirs = append(dirs, filepath.Join(filepath.Dir(own), e.Name()))
	}
	return dirs, nil
}

// processID is a process box's id as it is in a name.
var processID = regexp.MustCompile(`^[0-9a-f]{8}$`)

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
		"--label", labelFiles + "=" + Files{Project: projectLabel(spec), State: spec.Files.State}.String(),
		"--label", labelGuard + "=" + guardTag(spec),
		"--label", labelLifetime + "=" + spec.lifetime(),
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
	}
	if !spec.offline() {
		// A box with no network has no sidecar to be told of: no proxy.
		args = append(args, "-e", "HTTP_PROXY="+proxy, "-e", "HTTPS_PROXY="+proxy,
			"-e", "http_proxy="+proxy, "-e", "https_proxy="+proxy,
			"-e", "NO_PROXY=localhost,127.0.0.1", "-e", "no_proxy=localhost,127.0.0.1")
	}
	args = append(args, memArgs(spec.Runtime, spec.Memory)...)
	args = append(args, cpuArgs(spec.Runtime, spec.CPUs)...)
	args = append(args, "--pids-limit", strconv.FormatInt(spec.Pids, 10))
	if spec.offline() {
		args = append(args, "--network", "none")
	} else {
		args = append(args, "--network", NetworkName(spec.Name))
	}
	if spec.Files.Project == FilesClone {
		args = append(args, mountArgs(spec.Mounts)...)
		for _, d := range spec.Tmpfs {
			args = append(args, "--tmpfs", d+":exec,uid="+strconv.Itoa(spec.UID)+",gid="+strconv.Itoa(spec.GID)+",mode=0755")
		}
		// After the default variables above: docker takes the last value of a name.
		for _, e := range spec.Env {
			args = append(args, "-e", e)
		}
	} else {
		args = append(args, "-v", spec.Dir+":"+spec.Dir)
	}
	args = append(args, "-w", spec.workdir(), "-v", spec.Binary+":"+Binary+":ro")
	for _, m := range spec.GuardMounts {
		// Over the read-write project, after it: what git on this
		// machine trusts and runs, which nothing in the box may change.
		args = append(args, "-v", m+":"+m+":ro")
	}
	if spec.Lifetime == LifetimeProcess {
		args = append(args, "--label", labelID+"="+spec.ID, "--label", labelProject+"="+spec.projectName())
	}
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

// projectLabel is the project's mode as a box's files label names it: clone
// for a clone box, and rw otherwise, which is how every other box mounts it.
func projectLabel(s Spec) string {
	if s.Files.Project == FilesClone {
		return FilesClone
	}
	return FilesRW
}

// workdir is where the box starts: its Workdir, else Dir.
func (s Spec) workdir() string {
	if s.Workdir == "" {
		return s.Dir
	}
	return s.Workdir
}

// mountArgs are docker's arguments for mounts, in order: a bind as -v,
// read-only with ":ro"; a volume as --mount, read-only with ",readonly".
func mountArgs(mounts []Mount) []string {
	var args []string
	for _, m := range mounts {
		if m.Volume {
			arg := "type=volume,src=" + m.Source + ",dst=" + m.Target
			if m.ReadOnly {
				arg += ",readonly"
			}
			args = append(args, "--mount", arg)
			continue
		}
		arg := m.Source + ":" + m.Target
		if m.ReadOnly {
			arg += ":ro"
		}
		args = append(args, "-v", arg)
	}
	return args
}

// offline reports whether the box is a process box with no internet: it
// is made with no network at all, so no sidecar, no proxy and no
// internal network, and nothing talks to a sidecar about it.
func (s Spec) offline() bool {
	return s.Lifetime == LifetimeProcess && s.Rules.Internet == InternetOff
}

// lifetime is the spec's lifetime, kept when it names none.
func (s Spec) lifetime() string {
	if s.Lifetime == LifetimeProcess {
		return LifetimeProcess
	}
	return LifetimeKept
}

// projectName is the spec's project's name, its name when it has none.
func (s Spec) projectName() string {
	if s.Project != "" {
		return s.Project
	}
	return s.Name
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
// own path only when the unit has it (ro or rw), or for a unit of a clone
// box the box's mounts instead (see unitSpec), its state directory,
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
	}
	args = append(args, memArgs(spec.Runtime, spec.Memory)...)
	args = append(args, cpuArgs(spec.Runtime, spec.CPUs)...)
	args = append(args, "--pids-limit", strconv.FormatInt(spec.Pids, 10), "--network", NetworkName(spec.Name))
	if len(spec.Mounts) > 0 && spec.Files.Project != "" {
		// A clone box's unit mounts what the box mounts (its clones and
		// overlays, read-only when the unit is ro), so the unit and the box
		// see one tree; it starts where the box does.
		args = append(args, mountArgs(spec.Mounts)...)
		args = append(args, "-w", spec.workdir())
	} else {
		switch spec.Files.Project {
		case FilesRO:
			args = append(args, "-v", spec.Dir+":"+spec.Dir+":ro", "-w", spec.Dir)
		case FilesRW:
			args = append(args, "-v", spec.Dir+":"+spec.Dir, "-w", spec.Dir)
		}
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

// isKata reports whether runtime is Kata Containers, under any name docker
// has registered it by: "kata", "io.containerd.kata.v2" and the like.
func isKata(runtime string) bool {
	return strings.Contains(runtime, "kata")
}

// cpuArgs are docker's arguments for a container's CPU bound under the
// runtime rt, cpus being the spec's CPUs. Under a runtime that is not
// Kata, the bound is --cpus, a limit on this machine's CPU time, as it
// has always been. Under Kata the processes run in a VM, so the bound is
// the VM's vCPU count: it is given by Kata's default_vcpus annotation,
// which Kata reads when the VM starts, and --cpus is not passed. --cpus
// under Kata would need CPU hotplug, which fails under nested
// virtualization such as WSL2 ("vsock: failed to connect ... within
// 10s"). The count is cpus rounded up, at least one; with no cpus (0)
// it is every CPU this machine has.
func cpuArgs(rt string, cpus float64) []string {
	if !isKata(rt) {
		return []string{"--cpus", strconv.FormatFloat(cpus, 'f', -1, 64)}
	}
	n := runtime.NumCPU()
	if cpus > 0 {
		n = int(math.Ceil(cpus))
	}
	return []string{"--annotation", "io.katacontainers.config.hypervisor.default_vcpus=" + strconv.Itoa(max(1, n))}
}

// memArgs are docker's arguments for a container's memory bound under the
// runtime rt, memory being the spec's (as docker takes it, "4g"). Under a
// runtime that is not Kata it is --memory, with as much --memory-swap, so
// there is no swap beyond it. Under Kata the bound is the VM's memory, given
// by Kata's default_memory annotation in MiB: with --memory, Kata sizes the
// VM by hotplug, which here also drops the vCPUs default_vcpus gave back to
// one (measured under WSL2). A memory that does not parse keeps --memory, so
// docker reports it.
func memArgs(rt, memory string) []string {
	flags := []string{"--memory", memory, "--memory-swap", memory}
	if !isKata(rt) {
		return flags
	}
	n, err := parseSize(memory)
	if err != nil || n <= 0 {
		return flags
	}
	return []string{"--annotation", "io.katacontainers.config.hypervisor.default_memory=" + strconv.FormatInt(max(1, n>>20), 10)}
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
	var ip string
	if !spec.offline() {
		var err error
		if ip, err = c.boxNetwork(ctx, spec.Name); err != nil {
			return err
		}
		if err := c.upSidecar(ctx, spec, bin, ip); err != nil {
			return err
		}
	}
	data, err := c.dataDir(spec.stateKey())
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

// isolatedGateway is the bridge option that gives an internal network no
// gateway address on this machine. An internal network otherwise keeps one,
// and a container on it reaches every service this machine listens on at
// all its addresses through it, verified under runsc and runc with Docker
// 29: a box, an MCP unit, or a fetch's download running a registry's code
// could talk to a development server or a database here. It needs Docker 28
// or newer.
const isolatedGateway = "com.docker.network.bridge.gateway_mode_ipv4=isolated"

// minGatewayDocker is the Docker server major version that honours
// isolatedGateway. Docker 28 added gateway_mode_ipv4=isolated; an older
// daemon ignores the option and leaves the network a gateway on this
// machine.
const minGatewayDocker = 28

// dockerFlagMu guards making a Client's dockerOK, once, under concurrent
// checks.
var dockerFlagMu sync.Mutex

// dockerFlag is the Client's dockerOK, made on first use.
func (c *Client) dockerFlag() *atomic.Bool {
	dockerFlagMu.Lock()
	defer dockerFlagMu.Unlock()
	if c.dockerOK == nil {
		c.dockerOK = new(atomic.Bool)
	}
	return c.dockerOK
}

// checkDockerVersion is an error unless the docker server is
// minGatewayDocker or newer. A success is kept on the Client, so each
// Client asks docker once; a refusal is asked again. A Client copied after
// a success shares the answer, since the copy talks to the same docker.
func (c *Client) checkDockerVersion(ctx context.Context) error {
	ok := c.dockerFlag()
	if ok.Load() {
		return nil
	}
	out, err := c.Runner.Docker(ctx, "version", "-f", "{{.Server.Version}}")
	if err != nil {
		return fmt.Errorf("box: docker version: %w", err)
	}
	ver := strings.TrimSpace(string(out))
	major, _, _ := strings.Cut(strings.TrimPrefix(ver, "v"), ".")
	n, err := strconv.Atoi(major)
	if err != nil || n < minGatewayDocker {
		return fmt.Errorf("box: docker server %q: Docker 28 or newer is needed, since an older one ignores gateway_mode_ipv4=isolated and a box's network would reach this machine's services", ver)
	}
	ok.Store(true)
	return nil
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

// boxNetwork makes box name's internal network, unless it is there, and
// gives the address its sidecar has on it.
func (c *Client) boxNetwork(ctx context.Context, name string) (string, error) {
	if ip, err := c.proxyIP(ctx, name); err == nil {
		if err := c.checkIsolated(ctx, NetworkName(name), name); err != nil {
			return "", err
		}
		return ip, nil
	}
	labels := []string{"--label", Label + "=1", "--label", labelOwner + "=" + name}
	ip, err := c.internalNetwork(ctx, NetworkName(name), labels)
	if err != nil {
		return "", fmt.Errorf("box %s: network: %w", name, err)
	}
	return ip, nil
}

// internalNetwork makes the internal network nw with labels and gives the
// address a sidecar has on it. The network's bridge has no address on this
// machine (isolatedGateway), so nothing on it reaches this machine's own
// services; its containers reach each other, and the sidecar the internet
// through the egress network. docker gives a fixed address only on a
// network made with a subnet, so the network is made once to learn a
// subnet docker has free, and again with it. The docker server is checked
// first (checkDockerVersion), so no network is made by one too old to
// honour the option. The made network's gateway option is then checked too:
// a network without it gets a gateway, and is removed rather than used.
func (c *Client) internalNetwork(ctx context.Context, nw string, labels []string) (string, error) {
	if err := c.checkDockerVersion(ctx); err != nil {
		return "", err
	}
	if _, err := c.Runner.Docker(ctx, append(append([]string{"network", "create", "--internal", "-o", isolatedGateway}, labels...), nw)...); err != nil {
		return "", err
	}
	subnet, err := c.subnet(ctx, nw)
	if _, rmErr := c.Runner.Docker(ctx, "network", "rm", nw); rmErr != nil && err == nil {
		err = rmErr
	}
	if err != nil {
		return "", err
	}
	if _, err := c.Runner.Docker(ctx, append(append([]string{"network", "create", "--internal", "-o", isolatedGateway, "--subnet", subnet.String()}, labels...), nw)...); err != nil {
		return "", err
	}
	ok, err := c.isolatedNetwork(ctx, nw)
	if err == nil && !ok {
		err = fmt.Errorf("box: network %s: this docker did not isolate its gateway (Docker 28 or newer is needed); a box's network would reach this machine's services", nw)
	}
	if err != nil {
		if _, rmErr := c.Runner.Docker(ctx, "network", "rm", nw); rmErr != nil {
			err = errors.Join(err, rmErr)
		}
		return "", err
	}
	return sidecarIP(subnet)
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

// checkIsolated is an error unless network nw, the box's, is isolated. A
// network made before the option was checked, or by a docker that ignores
// it, keeps a gateway on this machine, and a box whose network is there
// cannot have it swapped under it: the person removes the box and starts
// again.
func (c *Client) checkIsolated(ctx context.Context, nw, box string) error {
	ok, err := c.isolatedNetwork(ctx, nw)
	if err != nil {
		return fmt.Errorf("box %s: network %s: %w", box, nw, err)
	}
	if !ok {
		return fmt.Errorf("box %s: network %s does not isolate its gateway (it was made before dax checked that, or by a docker that ignores the option), so a box on it would reach this machine's services; run `dax box down %s` and start again", box, nw, box)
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

// sidecarIP is the sidecar's address in subnet: the one after the
// gateway, which docker gives the first.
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
	if spec.offline() {
		// Its sidecar is none: there is nothing to ask.
		return nil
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

type found struct{ state, spec, bin, guard, project string }

// find is the box name's state and labels; false when there is none.
func (c *Client) find(ctx context.Context, name string) (found, bool, error) {
	out, err := c.Runner.Docker(ctx, "ps", "-a", "--filter", "label="+Label+"=1", "--filter", "name=^"+name+"$", "--format",
		`{{.State}}\t{{.Label "`+labelSpec+`"}}\t{{.Label "`+labelBinary+`"}}\t{{.Label "`+labelGuard+`"}}\t{{.Label "`+labelProject+`"}}`)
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
	guard := f[3]
	if guard == "" {
		guard = "none" // a box made before the guard was
	}
	return found{state: f[0], spec: f[1], bin: f[2], guard: guard, project: f[4]}, true, nil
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
	if len(s.Mounts) > 0 {
		// Likewise only with mounts: a clone box is another box for each
		// mount it has, so a clone of another repository is refused.
		words = append(words, "mounts")
		for _, m := range s.Mounts {
			words = append(words, strconv.FormatBool(m.Volume), m.Source, m.Target, strconv.FormatBool(m.ReadOnly))
		}
	}
	if len(s.Env) > 0 {
		// Likewise only with variables: a box whose caches set others is
		// another box.
		words = append(words, "env")
		words = append(words, s.Env...)
	}
	if len(s.Tmpfs) > 0 {
		// Likewise only with tmpfs directories.
		words = append(words, "tmpfs")
		words = append(words, s.Tmpfs...)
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
// project it mounts, its user and, for a unit of a clone box, the mounts
// and workdir it has.
func unitSpecLabel(s Spec) string {
	h := sha256.New()
	words := []string{s.Of, s.Unit, s.Decl, s.Dir, s.Image, strconv.Itoa(s.UID), strconv.Itoa(s.GID)}
	if len(s.Mounts) > 0 {
		// Likewise only with mounts, as specLabel's: a unit of a clone box
		// is another container for each mount and its workdir, and a unit
		// made without them keeps its label.
		words = append(words, "mounts", s.workdir())
		for _, m := range s.Mounts {
			words = append(words, strconv.FormatBool(m.Volume), m.Source, m.Target, strconv.FormatBool(m.ReadOnly))
		}
	}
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
