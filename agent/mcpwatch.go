package agent

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agenttool/mcpclient"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"
)

// watching is the session's MCP subscriptions being set up: each
// server's check of what it offers runs on its own goroutine, ended by
// the session's close before the agent's events close. eventRun says a
// run an event started may be going, which close ends.
type watching struct {
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	eventRun atomic.Bool
}

// watchEvents watches the event types of the servers that name them,
// once the resume sweep has ended what an earlier process left open
// (resumed), so no started record of this process's is ended by it. A
// server that is not connected is left out. It returns at once: each
// server's check runs on its own goroutine, ended by the session's
// close; the watches are the agent's, ended by CloseTasks.
func (s *Session) watchEvents(servers []MCPServer) {
	if s.providers != nil && s.ag != nil {
		// A provider notice is taken by the agent at the start of the next run.
		s.ag.Subscribe(func(_ context.Context, ev agentturn.Event) error {
			if _, ok := ev.(*agentturn.RunStart); ok && s.providers.told() {
				// Off the delivery barrier the subscriber runs under: Watch writes a
				// record and takes the agent's locks.
				go s.providers.watch()
			}
			return nil
		})
	}
	if !s.opts.Events || s.Kit == nil || s.ag == nil || s.watching != nil {
		return
	}
	remotes := map[string]*mcpclient.Remote{}
	for _, m := range s.Kit.MCPServers() {
		remotes[m.Remote.Name("")] = m.Remote
	}
	// A run an event starts takes its values from the watch's context
	// (agentturn: the producer's base), so it is the kit's run context:
	// the control, the questions' elicitor, the kept outputs, the
	// recorder and the session's id, as a prompted run has.
	ctx, cancel := context.WithCancel(s.ctl.RunContext(context.Background()))
	w := &watching{cancel: cancel}
	s.watching = w
	// A run an event started ends with the session (stopWatching).
	s.ag.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		if e, ok := ev.(*agentturn.RunStart); ok {
			switch e.Trigger.Kind {
			case agentturn.TriggerSourceEvent, agentturn.TriggerToolEvent:
				w.eventRun.Store(true)
			}
		}
		return nil
	})
	cursors := &fileCursors{path: filepath.Join(s.opts.UserDir, mcpEventsFile)}
	for _, m := range servers {
		if m.Events == nil {
			continue
		}
		r, ok := remotes["mcp__"+m.Name+"__"]
		if !ok {
			continue
		}
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			s.watchServer(ctx, m.Name, r, m.Events.Types, cursors)
		}()
	}
}

// stopWatching ends the subscriptions' setup, and the run an event
// started, so none outlives the session's record. The watches
// themselves end with the agent's events (CloseTasks).
// cancelWatching ends the subscriptions' setup and re-watching, without
// waiting; stopWatching waits for them.
func (s *Session) cancelWatching() {
	if w := s.watching; w != nil {
		w.cancel()
	}
}

func (s *Session) stopWatching() {
	w := s.watching
	if w == nil {
		return
	}
	w.cancel()
	w.wg.Wait()
	if w.eventRun.Load() && s.ag != nil && s.ag.State().Running {
		s.ag.Abort()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = s.ag.WaitForIdle(ctx)
		cancel()
	}
}

// watchServer checks that the server serves what the user asked for,
// and has the agent watch each of the types it does.
func (s *Session) watchServer(ctx context.Context, name string, r *mcpclient.Remote, types []MCPEventType, cursors *fileCursors) {
	if !r.EventsOffered() {
		warnf("mcp %s: the server does not offer MCP Events; its events block is not used", name)
		return
	}
	listed := map[string]bool{}
	ds, err := r.ListEvents(ctx)
	switch {
	case ctx.Err() != nil:
		return
	case err != nil:
		warnf("mcp %s: listing its events: %v; polling them anyway", name, err)
	default:
		for _, d := range ds {
			if d.Polls() {
				listed[d.Name] = true
			}
		}
	}
	var watched []watchedType
	for _, t := range types {
		if err == nil && !listed[t.Name] {
			warnf("mcp %s: the server has no event type %q that can be polled; it is left out", name, t.Name)
			continue
		}
		if ctx.Err() != nil {
			return
		}
		w, err := s.watchOwn(ctx, name, r, t, cursors)
		if errors.Is(err, agentturn.ErrEventsClosed) {
			return
		}
		watched = append(watched, w)
	}
	s.rewatch(ctx, name, r, watched, cursors)
}

