package provider

// The router: the model catalogue's connections behind one streamer
// (docs/plans/proposals/model-catalogue.md section 3). The session
// keeps one Options.Streamer, so the meter, the image filter,
// compaction and fork see one model as before; the router sends each
// request by its model id to the connection that serves the id.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/ChristopherDavenport/dax/internal/modelinfo"
	"github.com/ChristopherDavenport/openresponses"
)

// Route is a connection of the catalogue: the spec its model is built
// from and the model ids it serves. Main marks the main connection's
// own ids, whose Spec is not used: that connection is built already.
type Route struct {
	Spec   Spec
	Models []string
	Main   bool
}

// BuildFunc builds a connection's model; New is the one dax runs, a
// test gives its own.
type BuildFunc func(context.Context, Spec) (Model, error)

// Router sends each request to the connection serving its model id:
// the main connection, built before the session starts, for its own
// ids, each route's, built on its first request (claude-cli checks its
// login and starts processes, a key command runs) and kept until
// Close, and the live connection for an id no route names (a raw id
// /model gave). The live connection is the main one until Use names
// an id of another. A build that fails is that request's error and is
// tried again on the next.
type Router struct {
	main    *conn
	routes  []*conn
	byModel map[string]*conn
	build   BuildFunc
	notify  func(string)

	mu     sync.Mutex
	closed bool
	live   *conn
}

// conn is one connection: its model once built, wrapped in its own
// modelinfo describer.
type conn struct {
	spec Spec

	mu    sync.Mutex
	built bool
	model Model
	s     openresponses.Streamer // modelinfo.Wrap of model.Streamer
	sub   openresponses.Streamer // the sub-agents' through s's describer
}

// NewRouter is a router over main, already built, and routes, built by
// build (nil is New) on first use. notify receives each connection's
// modelinfo reports, as modelinfo.Wrap's does; it may be nil.
func NewRouter(main Model, routes []Route, build BuildFunc, notify func(string)) *Router {
	if build == nil {
		build = New
	}
	r := &Router{byModel: map[string]*conn{}, build: build, notify: notify}
	r.main = &conn{}
	r.main.set(main, notify)
	r.live = r.main
	for _, rt := range routes {
		if rt.Main {
			for _, id := range rt.Models {
				r.byModel[id] = r.main
			}
			continue
		}
		c := &conn{spec: rt.Spec}
		r.routes = append(r.routes, c)
		for _, id := range rt.Models {
			r.byModel[id] = c
		}
	}
	return r
}

// set makes m c's built model.
func (c *conn) set(m Model, notify func(string)) {
	c.model, c.built = m, true
	c.s = modelinfo.Wrap(m.Streamer, m.Describer, notify)
	if m.SubagentStreamer != nil {
		c.sub = modelinfo.Of(c.s).Over(m.SubagentStreamer)
	}
}

// connFor is the connection serving model: its route's, or the live
// connection for an id no route names.
func (r *Router) connFor(model string) *conn {
	if c, ok := r.byModel[model]; ok {
		return c
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.live
}

// Use builds model's connection now, so a sign-in or key command that
// fails is the switch's error rather than the next request's, and,
// when a route names model, makes that connection the live one, which
// later raw ids go to. A raw id keeps the live connection. On an error
// nothing changes.
func (r *Router) Use(ctx context.Context, model string) error {
	c, err := r.get(ctx, r.connFor(model))
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.live = c
	r.mu.Unlock()
	return nil
}

// Compacts reports whether model's connection has a compaction
// endpoint, building the connection if it is not yet; it leaves the
// live connection as it is.
func (r *Router) Compacts(ctx context.Context, model string) (bool, error) {
	c, err := r.get(ctx, r.connFor(model))
	if err != nil {
		return false, err
	}
	_, ok := c.s.(compactor)
	return ok, nil
}

// get is c built, building it now if it is not.
func (r *Router) get(ctx context.Context, c *conn) (*conn, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.built {
		return c, nil
	}
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed {
		return nil, errors.New("the session's models are closed")
	}
	m, err := r.build(ctx, c.spec)
	if err != nil {
		return nil, fmt.Errorf("model %s: %w", c.spec.Model, err)
	}
	c.set(m, r.notify)
	return c, nil
}

// Main is the main connection's streamer, wrapped in its describer as
// modelinfo.Wrap makes it, so modelinfo.Of finds the describer.
func (r *Router) Main() openresponses.Streamer { return r.main.s }

// Streamer is the router as the session's Options.Streamer. It
// compacts exactly when the main connection does, as modelinfo.Wrap's
// result does, so a caller asking whether the model compacts gets the
// main model's answer.
func (r *Router) Streamer() openresponses.Streamer {
	if _, ok := r.main.s.(compactor); ok {
		return compactingRouter{routed{r, false}}
	}
	return routed{r, false}
}

// SubagentStreamer is the router as Options.SubagentStreamer: each
// connection's sub-agent streamer where it has one (anthropic or
// vertex with subagent_cache_ttl), else its streamer.
func (r *Router) SubagentStreamer() openresponses.Streamer {
	if _, ok := r.main.s.(compactor); ok {
		return compactingRouter{routed{r, true}}
	}
	return routed{r, true}
}

// routed is a view of the router, the main conversation's or the
// sub-agents'.
type routed struct {
	r   *Router
	sub bool
}

func (v routed) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	c, err := v.r.get(ctx, v.r.connFor(req.Model))
	if err != nil {
		return err
	}
	if v.sub && c.sub != nil {
		return c.sub.CreateStream(ctx, req, sink)
	}
	return c.s.CreateStream(ctx, req, sink)
}

