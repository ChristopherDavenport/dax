package boxplace

// This file is a box's MCP units beside its place: workspace-mcp's units
// (package unit), each in containers of its own made from the box host
// config's unit, with its secrets resolved on this machine when it is
// started, and the sweep of what a dax that died left behind.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/container"
	"github.com/ChristopherDavenport/dax/internal/boxconfig"
	wsbox "github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/ChristopherDavenport/workspace-mcp/tools"
	"github.com/ChristopherDavenport/workspace-mcp/unit"
)

// unitLabel is the docker label every unit's container and egress sidecar
// carries, with the program's name as its value: the sweep takes only those.
const unitLabel = "io.github.christopherdavenport.dax.box.unit"

// sweepTimeout bounds the sweep, and resolveTimeout the reading of one unit's
// secrets.
const (
	sweepTimeout   = 2 * time.Minute
	resolveTimeout = time.Minute
)

// unresolved stands for a secret's value where a unit is only checked and
// described: what a unit's statement and the units' digest say holds no
// value, and no unit of that set with a secret is ever started.
const unresolved = "unresolved"

// MountingUnits are the names of the MCP units of the session's profile, as h
// resolves r, that mount files: the project or a state directory. A unit
// beside a place has no mount, so a profile with one runs on the box host.
func MountingUnits(h boxconfig.HostConfig, r boxconfig.Request) ([]string, error) {
	res, err := h.Resolve(r)
	if err != nil {
		return nil, fmt.Errorf("box: %w", err)
	}
	return mounting(res.Units), nil
}

func mounting(units []boxconfig.Settings) []string {
	var out []string
	for _, u := range units {
		if u.Files != (boxconfig.Files{}) {
			out = append(out, u.Unit)
		}
	}
	return out
}

// mapUnit is the unit that runs s, a resolved unit of the box host config,
// from image with the secret values: its command and description, its
// runtime, its limits and its internet. It mounts nothing, so a unit with
// files is refused.
func mapUnit(s boxconfig.Settings, image string, secrets map[string]string) (unit.Unit, error) {
	if s.Files != (boxconfig.Files{}) {
		return unit.Unit{}, fmt.Errorf("box: unit %s mounts files (%s), which a unit beside a place cannot", s.Unit, s.Files)
	}
	memory, err := parseMemory(s.Memory)
	if err != nil {
		return unit.Unit{}, fmt.Errorf("box: unit %s: %w", s.Unit, err)
	}
	var hosts []string
	switch s.Rules.Internet {
	case "", boxconfig.InternetOff:
	case boxconfig.InternetAllow:
		hosts = slices.Clone(s.Rules.Allow)
	case boxconfig.InternetOn:
		hosts = []string{"*"}
	default:
		return unit.Unit{}, fmt.Errorf("box: unit %s: internet %q: want off, on or allow", s.Unit, s.Rules.Internet)
	}
	runtime, runtimeName := unitRuntime(s.Runtime)
	return unit.Unit{
		Name:        s.Unit,
		Description: s.Description,
		Image:       image,
		Command:     slices.Clone(s.Command),
		Secrets:     secrets,
		Hosts:       hosts,
		Runtime:     runtime,
		RuntimeName: runtimeName,
		Limits:      container.Limits{CPUs: s.CPUs, MemoryBytes: memory, PIDs: s.Pids},
	}, nil
}

// unitRuntime is the runtime a unit names for the docker runtime docker: runsc,
// kata and runc by name, and another by its own name with the family it is of.
// A name of none of the three is said to be runc, the weakest: its statement
// must not claim a sandbox the name does not say, so nothing is confined by it.
func unitRuntime(docker string) (container.Runtime, string) {
	switch r := container.Runtime(docker); r {
	case "", container.RuntimeRunsc, container.RuntimeKata, container.RuntimeRunc:
		return r, ""
	}
	if family := agentworkspace.RuntimeFamily(docker); family != "" {
		return container.Runtime(family), docker
	}
	return container.RuntimeRunc, docker
}

