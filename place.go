package dax

// This file is a box session's place. A local box whose profile has no MCP
// unit that mounts files runs its tools in a place agentworkspace's place
// maker makes (internal/boxplace), not through the box host, with the units
// beside it; the session's end returns or abandons that place, and /return and
// /abandon say which.

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"

	"github.com/ChristopherDavenport/agentconsole/view"
	workspace "github.com/ChristopherDavenport/agentworkspace"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/internal/box"
	"github.com/ChristopherDavenport/dax/internal/boxplace"
	"github.com/ChristopherDavenport/dax/internal/config"
)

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
// place (its tools run on this machine, or on the box host).
func placeEndFrom(ctx context.Context) *placeEnd {
	e, _ := ctx.Value(placeEndKey{}).(*placeEnd)
	return e
}

// boxPath is whether a session's box runs in a place the place maker makes
// (true) or through the box host (false). A unit beside a place mounts
// nothing, so a profile with a unit that mounts files keeps the box host, and
// so does an ssh box host; box.mode rw and box.lifetime persistent are the
// place's alone, so the box host path refuses them. hc is the box host config,
// loaded only for a local box (ssh's is not read here).
func boxPath(s config.BoxSettings, hc box.HostConfig) (bool, error) {
	if s.SSH == nil {
		mounting, err := boxplace.MountingUnits(hc, s.Request)
		if err != nil {
			return false, err
		}
		if len(mounting) == 0 {
			return true, nil
		}
	}
	if s.Mode == config.BoxModeRW {
		return false, fmt.Errorf("box.mode %q needs a local box whose profile has no MCP unit that mounts files (such a unit runs on the box host)", s.Mode)
	}
	if s.Lifetime == config.BoxLifetimePersistent {
		return false, fmt.Errorf("box.lifetime %q needs a local box whose profile has no MCP unit that mounts files (such a unit runs on the box host)", s.Lifetime)
	}
	return false, nil
}

// boxHostNote is the line a session says when its local box goes through the
// box host for its units' files, "" otherwise.
func boxHostNote(s config.BoxSettings, hc box.HostConfig) string {
	if s.SSH != nil {
		return ""
	}
	mounting, err := boxplace.MountingUnits(hc, s.Request)
	if err != nil || len(mounting) == 0 {
		return ""
	}
	return fmt.Sprintf("box: the MCP units %s mount files, so this box runs on the box host; units that mount files go away with it", strings.Join(mounting, ", "))
}

// boxPlaceRef is the ref of the box place a --box session over dir records:
// the project's box name, which projectBox gives without running docker. It
// is "" when dir has no project directory.
func boxPlaceRef(dir string) string {
	b, err := projectBox(dir)
	if err != nil {
		return ""
	}
	return b.Name
}

// listsPlace is whether a box config's sessions run in a place the place maker
// makes, so dax sessions list lists them with the place's sessions over the
// directory, not under the box host's address. It is boxPath's answer for the
// config, with the host config loaded as a run loads it. A config boxPath
// refuses keeps the box host's listing (false, nil). A host config that does
// not load is an error: the listing would otherwise go to the wrong address.
func listsPlace(s config.BoxSettings) (bool, error) {
	var hc box.HostConfig
	if s.SSH == nil {
		h, err := lookHostConfig(s.HostConfig)
		if err != nil {
			return false, err
		}
		hc = h
	}
	maker, err := boxPath(s, hc)
	return err == nil && maker, nil
}

