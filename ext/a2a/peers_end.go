package a2a

// A created peer ends with the session
// that created it. The session cancels each task at one that the main agent waits on, and
// the agent, agentturn's, records how it ended (extension.Env.EndsWithSession,
// hub.endsWithSession), as the agents made here do with the work they gave others
// (hub.endsWith). The extension's close hook (extension.Env.OnClose) then ends every run
// still going and waits, bounded, so that the conversations' sessions have their ends
// before the record closes. It is dax serve's way with its A2A callers' runs (the root
// package's a2aPeers.recorderFor and close): a stop context every run's
// context is tied to, and a count of the runs going.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	a2amcp "github.com/ChristopherDavenport/a2a-mcp"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	"github.com/ChristopherDavenport/agentturn/session"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/foreign"
	"github.com/ChristopherDavenport/dax/internal/liverun"
)

// closeWait is how long the session's close waits for the peers' runs
// and tasks to end.
const closeWait = 4 * time.Second

// ending is how a session's created peers end with it.
type ending struct {
	// stop ends every run of every peer when the session closes; end
	// cancels it.
	stop context.Context
	end  context.CancelFunc

	endMu sync.Mutex
	// closing says the session is closing: no peer is created and no
	// message sent. over says that no run is started any more either: until then
	// the cancel of a task may need one, to settle the calls that waited for an answer.
	closing, over bool
	// runs counts the peers' runs going, each from its record to its
	// release.
	runs sync.WaitGroup
	// mirrors are the loops' tasks at their agents until their loops see them end.
	mirrors map[*mirror]struct{}
	// persons and callers are what the loops of each class share (limits).
	persons, callers *a2amcp.Limit
	// given is, by loop, the work it had given agents that was still going when its
	// own task ended, until whoever waits for that task is told (tellGiven).
	given map[string][]givenOn
}

// givenOn is work a made agent had given the agent called agent, by the id of its task,
// and whether it was cancelled as the giver's own task ended.
type givenOn struct {
	agent, id string
	cut       bool
}

// mirror is one task of a loop's that mirrors one at an agent.
type mirror struct {
	agent, context string
	// loop is the loop whose task this is, so it is
	// shown and counted there alone ("" for the main conversation).
	loop string
	// owner names the conversation as its runs do (ownerOf), "" for a
	// configured agent's.
	owner string
	task  agenttool.Task
	// call is the agent_send call that started the task, and rec its context,
	// without its cancellation: where the task's records go.
	call string
	rec  context.Context
	// kept says the task outlives the session, as a configured agent's does: the
	// close leaves it to the agent.
	kept bool
	// link is the way to the agent, inbox the call's, nil for none, and told how
	// many events the call was told since the loop last sent to the task.
	link  *agentLink
	inbox agenttool.EventSink
	told  int
	// cut says the task was cancelled as its loop's own ended (outlived).
	cut bool
	// over says that the agent's work is over, and atClose that the task ends with the
	// session, whose close cancels it (endsWithSession).
	over, atClose bool
}

// errClosed is what a call gets once the session is closing.
var errClosed = errors.New("the session is closing: the agents it made have ended")

// ended is the error an agent_create or agent_send gets once the session
// is closing, and nil before.
func (c *hub) ended() error {
	c.endMu.Lock()
	defer c.endMu.Unlock()
	if c.closing {
		return errClosed
	}
	return nil
}

// run counts one run of a peer's, refused once the session is closing;
// release ends the count.
func (c *hub) run() (release func(), err error) {
	c.endMu.Lock()
	defer c.endMu.Unlock()
	if c.over {
		return nil, errClosed
	}
	c.runs.Add(1)
	return c.runs.Done, nil
}

// The loops of one class, the person's (the main conversation and the peers
// below it) or the A2A callers', have together at most classShare times what
// one loop may, so a caller does not use up the person's share.
const classShare = 4

// limits are how many messages the loop's agents may be at work on at once:
// max_subagents, and its class's at most classShare times that.
func (c *peerSet) limits() []*a2amcp.Limit {
	most := c.env.MaxSubagents()
	c.endMu.Lock()
	defer c.endMu.Unlock()
	class := &c.persons
	if strings.HasPrefix(c.key, callerPrefix) {
		class = &c.callers
	}
	if *class == nil {
		// So that a very large max_subagents does not overflow.
		*class = a2amcp.NewLimit(min(most, math.MaxInt/classShare)*classShare, limitName)
	}
	return []*a2amcp.Limit{a2amcp.NewLimit(most, limitName), *class}
}