// units are a box's MCP units as its server offers them (box.Units). Those
// with no secret are started by declared, the set of every unit, which also
// lists them and says their statements and digest. One with secrets is
// started by a set of its own, made with the values as they are resolved at
// that start.
type units struct {
	declared *unit.Set
	// secret are the units with secrets, by name, and images each one's image
	// by content id.
	secret map[string]boxconfig.Settings
	images map[string]string
	opts   unit.Options
	// resolve is the value of the secret reference ref.
	resolve func(ctx context.Context, ref string) (string, error)
	// never are the variables no unit is given.
	never []string

	// base ends the resolving of a secret when Close is called.
	base context.Context
	stop context.CancelFunc

	mu     sync.Mutex
	closed bool
	// made are the sets the units with secrets were last started by, and sets
	// every one made, which Close closes. A set replaced because a value
	// changed is kept until then, since a process of it may still run: a
	// command: that mints a value at each start adds a set, its starter and
	// its values at each restart of that unit.
	made map[string]withValues
	sets []*unit.Set
	// failed is why the last start of a unit failed, by name, until it is
	// asked for (failure).
	failed map[string]error
}

type withValues struct {
	values map[string]string
	set    *unit.Set
}

var _ wsbox.Units = (*units)(nil)

// newUnits are the units of resolved, the profile's MCP units, each image made
// ready through images and named by its content id. A unit with hosts goes
// out through a sidecar of this dax in sidecarImage, the workspace's image,
// which has what the binary needs. Nothing is started and no secret is read.
func newUnits(ctx context.Context, o Options, resolved []boxconfig.Settings, sidecarImage, program string, images *Images) (*units, error) {
	sidecar, err := container.ImageDigest(ctx, o.Docker, sidecarImage)
	if err != nil {
		return nil, fmt.Errorf("box: %w", err)
	}
	u := &units{
		secret: map[string]boxconfig.Settings{},
		images: map[string]string{},
		made:   map[string]withValues{},
		failed: map[string]error{},
		never:  o.Never,
		opts: unit.Options{
			Proxy:   &container.ProxySidecar{Binary: o.Dax, Args: []string{Word, "box", "egress"}, Image: sidecar},
			LockDir: o.LockDir,
			Labels:  map[string]string{unitLabel: program},
			Docker:  o.Docker,
		},
		resolve: resolver(o),
	}
	var declared []unit.Unit
	for _, s := range resolved {
		if err := images.PrepareImage(ctx, s.Image, s.Build); err != nil {
			return nil, fmt.Errorf("box: unit %s: %w", s.Unit, err)
		}
		id, err := container.ImageDigest(ctx, o.Docker, s.Image)
		if err != nil {
			return nil, fmt.Errorf("box: unit %s: %w", s.Unit, err)
		}
		var placeholders map[string]string
		if len(s.Secrets) > 0 {
			placeholders = map[string]string{}
			for name := range s.Secrets {
				placeholders[name] = unresolved
			}
			u.secret[s.Unit], u.images[s.Unit] = s, id
		}
		m, err := mapUnit(s, id, placeholders)
		if err != nil {
			return nil, err
		}
		declared = append(declared, m)
	}
	if u.declared, err = unit.New(declared, u.opts); err != nil {
		return nil, fmt.Errorf("box: %w", err)
	}
	u.base, u.stop = context.WithCancel(context.Background())
	return u, nil
}

// resolver resolves a unit's secret reference as the box host does, in the
// environment a box host was started with: this process's without its
// credentials, but those o.PassEnv names, and without o.Never's whatever
// names them. A command runs in the home directory, or in / when that is
// unknown, with that environment less what leads into the project
// (commandEnviron): neither is where a box may have written.
func resolver(o Options) func(context.Context, string) (string, error) {
	base := o.Environ
	if base == nil {
		base = os.Environ()
	}
	env := slices.DeleteFunc(tools.ChildEnv(base, o.PassEnv, o.Never...), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return name != "" && slices.Contains(o.Never, name)
	})
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) || within(resolved(home), resolved(o.Location)) {
		home = "/"
	}
	c := SecretResolver{
		LookupEnv: func(name string) (string, bool) {
			for _, kv := range env {
				if n, v, ok := strings.Cut(kv, "="); ok && n == name {
					return v, true
				}
			}
			return "", false
		},
		CommandEnv: commandEnviron(env, o.Location),
		CommandDir: home,
	}
	return c.Resolve
}

