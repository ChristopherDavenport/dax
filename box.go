package dax

// This file is --box and `dax box`: a session's box, made by a box host
// (`dax box serve`, on this machine) whose relay is the session's
// executor; and the box host itself.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/ChristopherDavenport/agentworkspace/container"
	"github.com/ChristopherDavenport/dax/internal/box"
	"github.com/ChristopherDavenport/dax/internal/config"
	"github.com/ChristopherDavenport/dax/tool"
	"github.com/ChristopherDavenport/workspace-mcp/handshake"
)

// boxConfineOf is the session's box.confine, ConfineOff without a box:
// a plain executor's tools are never taken as confined.
func boxConfineOf(b *config.BoxSettings) string {
	if b == nil {
		return config.ConfineOff
	}
	return b.Confine
}

// projectBox is the box of the project in dir, by name and directory
// alone, without running docker.
func projectBox(dir string) (box.Box, error) {
	pd, err := box.ProjectDir(dir)
	if err != nil {
		return box.Box{}, fmt.Errorf("box: %w", err)
	}
	return box.Box{Name: box.NameFor(pd), Dir: pd}, nil
}

// boxLauncher is the command that starts s's box host for the project
// in dir, and what the session asks of it. It is the session's
// executor command, and its words are the executor's address, which
// dax sessions list derives without starting anything: they name the
// project, so two projects on one box host are two addresses. It is
// this dax as `box serve`: a config no longer resolves to a box host
// over ssh.
func boxLauncher(s config.BoxSettings, dir string) (argv []string, request json.RawMessage, err error) {
	request, err = json.Marshal(s.Request)
	if err != nil {
		return nil, nil, err
	}
	if argv, err = boxHostCommand(s, dir, "--"); err != nil {
		return nil, nil, err
	}
	return argv, request, nil
}

// olderBoxLauncher is boxLauncher's command as a dax before the GNU
// command line spelled it, one dash a flag (`box serve -project DIR`).
// A session such a dax ran in the box was reached by it, so its
// address is the one dax sessions list also looks under for the box.
func olderBoxLauncher(s config.BoxSettings, dir string) ([]string, error) {
	return boxHostCommand(s, dir, "-")
}

