package boxplace

// This file is a box's MCP units beside its place: workspace-mcp's units
// (package unit), each in containers of its own made from the box host
// config's unit, with its secrets resolved on this machine when it is
// started.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/container"
	"github.com/ChristopherDavenport/dax/internal/boxconfig"
	"github.com/ChristopherDavenport/workspace-mcp/tools"
	"github.com/ChristopherDavenport/workspace-mcp/unit"
)

// mapUnit is the unit that runs s, a resolved unit of the box host config,
// from image with secrets: its command and description, its
// runtime, its limits and its internet. It mounts nothing, so a unit with
// files is refused.
func mapUnit(s boxconfig.Settings, image string, secrets map[string]unit.Secret) (unit.Unit, error) {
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

// newUnits are the units of declared, the profile's MCP units, each image made
// ready through images and named by its content id, and the image of their egress
// sidecars: sidecarImage, the workspace's, which has what the binary needs. Nothing is
// started and no secret is read.
func newUnits(ctx context.Context, o Options, declared []boxconfig.Settings, sidecarImage string, images *Images) ([]unit.Unit, string, error) {
	sidecar, err := container.ImageDigest(ctx, o.Docker, sidecarImage)
	if err != nil {
		return nil, "", fmt.Errorf("box: %w", err)
	}
	resolve := resolver(o)
	var units []unit.Unit
	for _, s := range declared {
		if err := images.PrepareImage(ctx, s.Image, s.Build); err != nil {
			return nil, "", fmt.Errorf("box: unit %s: %w", s.Unit, err)
		}
		id, err := container.ImageDigest(ctx, o.Docker, s.Image)
		if err != nil {
			return nil, "", fmt.Errorf("box: unit %s: %w", s.Unit, err)
		}
		u, err := mapUnit(s, id, secretsOf(s, o.Never, resolve))
		if err != nil {
			return nil, "", err
		}
		units = append(units, u)
	}
	return units, sidecar, nil
}

// resolver resolves a unit's secret reference on this machine, in this
// process's environment without its credentials, but those o.PassEnv names,
// and without o.Never's whatever names them. A command runs in the home
// directory, or in / when that is unknown, with that environment less what
// leads into the project (commandEnviron): neither is where a box may have
// written.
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
	if err != nil || !filepath.IsAbs(home) || projectAt(o.Location).holds(resolved(home)) {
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
// may have written a library or a program, and its PATH as CleanPath gives it.
// With no entry of it left the PATH is the system's own directories: an empty
// one is the working directory to a shell. It is never nil, which would be this
// process's environment.
func commandEnviron(env []string, project string) []string {
	of := projectsAt([]string{project})
	out := []string{}
	path := ""
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		switch {
		case name == "PATH":
			path = value
		case strings.HasPrefix(name, "LD_"), strings.HasPrefix(name, "DYLD_"):
		case namesDir(value, of):
		default:
			out = append(out, kv)
		}
	}
	path, _ = CleanPath(path, project)
	if path == "" {
		path = systemPath
	}
	return append(out, "PATH="+path)
}

// namesDir reports whether value names one of projects: it holds its path, as
// named or with its links followed, ended there or at what no file's name goes
// on with, or an absolute entry of it, as a list, passes it.
func namesDir(value string, projects []project) bool {
	for _, p := range projects {
		for _, dir := range []string{p.named, p.followed} {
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
	}
	return slices.ContainsFunc(filepath.SplitList(value), func(entry string) bool {
		return filepath.IsAbs(entry) && passes(entry, projects)
	})
}

// nameByte reports whether c goes on a file's name, as most are written.
func nameByte(c byte) bool {
	return c == '.' || c == '_' || c == '-' || '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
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

// secretsOf are s's secrets, each resolved when its unit starts. An error names the
// kind of its reference, never a value, and not the line of a command.
func secretsOf(s boxconfig.Settings, never []string, resolve func(context.Context, string) (string, error)) map[string]unit.Secret {
	out := map[string]unit.Secret{}
	for name, ref := range s.Secrets {
		kind, rest, _ := strings.Cut(ref, ":")
		said := ref
		if kind == "command" {
			said = "command:"
		}
		out[name] = func(ctx context.Context) (string, error) {
			if kind == "env" && slices.Contains(never, rest) {
				return "", fmt.Errorf("%s: %s holds the model's key or another credential of dax's own, which no unit is given", said, rest)
			}
			v, err := resolve(ctx, ref)
			if err != nil {
				return "", fmt.Errorf("%s: %w", said, err)
			}
			return v, nil
		}
	}
	return out
}

// UnitSecrets is what a unit of s started under o would be given, read as a
// start reads it, with nothing started. The tests of dax's command line check
// by it that the Options it builds keep dax's own keys from every unit.
func UnitSecrets(ctx context.Context, o Options, s boxconfig.Settings) (map[string]string, error) {
	out := map[string]string{}
	for name, read := range secretsOf(s, o.Never, resolver(o)) {
		v, err := read(ctx)
		if err != nil {
			return nil, fmt.Errorf("secret %s: %w", name, err)
		}
		out[name] = v
	}
	return out, nil
}