// watchedType is one event type the session watches, with its source,
// which says whether it stopped for good.
type watchedType struct {
	t   MCPEventType
	id  string
	src *serverSource
}

// watchOwn has the session's agent watch one event type of the server,
// from where the session's cursors file has it, past what its record
// holds.
func (s *Session) watchOwn(ctx context.Context, name string, r *mcpclient.Remote, t MCPEventType, cursors *fileCursors) (watchedType, error) {
	return s.watchType(ctx, s.ag, name, r, t,
		sourceCursors{store: cursors, old: cursorKey(name, mcpclient.EventKey(t.Name, t.Arguments))},
		s.seenEvents(mcpclient.SourceID(name, t.Name, t.Arguments)))
}

// watchType has a watch one event type of the server, its cursor kept in
// cursors, seen being the ids of its events already delivered.
func (s *Session) watchType(ctx context.Context, a *agentturn.Agent, name string, r *mcpclient.Remote, t MCPEventType, cursors agentturn.CursorStore, seen []string) (watchedType, error) {
	id := mcpclient.SourceID(name, t.Name, t.Arguments)
	s.sources.set(id, name)
	src := &serverSource{server: name, typ: t.Name, r: r,
		src: r.EventSource(mcpclient.EventLoop{Name: t.Name, Arguments: t.Arguments, Floor: s.opts.eventsFloor})}
	if err := a.Watch(ctx, agentturn.WatchedSource{
		ID:     id,
		Source: name + " " + t.Name,
		// The user's config alone names a server's events
		// (checkEvents refuses a project's).
		Consent:     agenttool.ConsentConfig,
		Src:         src,
		Cursors:     cursors,
		MaxFailures: s.opts.watchMaxFailures,
		Seen:        seen,
	}); err != nil {
		if !errors.Is(err, agentturn.ErrEventsClosed) {
			warnf("mcp %s: watching events of type %s: %v", name, t.Name, err)
		}
		return watchedType{t: t, id: id, src: src}, err
	}
	return watchedType{t: t, id: id, src: src}, nil
}

// rewatchEvery is how often a server's types the agent stopped
// watching are looked at again.
const rewatchEvery = 30 * time.Second

// rewatch watches again, until ctx ends, each of the server's types
// whose watch the agent ended after failing in a row (agentturn's
// MaxFailures: an outage longer than its backoff), once the server
// answers: the poll loop before it retried forever, and a subscription
// the person set up should outlive an outage. The ending is said once,
// and so is the watch's return. A type whose source stopped for good
// (the server refused it, no longer offers events, or was closed) is
// not watched again. A new watch writes a new started record, after the
// ended one that says the failure.
func (s *Session) rewatch(ctx context.Context, name string, r *mcpclient.Remote, watched []watchedType, cursors *fileCursors) {
	every := s.opts.rewatchEvery
	if every <= 0 {
		every = rewatchEvery
	}
	stopped := map[string]bool{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
		if ctx.Err() != nil {
			return
		}
		open := map[string]bool{}
		for _, w := range s.ag.Watched() {
			open[w.ID] = true
		}
		live := false
		for i, w := range watched {
			if w.src.final.Load() {
				continue
			}
			live = true
			if open[w.id] {
				continue
			}
			if !stopped[w.id] {
				stopped[w.id] = true
				warnf("mcp %s: events of type %s stopped after failing in a row; watching again once the server answers", name, w.t.Name)
			}
			if st, _ := r.State(); st == mcpclient.StateClosed {
				return
			} else if st != mcpclient.StateLive && r.Refresh(ctx) != nil {
				continue
			}
			if !r.EventsOffered() {
				continue
			}
			again, err := s.watchOwn(ctx, name, r, w.t, cursors)
			if errors.Is(err, agentturn.ErrEventsClosed) || ctx.Err() != nil {
				return
			}
			if err != nil {
				// Said by watchType; tried again at the next look.
				continue
			}
			watched[i] = again
			delete(stopped, w.id)
			warnf("mcp %s: watching events of type %s again", name, w.t.Name)
		}
		if !live {
			// Every type stopped for good: nothing to watch again.
			return
		}
	}
}