// boxHostCommand is boxLauncher's command with dash before each of box
// serve's flags.
func boxHostCommand(s config.BoxSettings, dir, dash string) ([]string, error) {
	if s.SSH == nil {
		b, err := projectBox(dir)
		if err != nil {
			return nil, err
		}
		self, err := box.Self()
		if err != nil {
			return nil, fmt.Errorf("box: this dax: %w", err)
		}
		argv := []string{self, "box", "serve", dash + "project", b.Dir}
		if s.HostConfig != "" {
			argv = append(argv, dash+"config", s.HostConfig)
		}
		return argv, nil
	}
	// The project there: a path, by default the same path as here, which
	// the box host resolves there.
	where := []string{dash + "project", s.Project}
	if s.Project == "" {
		b, err := projectBox(dir)
		if err != nil {
			return nil, err
		}
		where[1] = b.Dir
	}
	remote := s.RemoteDax
	if remote == "" {
		remote = "dax"
	}
	argv := []string{"ssh", "-T", "-o", "BatchMode=yes"}
	if s.SSH.Port != "" {
		argv = append(argv, "-p", s.SSH.Port)
	}
	argv = append(argv, s.SSHArgs...)
	target := s.SSH.Host
	if s.SSH.User != "" {
		target = s.SSH.User + "@" + target
	}
	// ssh hands the remote command to the login's shell as one line, so
	// each word is quoted for it.
	argv = append(argv, "--", target, box.Quote(append([]string{remote, "box", "serve"}, where...)))
	return argv, nil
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

// loadHostConfig is the box host config at path, or at its default
// place when path is empty.
func loadHostConfig(path string) (box.HostConfig, error) {
	return hostConfigAt(path, box.LoadHostConfig)
}

// lookHostConfig is loadHostConfig for a command that only looks
// (box.ReadHostConfig).
func lookHostConfig(path string) (box.HostConfig, error) {
	return hostConfigAt(path, box.ReadHostConfig)
}

func hostConfigAt(path string, load func(string, bool) (box.HostConfig, error)) (box.HostConfig, error) {
	if path != "" {
		return load(path, true)
	}
	def, err := box.HostConfigPath()
	if err != nil {
		return box.HostConfig{}, err
	}
	return load(def, false)
}

// loadProjectHostConfig is loadHostConfig for a box over the project of dir,
// which the config may not lie in (box.HostConfig.CheckOutside).
func loadProjectHostConfig(path, dir string) (box.HostConfig, error) {
	h, err := loadHostConfig(path)
	if err != nil {
		return box.HostConfig{}, err
	}
	project, err := box.ProjectDir(dir)
	if err != nil {
		return box.HostConfig{}, fmt.Errorf("box: %w", err)
	}
	if err := h.CheckOutside(project); err != nil {
		return box.HostConfig{}, err
	}
	return h, nil
}

// boxDeps are what dax box acts through: docker (client), the box host
// a verb asks (ask), and how the box host starts an executor (start).
// Tests give fakes.
type boxDeps struct {
	client *box.Client
	ask    askFunc
	start  func(context.Context, []string) (box.Child, error)
}

// boxSkew is what a -flag means to a command dax runs in a box for
// itself: the dax that built its words is older than this one.
const boxSkew = "a box runs the dax of the box host that made it, and one that sends -flags is older than this one: start the session with this dax, whose box host makes the box again with it"

// newBoxCmd is `dax box`: serve, the box host; status and down, asked of
// it; up, ls and down NAME, for this machine's boxes; and proxy, the
// egress proxy a box's sidecar runs. What it prints goes to
// the command's output, and box serve speaks over its input and output.
func newBoxCmd(p program, d boxDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "box",
		Short: "the boxes --box runs the tools in, and the box host: status, down, up, ls, serve, proxy",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newBoxServeCmd(p, d), newBoxStatusCmd(d), newBoxDownCmd(d), newBoxPullCmd(d),
		newBoxUpCmd(p, d), newBoxLsCmd(d), newBoxProxyCmd(p), newBoxEgressCmd())
	return cmd
}

// askFunc sends one of the box host's own requests, method with params,
// to the box host argv starts with env, and gives its answer's result.
type askFunc func(ctx context.Context, argv, env []string, method string, params any) (json.RawMessage, error)

// askBoxHost starts the box host argv names, as --box would, sends it
// one request and reads its answer; the box host's standard error is
// this one's.
func askBoxHost(ctx context.Context, argv, env []string, method string, params any) (json.RawMessage, error) {
	req, err := json.Marshal(struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Method  string `json:"method"`
		Params  any    `json:"params,omitempty"`
	}{"2.0", 1, method, params})
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(append(req, '\n'))
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("box host: %w", err)
	}
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	decErr := json.NewDecoder(stdout).Decode(&resp)
	io.Copy(io.Discard, stdout)
	waitErr := cmd.Wait()
	switch {
	case decErr == nil && resp.Error != nil:
		return nil, errors.New(resp.Error.Message)
	case decErr == nil:
		return resp.Result, nil
	case waitErr != nil:
		return nil, fmt.Errorf("box host: %w", waitErr)
	}
	return nil, fmt.Errorf("box host: no answer: %w", decErr)
}