// openBox is the box server that makes a session's place in process, for a
// session started in dir, under the project dir holds, as the box config s
// says. Its offering is dax workspace-mcp serve in the place, serving the
// sets execute serves at the read limit maxRead; its progress goes to w. The server is
// connected by the caller, which makes and returns the place through
// boxplace.Lifecycle. It returns the project's name beside the server, which
// is the identity the session goes by once the place is made (Adopt). found
// is told of a persistent place of another dax's that a make takes. A unit's
// secrets are resolved without this machine's credentials but those passEnv
// names, and without those never names.
func (p program) openBox(ctx context.Context, s config.BoxSettings, dir string, hc box.HostConfig, maxRead int64, w io.Writer, found *boxplace.FoundPlace, passEnv, never []string) (*boxplace.Server, string, error) {
	b, err := projectBox(dir)
	if err != nil {
		return nil, "", err
	}
	here, err := box.ProjectDir(dir)
	if err != nil {
		return nil, "", fmt.Errorf("box: %w", err)
	}
	workdir, err := filepath.Rel(b.Dir, here)
	if err != nil {
		return nil, "", fmt.Errorf("box: %w", err)
	}
	if workdir == ".." || strings.HasPrefix(workdir, ".."+string(filepath.Separator)) {
		return nil, "", fmt.Errorf("box: the session's directory %s is outside its project %s", here, b.Dir)
	}
	self, err := box.Self()
	if err != nil {
		return nil, "", fmt.Errorf("box: this dax: %w", err)
	}
	sets, err := agent.ServedSets(p.servedExtensions, nil)
	if err != nil {
		return nil, "", fmt.Errorf("box: %w", err)
	}
	srv, err := boxplace.NewServer(ctx, boxplace.Options{
		Host:       hc,
		Request:    s.Request,
		Mode:       workspace.MakeMode(s.Mode),
		Persistent: s.Lifetime == config.BoxLifetimePersistent,
		Location:   b.Dir,
		Workdir:    workdir,
		Dax:        self,
		Project:    b.Name,
		Say:        func(line string) { fmt.Fprintln(w, view.Clean(line)) },
		Found:      found,
		PassEnv:    passEnv,
		Never:      never,
	}, boxplace.ServerSettings{
		Name: p.name, Version: p.version, Sets: sets, MaxReadBytes: maxRead,
		// Held with dax's warnings while a front has the screen.
		Warn: func(line string) { fmt.Fprintln(agent.Warnings(), view.Clean(line)) },
	})
	if err != nil {
		return nil, "", err
	}
	return srv, b.Name, nil
}

// placeDescriptor is the descriptor of the made place, the one
// boxplace.OfferArgs passes the offering for it (its kind, ref, instance, root and host), so the
// session's identity is the one the offering it replaces served. The project
// beside it is the ref the session goes by (Executor.Adopt), as it was
// with --project.
func placeDescriptor(made workspace.Made) workspace.Descriptor {
	return made.Descriptor
}

// startPlace sweeps the places left behind through lc, then makes the
// session's place as the box config s says, and says each step to w. A sweep
// that fails is said and does not stop the make. It returns the made place.
func startPlace(ctx context.Context, lc *boxplace.Lifecycle, s config.BoxSettings, w io.Writer) (workspace.Made, error) {
	say := func(line string) { fmt.Fprintln(w, view.Clean(line)) }
	swept, err := lc.Sweep(ctx)
	for _, sw := range swept {
		line := fmt.Sprintf("place %s: %s", sw.ID, sw.Action)
		if sw.Err != "" {
			line += " (" + sw.Err + ")"
		}
		say(line)
		if sw.Returned != nil {
			say(placeIndent(boxplace.Summary(*sw.Returned)))
		}
	}
	if err != nil {
		say("sweep: " + err.Error())
	}
	made, found, err := lc.Make(ctx, workspace.MakeMode(s.Mode), s.Lifetime == config.BoxLifetimePersistent)
	if err != nil {
		return workspace.Made{}, fmt.Errorf("make place: %w", err)
	}
	if found {
		say(fmt.Sprintf("place %s found running (persistent); it keeps the image, mode and network it was made with; /return or /abandon it to take a changed config", made.ID))
	} else {
		network := ""
		if made.Place.Network != nil {
			network = string(made.Place.Network.Mode)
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
// lc, the box's lifecycle client over the connected executor: returned, or
// abandoned when /abandon asked. Before the call, w is told that the place is
// being returned or abandoned and how long it may take; afterwards, what the
// end brought back is said to w.
// A persistent place no command ended is left running, and said so. lc's
// return and abandon are bounded and not cut by ctx's cancellation.
func endPlace(ctx context.Context, lc *boxplace.Lifecycle, id string, e *placeEnd, persistent bool, w io.Writer) {
	how := e.get()
	if how == "" && persistent {
		fmt.Fprintf(w, "place %s left running (persistent): /return or /abandon in a session over this project ends it\n", id)
		return
	}
	verb, doing, end := "returned", "returning", lc.Return
	if how == "abandon" {
		verb, doing, end = "abandoned", "abandoning", lc.Abandon
	}
	// The end waits on the box's maker, up to ReturnTimeout; say so before the
	// wait, so the person does not take the pause for a hang.
	fmt.Fprintf(w, "%s place %s (gives up after %v; Ctrl-C leaves it for the next session's sweep)\n", doing, id, boxplace.ReturnTimeout)
	r, err := end(ctx)
	if err != nil {
		fmt.Fprintf(w, "place %s: %s\n", id, view.Clean(err.Error()))
		fmt.Fprintln(w, placeIndent(view.Clean(boxplace.Summary(r))))
		return
	}
	fmt.Fprintf(w, "place %s %s:\n%s\n", id, verb, placeIndent(view.Clean(boxplace.Summary(r))))
}

// placeIndent puts two spaces before each line of s.
func placeIndent(s string) string {
	return "  " + strings.ReplaceAll(s, "\n", "\n  ")
}
