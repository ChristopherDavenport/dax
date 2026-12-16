package dax

// This file is the old box host's half of `dax box`: nothing in dax starts it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"

	"github.com/spf13/cobra"

	"github.com/ChristopherDavenport/dax/internal/box"
	"github.com/ChristopherDavenport/workspace-mcp/handshake"
)

// projectBox is the box of the project in dir, by name and directory
// alone, without running docker.
func projectBox(dir string) (box.Box, error) {
	name, pd, err := projectPlace(dir)
	if err != nil {
		return box.Box{}, err
	}
	return box.Box{Name: name, Dir: pd}, nil
}

// ensureBox makes or starts, through c, the box of the project in dir
// as r's workspace unit says, mounting this dax, and gives it running.
// What it does beyond that, a first start or making it again, is said
// through say.
func ensureBox(ctx context.Context, c *box.Client, dir string, r box.Resolved, say func(string)) (box.Box, error) {
	b, err := projectBox(dir)
	if err != nil {
		return b, err
	}
	bin, err := box.Self()
	if err != nil {
		return b, fmt.Errorf("box: this dax: %w", err)
	}
	c.Warn, c.Starting, c.Notice = say, say, say
	w := r.Workspace
	return c.Ensure(ctx, box.Spec{
		Name: b.Name, Dir: b.Dir, Unit: w.Unit,
		Image: w.Image, Build: w.Build, Runtime: w.Runtime, Memory: w.Memory, CPUs: w.CPUs, Pids: w.Pids,
		Files:  w.Files,
		Binary: bin, UID: os.Getuid(), GID: os.Getgid(),
		Rules: w.Rules,
		Guard: r.Guard,
	})
}

// commandOf is r's MCP unit name's command.
func commandOf(r box.Resolved, name string) []string {
	for _, u := range r.Units {
		if u.Unit == name {
			return u.Command
		}
	}
	return nil
}

// unitSpec is the container of r's MCP unit u, of box b: its sidecar
// runs this dax in the workspace's image, which has the glibc it needs.
func unitSpec(b box.Box, r box.Resolved, u box.Settings) (box.Spec, error) {
	bin, err := box.Self()
	if err != nil {
		return box.Spec{}, fmt.Errorf("box: this dax: %w", err)
	}
	spec := box.Spec{
		Name: box.UnitName(b.Name, u.Unit), Of: b.Name, Unit: u.Unit, Dir: b.Dir,
		Image: u.Image, Build: u.Build, Runtime: u.Runtime, Memory: u.Memory, CPUs: u.CPUs, Pids: u.Pids,
		Files: u.Files, Secrets: u.Secrets, Decl: u.Decl,
		Binary: bin, UID: os.Getuid(), GID: os.Getgid(),
		Rules: u.Rules, SidecarImage: r.Workspace.Image,
	}
	if u.Files.Project == box.FilesRW && b.Guard != "" {
		// A read-write unit mounts the project as the box does, so the box's
		// guard holds it too: the same paths, found once, for the box.
		spec.Guard, spec.GuardState, spec.GuardMounts = true, b.Guard, b.GuardMounts
	}
	return spec, nil
}

// boxSkew is what a -flag means to a command dax runs in a box for
// itself: the dax that built its words is older than this one.
const boxSkew = "a box runs the dax of the box host that made it, and one that sends -flags is older than this one: start the session with this dax, whose box host makes the box again with it"

// startExecutor starts argv, a box's `docker exec ... dax execute`,
// with its standard error the box host's.
func startExecutor(ctx context.Context, argv []string) (box.Child, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmdChild{cmd: cmd, stdin: stdin, stdout: stdout}, nil
}

type cmdChild struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.Reader
}

func (c cmdChild) Stdin() io.WriteCloser { return c.stdin }
func (c cmdChild) Stdout() io.Reader     { return c.stdout }
func (c cmdChild) Wait() error           { return c.cmd.Wait() }

// boxServeFlags are dax box serve's. --checkout and --ref are withdrawn
// and refused, see checkoutWithdrawn.
type boxServeFlags struct{ config, project, checkout, ref string }

func (f *boxServeFlags) defs() []flagDef {
	return []flagDef{
		flagOf(&f.config, "config", "", "the box host config; default ~/.config/dax/box-host.json, built-in defaults when it is not there"),
		flagOf(&f.project, "project", "", "the project's directory on this machine, mounted in the box at its own path; default the current directory"),
		flagOf(&f.checkout, "checkout", "", "withdrawn: refused, see the box docs; give --project"),
		flagOf(&f.ref, "ref", "", "withdrawn: refused, see the box docs; give --project"),
	}
}

// checkoutWithdrawn is the refusal of --checkout and --ref. A box could
// plant git config in a directory it writes, and the box host's git then
// ran outside the box, so no box host runs git in one.
func checkoutWithdrawn(flag string) error {
	return fmt.Errorf("%s is withdrawn: the box host ran git in a directory the box writes, which let a box run commands outside it; give --project, a clone you keep yourself", flag)
}