// limitName is what a refusal names the limits by.
const limitName = "max_subagents"

// track adds m to the mirrors.
func (c *hub) track(m *mirror) {
	c.endMu.Lock()
	defer c.endMu.Unlock()
	if c.mirrors == nil {
		c.mirrors = map[*mirror]struct{}{}
	}
	c.mirrors[m] = struct{}{}
}

// rested notes that the work of m is over: it counts no more. Its loop may not see the
// end yet.
func (c *hub) rested(m *mirror) {
	c.endMu.Lock()
	defer c.endMu.Unlock()
	m.over = true
}

// forget forgets m, whose loop has seen its end, but for one that the session's close
// ended, which close still tells of.
func (c *hub) forget(m *mirror) {
	c.endMu.Lock()
	defer c.endMu.Unlock()
	if !m.atClose {
		delete(c.mirrors, m)
	}
}

// mirrored are the mirrors still running.
func (c *hub) mirrored() []*mirror {
	c.endMu.Lock()
	defer c.endMu.Unlock()
	out := make([]*mirror, 0, len(c.mirrors))
	for m := range c.mirrors {
		if !m.over {
			out = append(out, m)
		}
	}
	return out
}

// endsWithSession says whether k, a task of the main agent's, ends with the session
// (extension.Env.EndsWithSession): work at an agent dax made does, whoever began it, and
// work at one the user configured goes on there. It is asked before the first of those is
// cancelled, and from then on the session is closing. One not found has just ended.
func (c *hub) endsWithSession(k agentturn.KeptTask) bool {
	c.endMu.Lock()
	defer c.endMu.Unlock()
	c.closing = true
	if k.Tool != AgentSendTool {
		return false
	}
	for m := range c.mirrors {
		if m.loop == "" && m.task.ID() == k.TaskID {
			m.atClose = !m.kept
			return m.atClose
		}
	}
	return true
}

// endsWith says whether k, still going as the task of the agent that has it ends, is
// to end too (front/a2a's WithEndedTasks): only work at an agent dax made, whose
// answer nobody will read. An agent the user configured is not ours to stop because
// the one that gave it work failed; what a cancel stops there is endLoop's. The
// task is looked up and its id not read, since a made agent may have made one by the
// name of a configured one it does not reach. One not found has just ended.
func (c *hub) endsWith(k agentturn.KeptTask) bool {
	if k.Tool != AgentSendTool {
		return false
	}
	for _, m := range c.mirrored() {
		if m.task.ID() == k.TaskID {
			c.outlived(m, !m.kept)
			return !m.kept
		}
	}
	return true
}

// endedWithAgent is why a task ended that an agent dax made had going as its own task
// ended.
const endedWithAgent = "the task of the agent that began it ended"

// endedWith is record, a made agent's agentturn.Config.ToolRecorder, but that a task
// cancelled as the agent's own task ended is recorded as that. front/a2a closes the
// tasks of an agent whose task ends as agentturn closes a session's, whose reason then
// says that the session closed, before what the agent the work was given to said of its
// end, which is kept. While the session does close, it is so.
func (c *hub) endedWith(record agenttool.RecordFunc) agenttool.RecordFunc {
	if record == nil {
		return nil
	}
	closed := string(agenttool.TaskCancelled) + ": " + agentturn.CancelReasonSessionClosed
	return func(ctx context.Context, rec *agenttool.Record) error {
		var b agenttool.Background
		if rec == nil || rec.NS != agenttool.BackgroundNS || json.Unmarshal(rec.Data, &b) != nil ||
			b.Phase != agenttool.BackgroundEnded || b.Kind != agenttool.BackgroundKindTask || c.ended() != nil {
			return record(ctx, rec)
		}
		said, ok := strings.CutPrefix(b.Reason, closed)
		if !ok || said != "" && !strings.HasPrefix(said, ": ") {
			return record(ctx, rec)
		}
		b.Reason = string(agenttool.TaskCancelled) + ": " + endedWithAgent + said
		again, err := agenttool.RecordOf(b)
		if err != nil {
			return err
		}
		return record(ctx, again)
	}
}

