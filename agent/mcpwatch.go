package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agenttool/mcpclient"
	"github.com/ChristopherDavenport/agentturn"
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
	// One place for all the person's sessions (no Watcher): a new one hears what
	// came since the last.
	cursors := olderCursors{agentkit.DirCursors(filepath.Join(s.opts.UserDir, mcpEventsDir)), filepath.Join(s.opts.UserDir, "mcp-events.json")}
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
			_ = s.watchServer(ctx, s.ag, m.Name, r, m.Events.Types, cursors, s.Kit.Session())
		}()
	}
}

// stopWatching ends the subscriptions' setup, and the run an event
// started, so none outlives the session's record. The watches
// themselves end with the agent's events (CloseTasks).
// cancelWatching ends the subscriptions' setup, without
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

// mcpEventsDir is where the subscriptions' cursors are kept, under the user's
// directory.
const mcpEventsDir = "mcp-events"

// olderCursors takes a cursor the store does not have yet from the one file in
// which dax kept them all up to v0.0.119.
type olderCursors struct {
	agentturn.CursorStore
	file string
}

func (c olderCursors) Load(ctx context.Context, id string) (string, error) {
	cursor, err := c.CursorStore.Load(ctx, id)
	if cursor != "" || err != nil {
		return cursor, err
	}
	var old struct{ Cursors map[string]string }
	b, err := os.ReadFile(c.file)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err = cmp.Or(err, checkPrivate(c.file)); err == nil {
		err = json.Unmarshal(b, &old)
	}
	if err != nil {
		return "", fmt.Errorf("the older cursors in %s, which you can remove: %w", c.file, err)
	}
	return old.Cursors[id], nil
}

// watchServer has a watch types of the server named name, whose events the
// user's config alone names (checkEvents refuses a project's). seen is the
// record whose events are not delivered again, nil for none. What goes wrong is
// in the log, and what is not watched in the error too.
func (s *Session) watchServer(ctx context.Context, a *agentturn.Agent, name string, r *mcpclient.Remote, types []MCPEventType, cursors agentturn.CursorStore, seen *agentsession.Session) error {
	for _, t := range types {
		s.sources.set(mcpclient.SourceID(name, t.Name, t.Arguments), name)
	}
	err := agentkit.WatchMCPEvents(ctx, a, agentkit.MCPEventWatch{
		Server: name, Remote: r, Types: types, Consent: agenttool.ConsentConfig, Cursors: cursors,
		Session: seen, Report: func(err error) { warnf("%v", err) }, Floor: s.opts.eventsFloor,
	})
	if err != nil && ctx.Err() == nil && !errors.Is(err, agentturn.ErrEventsClosed) {
		warnf("%v", err)
	}
	return err
}