type compactingRouter struct{ routed }

// Compact goes to the connection serving req.Model, which must compact.
func (v compactingRouter) Compact(ctx context.Context, req openresponses.CompactRequest) (*openresponses.CompactResponse, error) {
	c, err := v.r.get(ctx, v.r.connFor(req.Model))
	if err != nil {
		return nil, err
	}
	cs, ok := c.s.(compactor)
	if !ok {
		return nil, fmt.Errorf("model %s: its provider does not compact", req.Model)
	}
	return cs.Compact(ctx, req)
}

// Describe is what model's connection's vendor says of it, building
// the connection if it is not yet.
func (r *Router) Describe(ctx context.Context, model string) (modelinfo.Info, error) {
	c, err := r.get(ctx, r.connFor(model))
	if err != nil {
		return modelinfo.Info{Model: model}, err
	}
	return modelinfo.Of(c.s).Describe(ctx, model)
}

// Fit is modelinfo.Streamer.Fit by model's connection; want when the
// connection cannot be built.
func (r *Router) Fit(ctx context.Context, model string, want openresponses.ReasoningEffort) openresponses.ReasoningEffort {
	c, err := r.get(ctx, r.connFor(model))
	if err != nil {
		return want
	}
	return modelinfo.Of(c.s).Fit(ctx, model, want)
}

// TakesImages is modelinfo.Streamer.TakesImages by model's connection;
// false when the connection cannot be built.
func (r *Router) TakesImages(ctx context.Context, model string) bool {
	c, err := r.get(ctx, r.connFor(model))
	if err != nil {
		return false
	}
	return modelinfo.Of(c.s).TakesImages(ctx, model)
}

// Close closes every connection that was built, the main one included,
// and no connection is built after it.
func (r *Router) Close() error {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	var errs []error
	for _, c := range append([]*conn{r.main}, r.routes...) {
		c.mu.Lock()
		if c.built && c.model.Close != nil {
			errs = append(errs, c.model.Close())
		}
		c.mu.Unlock()
	}
	return errors.Join(errs...)
}

// ScrubFor is the variables a connection's key command and processes
// lose, of all the session's credentials: every one but the
// connection's own key variable. A claude-cli connection keeps every
// variable the claude CLI may sign in with (ANTHROPIC_*, CLAUDE_*):
// what the CLI signs in with is left alone.
func ScrubFor(spec Spec, all []string) []string {
	own := spec.KeyEnv
	if own == "" && len(spec.KeyCommand) == 0 {
		own = KeyEnv(spec.Provider)
	}
	var out []string
	for _, v := range all {
		switch {
		case v == "" || v == own || slices.Contains(out, v):
		case spec.Provider == "claude-cli" && (strings.HasPrefix(v, "ANTHROPIC_") || strings.HasPrefix(v, "CLAUDE_")):
		default:
			out = append(out, v)
		}
	}
	return out
}