// boxHostOf is the box host the user's config at cfgPath names, as a
// session's --box would start it for the project in dir, and the
// environment its launcher gets: this machine's without credentials,
// but those pass_env and executor.pass_env name. With no box in the
// config it is a local box host's default.
func boxHostOf(cfgPath, dir string) (*config.BoxSettings, []string, []string, error) {
	user, err := loadUser(cfgPath)
	if err != nil {
		return nil, nil, nil, err
	}
	pass := slices.Clone(user.PassEnv)
	if user.Executor != nil {
		pass = append(pass, user.Executor.PassEnv...)
	}
	// The config's executor is for sessions; these ask the box host.
	user.Executor = nil
	on := true
	bs, err := config.BoxOf(user, config.Flags{Box: &on})
	if err != nil {
		return nil, nil, nil, err
	}
	argv, _, err := boxLauncher(*bs, dir)
	if err != nil {
		return nil, nil, nil, err
	}
	// The launcher gets none of the session's credentials: not the
	// key, nor a server's or a peer's, which are theirs alone.
	env := tool.ChildEnv(os.Environ(), pass, append([]string{user.APIKeyEnv}, user.Credentials()...)...)
	return bs, argv, env, nil
}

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

// newBoxStatusCmd is dax box status: this project's box and its units,
// from the box host your config's box names.
func newBoxStatusCmd(d boxDeps) *cobra.Command {
	var userCfg string
	cmd := &cobra.Command{
		Use:   "status",
		Short: "this project's box and its units, from the box host your config's box names",
		Args:  argsAtMost(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := os.Getwd()
			if err != nil {
				return err
			}
			_, argv, env, err := boxHostOf(userCfg, dir)
			if err != nil {
				return err
			}
			res, err := d.ask(cmd.Context(), argv, env, box.MethodStatus, nil)
			if err != nil {
				return err
			}
			var st boxStatus
			if err := json.Unmarshal(res, &st); err != nil {
				return fmt.Errorf("box status: %w", err)
			}
			printStatus(cmd.OutOrStdout(), st)
			return nil
		},
	}
	defineFlags(cmd.Flags(), []flagDef{boxUserConfig(&userCfg, "your config, whose box names the box host; default ~/.config/dax/config.json")})
	return cmd
}

var boxDownRelations = relations{withoutArgs: []rule{{"config", "NAME", "box down NAME acts on this machine's docker, with no config"}}}

// newBoxDownCmd is dax box down: this project's box and its units,
// removed through the box host that made it; or with NAME the box NAME
// on this machine's docker.
func newBoxDownCmd(d boxDeps) *cobra.Command {
	var userCfg string
	var dropState bool
	cmd := &cobra.Command{
		Use:     "down [NAME]",
		Short:   "remove this project's box and its units, through the box host your config's box names; or the box NAME on this machine's docker",
		Args:    argsAtMost(1),
		PreRunE: boxDownRelations.preRun,
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			if len(args) == 1 {
				name := args[0]
				if err := d.client.Remove(cmd.Context(), name, dropState); err != nil {
					return err
				}
				fmt.Fprintf(out, "removed %s\n", name)
				return nil
			}
			// This project's box, through the box host that made it, here
			// or there: its state there goes with it.
			dir, err := os.Getwd()
			if err != nil {
				return err
			}
			_, argv, env, err := boxHostOf(userCfg, dir)
			if err != nil {
				return err
			}
			res, err := d.ask(cmd.Context(), argv, env, box.MethodDown, map[string]bool{"state": dropState})
			if err != nil {
				return err
			}
			var r struct {
				Removed string `json:"removed"`
			}
			json.Unmarshal(res, &r)
			fmt.Fprintf(out, "removed %s\n", r.Removed)
			return nil
		},
	}
	defineFlags(cmd.Flags(), []flagDef{
		flagOf(&dropState, "state", false, "remove the units' state directories too (a RAG's index); kept by default"),
		boxUserConfig(&userCfg, "with no NAME, your config, whose box names the box host; default ~/.config/dax/config.json"),
	})
	return cmd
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