// newBoxServeCmd is dax box serve (serveBoxHost).
func newBoxServeCmd(p program, d boxDeps) *cobra.Command {
	f := &boxServeFlags{}
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "the box host: a session's executor, started by --box on this machine",
		Args:  argsAtMost(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if f.checkout != "" {
				return checkoutWithdrawn("--checkout")
			}
			if f.ref != "" {
				return checkoutWithdrawn("--ref")
			}
			return serveBoxHost(cmd.Context(), f, p, cmd.InOrStdin(), cmd.OutOrStdout(), d.client, d.start)
		},
		Annotations: map[string]string{olderCaller: "the dax that started this box host is older than this one: update it, and if it started this one over ssh, which dax no longer does, use --workspace ssh:// there"},
	}
	defineFlags(cmd.Flags(), f.defs())
	return cmd
}

// serveBoxHost is `dax box serve`, the box host: over in and out, the
// session's executor protocol, relayed to the executor in the box the
// session's first message asks for, which it makes through c from its
// config; or, as the first message, one of the box host's own requests
// about its project (status, down), answered before it exits. It
// is a session's executor command, here or over ssh, and writes nothing
// to out but the protocol. Its one project is --project, and no request
// reaches another.
func serveBoxHost(ctx context.Context, f *boxServeFlags, p program, in io.Reader, out io.Writer, c *box.Client, start func(context.Context, []string) (box.Child, error)) error {
	// A config that cannot be used refuses the session that asks for a box,
	// and not the requests that look at one or end it.
	h, loadErr := loadHostConfig(f.config)
	say := func(msg string) { fmt.Fprintf(os.Stderr, "%s: %s\n", p.name, msg) }
	proj := boxProject{dir: f.project}
	if proj.dir == "" {
		dir, err := os.Getwd()
		if err != nil {
			return err
		}
		proj.dir = dir
	}
	admin := func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		return boxAdmin(ctx, c, proj, method, params)
	}
	return box.Relay(ctx, in, out, handshake.Key, func(ctx context.Context, req box.Request) (box.Hosted, error) {
		if loadErr != nil {
			return box.Hosted{}, loadErr
		}
		if err := h.CheckOutside(proj.dir); err != nil {
			return box.Hosted{}, err
		}
		r, err := h.Resolve(req)
		if err != nil {
			return box.Hosted{}, err
		}
		b, err := ensureBox(ctx, c, proj.dir, r, say)
		if err != nil {
			return box.Hosted{}, err
		}
		// The units are made with the box, before the session is answered:
		// a build is not held to a process start's timeout, and a unit that
		// cannot be made (a secret that is not set) refuses the session
		// with the reason.
		units := map[string]box.Spec{}
		var names []string
		descriptions := map[string]string{}
		for _, u := range r.Units {
			spec, err := unitSpec(b, r, u)
			if err != nil {
				return box.Hosted{}, err
			}
			if _, err := c.EnsureUnit(ctx, spec); err != nil {
				return box.Hosted{}, err
			}
			units[u.Unit] = spec
			names = append(names, u.Unit)
			if u.Description != "" {
				descriptions[u.Unit] = u.Description
			}
		}
		// The session records the image the box runs, its container and
		// this machine, with the box's name as the project.
		host, _ := os.Hostname()
		place, err := box.PlaceOf(r.Workspace, b.Where)
		if err != nil {
			return box.Hosted{}, err
		}
		info, err := box.InfoOf(r, b.Where)
		if err != nil {
			return box.Hosted{}, err
		}
		argv, err := b.HostedCommand(host, place)
		if err != nil {
			return box.Hosted{}, err
		}
		child, err := start(ctx, argv)
		if err != nil {
			return box.Hosted{}, err
		}
		for i := range info.Units {
			if info.Units[i].Kind == box.KindWorkspace {
				// What the box was made with, which the session's claim
				// over the workspace waits for.
				info.Units[i].Guard = b.Guard
			}
		}
		hosted := box.Hosted{Child: child, Info: info, Units: names, Descriptions: descriptions}
		if len(units) > 0 {
			// A unit's server runs in its container, over this connection;
			// the container is started again first if it stopped since.
			// What it writes is redacted of the secrets its container
			// holds, and the session is told once per unit and secret.
			var mu sync.Mutex
			told := map[[2]string]bool{}
			hosted.StartUnit = func(ctx context.Context, name string, stderr bool) (box.Proc, error) {
				spec := units[name]
				ctr, err := c.EnsureUnit(ctx, spec)
				if err != nil {
					return nil, err
				}
				return c.StartUnitProc(ctx, spec, ctr, commandOf(r, name), stderr, func(secret string, _ int) {
					mu.Lock()
					first := !told[[2]string{name, secret}]
					told[[2]string{name, secret}] = true
					mu.Unlock()
					if first {
						say(fmt.Sprintf("unit %s: redacted %s in its output; a server that returns its secret is redacted by the box host, see docs/sandbox.md", name, secret))
					}
				})
			}
		}
		return hosted, nil
	}, box.WithAdmin(admin))
}