// serverSource is one subscription of an MCP server as the agent
// watches it: mcpclient's source, with the server started again when
// its session ended, and what stops it said once. agentturn restarts a
// watch that fails, from the cursor saved, after a backoff.
type serverSource struct {
	server, typ string
	r           *mcpclient.Remote
	src         agenttool.EventSource

	mu   sync.Mutex
	last string
	// final says the source stopped for good: it returned nil, so the
	// session does not watch it again (rewatch).
	final atomic.Bool
}

// Watch implements agenttool.EventSource. It returns nil, ending the
// watch, when the server is closed, no longer offers events, or
// refuses the type.
func (w *serverSource) Watch(ctx context.Context, from string, sink agenttool.EventSink) error {
	st, _ := w.r.State()
	if st == mcpclient.StateClosed {
		w.final.Store(true)
		return nil
	}
	if st != mcpclient.StateLive {
		// The restart is the remote's, lazily; a poll would only find
		// the session ended.
		if err := w.r.Refresh(ctx); err != nil {
			w.failed(err)
			return err
		}
		if !w.r.EventsOffered() {
			warnf("mcp %s: the restarted server no longer offers MCP Events", w.server)
			w.final.Store(true)
			return nil
		}
	}
	ts := &trackedSink{EventSink: sink}
	err := w.src.Watch(ctx, from, ts)
	var ee *mcpclient.EventError
	switch {
	case err == nil:
		w.final.Store(true)
		return nil
	case ctx.Err() != nil, ts.refused(err):
		return err
	case errors.Is(err, mcpclient.ErrClosed):
		w.final.Store(true)
		return nil
	case errors.As(err, &ee) && ee.Code == mcpclient.EventsCodeForbidden:
		warnf("mcp %s: the server refused events of type %s: %v; not polled again", w.server, w.typ, err)
		w.final.Store(true)
		return nil
	}
	w.failed(err)
	return err
}

// failed says err, unless it is the one said last.
func (w *serverSource) failed(err error) {
	msg := fmt.Sprint(err)
	w.mu.Lock()
	same := msg == w.last
	w.last = msg
	w.mu.Unlock()
	if !same {
		warnf("mcp %s: polling events of type %s: %v; trying again", w.server, w.typ, err)
	}
}

// trackedSink keeps the error the agent's sink refused an event with,
// which a full inbox gives, so the watch's end by it is not a failure
// to say.
type trackedSink struct {
	agenttool.EventSink
	mu  sync.Mutex
	err error
}

func (t *trackedSink) Emit(ctx context.Context, ev agenttool.EventOccurrence) error {
	err := t.EventSink.Emit(ctx, ev)
	if err != nil {
		t.mu.Lock()
		t.err = err
		t.mu.Unlock()
	}
	return err
}

// Position passes the source's position on to the agent's sink, which
// keeps it (agenttool.EventPositioner): a first poll that found nothing
// is where a restarted session resumes.
func (t *trackedSink) Position(ctx context.Context, cursor string) error {
	if pos, ok := t.EventSink.(agenttool.EventPositioner); ok {
		return pos.Position(ctx, cursor)
	}
	return nil
}

func (t *trackedSink) refused(err error) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.err != nil && errors.Is(err, t.err)
}

// sourceCursors is one subscription's cursor in the cursors file, as
// agentturn's CursorStore: kept under the source's id
// (mcpclient.SourceID), and read, until a cursor is saved there, from
// the key the poll loop before it kept (cursorKey), which is left in
// place.
type sourceCursors struct {
	store *fileCursors
	old   string
}

// Load returns the cursor saved under id, else under the old key, ""
// for none.
func (c sourceCursors) Load(ctx context.Context, id string) (string, error) {
	for _, k := range []string{id, c.old} {
		if k == "" {
			continue
		}
		v, err := c.store.Load(ctx, k)
		if err != nil {
			return "", err
		}
		if v != nil {
			return *v, nil
		}
	}
	return "", nil
}

// Save keeps cursor under id.
func (c sourceCursors) Save(ctx context.Context, id, cursor string) error {
	return c.store.Save(ctx, id, cursor)
}

// seenEvents is what the session's record holds of the source id's
// events, so a batch the server replays after a restart is not handled
// twice (agentturn's WatchedSource.Seen).
func (s *Session) seenEvents(id string) []string {
	sess := s.Kit.Session()
	if sess == nil {
		return nil
	}
	return session.SeenSourceEvents(sess, id, 256)
}
