package dax

// This file is --box and `dax box`: a session's box, made by a box host
// (`dax box serve`, here or over ssh) whose relay is the session's
// executor; and the box host itself.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/internal/box"
	"github.com/ChristopherDavenport/dax/internal/config"
	"github.com/ChristopherDavenport/dax/internal/executor"
	"github.com/ChristopherDavenport/dax/tool"
)

// boxConfineOf is the session's box.confine, ConfineOff without a box:
// a plain executor's tools are never taken as confined.
func boxConfineOf(b *config.BoxSettings) string {
	if b == nil {
		return config.ConfineOff
	}
	return b.Confine
}

// checkBoxLifetime refuses a box host whose workspace unit is not the
// lifetime the session's box.lifetime asks for; "" asks for none. boxRaw
// is the box host's answer to the session, its profile and its units'
// envelopes, whose empty lifetime is kept.
func checkBoxLifetime(want string, boxRaw json.RawMessage) error {
	if want == "" {
		return nil
	}
	var info struct {
		Units []struct {
			Kind     string `json:"kind"`
			Lifetime string `json:"lifetime"`
		} `json:"units"`
	}
	if err := json.Unmarshal(boxRaw, &info); err != nil {
		return fmt.Errorf("box: the box host's answer: %w", err)
	}
	for _, u := range info.Units {
		if u.Kind != "workspace" {
			continue
		}
		got := u.Lifetime
		if got == "" {
			got = box.LifetimeKept
		}
		if got != want {
			return fmt.Errorf("box: the box host's workspace unit has lifetime %q; this session's box.lifetime asks for %q", got, want)
		}
		return nil
	}
	return fmt.Errorf("box: the box host's answer names no workspace unit; this session's box.lifetime asks for %q", want)
}

// checkBoxFiles refuses a box host whose workspace unit's project is not the
// files mode the session's box.files asks for; "" asks for none. boxRaw is as
// checkBoxLifetime's: the envelopes' files are the granted ones, which
// box.Files.String writes, so the project's mode is read out of them.
func checkBoxFiles(want string, boxRaw json.RawMessage) error {
	if want == "" {
		return nil
	}
	var info struct {
		Units []struct {
			Kind  string `json:"kind"`
			Files string `json:"files"`
		} `json:"units"`
	}
	if err := json.Unmarshal(boxRaw, &info); err != nil {
		return fmt.Errorf("box: the box host's answer: %w", err)
	}
	for _, u := range info.Units {
		if u.Kind != "workspace" {
			continue
		}
		if got := projectMode(u.Files); got != want {
			return fmt.Errorf("box: the box host's workspace unit has files %q; this session's box.files asks for %q", u.Files, want)
		}
		return nil
	}
	return fmt.Errorf("box: the box host's answer names no workspace unit; this session's box.files asks for %q", want)
}

// projectMode is the project's mode in an envelope's files: the part
// "project <mode>" of "project clone, state rw" or the like; "" when there
// is none, as for "none".
func projectMode(files string) string {
	for _, part := range strings.Split(files, ", ") {
		if mode, ok := strings.CutPrefix(part, "project "); ok {
			return mode
		}
	}
	return ""
}

// boxNotes are the notes in the box host's answer (BoxInfo.Notes): what
// a clone left out, and where it starts. An answer with none, or one that
// does not parse, gives none.
func boxNotes(boxRaw json.RawMessage) []string {
	var info struct {
		Notes []string `json:"notes"`
	}
	if json.Unmarshal(boxRaw, &info) != nil {
		return nil
	}
	return info.Notes
}

// finishBox finishes ex's process box at the session's exit, before the
// session closes, and records the box host's result in the session's
// record (dax.box) and says it on standard error. Whatever the box host
// answers is recorded; a failure is only a warning.
func finishBox(ex *agent.Executor, sess *agent.Session, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := ex.FinishBox(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: box: finishing: %v\n", name, err)
	}
	if res == nil {
		return
	}
	sess.RecordBox(ctx, res)
	var r struct {
		Box            string   `json:"box"`
		Branches       []string `json:"branches"`
		Error          string   `json:"error"`
		Discarded      []string `json:"discarded"`
		DiscardedTotal int      `json:"discarded_total"`
	}
	if err := json.Unmarshal(res, &r); err != nil {
		fmt.Fprintf(os.Stderr, "%s: box: finishing: the result: %v\n", name, err)
		return
	}
	line := name + ": box " + r.Box + " finished"
	if r.Error != "" {
		line += "; " + r.Error
	}
	fmt.Fprintln(os.Stderr, line)
	// One line a branch, each as the box host named it; a "lost: " entry is a
	// worktree that was in the box's memory and is lost, said the same way.
	for _, b := range r.Branches {
		fmt.Fprintln(os.Stderr, name+": box: "+strings.TrimPrefix(b, "lost: "))
	}
	if r.DiscardedTotal > 0 {
		fmt.Fprintln(os.Stderr, name+": box: "+discardedLine(r.Discarded, r.DiscardedTotal))
	}
}

// discardedLine says what a finish discarded, for the session's last lines:
// the count of paths the box wrote outside every repository, then the first
// five of paths, comma separated, and how many more there are. total is the
// count of all of them, which may be more than paths holds. It is "" when
// total is 0.
func discardedLine(paths []string, total int) string {
	if total == 0 {
		return ""
	}
	const shown = 5
	list := paths[:min(shown, len(paths))]
	noun, verb := "paths", "were"
	if total == 1 {
		noun, verb = "path", "was"
	}
	line := fmt.Sprintf("%d %s outside any repository %s discarded: %s", total, noun, verb, strings.Join(list, ", "))
	if more := total - len(list); more > 0 {
		line += fmt.Sprintf(", and %d more", more)
	}
	return line
}