// outlived notes that the work m was still going when the task of the agent that gave it
// ended, and whether it was cancelled then: noted once, but for work left going that is
// cancelled later.
func (c *hub) outlived(m *mirror, cut bool) {
	c.endMu.Lock()
	defer c.endMu.Unlock()
	if m.cut {
		return
	}
	m.cut = cut
	id, of := m.task.ID(), c.given[m.loop]
	if i := slices.IndexFunc(of, func(g givenOn) bool { return g.id == id }); i >= 0 {
		of[i].cut = cut
		return
	}
	if c.given == nil {
		c.given = map[string][]givenOn{}
	}
	c.given[m.loop] = append(of, givenOn{agent: m.agent, id: id, cut: cut})
}

// tellGiven is what is said of the work that the agent whose conversations are the loops
// had given on and that was still going when its own task ended, "" for none. It is
// said once.
func (c *hub) tellGiven(loops ...string) string {
	var of []givenOn
	c.endMu.Lock()
	for _, loop := range loops {
		of = append(of, c.given[loop]...)
		delete(c.given, loop)
	}
	c.endMu.Unlock()
	names := func(cut bool) string {
		var out []string
		for _, g := range of {
			if g.cut == cut && !slices.Contains(out, g.agent) {
				out = append(out, g.agent)
			}
		}
		slices.Sort(out)
		return strings.Join(out, ", ")
	}
	var says []string
	if n := names(true); n != "" {
		says = append(says, "The work it had given "+n+" was cancelled with it.")
	}
	if n := names(false); n != "" {
		says = append(says, "The work it had given "+n+" goes on there, and nobody is told of its end.")
	}
	return strings.Join(says, " ")
}

// close is the session's close hook. The session has ended the main agent's tasks by
// now, and recorded how each did (endsWithSession); the cancel of one has the agent that
// worked on it end the work it had given others the same way (endsWith). What is left is
// an A2A caller's, whose own agent has let go of it: it is cancelled here, and its end
// written beside the agent_send call that started it, so that a resumed session does not
// read it as lost. One the main agent's call was cut before it had is cancelled too, and has
// no end written: the agent writes that a task started when it has it, and then its end.
// Then every run still going is cut by the stop context, and waited for.
//
// A task of the main agent's that the close ended is told to the resumed session
// (tellClosed); one that completed all the same has its answer queued by the session.
//
// Nothing of a configured agent's is cancelled: its task goes on there, and one
// that waits on a question or an approval is left waiting, until a resumed
// session answers it or the agent gives it up.
func (c *hub) close() {
	c.endMu.Lock()
	c.closing = true
	var main, cut, callers, nested []*mirror
	for m := range c.mirrors {
		switch {
		case m.atClose:
			main = append(main, m)
		case m.kept || m.over:
		case m.loop == "":
			cut = append(cut, m)
		case callerRoot(m.loop):
			callers = append(callers, m)
		default:
			nested = append(nested, m)
		}
	}
	c.endMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), closeWait)
	defer cancel()
	for _, m := range slices.Concat(callers, cut) {
		_ = m.task.Cancel(ctx)
	}
	// Before the runs are cut: a task whose agent's run is cut ends for that and not
	// for the session's close.
	settled, stop := context.WithTimeout(ctx, closeWait/2)
	for _, m := range nested {
		c.awaited(settled, m)
	}
	stop()
	c.endMu.Lock()
	c.over = true
	c.endMu.Unlock()
	c.setsMu.Lock()
	sets := slices.Collect(maps.Values(c.sets))
	c.setsMu.Unlock()
	c.end()
	if err := closeExecutors(ctx, sets); err != nil {
		c.env.Log("agents made here: those parked for an answer had not ended %v after the session's close: %v", closeWait, err)
	}
	done := make(chan struct{})
	go func() {
		c.runs.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		c.env.Log("agents made here: runs still going %v after the session's close asked them to end", closeWait)
	}
	for _, m := range callers {
		if !c.awaited(ctx, m) {
			continue
		}
		if err := agenttool.BackgroundEnd(m.rec, agenttool.BackgroundKindTask, m.task.ID(), endedAs(m.task)); err != nil {
			c.env.Log("agent %s: recording the end of the task %s: %v", m.agent, m.task.ID(), err)
		}
	}
	for _, m := range main {
		if c.awaited(ctx, m) && endedAs(m.task) != string(agenttool.TaskCompleted) {
			c.tellClosed(m)
		}
	}
	// The runs over, so their aborts have reached the agents, and the ends of
	// what was cancelled heard, for which the link is needed: the loops' ways to
	// the agents close, which cancels nothing there.
	for _, set := range sets {
		set.closeAgents()
	}
}