// commandEnviron is the environment a command: line runs with: env without the
// loader's variables (LD_*, DYLD_*) and those that name project, where a box
// may have written a library or a program, and its PATH as commandPath gives
// it. It is never nil, which would be this process's environment.
func commandEnviron(env []string, project string) []string {
	named, followed := filepath.Clean(project), resolved(project)
	out := []string{}
	path := ""
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		switch {
		case name == "PATH":
			path = value
		case strings.HasPrefix(name, "LD_"), strings.HasPrefix(name, "DYLD_"):
		case namesDir(value, named, followed):
		default:
			out = append(out, kv)
		}
	}
	return append(out, "PATH="+commandPath(path, project))
}

// namesDir reports whether value names the directory given as named and, with
// its links followed, as followed: it holds either path, ended there or at what
// no file's name goes on with, or an entry of it, as a list, leads there.
func namesDir(value, named, followed string) bool {
	for _, dir := range []string{named, followed} {
		for rest := value; ; {
			i := strings.Index(rest, dir)
			if i < 0 {
				break
			}
			rest = rest[i+len(dir):]
			if rest == "" || !nameByte(rest[0]) {
				return true
			}
		}
	}
	for _, entry := range filepath.SplitList(value) {
		if filepath.IsAbs(entry) && within(followedAsFar(entry), followed) {
			return true
		}
	}
	return false
}

// followedAsFar is p with the links followed of as much of it as is there: a
// box may yet make the rest.
func followedAsFar(p string) string {
	rest := ""
	for at := filepath.Clean(p); ; {
		if to, err := filepath.EvalSymlinks(at); err == nil {
			return filepath.Join(to, rest)
		}
		up := filepath.Dir(at)
		if up == at {
			return filepath.Clean(p)
		}
		rest, at = filepath.Join(filepath.Base(at), rest), up
	}
}

