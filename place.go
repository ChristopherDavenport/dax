package dax

// This file is a box session's place: a --box session's tools run in a place
// agentworkspace's place maker makes (internal/boxplace), with the profile's
// MCP units beside it; the session's end returns or abandons that place, and
// /return and /abandon say which.

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"

	"github.com/ChristopherDavenport/agentconsole/view"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	wsbox "github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/ChristopherDavenport/workspace-mcp/connect"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/internal/boxconfig"
	"github.com/ChristopherDavenport/dax/internal/boxplace"
	"github.com/ChristopherDavenport/dax/internal/config"
)

// boxAskedSets are the harness sets a box session asks its box server for, on its
// own connection and on a workspace's: the places set, for a workspace's derive, bring,
// land and drop, and for the sweep. No maker set is asked for: nothing here calls
// connect.Maker.
var boxAskedSets = []string{wsbox.PlacesSetID}

// boxHiddenSets are the sets a box session keeps out of every model's tools: the
// place's lifecycle and the places set. connect.MakerSetID is hidden too, though
// nothing asks for it, so that a later change cannot show it.
var boxHiddenSets = []string{wsbox.PlaceSetID, wsbox.PlacesSetID, connect.MakerSetID}

// placeEnd is how a box session's place ends when the session does: "" (the
// lifetime's way), "return" or "abandon", set by /return and /abandon.
type placeEnd struct {
	mu  sync.Mutex
	how string
}

func (e *placeEnd) set(how string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.how = how
}

// setOnce sets how when no choice is set yet, and reports the choice that
// holds: how with ok, or the earlier one, already, with !ok. The first
// choice is the session's: a second /return or /abandon asks the place
// nothing more.
func (e *placeEnd) setOnce(how string) (already string, ok bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.how != "" {
		return e.how, false
	}
	e.how = how
	return how, true
}

func (e *placeEnd) get() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.how
}

type placeEndKey struct{}

// withPlaceEnd is ctx carrying e, the session's place end, for the slash
// commands the session's fronts run under ctx.
func withPlaceEnd(ctx context.Context, e *placeEnd) context.Context {
	return context.WithValue(ctx, placeEndKey{}, e)
}

// placeEndFrom is the place end ctx carries; nil when the session has no
// place (its tools do not run in a box).
func placeEndFrom(ctx context.Context) *placeEnd {
	e, _ := ctx.Value(placeEndKey{}).(*placeEnd)
	return e
}

// projectPlace is the name and directory of the box of the project in dir,
// by the directory alone, without running docker.
func projectPlace(dir string) (name, projectDir string, err error) {
	pd, err := boxplace.ProjectDir(dir)
	if err != nil {
		return "", "", fmt.Errorf("box: %w", err)
	}
	return boxplace.NameFor(pd), pd, nil
}

// leaveProjects takes out of this process's environment what leads into
// projects, the directories a box may write (boxplace.LeaveProjects), before a
// program is looked up, and says to w what was left out. dir is the working
// directory.
func leaveProjects(w io.Writer, dir string, projects ...string) error {
	line, err := boxplace.LeaveProjects(boxplace.OSEnvironment(), dir, projects...)
	if err != nil {
		return fmt.Errorf("box: %w", err)
	}
	if line != "" {
		fmt.Fprintln(w, view.Clean(line))
	}
	return nil
}

// loadHostConfig is the box host config at path, or at its default
// place when path is empty.
func loadHostConfig(path string) (boxconfig.HostConfig, error) {
	if path != "" {
		return boxconfig.LoadHostConfig(path, true)
	}
	def, err := boxconfig.HostConfigPath()
	if err != nil {
		return boxconfig.HostConfig{}, err
	}
	return boxconfig.LoadHostConfig(def, false)
}