// awaited waits for the end of m until ctx's, and says whether it came. One that did not
// has no end on the record, and a resumed session is told that it is lost.
func (c *hub) awaited(ctx context.Context, m *mirror) bool {
	select {
	case <-m.task.Done():
		return true
	case <-ctx.Done():
		c.env.Log("agent %s: the task %s in the context %s had not ended when the session closed", m.agent, m.task.ID(), m.context)
		return false
	}
}

// endedAs is how t, which is over, ended, as its ended record says it: one that is
// cancelled was by the session's close.
func endedAs(t agenttool.Task) string {
	st, err := t.State(context.Background())
	switch {
	case err != nil:
		return string(agenttool.TaskFailed)
	case st.Status == agenttool.TaskCancelled:
		return string(st.Status) + ": " + agentturn.CancelReasonSessionClosed
	}
	return string(st.Status)
}

// closeExecutors ends the agents that the peers of sets have parked for
// an answer (front/a2a's Executor.Close), with the work each left
// running, and waits for them until ctx ends. A parked agent ends with
// its run's context too, which has been cancelled by then; this waits for
// the ending, and no agent is parked after it.
func closeExecutors(ctx context.Context, sets []*peerSet) error {
	var execs []*fronta2a.Executor
	for _, c := range sets {
		c.mu.Lock()
		for _, p := range c.peers {
			execs = append(execs, p.exec)
		}
		c.mu.Unlock()
	}
	errs := make([]error, len(execs))
	var wg sync.WaitGroup
	for i, e := range execs {
		wg.Go(func() { errs[i] = e.Close(ctx) })
	}
	wg.Wait()
	return errors.Join(errs...)
}

// tellClosed queues, for the resumed session's first run, that the task
// m ended when the session closed: the ended record says so, and the close tells
// nobody of a task it cancelled (agentturn's CloseTasksFunc), so the
// model's transcript would still say an answer will follow. The session
// takes a delivery until its close hooks have run, and writes it on the
// record as a queued input, which a resumed session's next run takes
// first (extension.Env.Deliver).
func (c *hub) tellClosed(m *mirror) {
	// The header is outside the markers: the call's ID is a model's, so it is
	// quoted, and cut so that the header's own cut keeps what it says.
	header := fmt.Sprintf("The task of the agent %s in the context %s (call %s) ended when the session closed, and its answer was not delivered. The context is kept: go on with it by %s.",
		m.agent, quotedID(m.context), quotedID(m.call), AgentSendTool)
	err := c.env.Deliver(extension.Delivery{
		Trigger: agentturn.CalleeTrigger(m.call, m.task.ID()),
		Header:  header,
		Payload: "cancelled: " + agentturn.CancelReasonSessionClosed,
	})
	if err != nil {
		c.env.Log("agent %s: telling the next session that the task %s in the context %s ended at the close: %v", m.agent, m.task.ID(), m.context, err)
	}
}

// quotedIDBytes is the most of one quoted ID in a delivery's header.
const quotedIDBytes = 100

// quotedID is id quoted, cut until it takes at most quotedIDBytes.
func quotedID(id string) string {
	q := strconv.Quote(id)
	for n := quotedIDBytes - 2; len(q) > quotedIDBytes && n > 0; n -= 8 {
		q = strconv.Quote(foreign.Cut(id, n) + "...")
	}
	return q
}

// stillWorking refuses a message to the agent name whose conversation an earlier
// run in this process still writes. The model reads it.
func stillWorking(name string) error {
	return fmt.Errorf("the agent %s is still finishing earlier work, and took no message: try again later, and tell the person if it goes on being refused: a restart of dax ends it", name)
}

