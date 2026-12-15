package dax

// This file is a box session's place. A local box whose profile has no MCP
// units runs its tools in a place agentworkspace's place maker makes
// (internal/boxplace), not through the box host; the session's end returns
// or abandons that place, and /return and /abandon say which.

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ChristopherDavenport/agentconsole/view"
	workspace "github.com/ChristopherDavenport/agentworkspace"

	"github.com/ChristopherDavenport/dax/internal/box"
	"github.com/ChristopherDavenport/dax/internal/boxplace"
	"github.com/ChristopherDavenport/dax/internal/config"
)

// placeEndTimeout bounds a return or an abandon at the session's end. It
// runs under no deadline of the session's own, so a cancelled session still
// gives its place this long.
const placeEndTimeout = 10 * time.Minute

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
// (true) or through the box host (false). The place maker runs no MCP unit,
// so a profile with one, an ssh box host and a box.checkout keep the box
// host; box.mode rw and box.lifetime persistent are the place's alone, so
// the box host path refuses them. hc is the box host config, loaded only for
// a local box (ssh's is not read here).
func boxPath(s config.BoxSettings, hc box.HostConfig) (bool, error) {
	if s.SSH == nil && s.Checkout == nil {
		units, err := boxplace.HasUnits(hc, s.Request)
		if err != nil {
			return false, err
		}
		if !units {
			return true, nil
		}
	}
	if s.Mode == config.BoxModeRW {
		return false, fmt.Errorf("box.mode %q needs a local box whose profile has no MCP units (they run on the box host)", s.Mode)
	}
	if s.Lifetime == config.BoxLifetimePersistent {
		return false, fmt.Errorf("box.lifetime %q needs a local box whose profile has no MCP units (they run on the box host)", s.Lifetime)
	}
	return false, nil
}

// openBoxPlace makes or finds the place of a session started in dir, under
// the project dir holds, as the box config s says. Its progress goes to w.
func openBoxPlace(ctx context.Context, s config.BoxSettings, dir string, hc box.HostConfig, w io.Writer) (*boxplace.Place, error) {
	b, err := projectBox(dir)
	if err != nil {
		return nil, err
	}
	here, err := box.ProjectDir(dir)
	if err != nil {
		return nil, fmt.Errorf("box: %w", err)
	}
	workdir, err := filepath.Rel(b.Dir, here)
	if err != nil {
		return nil, fmt.Errorf("box: %w", err)
	}
	if workdir == ".." || strings.HasPrefix(workdir, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("box: the session's directory %s is outside its project %s", here, b.Dir)
	}
	self, err := box.Self()
	if err != nil {
		return nil, fmt.Errorf("box: this dax: %w", err)
	}
	return boxplace.Open(ctx, boxplace.Options{
		Host:       hc,
		Request:    s.Request,
		Mode:       workspace.MakeMode(s.Mode),
		Persistent: s.Lifetime == config.BoxLifetimePersistent,
		Location:   b.Dir,
		Workdir:    workdir,
		Dax:        self,
		Project:    b.Name,
		Say:        func(line string) { fmt.Fprintln(w, view.Clean(line)) },
	})
}

// endPlace ends a box session's place once the session has ended: returned,
// or abandoned when /abandon asked, and what the end brought back is said
// to w. A persistent place no command ended is left running, and said so.
// It runs under ctx's values, not its cancellation.
func endPlace(ctx context.Context, bp *boxplace.Place, e *placeEnd, persistent bool, w io.Writer) {
	how := e.get()
	id := bp.Made().ID
	if how == "" && persistent {
		fmt.Fprintf(w, "place %s left running (persistent): /return or /abandon in a session over this project ends it\n", id)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), placeEndTimeout)
	defer cancel()
	verb, end := "returned", bp.Return
	if how == "abandon" {
		verb, end = "abandoned", bp.Abandon
	}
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