// boxProject is a box host's one project: a directory on this machine.
type boxProject struct {
	dir string
}

// boxStatus is dax/box.status's answer: the project's box and its units.
type boxStatus struct {
	Project string          `json:"project"`
	Box     string          `json:"box"`
	Units   []boxStatusUnit `json:"units"`
	Note    string          `json:"note,omitempty"`
}

type boxStatusUnit struct {
	Name     string `json:"name"`
	Unit     string `json:"unit"`
	State    string `json:"state"`
	Runtime  string `json:"runtime"`
	Files    string `json:"files"`
	Internet string `json:"internet"`
	Image    string `json:"image"`
}

// boxAdmin answers the box host's own requests about proj, its one
// project, through c.
func boxAdmin(ctx context.Context, c *box.Client, proj boxProject, method string, params json.RawMessage) (any, error) {
	_, statErr := os.Stat(proj.dir)
	missing := errors.Is(statErr, os.ErrNotExist)
	switch method {
	case box.MethodStatus:
		st := boxStatus{Project: proj.dir, Units: []boxStatusUnit{}}
		if missing {
			st.Note = "not there yet: a session's start makes it"
			st.Box = box.NameFor(filepath.Clean(proj.dir))
			return st, nil
		}
		b, err := projectBox(proj.dir)
		if err != nil {
			return nil, err
		}
		st.Box = b.Name
		all, err := c.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, i := range all {
			if i.Name == b.Name || i.Of == b.Name {
				st.Units = append(st.Units, boxStatusUnit{Name: i.Name, Unit: i.Unit, State: i.State, Runtime: i.Runtime, Files: i.Files, Internet: i.Internet, Image: i.Image})
			}
		}
		return st, nil
	case box.MethodDown:
		var p struct {
			State bool `json:"state"`
		}
		if len(params) > 0 && string(params) != "null" {
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, fmt.Errorf("%s: %w", method, err)
			}
		}
		name := box.NameFor(filepath.Clean(proj.dir))
		if !missing {
			b, err := projectBox(proj.dir)
			if err != nil {
				return nil, err
			}
			name = b.Name
		}
		if err := c.Remove(ctx, name, p.State); err != nil {
			return nil, err
		}
		return map[string]any{"removed": name, "state": p.State}, nil
	case box.MethodPull:
		// Refused, and before anything: no git runs on the box host.
		return nil, errors.New("pull is withdrawn: it ran git on the box host in a directory the box writes; commit outside the box")
	}
	return nil, fmt.Errorf("%s: not one of the box host's requests (status, down)", method)
}

// boxUserConfig is the --config of the verbs the box host your config's
// box names answers.
func boxUserConfig(p *string, usage string) flagDef {
	return flagOf(p, "config", "", usage)
}

// newBoxPullCmd is dax box pull, withdrawn: the box host ran git in a
// directory a box writes to fetch its head, so the command refuses before
// it asks anything. It stays, so the reason is what a user is told.
func newBoxPullCmd(d boxDeps) *cobra.Command {
	var userCfg, branch string
	var force bool
	cmd := &cobra.Command{
		Use:   "pull",
		Short: "withdrawn: the box host's checkout is no longer fetched",
		Args:  argsAtMost(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return errors.New("pull is withdrawn: it ran git on the box host in a directory the box writes; commit outside the box")
		},
	}
	defineFlags(cmd.Flags(), []flagDef{
		boxUserConfig(&userCfg, "your config, whose box names the box host; default ~/.config/dax/config.json"),
		flagOf(&branch, "branch", "", "withdrawn"),
		flagOf(&force, "force", false, "withdrawn"),
	})
	return cmd
}

// newBoxProxyCmd is dax box proxy, which a box's sidecar runs: the
// egress proxy, or with --check whether one answers.
func newBoxProxyCmd(p program) *cobra.Command {
	var listen, rules, check string
	cmd := &cobra.Command{
		Use:   "proxy",
		Short: "internal: the egress proxy a box's sidecar runs",
		Args:  argsAtMost(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if check != "" {
				return box.CheckProxy(cmd.Context(), check)
			}
			logf := func(format string, a ...any) { fmt.Fprintf(os.Stderr, format+"\n", a...) }
			fmt.Fprintf(os.Stderr, "%s box proxy: serving %s under %s\n", p.name, listen, rules)
			return box.ServeProxy(cmd.Context(), listen, box.NewProxy(rules, logf))
		},
		Annotations: map[string]string{olderCaller: boxSkew},
	}
	defineFlags(cmd.Flags(), []flagDef{
		flagOf(&listen, "listen", ":"+box.ProxyPort, "address to serve on"),
		flagOf(&rules, "rules", box.RulesMount+"/"+box.RulesFile, "the rules file, read again when it changes"),
		flagOf(&check, "check", "", "ask the proxy at this address whether it is up, and exit"),
	})
	return cmd
}