// newBoxUpCmd is dax box up: this directory's box, made or started from
// this machine's box host config, and its executor's command printed.
func newBoxUpCmd(p program, d boxDeps) *cobra.Command {
	var cfgPath, profile, internet string
	var guard bool
	cmd := &cobra.Command{
		Use:   "up",
		Short: "make or start this directory's box from this machine's box host config; print its executor's command",
		Args:  argsAtMost(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := os.Getwd()
			if err != nil {
				return err
			}
			h, err := loadProjectHostConfig(cfgPath, dir)
			if err != nil {
				return err
			}
			on, err := boxUpGuard(cmd, guard)
			if err != nil {
				return err
			}
			req := box.Request{Profile: profile, Tighten: box.Tighten{Internet: internet}, Guard: &on}
			r, err := h.Resolve(req)
			if err != nil {
				return err
			}
			b, err := ensureBox(cmd.Context(), d.client, dir, r, func(msg string) { fmt.Fprintf(os.Stderr, "%s: %s\n", p.name, msg) })
			if err != nil {
				return err
			}
			// The image's digest as the ref, the container as the instance
			// and the box's name as the project, as the box host starts it:
			// dax execute refuses a container named by anything but its
			// image's digest (#203).
			place, err := box.PlaceOf(r.Workspace, b.Where)
			if err != nil {
				return err
			}
			argv, err := b.HostedCommand("", place)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s --executor %s\n", p.name, box.Quote([]string{box.Quote(argv)}))
			return nil
		},
	}
	defineFlags(cmd.Flags(), []flagDef{
		flagOf(&cfgPath, "config", "", "the box host config; default ~/.config/dax/box-host.json"),
		flagOf(&profile, "profile", "", "the box host config's profile; default its default"),
		flagOf(&internet, "internet", "", "narrow the profile's internet: off, allow (its hosts) or on"),
		flagOf(&guard, "guard", true, "hold the repository's .git read-only in the box (the default; it should match box.guard in your config, which is read when this flag is not given); --guard=false gives the box full access to it"),
	})
	return cmd
}

// boxUpGuard is the git guard dax box up asks for: --guard when it is
// given, else box.guard of your config when it is set, else on, which is
// what the box of a session asks for too.
func boxUpGuard(cmd *cobra.Command, flag bool) (bool, error) {
	if cmd.Flags().Changed("guard") {
		return flag, nil
	}
	u, err := loadUser("")
	if err != nil {
		return false, err
	}
	if u.Box != nil && u.Box.Guard != nil {
		return *u.Box.Guard, nil
	}
	return flag, nil
}

// newBoxLsCmd is dax box ls: every box on this machine's docker.
func newBoxLsCmd(d boxDeps) *cobra.Command {
	return &cobra.Command{
		Use:   "ls",
		Short: "every box on this machine's docker",
		Args:  argsAtMost(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			boxes, err := d.client.List(cmd.Context())
			if err != nil {
				return err
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tUNIT\tSTATE\tRUNTIME\tFILES\tINTERNET\tDIR")
			for _, b := range boxes {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", b.Name, b.Unit, b.State, b.Runtime, b.Files, b.Internet, b.Dir)
			}
			return tw.Flush()
		},
	}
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

// newBoxEgressCmd is dax box egress, the hidden subcommand a place's
// sidecar ran before it was `dax workspace-mcp box egress`: the egress
// proxy agentworkspace's container package serves, with the arguments it
// reads (--listen, --rules, --check). It is kept for a persistent place
// made by an older dax, whose sidecar is run with these words. Its flags
// are not parsed here, so they are that package's to define.
func newBoxEgressCmd() *cobra.Command {
	return &cobra.Command{
		Use:                "egress",
		Short:              "the egress proxy a place's sidecar runs",
		Hidden:             true,
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return container.ProxyMain(cmd.Context(), args, cmd.ErrOrStderr())
		},
	}
}

// printStatus writes st as dax box status shows it.
func printStatus(w io.Writer, st boxStatus) {
	fmt.Fprintf(w, "project  %s\n", st.Project)
	if st.Note != "" {
		fmt.Fprintf(w, "note     %s\n", st.Note)
	}
	if len(st.Units) == 0 {
		fmt.Fprintf(w, "box      %s: not there\n", st.Box)
		return
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tUNIT\tSTATE\tRUNTIME\tFILES\tINTERNET\tIMAGE")
	for _, u := range st.Units {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", u.Name, u.Unit, u.State, u.Runtime, u.Files, u.Internet, u.Image)
	}
	tw.Flush()
}