// record is the executor's RecorderFor: each conversation of a created
// peer is a subsession of the main session, linked by the spawn ID that
// is its context ID. The first task starts the child; a later one, each
// with an agent of its own seeded from the executor's conversation
// store, continues it. A session that records nothing runs the peer
// unrecorded. The run is counted and its context ends with the session
// (close). A conversation the peer does not serve is refused before the record
// is asked for it (serves).
func (p *peer) record(ctx context.Context, contextID string, a *agentturn.Agent) (context.Context, func(), error) {
	if !p.serves(contextID) {
		return nil, nil, errNotServed
	}
	release, err := p.c.run()
	if err != nil {
		return nil, nil, err
	}
	if p.c.loopCtx.Err() != nil {
		release()
		return nil, nil, errLoopEnded
	}
	// The run holds the context of the call that sent its message, which
	// its questions go to, and counts as its loop's work.
	owner := p.c.ownerOf(contextID)
	rest, ran := p.c.holdOrigin(owner), p.c.running()
	counted := release
	p.live.Add(1)
	release = func() {
		rest()
		ran()
		p.live.Add(-1)
		counted()
	}
	// A peer of any loop but the main conversation's runs as the call that
	// sent its message says: a caller's as the caller, and a nested one
	// recorded under the peer that created it. With no call to say it, a
	// caller's would run as the person's, and a nested one is refused the
	// same way.
	if p.c.key != "" && p.c.originCtx(owner) == nil {
		release()
		return nil, nil, fmt.Errorf("%s: no call to carry the caller from, so the agent does not run", p.name)
	}
	// A nested loop's peer is a child of the creating peer's session,
	// which the call that sent the message names and the request does not.
	ctx = p.originOf(ctx, contextID)
	cctx, err := p.kit.ContinueChild(ctx, contextID)
	if errors.Is(err, session.ErrNoSpawn) {
		cctx, err = p.kit.StartChild(ctx, contextID)
	}
	detach, ended := func() {}, func() {}
	switch {
	case errors.Is(err, agentkit.ErrNoChildRecorder):
		// Recorded nowhere, the kit would take all the peer's conversations for
		// one, with one fold.
		cctx = agentpolicy.ContextWithGrantScope(ctx, owner)
	case err != nil:
		release()
		return nil, nil, err
	default:
		// Taken before anything is written, and held until the recorder is
		// detached: a run of a session that closed, and is taken up again
		// here, may still be writing this one, and two at once would tear the
		// record. ContinueChild has written nothing.
		sid := session.SessionIDFromContext(cctx)
		claimed, ok := liverun.Claim(sid)
		if !ok {
			release()
			p.c.env.Log("agent %s: a message is refused, since an earlier run still writes the session %s; it is held until that run ends or dax restarts", p.name, sid)
			return nil, nil, stillWorking(p.name)
		}
		ended = claimed
		detach = p.kit.AttachChild(a)
	}
	// The run is cut when the loop that created the peer ends (loopCtx),
	// which the session's close ends too.
	// What the conversation's own peer tools go by (loopNote).
	note := loopNote{has: p.has, holder: p.holder, level: p.level, events: p.events, handed: p.def.Handed, workspace: p.def.Workspace}
	if err == nil {
		note.rec, note.sid = agentkit.RecorderFromContext(cctx), session.SessionIDFromContext(cctx)
	}
	p.c.note(owner, note)
	if heard := p.store.take(contextID); len(heard) > 0 {
		// The agent runs nothing yet, so it is not refused.
		_ = a.SetPersonMessages(heard)
	}
	p.mu.Lock()
	p.scopes[contextID] = context.WithoutCancel(cctx)
	p.mu.Unlock()
	if p.def.Workdir != "" {
		cctx = extension.WithWorkdir(cctx, p.def.Workdir)
	}
	// The tasks its calls hand back go on the session's list under its
	// name (extension.Env.SharedTasks).
	rctx, cancel := context.WithCancel(extension.WithHolder(extension.WithAgentName(extension.WithOwner(cctx, owner), p.name), p.holder))
	unhookLoop := context.AfterFunc(p.c.loopCtx, cancel)
	unhookPeer := context.AfterFunc(p.stopCtx(), cancel)
	unhook := func() { unhookLoop(); unhookPeer() }
	// Who created the peer rides into the run: a caller's peer is a
	// caller's, whatever context the run was served on.
	if o := p.c.originCtx(owner); o != nil {
		rctx = p.c.env.CarryCaller(o, rctx)
	}
	if note.rec != nil {
		rctx = fronta2a.ContextWithEntries(rctx, note.rec)
	}
	// A watching peer's new task watches, on the run's context, whose
	// values the runs an event starts have.
	unwatch := p.startWatching(rctx, contextID, a)
	return rctx, func() {
		unwatch()
		unhook()
		cancel()
		detach()
		ended()
		// A run that left calls pending is not the conversation's last: a
		// cancel of its task settles them, on a run that needs the context
		// of the call too (leftWaiting).
		if a != nil {
			p.c.leftWaiting(owner, len(a.State().Pending) > 0)
		}
		release()
	}, nil
}