// loadProjectHostConfig is loadHostConfig for a box over the project of dir,
// which the config may not lie in (boxconfig.HostConfig.CheckOutside).
func loadProjectHostConfig(path, dir string) (boxconfig.HostConfig, error) {
	h, err := loadHostConfig(path)
	if err != nil {
		return boxconfig.HostConfig{}, err
	}
	project, err := boxplace.ProjectDir(dir)
	if err != nil {
		return boxconfig.HostConfig{}, fmt.Errorf("box: %w", err)
	}
	if err := h.CheckOutside(project); err != nil {
		return boxconfig.HostConfig{}, err
	}
	return h, nil
}

// boxPlaceRef is the ref of the box place a --box session over dir records:
// the project's box name, which projectPlace gives without running docker. It
// is "" when dir has no project directory.
func boxPlaceRef(dir string) string {
	name, _, err := projectPlace(dir)
	if err != nil {
		return ""
	}
	return name
}

// openBox is the box server that makes a session's place in process, for a
// session started in dir, under the project dir holds, as the box config s
// says. Its offering is dax workspace-mcp serve in the place, serving the
// sets execute serves at the read limit maxRead; its progress goes to w. The server is
// connected by the caller, which makes and returns the place through
// connect.Box. It returns the project's name beside the server, which
// is the identity the session goes by once the place is made (Adopt). found
// is told of a persistent place of another dax's that a make takes. A unit's
// secrets are resolved without this machine's credentials but those passEnv
// names, and without those never names.
func (p program) openBox(ctx context.Context, s config.BoxSettings, dir string, hc boxconfig.HostConfig, maxRead int64, w io.Writer, found *boxplace.FoundPlace, passEnv, never []string) (*boxplace.Server, string, error) {
	name, projectDir, err := projectPlace(dir)
	if err != nil {
		return nil, "", err
	}
	here, err := boxplace.ProjectDir(dir)
	if err != nil {
		return nil, "", fmt.Errorf("box: %w", err)
	}
	workdir, err := filepath.Rel(projectDir, here)
	if err != nil {
		return nil, "", fmt.Errorf("box: %w", err)
	}
	if workdir == ".." || strings.HasPrefix(workdir, ".."+string(filepath.Separator)) {
		return nil, "", fmt.Errorf("box: the session's directory %s is outside its project %s", here, projectDir)
	}
	self, err := boxplace.Self()
	if err != nil {
		return nil, "", fmt.Errorf("box: this dax: %w", err)
	}
	sets, err := agent.ServedSets(p.servedExtensions, nil)
	if err != nil {
		return nil, "", fmt.Errorf("box: %w", err)
	}
	newServer := p.boxServer
	if newServer == nil {
		newServer = boxplace.NewServer
	}
	srv, err := newServer(ctx, boxplace.Options{
		Host:        hc,
		Request:     s.Request,
		Mode:        workspace.MakeMode(s.Mode),
		Persistent:  s.Lifetime == config.BoxLifetimePersistent,
		Location:    projectDir,
		Workdir:     workdir,
		Dax:         self,
		Project:     name,
		LooksSecret: coding.LooksSecret,
		Say:         func(line string) { fmt.Fprintln(w, view.Clean(line)) },
		Found:       found,
		PassEnv:     passEnv,
		Never:       never,
	}, boxplace.ServerSettings{
		Name: p.name, Version: p.version, Sets: sets, MaxReadBytes: maxRead,
		// Held with dax's warnings while a front has the screen.
		Warn: func(line string) { fmt.Fprintln(agent.LabelledWarnings("box"), view.Clean(line)) },
	})
	if err != nil {
		return nil, "", err
	}
	return srv, name, nil
}

// placeDescriptor is the descriptor of the made place, the one
// boxplace.OfferArgs passes the offering for it (its kind, ref, instance, root and host), so the
// session's identity is the one the offering it replaces served. The project
// beside it is the ref the session goes by (Executor.Adopt), as it was
// with --project.
func placeDescriptor(made workspace.Made) workspace.Descriptor {
	return made.Descriptor
}