// finishBoxQuietly finishes ex's process box when nothing has: a way out
// of the session before its close, such as a box refused for its
// lifetime, so the box goes now rather than at its daemon's grace. Nothing
// is recorded; a failure is a warning.
func finishBoxQuietly(ex *agent.Executor, name string) {
	if ex.BoxFinishTried() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if _, err := ex.FinishBox(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "%s: box: finishing: %v\n", name, err)
	}
}

// downBox removes box n for `dax box down`. A process box whose daemon is
// alive is finished by that daemon, which removes it and writes its result;
// a refusal, or a result that says the box was not removed, is an error.
// After that, state is removed when asked, and a box that is gone is no
// error there. A box with no live daemon is removed here, as it always was.
func downBox(ctx context.Context, c *box.Client, n string, state bool) error {
	fctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	res, live, err := c.FinishDaemon(fctx, n)
	if err != nil {
		return err
	}
	if !live {
		return c.Remove(ctx, n, state)
	}
	if !res.Removed {
		why := res.Error
		if why == "" {
			why = "its daemon did not remove it"
		}
		return fmt.Errorf("box %s: %s", n, why)
	}
	if !state {
		return nil
	}
	if err := c.Remove(ctx, n, true); err != nil && !errors.Is(err, box.ErrNoBox) {
		return err
	}
	return nil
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
// project, so two projects on one box host are two addresses. Here it
// is this dax as `box serve`; over ssh, ssh running the box host's dax
// there.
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
	// The project there: a checkout the box host keeps, by its URL, or a
	// path, by default the same path as here, which the box host
	// resolves there.
	where := []string{dash + "project", s.Project}
	switch {
	case s.Checkout != nil:
		where = []string{dash + "checkout", s.Checkout.URL}
		if s.Checkout.Ref != "" {
			where = append(where, dash+"ref", s.Checkout.Ref)
		}
	case s.Project == "":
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

// boxHostRun runs a command on this machine for a clone box's caches and
// their versions: box.RunOnHost in production. It is the tests' seam, which
// a test replaces with a fake and restores when it ends.
var boxHostRun box.HostRun = box.RunOnHost

// ensureBox makes or starts, through c, the box of the project in dir
// as r's workspace unit says, mounting this dax, and gives it running.
// What it does beyond that, a first start or making it again, is said
// through say. A clone's notes (what the clone left out, where it
// starts, the ecosystems whose caches it mounts) are said too, and
// returned for the session's answer. ecos are the ecosystems a clone box
// takes caches from; nil takes none. A process box is named with id,
// which its daemon gives (newBoxID, made by box serve); a kept box takes
// no id.
func ensureBox(ctx context.Context, c *box.Client, dir string, r box.Resolved, ecos map[string]box.Ecosystem, id string, say func(string)) (box.Box, []string, error) {
	b, err := projectBox(dir)
	if err != nil {
		return b, nil, err
	}
	bin, err := box.Self()
	if err != nil {
		return b, nil, fmt.Errorf("box: this dax: %w", err)
	}
	var notes []string
	c.Warn, c.Starting, c.Notice = say, say, say
	w := r.Workspace
	spec := box.Spec{
		Name: b.Name, Project: b.Name, Dir: b.Dir, Unit: w.Unit, Lifetime: w.Lifetime,
		Image: w.Image, Build: w.Build, Runtime: w.Runtime, Memory: w.Memory, CPUs: w.CPUs, Pids: w.Pids,
		Files:  w.Files,
		Binary: bin, UID: os.Getuid(), GID: os.Getgid(),
		Rules: w.Rules,
		Guard: r.Guard,
	}
	if w.Lifetime == box.LifetimeProcess {
		if id == "" {
			return b, nil, errors.New("box: a process box is made by its box daemon, which names it")
		}
		spec.ID = id
		spec.Name = b.Name + "-" + id
	}
	// took says how long a step of the start took, once it has finished
	// without an error.
	took := func(step string, began time.Time) {
		say(fmt.Sprintf("box %s: %s took %s", spec.Name, step, time.Since(began).Round(time.Millisecond)))
	}
	// set is the caches of a clone box's ecosystems, and repos the paths of
	// its repositories, for the version check after the box is made.
	var (
		set   box.CacheSet
		repos []string
	)
	if w.Files.Project == box.FilesClone {
		// A clone is for a process box alone: a kept box edits in place.
		if id == "" {
			return b, nil, errors.New("box: clones need a process box")
		}
		stateDir, err := c.BoxDir(spec.Name)
		if err != nil {
			return b, nil, err
		}
		began := time.Now()
		prep, err := c.PrepareClone(ctx, spec.Name, b.Dir, stateDir, w.Image, r.Resume)
		if err != nil {
			return b, nil, err
		}
		took("prepare", began)
		spec.Mounts, spec.Workdir = prep.Mounts, prep.Workdir
		if len(ecos) > 0 {
			began = time.Now()
			set, err = makeCaches(ctx, c, b.Dir, spec, prep, stateDir, ecos)
			if err != nil {
				return b, nil, err
			}
			took("caches", began)
			spec.Mounts = append(spec.Mounts, set.Mounts...)
			spec.Env, spec.Tmpfs = set.Env, set.Tmpfs
		}
		for _, tr := range prep.Tree.Repos {
			repos = append(repos, tr.Path)
		}
		// The manifest records how the box runs, so a finish runs branch-back
		// the same way. spec.Image is the tag a built unit runs, already set.
		// Its mounts include the caches' overlays, as the box was given them.
		if err := box.UpdateManifest(stateDir, func(m *box.Manifest) {
			m.Image, m.Runtime, m.Memory, m.UID, m.GID, m.Binary, m.Mounts = spec.Image, spec.Runtime, spec.Memory, spec.UID, spec.GID, spec.Binary, spec.Mounts
			m.Caches = set.Caches
		}); err != nil {
			return b, nil, err
		}
		for _, note := range prep.Notes {
			say("box " + spec.Name + ": " + note)
		}
		notes = prep.Notes
		var cacheNotes []string
		if len(set.Applied) > 0 {
			cacheNotes = append([]string{"ecosystems: " + strings.Join(set.Applied, ", ")}, set.Notes...)
		}
		for _, note := range cacheNotes {
			say("box " + spec.Name + ": " + note)
		}
		notes = append(notes, cacheNotes...)
	}
	began := time.Now()
	made, err := c.Ensure(ctx, spec)
	if err == nil {
		took("start", began)
	}
	if err == nil && len(set.Applied) > 0 {
		// A version note is said and returned, and never fails the start.
		for _, note := range c.CheckVersions(ctx, made.Name, ecos, set, repos) {
			say("box " + spec.Name + ": " + note)
			notes = append(notes, note)
		}
	}
	return made, notes, err
}

// makeCaches makes the caches of ecos for the clone box spec, whose clone
// prep made in stateDir for the project in project: each cache is an overlay
// of its host directory, numbered after prep's overlays. Neither the project
// nor a repository's git directory may be a cache, so the caches never hold
// the box's own repositories. On an error the clone is removed with the
// overlays made so far, so that a later start is not blocked by them.
func makeCaches(ctx context.Context, c *box.Client, project string, spec box.Spec, prep box.Prepared, stateDir string, ecos map[string]box.Ecosystem) (box.CacheSet, error) {
	forbidden := []string{project}
	for _, rc := range prep.Manifest.Repos {
		for _, dir := range rc.Objects {
			// An object directory is <git dir>/objects, so its parent is the git directory.
			forbidden = append(forbidden, filepath.Dir(dir))
		}
	}
	slices.Sort(forbidden)
	forbidden = slices.Compact(forbidden)
	home, _ := os.UserHomeDir()
	set, _, err := c.PrepareCaches(ctx, ecos, box.CacheInput{
		Box: spec.Name, StateDir: stateDir, Next: prep.NextOverlay, Tree: prep.Tree,
		Forbidden: forbidden, HostHome: home, Lookup: os.LookupEnv, Run: boxHostRun,
	})
	if err != nil {
		return box.CacheSet{}, errors.Join(err, undoClone(context.WithoutCancel(ctx), c, spec.Name, spec.Image, stateDir, prep))
	}
	return set, nil
}

// undoClone removes what PrepareClone made for the box name in stateDir, as
// PrepareClone does for its own errors: the overlays, by the box's label, the
// clones, and the pins each repository holds for the box. Each step's error is
// collected.
func undoClone(ctx context.Context, c *box.Client, name, image, stateDir string, prep box.Prepared) error {
	errs := []error{c.RemoveOverlays(ctx, name, image, filepath.Join(stateDir, "overlays")), os.RemoveAll(filepath.Join(stateDir, "clones"))}
	for _, rc := range prep.Manifest.Repos {
		errs = append(errs, box.Unpin(ctx, rc.Path, name))
	}
	return errors.Join(errs...)
}

// newBoxID is a process box's id: eight hex digits from crypto/rand.
func newBoxID() (string, error) {
	var id [4]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(id[:]), nil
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
// A unit whose project is ro or rw mounts what b mounts (a clone box's
// clones and overlays), read-only when the unit is ro; one with none
// mounts nothing.
func unitSpec(b box.Box, r box.Resolved, u box.Settings) (box.Spec, error) {
	bin, err := box.Self()
	if err != nil {
		return box.Spec{}, fmt.Errorf("box: this dax: %w", err)
	}
	// The unit's state is the project's, not the box's: a process box's
	// units keep it across runs.
	project := b.Project
	if project == "" {
		project = b.Name
	}
	s := box.Spec{
		Name: box.UnitName(b.Name, u.Unit), Of: b.Name, Unit: u.Unit, Dir: b.Dir, StateKey: box.UnitName(project, u.Unit),
		Image: u.Image, Build: u.Build, Runtime: u.Runtime, Memory: u.Memory, CPUs: u.CPUs, Pids: u.Pids,
		Files: u.Files, Secrets: u.Secrets, Decl: u.Decl,
		Binary: bin, UID: os.Getuid(), GID: os.Getgid(),
		Rules: u.Rules, SidecarImage: r.Workspace.Image,
	}
	if len(b.Mounts) > 0 && (u.Files.Project == box.FilesRO || u.Files.Project == box.FilesRW) {
		s.Mounts, s.Workdir = b.Mounts, b.Workdir
		if u.Files.Project == box.FilesRO {
			// A copy, so the box's own mounts are not changed.
			s.Mounts = make([]box.Mount, len(b.Mounts))
			for i, m := range b.Mounts {
				m.ReadOnly = true
				s.Mounts[i] = m
			}
		}
	}
	return s, nil
}

// loadHostConfig is the box host config at path, or at its default
// place when path is empty.
func loadHostConfig(path string) (box.HostConfig, error) {
	if path != "" {
		return box.LoadHostConfig(path, true)
	}
	def, err := box.HostConfigPath()
	if err != nil {
		return box.HostConfig{}, err
	}
	return box.LoadHostConfig(def, false)
}

// boxDeps are what dax box acts through: docker (client), the box host
// a verb asks (ask), and how the box host starts an executor (start).
// Tests give fakes.
type boxDeps struct {
	client *box.Client
	ask    askFunc
	start  func(context.Context, []string) (box.Child, error)
	// spawn starts a process box's daemon: argv, with its output appended to
	// the log at logPath, in a session of its own: startDaemon in dax. Nil
	// refuses process boxes, so a test that forgets a fake never forks its
	// own binary as a daemon (which runs every test again, recursively).
	spawn spawnFunc
}

// spawnFunc starts the daemon argv names; see boxDeps.spawn.
type spawnFunc func(argv []string, logPath string) error

// startDaemon is boxDeps' default spawn: this dax as `box daemon`, in its
// own session, its standard input empty and its output in logPath, and
// the box host's environment.
func startDaemon(argv []string, logPath string) error {
	log, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// boxSkew is what a -flag means to a command dax runs in a box for
// itself: the dax that built its words is older than this one.
const boxSkew = "a box runs the dax of the box host that made it, and one that sends -flags is older than this one: start the session with this dax, whose box host makes the box again with it"

// newBoxCmd is `dax box`: serve, the box host; status, down and pull,
// asked of it; up, ls and down NAME, for this machine's boxes; and
// proxy, the egress proxy a box's sidecar runs. What it prints goes to
// the command's output, and box serve speaks over its input and output.
func newBoxCmd(p program, d boxDeps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "box",
		Short: "the boxes --box runs the tools in, and the box host: status, down, pull, up, ls, serve, proxy",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newBoxServeCmd(p, d), newBoxDaemonCmd(p, d), newBoxStatusCmd(d), newBoxDownCmd(d), newBoxPullCmd(d),
		newBoxUpCmd(p, d), newBoxLsCmd(d), newBoxProxyCmd(p), newBoxBranchBackCmd(), newBoxFetchRunCmd(), newBoxIngestCmd())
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

// boxServeFlags are dax box serve's.
type boxServeFlags struct{ config, project, checkout, ref string }

func (f *boxServeFlags) defs() []flagDef {
	return []flagDef{
		flagOf(&f.config, "config", "", "the box host config; default ~/.config/dax/box-host.json, built-in defaults when it is not there"),
		flagOf(&f.project, "project", "", "the project's directory on this machine, mounted in the box at its own path; default the current directory"),
		flagOf(&f.checkout, "checkout", "", "in place of --project, a repository's URL: the project is this box host's checkout of it, cloned and kept current within its config's checkouts.allow"),
		flagOf(&f.ref, "ref", "", "with --checkout, the branch or tag; default the remote's default branch"),
	}
}

var boxServeRelations = relations{
	goesWith:  []rule{{"ref", "checkout", ""}},
	exclusive: []rule{{"checkout", "project", "both name the project; give one"}},
}

// newBoxServeCmd is dax box serve (serveBoxHost).
func newBoxServeCmd(p program, d boxDeps) *cobra.Command {
	f := &boxServeFlags{}
	cmd := &cobra.Command{
		Use:     "serve",
		Short:   "the box host: a session's executor, started by --box here or over ssh",
		Args:    argsAtMost(0),
		PreRunE: boxServeRelations.preRun,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return serveBoxHost(cmd.Context(), f, p, cmd.InOrStdin(), cmd.OutOrStdout(), d)
		},
		Annotations: map[string]string{olderCaller: "the dax that started this box host, by --box here or over ssh, is older than this one: run one dax version on both machines"},
	}
	defineFlags(cmd.Flags(), f.defs())
	return cmd
}

// boxServeSetup is what box serve and box daemon read from their flags: the
// box host config, and the project. refused is the answer to whatever a
// session asks when the project is a checkout the config does not take, so
// the session reads why.
func boxServeSetup(f *boxServeFlags) (h box.HostConfig, proj boxProject, refused, err error) {
	if f.ref != "" {
		if err := box.CheckRef("--ref", f.ref); err != nil {
			return h, proj, nil, err
		}
	}
	h, err = loadHostConfig(f.config)
	if err != nil {
		return h, proj, nil, err
	}
	if f.checkout != "" {
		proj, refused = checkoutProject(h, f.checkout, f.ref)
		return h, proj, refused, nil
	}
	proj.dir = f.project
	if proj.dir == "" {
		if proj.dir, err = os.Getwd(); err != nil {
			return h, proj, nil, err
		}
	}
	return h, proj, nil, nil
}

// serveBoxHost is `dax box serve`, the box host, over in and out, the
// session's executor protocol. Its first message decides what the run is:
// a reattach to a process box, or its finish, is piped to the box's daemon,
// which this run does not own; a process box's first start starts its
// daemon and pipes to it; anything else is relayed in-process, as a kept box
// always was, to the executor in the box the message asks for, or answered
// as one of the box host's own requests (status, down, pull). It writes
// nothing to out but the protocol. Its one project is --project, or
// --checkout's checkout, and no request reaches another.
func serveBoxHost(ctx context.Context, f *boxServeFlags, p program, in io.Reader, out io.Writer, d boxDeps) error {
	h, proj, refused, err := boxServeSetup(f)
	if err != nil {
		return err
	}
	say := func(msg string) { fmt.Fprintf(os.Stderr, "%s: %s\n", p.name, msg) }
	br := bufio.NewReaderSize(in, 64<<10)
	line, err := box.ReadFirstLine(br)
	if err != nil {
		return fmt.Errorf("box host: the session's first message: %w", err)
	}
	first, err := box.ParseFirst(line, executor.CapabilityKey)
	if err != nil {
		box.Refuse(out, first.ID, err)
		return err
	}
	if first.Attach != nil || first.Finish != nil || first.Fetch != nil {
		// The box is its daemon's, and outlives this run: a signal that would
		// end the run does not end the box.
		signal.Ignore(os.Interrupt, syscall.SIGTERM)
		return d.client.Reattach(first, line, br, out)
	}
	if refused == nil && first.BoxErr == nil && (first.Method == "initialize" || first.Method == "server/discover") {
		req := box.Request{}
		if first.Box != nil {
			req = *first.Box
		}
		if r, err := h.Resolve(req); err == nil && r.Workspace.Lifetime == box.LifetimeProcess {
			return serveProcess(ctx, f, p, d, proj, first, line, br, out, say)
		}
	}
	admin := func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		if refused != nil {
			return nil, refused
		}
		return boxAdmin(ctx, d.client, proj, method, params)
	}
	return box.Relay(ctx, io.MultiReader(bytes.NewReader(line), br), out, executor.CapabilityKey,
		boxStart(d.client, h, proj, refused, "", say, d.start), box.WithAdmin(admin))
}

// boxStart is a box host's start of a session: the box the session asks for,
// made by the first start (named with id, a process box's, which its daemon
// gives; empty for a kept box), and the executor in it, started for each
// session. refused, when set, is every start's answer. The host config's
// ecosystems are checked once: one that does not check refuses every start.
func boxStart(c *box.Client, h box.HostConfig, proj boxProject, refused error, id string, say func(string), start func(context.Context, []string) (box.Child, error)) box.Start {
	var mu sync.Mutex // one start at a time: the box is made once
	var made box.Box
	var notes []string // the clone's notes, in every answer on this box
	var have bool
	ecos, ecosErr := box.Ecosystems(h)
	return func(ctx context.Context, req box.Request) (box.Hosted, error) {
		if refused != nil {
			return box.Hosted{}, refused
		}
		if ecosErr != nil {
			return box.Hosted{}, ecosErr
		}
		mu.Lock()
		defer mu.Unlock()
		r, err := h.Resolve(req)
		if err != nil {
			return box.Hosted{}, err
		}
		var co *box.CheckoutInfo
		if proj.url != "" {
			// Cloned, or fetched and moved on only where nothing of a session's
			// is lost; what was done, or why not, is said.
			st, err := box.SyncCheckout(ctx, proj.dir, proj.url, proj.ref)
			if err != nil {
				return box.Hosted{}, err
			}
			say(fmt.Sprintf("checkout %s at %s: %s; head %s", box.Redact(proj.url), proj.dir, st.Note, short(st.Head)))
			co = &box.CheckoutInfo{URL: box.Redact(proj.url), Ref: proj.ref, Head: st.Head}
		}
		if !have {
			b, n, err := ensureBox(ctx, c, proj.dir, r, ecos, id, say)
			if err != nil {
				return box.Hosted{}, err
			}
			made, notes, have = b, n, true
		}
		b := made
		// The units are made with the box, before the session is answered: a
		// build is not held to a process start's timeout, and a unit that
		// cannot be made (a secret that is not set) refuses the session with
		// the reason.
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
		// The session records the image the box runs, its container and this
		// machine, with the box's name as the project.
		host, _ := os.Hostname()
		argv, err := b.HostedCommand(host)
		if err != nil {
			return box.Hosted{}, err
		}
		child, err := start(ctx, argv)
		if err != nil {
			return box.Hosted{}, err
		}
		info := r.BoxInfo()
		info.Checkout = co
		info.Notes = notes
		for i := range info.Units {
			if info.Units[i].Kind == box.KindWorkspace {
				// What the box was made with, which the session's claim over the
				// workspace waits for.
				info.Units[i].Guard = b.Guard
			}
		}
		hosted := box.Hosted{Child: child, Info: info, Units: names, Descriptions: descriptions}
		if len(units) > 0 {
			// A unit's server runs in its container, over this connection; the
			// container is started again first if it stopped since. What it
			// writes is redacted of the secrets its container holds, and the
			// session is told once per unit and secret.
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
	}
}

// daemonWait is how long a box serve waits for a new daemon's socket.
const daemonWait = 30 * time.Second

// serveProcess is a process box's first run: it starts the box's daemon,
// which makes the box, and connects the run to it, so the run's session is
// the box's first. The daemon outlives the run; the run ends with its
// connection, and so does not end the box.
func serveProcess(ctx context.Context, f *boxServeFlags, p program, d boxDeps, proj boxProject, first box.First, line []byte, br *bufio.Reader, out io.Writer, say func(string)) error {
	c := d.client
	// A signal that would end the run does not end the box, which the run
	// reaches and does not own.
	signal.Ignore(os.Interrupt, syscall.SIGTERM)
	refuse := func(err error) error {
		box.Refuse(out, first.ID, err)
		return err
	}
	if proj.url != "" {
		// A checkout is cloned before its box can be named. The daemon syncs it
		// again at its session's start, where nothing of a session's is lost.
		st, err := box.SyncCheckout(ctx, proj.dir, proj.url, proj.ref)
		if err != nil {
			return refuse(err)
		}
		say(fmt.Sprintf("checkout %s at %s: %s; head %s", box.Redact(proj.url), proj.dir, st.Note, short(st.Head)))
	}
	b, err := projectBox(proj.dir)
	if err != nil {
		return refuse(err)
	}
	id, err := newBoxID()
	if err != nil {
		return refuse(fmt.Errorf("box: %w", err))
	}
	name := b.Name + "-" + id
	if err := c.PrepareDaemon(name); err != nil {
		return refuse(err)
	}
	logPath, err := c.DaemonLog(name)
	if err != nil {
		return refuse(err)
	}
	argv, err := daemonArgv(f, proj, name, id)
	if err != nil {
		return refuse(err)
	}
	if d.spawn == nil {
		return refuse(fmt.Errorf("box %s: no daemon can be started here", name))
	}
	if err := d.spawn(argv, logPath); err != nil {
		return refuse(fmt.Errorf("box %s: its daemon: %w", name, err))
	}
	if err := c.WaitDaemon(ctx, name, daemonWait); err != nil {
		for _, l := range c.DaemonLogTail(name, 8) {
			say(l)
		}
		return refuse(fmt.Errorf("box %s: its daemon did not start: %w", name, err))
	}
	return c.Connect(name, line, br, out)
}

// daemonArgv is the command that starts box name's daemon: this dax as
// `box daemon`, with the flags that name the project this run was given.
func daemonArgv(f *boxServeFlags, proj boxProject, name, id string) ([]string, error) {
	self, err := box.Self()
	if err != nil {
		return nil, fmt.Errorf("box: this dax: %w", err)
	}
	argv := []string{self, "box", "daemon"}
	if f.config != "" {
		argv = append(argv, "--config", f.config)
	}
	if f.checkout != "" {
		argv = append(argv, "--checkout", f.checkout)
		if f.ref != "" {
			argv = append(argv, "--ref", f.ref)
		}
	} else {
		argv = append(argv, "--project", proj.dir)
	}
	return append(argv, "--box", name, "--id", id), nil
}

// boxDaemonFlags are dax box daemon's: box serve's, and the process box the
// daemon owns, by its name and its id.
type boxDaemonFlags struct {
	boxServeFlags
	boxName, boxID string
}

func (f *boxDaemonFlags) defs() []flagDef {
	return append(f.boxServeFlags.defs(),
		flagOf(&f.boxName, "box", "", "the process box the daemon owns, by its name"),
		flagOf(&f.boxID, "id", "", "the process box's id, the last part of its name"))
}

// newBoxDaemonCmd is dax box daemon: the daemon of a process box, which a
// box serve starts, and which owns the box until it is finished. It is
// hidden: a person does not run it.
func newBoxDaemonCmd(p program, d boxDeps) *cobra.Command {
	f := &boxDaemonFlags{}
	cmd := &cobra.Command{
		Use:     "daemon",
		Short:   "internal: the daemon of a process box, which a box serve starts and which keeps the box until it is finished",
		Hidden:  true,
		Args:    argsAtMost(0),
		PreRunE: boxServeRelations.preRun,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// The daemon is not the run that started it: the signals that end
			// a run do not end the daemon.
			signal.Ignore(os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGPIPE)
			return runBoxDaemon(cmd.Context(), f, p, d)
		},
	}
	defineFlags(cmd.Flags(), f.defs())
	return cmd
}

// runBoxDaemon is box daemon: the daemon of the process box --box names. It
// makes the box on its first session and keeps it until it is finished.
func runBoxDaemon(ctx context.Context, f *boxDaemonFlags, p program, d boxDeps) error {
	if f.boxName == "" || f.boxID == "" {
		return errors.New("box daemon: --box and --id name the process box it owns")
	}
	h, proj, refused, err := boxServeSetup(&f.boxServeFlags)
	if err != nil {
		return err
	}
	if refused != nil {
		return refused
	}
	b, err := projectBox(proj.dir)
	if err != nil {
		return err
	}
	if b.Name+"-"+f.boxID != f.boxName {
		return fmt.Errorf("box daemon: %s is not this project's box, %s-%s", f.boxName, b.Name, f.boxID)
	}
	say := func(msg string) { fmt.Fprintf(os.Stderr, "%s: %s\n", p.name, msg) }
	// The ecosystems a fetch runs from. When they do not load, boxStart refuses
	// every start with the error, and the daemon refuses every fetch: they stay nil.
	var ecos map[string]box.Ecosystem
	if e, err := box.Ecosystems(h); err == nil {
		ecos = e
	}
	return d.client.RunDaemon(ctx, box.Daemon{
		Name:       f.boxName,
		Key:        executor.CapabilityKey,
		Grace:      h.Grace(),
		Start:      boxStart(d.client, h, proj, nil, f.boxID, say, d.start),
		Log:        say,
		Ecosystems: ecos,
	})
}

// boxProject is a box host's one project: a directory, and for a
// checkout its repository's URL and ref.
type boxProject struct {
	dir, url, ref string
}

// checkoutProject is the checkout of raw, a repository's URL, as the
// box host config h keeps it: refused unless h's checkouts.allow
// matches it.
func checkoutProject(h box.HostConfig, raw, ref string) (boxProject, error) {
	norm, err := box.NormalizeURL(raw)
	if err != nil {
		return boxProject{}, fmt.Errorf("--checkout %w", err)
	}
	switch {
	case len(h.Checkouts.Allow) == 0:
		return boxProject{}, fmt.Errorf("this box host keeps no checkouts: its config has no checkouts.allow, so %s is refused", box.Redact(norm))
	case !h.Checkouts.Allows(norm):
		return boxProject{}, fmt.Errorf("%s is not among this box host's checkouts.allow", box.Redact(norm))
	}
	dir, err := h.Checkouts.Path(norm)
	if err != nil {
		return boxProject{}, err
	}
	return boxProject{dir: dir, url: norm, ref: ref}, nil
}

// short is the first twelve hex digits of a commit.
func short(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}

// boxStatus is dax/box.status's answer: the project's box and units, and
// its git state, a checkout's with its URL.
type boxStatus struct {
	Project string             `json:"project"`
	Box     string             `json:"box"`
	Units   []boxStatusUnit    `json:"units"`
	Git     *box.CheckoutState `json:"git,omitempty"`
	Note    string             `json:"note,omitempty"`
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
			if proj.url != "" {
				st.Note = "not cloned yet: a session's start clones it"
			}
			st.Box = box.NameFor(filepath.Clean(proj.dir))
			return st, nil
		}
		b, err := projectBox(proj.dir)
		if err != nil {
			return nil, err
		}
		st.Box = b.Name
		boxes, err := c.Boxes(ctx, b.Name)
		if err != nil {
			return nil, err
		}
		all, err := c.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, i := range all {
			if slices.Contains(boxes, i.Name) || slices.Contains(boxes, i.Of) {
				st.Units = append(st.Units, boxStatusUnit{Name: i.Name, Unit: i.Unit, State: i.State, Runtime: i.Runtime, Files: i.Files, Internet: i.Internet, Image: i.Image})
			}
		}
		if g, err := box.ReadCheckout(ctx, proj.dir); err == nil {
			g.URL, g.Ref = box.Redact(proj.url), proj.ref
			st.Git = &g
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
		// The project's kept box and its process boxes, each removed; with
		// none, Remove says there is no box.
		names, err := c.Boxes(ctx, name)
		if err != nil {
			return nil, err
		}
		if len(names) == 0 {
			names = []string{name}
		}
		for _, n := range names {
			if err := downBox(ctx, c, n, p.State); err != nil {
				return nil, err
			}
		}
		return map[string]any{"removed": strings.Join(names, ", "), "state": p.State}, nil
	case box.MethodPull:
		if missing {
			return nil, fmt.Errorf("pull: %s is not there yet: no session has started in it", proj.dir)
		}
		if b, err := projectBox(proj.dir); err == nil {
			guarded, err := c.Guarded(ctx, b.Name)
			if err != nil {
				return nil, err
			}
			if guarded {
				return nil, fmt.Errorf("pull: box %s holds the repository read-only (box.confine workspace), so it has no commits of its own to take; commit outside it", b.Name)
			}
		}
		bundle, err := box.BundleHead(ctx, proj.dir, box.MaxBundle)
		if err != nil {
			return nil, err
		}
		bundle.Name = box.RepoName(filepath.Base(proj.dir))
		if proj.url != "" {
			bundle.Name = box.RepoName(proj.url)
		}
		return bundle, nil
	}
	return nil, fmt.Errorf("%s: not one of the box host's requests (status, down, pull)", method)
}

// boxUserConfig is the --config of the verbs the box host your config's
// box names answers.
func boxUserConfig(p *string, usage string) flagDef {
	return flagOf(p, "config", "", usage)
}

// newBoxStatusCmd is dax box status: this project's box, its units and
// its checkout, from the box host your config's box names.
func newBoxStatusCmd(d boxDeps) *cobra.Command {
	var userCfg string
	cmd := &cobra.Command{
		Use:   "status",
		Short: "this project's box, its units and its checkout, from the box host your config's box names",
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

// newBoxPullCmd is dax box pull: the box host's checkout's head fetched
// into this repository.
func newBoxPullCmd(d boxDeps) *cobra.Command {
	var userCfg, branch string
	var force bool
	cmd := &cobra.Command{
		Use:   "pull",
		Short: "fetch the box host's checkout's head into this repository",
		Args:  argsAtMost(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, out := cmd.Context(), cmd.OutOrStdout()
			dir, err := os.Getwd()
			if err != nil {
				return err
			}
			bs, argv, env, err := boxHostOf(userCfg, dir)
			if err != nil {
				return err
			}
			if bs.SSH == nil {
				return errors.New("box pull: the box host is local, so the project is already here: its commits are this directory's")
			}
			repo, err := gitTop(ctx, dir)
			if err != nil {
				return fmt.Errorf("box pull: run it in the git repository the work should come to: %w", err)
			}
			res, err := d.ask(ctx, argv, env, box.MethodPull, nil)
			if err != nil {
				return err
			}
			var b box.Bundle
			if err := json.Unmarshal(res, &b); err != nil {
				return fmt.Errorf("box pull: %w", err)
			}
			name := branch
			if name == "" {
				name = "dax-box/" + b.Name
			}
			before, err := box.FetchBundle(ctx, repo, b, name, force)
			if err != nil {
				return err
			}
			from := "a detached head"
			if b.Branch != "" {
				from = "branch " + b.Branch
			}
			switch {
			case before == "":
				fmt.Fprintf(out, "fetched %s (%s there) into %s, a new branch\n", short(b.Head), from, name)
			case before == b.Head:
				fmt.Fprintf(out, "%s is already at %s (%s there)\n", name, short(b.Head), from)
			default:
				fmt.Fprintf(out, "fetched %s (%s there) into %s, which was at %s\n", short(b.Head), from, name, short(before))
			}
			if b.Dirty {
				fmt.Fprintln(out, "the checkout there has uncommitted changes, which a pull does not bring: commit them in a session first")
			}
			return nil
		},
	}
	defineFlags(cmd.Flags(), []flagDef{
		boxUserConfig(&userCfg, "your config, whose box names the box host; default ~/.config/dax/config.json"),
		flagOf(&branch, "branch", "", "the branch to fetch into; default dax-box/<the repository's name>"),
		flagOf(&force, "force", false, "replace the branch even when it has commits the box's head does not"),
	})
	return cmd
}

// newBoxBranchBackCmd is dax box branch-back: internal, run by the daemon in
// a box's throwaway container. It commits the work the box left in the
// clones its manifest names and writes the bundles of what moved into --out.
// It prints nothing on success.
func newBoxBranchBackCmd() *cobra.Command {
	var manifest, out, name string
	cmd := &cobra.Command{
		Use:    "branch-back",
		Short:  "internal: commit the work a box left in its clones and bundle the branches that moved, into --out",
		Hidden: true,
		Args:   argsAtMost(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if manifest == "" || out == "" || name == "" {
				return errors.New("box branch-back: --manifest, --out and --box name the box's manifest, the directory for its bundles and the box")
			}
			m, err := box.ReadManifestFile(manifest)
			if err != nil {
				return fmt.Errorf("box branch-back: %w", err)
			}
			if _, err := box.BranchBack(cmd.Context(), name, m, out); err != nil {
				return fmt.Errorf("box branch-back: %w", err)
			}
			return nil
		},
	}
	defineFlags(cmd.Flags(), []flagDef{
		flagOf(&manifest, "manifest", "", "the box's manifest.json"),
		flagOf(&out, "out", "", "the directory the bundles and result.json go in"),
		flagOf(&name, "box", "", "the box's name, as its manifest and pins name it"),
	})
	return cmd
}

// newBoxFetchRunCmd is dax box fetch-run: internal, run by the daemon in a
// fetch's download container. It runs the commands of the plan in --plan, in
// order, in the scratch copy. Their output, the last of it, goes to --output
// as text, and how they ended goes as JSON to --result; nothing goes to
// stdout, which the container does not log. A command that fails is a result,
// so the exit status is 0 then; only a plan that cannot run, or a file that
// cannot be written, is an error.
func newBoxFetchRunCmd() *cobra.Command {
	var plan, result, output string
	cmd := &cobra.Command{
		Use:    "fetch-run",
		Short:  "internal: run a fetch's commands in order from --plan, and write their output to --output and how they ended to --result",
		Hidden: true,
		Args:   argsAtMost(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if plan == "" || result == "" || output == "" {
				return errors.New("box fetch-run: --plan, --result and --output name the plan, the file the result goes in and the file the output goes in")
			}
			b, err := os.ReadFile(plan)
			if err != nil {
				return fmt.Errorf("box fetch-run: %w", err)
			}
			var p box.FetchPlan
			if err := json.Unmarshal(b, &p); err != nil {
				return fmt.Errorf("box fetch-run: the plan: %w", err)
			}
			res, err := box.RunFetchPlanWithOutput(cmd.Context(), p, output)
			if err != nil {
				return fmt.Errorf("box fetch-run: %w", err)
			}
			out, err := json.Marshal(res)
			if err != nil {
				return fmt.Errorf("box fetch-run: %w", err)
			}
			if err := os.WriteFile(result, append(out, '\n'), 0o644); err != nil {
				return fmt.Errorf("box fetch-run: %w", err)
			}
			return nil
		},
	}
	defineFlags(cmd.Flags(), []flagDef{
		flagOf(&plan, "plan", "", "the fetch's plan.json"),
		flagOf(&result, "result", "", "the file the result goes in, as JSON"),
		flagOf(&output, "output", "", "the file the commands' last output goes in, as text"),
	})
	return cmd
}

// newBoxIngestCmd is dax box ingest: internal, run by the daemon in a box's
// ingest container, without network. It copies each staging cache in --plan
// into the box's cache of the same name, and prints the counts as JSON on
// stdout.
func newBoxIngestCmd() *cobra.Command {
	var plan string
	cmd := &cobra.Command{
		Use:    "ingest",
		Short:  "internal: copy the staging caches in --plan into the box's caches, and print the counts as JSON",
		Hidden: true,
		Args:   argsAtMost(0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if plan == "" {
				return errors.New("box ingest: --plan names the plan of caches to copy")
			}
			b, err := os.ReadFile(plan)
			if err != nil {
				return fmt.Errorf("box ingest: %w", err)
			}
			var p box.IngestPlan
			if err := json.Unmarshal(b, &p); err != nil {
				return fmt.Errorf("box ingest: the plan: %w", err)
			}
			res, err := box.Ingest(p.Caches)
			if err != nil {
				return fmt.Errorf("box ingest: %w", err)
			}
			out, err := json.Marshal(res)
			if err != nil {
				return fmt.Errorf("box ingest: %w", err)
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), string(out))
			return err
		},
	}
	defineFlags(cmd.Flags(), []flagDef{
		flagOf(&plan, "plan", "", "the JSON plan, {\"caches\": [...]}, naming each cache's staging directory, path and replace patterns"),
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
			h, err := loadHostConfig(cfgPath)
			if err != nil {
				return err
			}
			// A process box is removed when a serve run ends; `up` ends with
			// its command printed, so it asks for a kept box, which stays.
			req := box.Request{Profile: profile, Tighten: box.Tighten{Internet: internet}, Guard: guard, Lifetime: box.LifetimeKept}
			r, err := h.Resolve(req)
			if err != nil {
				// Resolve's only lifetime refusal is the one for this request's
				// kept, of a unit that says process only.
				if strings.HasPrefix(err.Error(), "lifetime ") {
					return fmt.Errorf("dax box up makes kept boxes only: %w", err)
				}
				return err
			}
			b, _, err := ensureBox(cmd.Context(), d.client, dir, r, nil, "", func(msg string) { fmt.Fprintf(os.Stderr, "%s: %s\n", p.name, msg) })
			if err != nil {
				return err
			}
			// The image's digest as the ref, the container as the instance
			// and the box's name as the project, as the box host starts it:
			// dax execute refuses a container named by anything but its
			// image's digest (#203).
			argv, err := b.HostedCommand("")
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
		flagOf(&guard, "guard", false, "hold the repository's .git read-only in the box, as box.confine workspace does"),
	})
	return cmd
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

// printStatus writes st as dax box status shows it.
func printStatus(w io.Writer, st boxStatus) {
	fmt.Fprintf(w, "project  %s\n", st.Project)
	if g := st.Git; g != nil {
		if g.URL != "" {
			ref := g.Ref
			if ref == "" {
				ref = "the remote's default branch"
			}
			fmt.Fprintf(w, "checkout %s (%s)\n", g.URL, ref)
		}
		on := "detached"
		if g.Branch != "" {
			on = g.Branch
		}
		dirty := ""
		if g.Dirty {
			dirty = ", uncommitted changes"
		}
		fmt.Fprintf(w, "head     %s on %s%s\n", short(g.Head), on, dirty)
	}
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

// gitTop is the top of the git repository dir is in.
func gitTop(ctx context.Context, dir string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--show-toplevel")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s is not in a git repository", dir)
	}
	return strings.TrimSpace(string(out)), nil
}