// nameByte reports whether c goes on a file's name, as most are written.
func nameByte(c byte) bool {
	return c == '.' || c == '_' || c == '-' || '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}

// commandPath is the PATH a command: line runs with: the entries of path that
// are absolute and, as named and with their links followed, outside project,
// where a box may write a program. Each is given with its links followed, so
// that one changed later does not lead there, and one that cannot be followed
// is left out. With none left it is the system's own directories: an empty
// PATH would be the working directory.
func commandPath(path, project string) string {
	named, followed := filepath.Clean(project), resolved(project)
	var keep []string
	for _, entry := range filepath.SplitList(path) {
		if !filepath.IsAbs(entry) {
			continue
		}
		at, err := filepath.EvalSymlinks(entry)
		if err != nil {
			continue
		}
		if clean := filepath.Clean(entry); within(clean, named) || within(clean, followed) || within(at, followed) {
			continue
		}
		keep = append(keep, at)
	}
	if len(keep) == 0 {
		return "/usr/bin:/bin"
	}
	return strings.Join(keep, string(filepath.ListSeparator))
}

// resolved is p with its links followed, or p cleaned when they cannot be.
func resolved(p string) string {
	if at, err := filepath.EvalSymlinks(p); err == nil {
		return at
	}
	return filepath.Clean(p)
}

// within reports whether p is dir or lies under it.
func within(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// values are the values of s's secrets, resolved now. An error names the
// secret and the kind of its reference, never a value, and not the line of a
// command.
func (u *units) values(ctx context.Context, s boxconfig.Settings) (map[string]string, error) {
	// The start's own context is not the request's (the server's process
	// table is held while it runs), so a command that waits is bounded here.
	ctx, cancel := context.WithTimeout(ctx, resolveTimeout)
	defer cancel()
	defer context.AfterFunc(u.base, cancel)()
	out := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(s.Secrets)) {
		ref := s.Secrets[name]
		kind, rest, _ := strings.Cut(ref, ":")
		said := ref
		if kind == "command" {
			said = "command:"
		}
		if kind == "env" && slices.Contains(u.never, rest) {
			return nil, fmt.Errorf("secret %s: %s: %s holds the model's key or another credential of dax's own, which no unit is given", name, said, rest)
		}
		v, err := u.resolve(ctx, ref)
		if err != nil {
			return nil, fmt.Errorf("secret %s: %s: %w", name, said, err)
		}
		out[name] = v
	}
	return out, nil
}

// withSecrets is the set that runs s with its secrets as they resolve now: the
// last one when they are the same, so its starter is kept.
func (u *units) withSecrets(ctx context.Context, s boxconfig.Settings) (*unit.Set, map[string]string, error) {
	values, err := u.values(ctx, s)
	if err != nil {
		return nil, nil, err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return nil, nil, errors.New("the box's units are closed")
	}
	if have, ok := u.made[s.Unit]; ok && maps.Equal(have.values, values) {
		return have.set, values, nil
	}
	m, err := mapUnit(s, u.images[s.Unit], values)
	if err != nil {
		return nil, nil, err
	}
	set, err := unit.New([]unit.Unit{m}, u.opts)
	if err != nil {
		return nil, nil, err
	}
	u.made[s.Unit] = withValues{values, set}
	u.sets = append(u.sets, set)
	return set, values, nil
}

// Servers lists the units.
func (u *units) Servers(ctx context.Context) ([]agentworkspace.Server, error) {
	return u.declared.Servers(ctx)
}

// Place is the statement of the unit called name. It needs no docker and no
// secret, and starts nothing.
func (u *units) Place(name string) (agentworkspace.Place, bool) { return u.declared.Place(name) }

// Digest is the digest of the units' declaration.
func (u *units) Digest() string { return u.declared.Digest() }

// StartServer starts the unit called name, reading its secrets first. A start
// that fails says why, with no secret's value, and the cause is kept for
// failure. An earlier start's cause is dropped as this one begins, so it is
// never given for this one.
func (u *units) StartServer(ctx context.Context, name string, stderr io.Writer) (agentworkspace.Process, error) {
	u.failure(name)
	p, err := u.start(ctx, name, stderr)
	if err != nil {
		u.mu.Lock()
		defer u.mu.Unlock()
		u.failed[name] = err
	}
	return p, err
}

// failure takes why the last start of the unit called name failed, nil when it
// did not.
func (u *units) failure(name string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	err := u.failed[name]
	delete(u.failed, name)
	return err
}

func (u *units) start(ctx context.Context, name string, stderr io.Writer) (agentworkspace.Process, error) {
	s, ok := u.secret[name]
	if !ok {
		return u.declared.StartServer(ctx, name, stderr)
	}
	set, values, err := u.withSecrets(ctx, s)
	if err != nil {
		return nil, fmt.Errorf("unit %q: %w", name, err)
	}
	p, err := set.StartServer(ctx, name, stderr)
	if err != nil {
		return nil, redact(err, values)
	}
	return p, nil
}

// Close ends every unit's processes and their containers, and refuses another
// start.
func (u *units) Close() error {
	u.stop()
	u.mu.Lock()
	u.closed = true
	sets := append([]*unit.Set{u.declared}, u.sets...)
	u.mu.Unlock()
	errs := make([]error, len(sets))
	var wg sync.WaitGroup
	for i, s := range sets {
		wg.Go(func() { errs[i] = s.Close() })
	}
	wg.Wait()
	return errors.Join(errs...)
}

// redact is err with each of values out of its text. errors.Is reaches err,
// and its text is not reached through it.
func redact(err error, values map[string]string) error {
	msg := err.Error()
	for name, v := range values {
		msg = strings.ReplaceAll(msg, v, "[REDACTED "+name+"]")
	}
	return redacted{msg, err}
}

type redacted struct {
	msg string
	err error
}

func (e redacted) Error() string        { return e.msg }
func (e redacted) Is(target error) bool { return errors.Is(e.err, target) }

// sweep removes what the units of a dax that died left, as workspace-mcp's box
// command does: container.Sweep takes only what this user's lock directory
// made, under a lock no live process holds, and of the containers and sidecars
// only those with the program's unit label, so places and other programs' are
// left. It says a line for what it removed and for what failed.
func sweep(ctx context.Context, o Options, program string, say func(string)) {
	ctx, cancel := context.WithTimeout(ctx, sweepTimeout)
	defer cancel()
	var opts []container.Option
	if o.Docker != nil {
		opts = append(opts, container.WithDocker(o.Docker))
	}
	if o.LockDir != "" {
		opts = append(opts, container.WithLockDir(o.LockDir))
	}
	removed, err := container.Sweep(ctx, map[string]string{unitLabel: program}, nil, opts...)
	if len(removed) > 0 {
		say("box: sweep: removed the unit containers a session left: " + strings.Join(removed, ", "))
	}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		say(fmt.Sprintf("box: sweep: the units' containers were not all swept in %v; the next session sweeps again", sweepTimeout))
	case ctx.Err() != nil:
		// Cut short by the session's end.
	case err != nil:
		say("box: sweep: the units: " + oneLine(err.Error()))
	}
}

// oneLine is s with its lines joined.
func oneLine(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' }), "; ")
}
