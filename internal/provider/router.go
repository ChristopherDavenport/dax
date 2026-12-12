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
// Close. An id no route names (a raw id /model gave) goes to the
// connection Bind bound it to, else to the main one, as before the
// catalogue. A binding is the id's, not a session's: a session opened
// later (/new, /resume) or another unit naming no raw id is not moved
// by it, and the same raw id chosen again on another connection is
// bound again there. A build that fails is that request's error and
// is tried again on the next.
type Router struct {
	main    *conn
	routes  []*conn
	byModel map[string]*conn
	build   BuildFunc
	notify  func(string)

	mu     sync.Mutex
	closed bool
	bound  map[string]*conn // raw id → its connection, never main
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
	r := &Router{byModel: map[string]*conn{}, bound: map[string]*conn{}, build: build, notify: notify}
	r.main = &conn{}
	r.main.set(main, notify)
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

// connFor is the connection serving model: its route's, the one a
// raw id is bound to, or the main one for an unbound raw id.
func (r *Router) connFor(model string) *conn {
	if c, ok := r.byModel[model]; ok {
		return c
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.bound[model]; ok {
		return c
	}
	return r.main
}

// target is the connection model would run on if chosen now while on
// is the model in use: its route's for an entry's id, else on's
// connection, which a raw id stays on.
func (r *Router) target(model, on string) *conn {
	if c, ok := r.byModel[model]; ok {
		return c
	}
	return r.connFor(on)
}

// Prepare builds the connection model would run on, chosen while on is
// the model in use (see target), so a sign-in or key command that fails
// is the switch's error rather than the next request's. It changes no
// routing: Bind does that once the switch is taken.
func (r *Router) Prepare(ctx context.Context, model, on string) error {
	_, err := r.get(ctx, r.target(model, on))
	return err
}

// Bind binds a raw id to on's connection, so its requests go there
// from now on; an entry's id keeps its route, and a raw id on the main
// connection is unbound, which sends it there.
func (r *Router) Bind(model, on string) {
	if _, ok := r.byModel[model]; ok {
		return
	}
	c := r.connFor(on)
	r.mu.Lock()
	defer r.mu.Unlock()
	if c == r.main {
		delete(r.bound, model)
		return
	}
	r.bound[model] = c
}

// Compacts reports whether the connection model would run on, chosen
// while on is in use, has a compaction endpoint, building the
// connection if it is not yet; it changes no routing.
func (r *Router) Compacts(ctx context.Context, model, on string) (bool, error) {
	c, err := r.get(ctx, r.target(model, on))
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