// sweepPlaces sweeps the places left behind through lc and says each step. A sweep
// that fails is said.
func sweepPlaces(ctx context.Context, lc *connect.Box, say func(string)) {
	swept, err := lc.Sweep(ctx)
	for _, sw := range swept {
		line := fmt.Sprintf("place %s: %s", sw.ID, sw.Action)
		if sw.Err != "" {
			line += " (" + sw.Err + ")"
		}
		say(line)
		if sw.Returned != nil {
			say(placeIndent((connect.BoxReturned{Returned: *sw.Returned}).Summary()))
		}
	}
	if err != nil {
		say("sweep: " + err.Error())
	}
}

// startPlace sweeps the places left behind through lc, then makes the
// session's place as the box config s says, and says each step to w. A sweep
// that fails is said and does not stop the make. It returns the made place.
func startPlace(ctx context.Context, lc *connect.Box, s config.BoxSettings, w io.Writer) (workspace.Made, error) {
	say := func(line string) { fmt.Fprintln(w, view.Clean(line)) }
	sweepPlaces(ctx, lc, say)
	got, err := lc.Make(ctx, connect.BoxMake{Mode: workspace.MakeMode(s.Mode), Persistent: s.Lifetime == config.BoxLifetimePersistent})
	if err != nil {
		return workspace.Made{}, fmt.Errorf("make place: %w", err)
	}
	made := got.Made
	if got.Found {
		say(fmt.Sprintf("place %s found running (persistent); it keeps the image, mode, network and ecosystems it was made with; /return or /abandon it to take a changed config", made.ID))
	} else {
		network := ""
		if made.Place.Network != nil {
			network = networkWord(made.Place.Network.Mode)
		}
		mode := s.Mode
		if mode == "" {
			mode = config.BoxModeClone
		}
		say(fmt.Sprintf("place %s made (%s, network %s)", made.ID, mode, network))
		if made.Persistent {
			say("persistent: the place outlives this session; /return or /abandon ends it")
		}
	}
	for _, n := range made.Notes {
		say(n)
	}
	return made, nil
}

// endPlace ends a box session's place once the session has ended, through
// lc, the box's client over the connected executor: returned, or
// abandoned when /abandon asked. Before the call, w is told that the place is
// being returned or abandoned and how long it may take; afterwards, what the
// end brought back is said to w.
// A persistent place no command ended is left running, and said so. lc's
// return and abandon are bounded and not cut by ctx's cancellation.
func endPlace(ctx context.Context, lc *connect.Box, id string, e *placeEnd, persistent bool, w io.Writer) {
	how := e.get()
	if how == "" && persistent {
		fmt.Fprintf(w, "place %s left running (persistent): /return or /abandon in a session over this project ends it\n", id)
		return
	}
	verb, doing, end := "returned", "returning", lc.Return
	if how == "abandon" {
		verb, doing, end = "abandoned", "abandoning", lc.Abandon
	}
	// The end waits on the box's maker, up to BoxEndTimeout; say so before the
	// wait, so the person does not take the pause for a hang.
	fmt.Fprintf(w, "%s place %s (gives up after %v; Ctrl-C leaves it for the next session's sweep)\n", doing, id, connect.BoxEndTimeout)
	r, err := end(ctx)
	if err != nil {
		fmt.Fprintf(w, "place %s: %s\n", id, view.Clean(err.Error()))
		fmt.Fprintln(w, placeIndent(view.Clean(r.Summary())))
		return
	}
	fmt.Fprintf(w, "place %s %s:\n%s\n", id, verb, placeIndent(view.Clean(r.Summary())))
}

// placeIndent puts two spaces before each line of s.
func placeIndent(s string) string {
	return "  " + strings.ReplaceAll(s, "\n", "\n  ")
}

// networkWord is a place's network mode as the person reads it: internal is a place
// with services and no internet.
func networkWord(m workspace.NetworkMode) string {
	if m == workspace.NetworkInternal {
		return "internal (services only, no internet)"
	}
	return string(m)
}
