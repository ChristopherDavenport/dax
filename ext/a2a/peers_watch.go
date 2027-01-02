package a2a

// A watching peer: agent_create's events names event types of the
// session's (extension.Env.EventTypes) that wake it. Each new task of a
// conversation of it watches them on the task's agent, so the task stays
// open (front/a2a's WithHoldForWatches), and what the peer answers to an
// event reaches the creator as a report. The watching ends with the task:
// cancelled (as agent_close's drop_work does), at the end of a source, or
// at the limit of maxWatchRuns.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/ChristopherDavenport/agentturn"
)

// maxWatchRuns is how many runs the tasks of watching peers, all together,
// may take past each task's first for each time the person writes, whatever
// started one: an event, a message into the task, a late result, a report.
// It is counted for the session and not for a peer, so that neither a peer
// made again nor two that wake each other go past it.
const maxWatchRuns = 32

// spentReason is why the watches ended at maxWatchRuns.
var spentReason = fmt.Sprintf("the watching agents have been woken %d times since the person last wrote", maxWatchRuns)

// watchCount is the session's count against maxWatchRuns since the person's
// prompt numbered prompts (extension.Env.PersonPrompts), and the agents of
// the tasks that watch, whose watches reaching it ends. Guarded by mu.
type watchCount struct {
	mu      sync.Mutex
	runs    int
	prompts uint64
	agents  map[*agentturn.Agent]bool
}

// eventTypes are the event types the loop holds, which it may give a peer
// it creates: the session's for the main conversation, those it was given
// for a created peer's, and none for an A2A caller's or any below it.
func (c *peerSet) eventTypes() []string {
	switch {
	case strings.HasPrefix(c.key, callerPrefix):
		return nil
	case c.key != "":
		return c.noteOf().events
	}
	return c.env.EventTypes()
}

// wakes are the event types that wake a peer d defines: those of d the loop
// holds.
func (c *peerSet) wakes(d Definition) []string {
	held := c.eventTypes()
	return slices.DeleteFunc(slices.Clone(d.Events), func(n string) bool { return !slices.Contains(held, n) })
}

// wokenBy begins what agents says of a peer's events.
const wokenBy = "woken while a task of it is open by "

// spend counts n more runs of watching peers' tasks, and reports whether
// they have reached maxWatchRuns since the person last wrote, ending every
// watch if so.
func (h *hub) spend(n int) bool {
	now := h.env.PersonPrompts()
	c := &h.watches
	c.mu.Lock()
	defer c.mu.Unlock()
	if now != c.prompts {
		c.prompts, c.runs = now, 0
	}
	c.runs += n
	if c.runs < maxWatchRuns {
		return false
	}
	for a := range c.agents {
		a.EndWatches(spentReason)
	}
	return true
}

// startWatching has a, the agent of a task of the conversation contextID,
// watch the peer's events on ctx, when it is a new task's: a run that
// settles or answers a task's calls resumes one, and watches nothing. What
// cannot be watched is told (unwatched), and the message goes on. It
// returns what ends the watching once the task is over.
func (p *peer) startWatching(ctx context.Context, contextID string, a *agentturn.Agent) func() {
	none := func() {}
	if len(p.events) == 0 || a == nil || len(a.State().Pending) > 0 || len(a.Watched()) > 0 {
		return none
	}
	p.mu.Lock()
	delete(p.unopened, contextID)
	cursors := p.cursors[contextID]
	if cursors == nil {
		cursors = &agentturn.MemoryCursors{}
		p.cursors[contextID] = cursors
	}
	p.mu.Unlock()
	if p.c.spend(0) {
		return none
	}
	if err := p.c.env.WatchEvents(ctx, a, p.events, cursors); err != nil {
		p.mu.Lock()
		p.unopened[contextID] = strings.ReplaceAll(err.Error(), "\n", "; ")
		p.mu.Unlock()
	}
	// Every run of the task after its first counts, once it asks the model:
	// the run front/a2a follows a failed or cancelled one with, to answer the
	// calls that one left, asks nothing, and is no wake.
	runs, counted := 0, false
	unsubscribe := a.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		switch ev.(type) {
		case *agentturn.RunStart:
			runs, counted = runs+1, false
		case *agentturn.TurnStart:
			if runs > 1 && !counted {
				counted = true
				p.c.spend(1)
			}
		}
		return nil
	})
	w := &p.c.watches
	w.mu.Lock()
	w.agents[a] = true
	w.mu.Unlock()
	// The limit may have been reached since it was looked at.
	p.c.spend(0)
	return func() {
		unsubscribe()
		w.mu.Lock()
		delete(w.agents, a)
		w.mu.Unlock()
		// Where the task's run never started, nothing else ends them.
		a.EndWatches("")
	}
}

// unwatched is what the peer cannot watch in the context's work, for the answer
// to a message in it: "" for none.
func (p *peer) unwatched(contextID string) string {
	if len(p.events) == 0 {
		return ""
	}
	if p.c.spend(0) {
		return fmt.Sprintf("[%s is not watching: %s. A message sent after the person next writes has it watch again.]", p.name, spentReason)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if not := p.unopened[contextID]; not != "" {
		return fmt.Sprintf("[%s is not watching %s]", p.name, not)
	}
	return ""
}
