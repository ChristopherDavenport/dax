package a2a

// One set of agents a loop. A loop is a conversation that calls the
// extension's tools: the session's main conversation, and each conversation of a
// created peer, which may hold them too (agent_create's tools
// argument names them like any other). A peer a loop creates, its
// conversations, tasks and definition are that loop's
// alone: two loops may each have a peer of one name, a peer's peer is
// recorded under the peer and found again when the peer is resumed, and
// what ends a loop for good ends what it created.
//
// The hub is what the session shares: its env, the sub-agent options,
// the configured agents (each loop has its own way to them, agents.go),
// and the ending of everything (peers_end.go). A loop is named by the
// owner its runs carry (extension.OwnerFrom): "" for the main
// conversation, and for a peer's conversation the owner chain down the
// tree, so the conversation main of a peer x created by the peer a is
// another loop than the one of an x the main agent created.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"

	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/askedby"
	"github.com/ChristopherDavenport/dax/internal/heldtask"
)

// loopNote is what a loop that is not the main conversation's is given
// by the run of its conversation (peer.record, or the call of a caller's
// conversation): for a created peer's conversation what the peer was given
// and the level its runs are at, which are what
// it may hand on; and the recorder and session its records go to.
type loopNote struct {
	has agentkit.Definition
	// holder is what the peer of the loop holds of the made workspaces.
	holder *extension.Holder
	level  int
	rec    *session.Recorder
	sid    string
	// events are the event types the peer was given (peers_watch.go).
	events []string
	// handed are the agents the peer was given (peers_handed.go).
	handed []Definition
	// workspace is the made workspace the peer was made to work in.
	workspace string
}

// errNoNote is what a tool gets in a created peer's conversation the
// hub has no note of, which is none a message started: it is never taken
// for the main conversation, whose rights it has not.
var errNoNote = errors.New("the agent tools are not available here: there is no note of what this conversation was given")

// nestedKey reports whether key is a created peer's conversation's: the
// main conversation and an A2A caller's own hold what the session and the
// caller do.
func nestedKey(key string) bool {
	return key != "" && (!strings.HasPrefix(key, callerPrefix) || strings.Contains(key, "/"))
}

// errLoopEnded is what a call gets in a conversation whose task was
// cancelled: the peers it created ended with it.
var errLoopEnded = errors.New("this conversation was cancelled: the agents it made have ended")

// off says why the session creates and runs no peer of its own, "" when
// it does: dax's agents setting is off (Options.NoCreate), or there is
// no sub-agent default for one to run on. The configured agents are
// served elsewhere and are sent to all the same.
func (h *hub) off() string {
	switch {
	case h.noCreate:
		return `sub-agents are off in this session: the agents setting is false (config "agents", --agents)`
	case h.sub.SubagentDefault(h.env) == "":
		return "sub-agents are off in this session: no model is set for them (subagent_model, or with a models catalogue subagent_default)"
	}
	return ""
}

// hub is what the loops' sets share.
type hub struct {
	env extension.Env
	sub agents.Options
	// noCreate is Options.NoCreate (off).
	noCreate bool
	// creates says agent_create is offered (Options.creates). It implies
	// that off is "", not the other way: a session may have a sub-agent
	// model the options the extension was made with do not name.
	creates bool

	// ending is how the peers end with the session (peers_end.go).
	ending
	// watches is the count of the watching peers' runs (peers_watch.go).
	watches watchCount

	// remotes are the configured agents.
	remotes []*entry

	// origins are the contexts of the calls that last sent to each
	// created peer's conversation, by the owner its runs carry
	// (startedBy): where a question a peer's own call asks is put.
	// originHolds counts, for each, what may still use it: the calls
	// sending to the conversation, its task, and its runs; originWaits are the conversations whose last
	// run left calls pending, which a cancel of the task settles on a run
	// of its own. An entry nothing holds and that waits on nothing is
	// deleted.
	originMu    sync.Mutex
	origins     map[string]context.Context
	originHolds map[string]int
	originWaits map[string]bool

	// setsMu guards sets, notes, seq, and each set's note and counts.
	setsMu sync.Mutex
	sets   map[string]*peerSet
	// notes are the loops of created peers' conversations, by key, as
	// their last run left them.
	notes map[string]loopNote
	// seq orders the calls made, for the caller's loop used least
	// recently.
	seq uint64
}

// newHub is the peers of the session env is, ending with it.
func newHub(env extension.Env, sub agents.Options) *hub {
	h := &hub{env: env, sub: sub, sets: map[string]*peerSet{}, notes: map[string]loopNote{},
		watches: watchCount{agents: map[*agentturn.Agent]bool{}}}
	h.stop, h.end = context.WithCancel(context.Background())
	env.EndsWithSession(h.endsWithSession)
	env.OnClose(h.close)
	return h
}

// main is the main conversation's set, made when first asked for. The
// configured agents are known by then (a2a.go's New).
func (h *hub) main() *peerSet {
	h.setsMu.Lock()
	defer h.setsMu.Unlock()
	return h.setLocked("", loopNote{})
}

// errCallersFull is what a caller's conversation that has no set gets
// when every set kept is at work.
var errCallersFull = fmt.Errorf("this session keeps the agents of %d callers' conversations, and all of them are at work: try again later", maxCallerSets)

// callerRoot reports whether key is an A2A caller's conversation's own.
func callerRoot(key string) bool {
	return strings.HasPrefix(key, callerPrefix) && !strings.Contains(key, "/")
}

// of is the set of the loop a call on ctx is made in; done says the call
// is over.
func (h *hub) of(ctx context.Context) (c *peerSet, done func(), err error) {
	key := extension.OwnerFrom(ctx)
	var note loopNote
	if who, ok := h.env.Caller(ctx); ok && key == "" {
		// An A2A caller's conversation has a set of its own, apart from the
		// person's. Its peers' runs carry who the caller is
		// (Env.CarryCaller), so every check that reads the caller sees
		// them as the caller's.
		key = callerKey(who)
		// The loop's session is the conversation's, the recorder's own,
		// whichever of its runs calls first: a sub-agent's
		// session is not where the conversation's peers are recorded. The
		// recorder is read before setsMu is taken.
		if rec := agentkit.RecorderFromContext(ctx); rec != nil {
			note.rec, note.sid = rec, rec.SessionID()
		}
	}
	var dropped []*peerSet
	defer func() {
		for _, d := range dropped {
			d.loopEnd()
			d.closeAgents()
		}
	}()
	h.setsMu.Lock()
	defer h.setsMu.Unlock()
	if nestedKey(key) {
		var ok bool
		if note, ok = h.notes[key]; !ok {
			return nil, nil, errNoNote
		}
	}
	if callerRoot(key) && h.sets[key] == nil {
		if dropped, err = h.roomLocked(); err != nil {
			return nil, nil, err
		}
	}
	c = h.setLocked(key, note)
	// A caller's conversation is recorded by a recorder of each task's
	// own: the set goes by the one of the latest call.
	if callerRoot(key) && note.rec != nil {
		c.noted = note
	}
	h.seq++
	c.used = h.seq
	c.calls++
	return c, func() {
		h.setsMu.Lock()
		defer h.setsMu.Unlock()
		c.calls--
	}, nil
}

// roomLocked makes room for one more caller's loop, when maxCallerSets
// are kept: it drops the one used least recently that has nothing in
// motion, with the loops under it, and returns them for the caller to
// end. A dropped loop's peers are found again on its conversation's
// record when it next calls. With every one in motion it is
// errCallersFull. The caller holds h.setsMu.
func (h *hub) roomLocked() ([]*peerSet, error) {
	mirrors := h.mirrored()
	under := func(k, root string) bool { return k == root || strings.HasPrefix(k, root+"/") }
	moving := func(root string) bool {
		for k, c := range h.sets {
			if under(k, root) && (c.calls > 0 || c.runs > 0) {
				return true
			}
		}
		return slices.ContainsFunc(mirrors, func(m *mirror) bool { return under(m.loop, root) })
	}
	kept, oldest := 0, ""
	for k, c := range h.sets {
		if !callerRoot(k) {
			continue
		}
		kept++
		if (oldest == "" || c.used < h.sets[oldest].used) && !moving(k) {
			oldest = k
		}
	}
	switch {
	case kept < maxCallerSets:
		return nil, nil
	case oldest == "":
		return nil, errCallersFull
	}
	var dropped []*peerSet
	for k, c := range h.sets {
		if under(k, oldest) {
			dropped = append(dropped, c)
			delete(h.sets, k)
		}
	}
	for k := range h.notes {
		if under(k, oldest) {
			delete(h.notes, k)
		}
	}
	h.forgetOrigins(oldest)
	return dropped, nil
}

// running counts a run of a peer the loop created, until the func it
// returns is called.
func (c *peerSet) running() func() {
	c.setsMu.Lock()
	defer c.setsMu.Unlock()
	c.runs++
	return func() {
		c.setsMu.Lock()
		defer c.setsMu.Unlock()
		c.runs--
	}
}

// note keeps what a run of the conversation key says of its loop, and
// gives it to the loop's set if there is one.
func (h *hub) note(key string, n loopNote) {
	h.setsMu.Lock()
	defer h.setsMu.Unlock()
	h.notes[key] = n
	if c := h.sets[key]; c != nil {
		c.noted = n
	}
}

// setLocked is the set named key, made with note when there is none. The
// caller holds h.setsMu.
func (h *hub) setLocked(key string, note loopNote) *peerSet {
	if c := h.sets[key]; c != nil {
		return c
	}
	c := &peerSet{hub: h, key: key, noted: note,
		defs: map[string]Definition{}, peers: map[string]*peer{}, calling: map[string]*agentCall{}}
	parent := h.stop
	if key != "" {
		parentKey := ""
		if i := strings.LastIndex(key, "/"); i >= 0 {
			parentKey = key[:i]
		}
		if ps := h.sets[parentKey]; ps != nil {
			parent = ps.loopCtx
		} else {
			// The creating loop ended: so does this one, at once.
			var cancel context.CancelFunc
			parent, cancel = context.WithCancel(h.stop)
			cancel()
		}
	}
	c.loopCtx, c.loopEnd = context.WithCancel(parent)
	// The main conversation reaches every configured agent, a created peer's
	// those it was handed, and an A2A caller's, with every loop under it, none:
	// they are the person's.
	if key == "" {
		c.reaches = h.remotes
	}
	for _, d := range note.handed {
		d.given = true
		if d.Configured && d.why == "" {
			i := slices.IndexFunc(h.remotes, func(e *entry) bool { return e.name == d.Name })
			if i >= 0 && !strings.HasPrefix(key, callerPrefix) {
				c.reaches = append(c.reaches, h.remotes[i])
				continue
			}
			d.why = notConfigured
		}
		c.defs[d.Name] = d
	}
	h.sets[key] = c
	return c
}

// noteOf is the set's note.
func (c *peerSet) noteOf() loopNote {
	c.setsMu.Lock()
	defer c.setsMu.Unlock()
	return c.noted
}

// holding is ctx for building a peer of this loop, or counting its level:
// in a created peer's conversation, with what the peer holds and the
// level its runs are at (agents.Holding), whatever call ctx is of.
func (c *peerSet) holding(ctx context.Context) context.Context {
	if !nestedKey(c.key) {
		return ctx
	}
	n := c.noteOf()
	// What it was given of a workspace is in both.
	made := slices.DeleteFunc(n.holder.Tools(), func(t string) bool { return slices.Contains(n.has.Tools, t) })
	n.has.Tools = slices.Concat(n.has.Tools, made)
	return agents.Holding(ctx, n.has, n.level)
}

// where is the recorder and the session the loop's records go to: the
// kit's for the main conversation, and the conversation's own for any
// other loop. A nil recorder is a session that records nothing.
func (c *peerSet) where() (*session.Recorder, string) {
	if c.key != "" {
		n := c.noteOf()
		return n.rec, n.sid
	}
	kit := c.env.Kit()
	if kit == nil {
		return nil, ""
	}
	return kit.Recorder(), kit.SessionID()
}

// ended is the error an agent_create or agent_send gets once the session
// is closing, or the loop's conversation ended, and nil before.
func (c *peerSet) ended() error {
	if err := c.hub.ended(); err != nil {
		return err
	}
	if c.loopCtx.Err() != nil {
		return errLoopEnded
	}
	return nil
}

// ownerOf is the owner the runs of the conversation whose context ID is
// contextID carry, which names the loop that conversation is: the chain
// of the owners above it, so it is unique down the tree.
func (c *peerSet) ownerOf(contextID string) string {
	if c.key == "" {
		return contextID
	}
	return c.key + "/" + contextID
}

// endLoop ends the loops under key: a conversation's task was cancelled,
// so what it created ends, all the way down. A loop's set is dropped, and
// built again from the conversation's record when it is next called; the
// runs of its peers are cut, which ends their processes, and the tasks
// they hold are cancelled. It waits for those until ctx ends.
func (h *hub) endLoop(ctx context.Context, key string) {
	if key == "" {
		return
	}
	var ended []*peerSet
	h.setsMu.Lock()
	for k, c := range h.sets {
		if k == key || strings.HasPrefix(k, key+"/") {
			ended = append(ended, c)
			delete(h.sets, k)
		}
	}
	h.setsMu.Unlock()
	// The tasks first: a cancel settles the calls a task left waiting on a
	// run of its peer's own, which an ended loop refuses.
	h.cancelUnder(ctx, key)
	for _, c := range ended {
		c.loopEnd()
	}
	wctx, cancel := context.WithTimeout(context.Background(), closeWait)
	defer cancel()
	if len(ended) > 0 {
		if err := closeExecutors(wctx, ended); err != nil {
			h.env.Log("agents made here: those parked for an answer had not ended %v after their loop did: %v", closeWait, err)
		}
	}
	// One whose message was being sent as the first were cancelled.
	h.cancelUnder(ctx, key)
	h.settleUnder(wctx, key)
	// What those below had given on is nobody's to be told.
	h.endMu.Lock()
	maps.DeleteFunc(h.given, func(loop string, _ []givenOn) bool { return strings.HasPrefix(loop, key+"/") })
	h.endMu.Unlock()
	// Their tasks cancelled, the loops' ways to the agents close.
	for _, c := range ended {
		c.closeAgents()
	}
}

// cancelUnder cancels the tasks of the loops under key, and returns once
// the calls they left waiting are settled, ctx ended, or the session closes,
// which refuses the run that settles them.
func (h *hub) cancelUnder(ctx context.Context, key string) {
	var owners []string
	for _, m := range h.mirrored() {
		if m.loop == key || strings.HasPrefix(m.loop, key+"/") {
			select {
			case <-m.task.Done():
			default:
				h.outlived(m, m.task.Cancel(ctx) == nil)
			}
			owners = append(owners, m.owner)
		}
	}
	for ctx.Err() == nil && h.ended() == nil && h.waiting(owners) {
		time.Sleep(5 * time.Millisecond)
	}
}

// settleUnder waits until the tasks of the loops under key at agents dax made have
// ended, or ctx has. A task whose way to its agent closes first is no longer
// followed, and the record of the agent that gave the work never says that it
// ended. One at a configured agent goes on there, whose end is not recorded.
func (h *hub) settleUnder(ctx context.Context, key string) {
	for _, m := range h.mirrored() {
		if m.kept || m.loop != key && !strings.HasPrefix(m.loop, key+"/") {
			continue
		}
		select {
		case <-m.task.Done():
		case <-ctx.Done():
			h.env.Log("agent %s: the task %s had not ended %v after it was cancelled: the record of the agent that gave it has no end of it", m.agent, m.task.ID(), closeWait)
		}
	}
}

// waiting says whether a conversation of owners has calls its last run left
// pending.
func (h *hub) waiting(owners []string) bool {
	h.originMu.Lock()
	defer h.originMu.Unlock()
	return slices.ContainsFunc(owners, func(o string) bool { return h.originWaits[o] })
}

// landed runs when the work w at p ended with the task t: a task
// cancelled ends the loop the conversation was, with the peers it
// created. It is what is then said of the work the conversation had given on
// (tellGiven). The session's close ends every loop itself, and waits for t.
func (p *peer) landed(w *agentCall, t agenttool.Task) string {
	defer w.rests()
	if p.c.hub.ended() != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), closeWait)
	defer cancel()
	owner := p.c.ownerOf(w.context)
	if st, err := t.State(ctx); err == nil && st.Status == agenttool.TaskCancelled {
		p.c.endLoop(ctx, owner)
	}
	return p.c.tellGiven(owner)
}

// loopTool is a tool as the loop a call of it is made in runs it.
type loopTool func(*peerSet, context.Context, agenttool.Call) (agenttool.Result, error)

// in is do run on the set of the loop each call is made in, picked by the call's
// context.
func (h *hub) in(do loopTool) func(context.Context, agenttool.Call) (agenttool.Result, error) {
	return func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
		c, done, err := h.of(ctx)
		if err != nil {
			return agenttool.Result{}, err
		}
		defer done()
		return do(c, ctx, call)
	}
}

// startedBy notes the context of the call that sends to the
// conversation contextID, without its cancellation, for the run the message
// starts (originOf) and for the questions the peer's calls put up
// (askedOn, asking). Work that goes on in the conversation is the call's that began it,
// and stays that call's: a later one changes nothing. rest gives up the send's
// hold on it, once the message is answered and no task of the conversation is
// left (originHolds, originWaits).
func (p *peer) startedBy(ctx context.Context, contextID string) (rest func()) {
	// The set and not p in what is returned: the call that keeps it may be held by
	// its request's context for longer than a closed agent is to be.
	c := p.c
	o := context.WithoutCancel(ctx)
	owner := c.ownerOf(contextID)
	c.originMu.Lock()
	defer c.originMu.Unlock()
	if c.origins == nil {
		c.origins = map[string]context.Context{}
	}
	if c.originHolds[owner] == 0 {
		c.origins[owner] = o
	}
	c.holdLocked(owner)
	return func() { c.restOrigin(owner) }
}

// holdOrigin keeps the origin of the conversation owner, if there is
// one, until rest is called: a run that may outlive the call that
// started it holds it.
func (h *hub) holdOrigin(owner string) (rest func()) {
	h.originMu.Lock()
	defer h.originMu.Unlock()
	if h.origins[owner] == nil {
		return func() {}
	}
	h.holdLocked(owner)
	return func() { h.restOrigin(owner) }
}

// holdLocked counts one more hold on owner's origin. The caller holds
// h.originMu.
func (h *hub) holdLocked(owner string) {
	if h.originHolds == nil {
		h.originHolds = map[string]int{}
	}
	h.originHolds[owner]++
}

// restOrigin gives up one hold on owner's origin, and deletes it with
// the last.
func (h *hub) restOrigin(owner string) {
	h.originMu.Lock()
	defer h.originMu.Unlock()
	if h.originHolds[owner]--; h.originHolds[owner] <= 0 {
		delete(h.originHolds, owner)
		if !h.originWaits[owner] {
			delete(h.origins, owner)
		}
	}
}

// leftWaiting notes whether the run of the conversation owner that ends
// now left calls pending.
func (h *hub) leftWaiting(owner string, pending bool) {
	h.originMu.Lock()
	defer h.originMu.Unlock()
	if !pending {
		delete(h.originWaits, owner)
		return
	}
	if h.originWaits == nil {
		h.originWaits = map[string]bool{}
	}
	h.originWaits[owner] = true
}

// forgetOrigins deletes the origins of the conversations under the loop
// key, which is dropped: nothing reaches them again.
func (h *hub) forgetOrigins(key string) {
	h.originMu.Lock()
	defer h.originMu.Unlock()
	for owner := range h.origins {
		if strings.HasPrefix(owner, key+"/") {
			delete(h.origins, owner)
			delete(h.originHolds, owner)
			delete(h.originWaits, owner)
		}
	}
}

// originOf is req naming the conversation that last sent to the
// conversation contextID, if the peer is a nested loop's: the session a
// nested peer's session is a child of, and whose grants its own are
// linked to, is the creating peer's, which only the call's context names.
// It carries that conversation's recorder, run, session and grant scope
// and nothing else of the call: not its elicitor, its tasks, its
// transcript or the call itself, which a run of the main agent's peers
// has none of either.
func (p *peer) originOf(req context.Context, contextID string) context.Context {
	if p.c.key == "" {
		return req
	}
	o := p.c.originCtx(p.c.ownerOf(contextID))
	if o == nil {
		return req
	}
	out := agentkit.ContextWithRecorder(req, agentkit.RecorderFromContext(o))
	if id := agentturn.RunIDFromContext(o); id != "" {
		out = agentturn.ContextWithRunID(out, id)
	}
	if id := session.SessionIDFromContext(o); id != "" {
		out = session.ContextWithSessionID(out, id)
	}
	if kit := p.c.env.Kit(); kit != nil {
		out = agentpolicy.ContextWithGrantScope(out, kit.GrantScope(o))
	}
	return out
}

// originCtx is the context of the call that last sent to the
// conversation whose runs carry owner, or nil.
func (h *hub) originCtx(owner string) context.Context {
	h.originMu.Lock()
	defer h.originMu.Unlock()
	return h.origins[owner]
}

// asking is the elicitor of a created peer's runs. A permission a call of
// the peer's puts up (its own agent_send, relaying what an
// agent it sent to asks to run) goes to the elicitor of the call that
// sent the message the run answers, and so up through each level to the
// person, the call kept (agentturn.AskedCall), which names who asks. A page a server
// asks to be opened (a URL question) goes up the same way, with no call to
// allow and saying who asks (askedby). Anything else is a question for
// information, which only the model it is addressed to answers, as its
// conversation: it is cancelled by policy.
func (h *hub) asking(ctx context.Context, q agenttool.Elicitation) (agenttool.Answer, error) {
	asked, ok := agentturn.AskedCallFrom(ctx)
	page := q.URL != ""
	if !ok && !page {
		h.env.Log("[the agent %s: a tool asks you a question; dax does not put a tool's question to you: %s]", view.CleanLine(extension.OwnerFrom(ctx)), clip(view.CleanLine(q.Message), maxToolQuestion))
		cancel := func(context.Context, agenttool.Elicitation) (agenttool.Answer, error) {
			return agenttool.Answer{Action: agenttool.ActionCancel, By: agenttool.ByPolicy}, nil
		}
		if rec := agentkit.RecorderFromContext(ctx); rec != nil {
			return rec.Elicitor(agentsession.ByPolicy, cancel)(ctx, q)
		}
		return cancel(ctx, q)
	}
	origin := h.originCtx(extension.OwnerFrom(ctx))
	if origin == nil {
		return agenttool.Answer{Action: agenttool.ActionCancel}, errors.New("no call is waiting for this agent's question")
	}
	elicit, ok := agenttool.ElicitorFrom(origin)
	if !ok {
		return agenttool.Answer{Action: agenttool.ActionCancel}, errors.New("nobody can be asked: the call that sent the message has no one to put a question to")
	}
	if _, task := agentturn.TaskQuestionFrom(ctx); task || heldtask.Is(ctx) {
		// The caller's elicitor is not told the question is a held
		// task's, which may wait for somebody to answer.
		origin = heldtask.With(origin)
	}
	if page {
		from := askedby.From(ctx)
		if from.Peer == "" {
			from.Peer = extension.AgentNameFrom(ctx)
		}
		origin = askedby.With(origin, from)
	} else {
		origin = agentturn.ContextWithAskedCall(origin, asked)
	}
	octx, cancel := context.WithCancel(origin)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	return elicit(octx, q)
}

// maxToolQuestion bounds a tool's unasked question in the line about
// it, in runes.
const maxToolQuestion = 200

// callerPrefix starts the key of a loop that is an A2A caller's
// conversation, or a peer's under one.
const callerPrefix = "caller:"

// callerKey is the key of the caller's conversation who names (the
// caller and its session, extension.Env.Caller). It holds no "/", which
// joins the owners below it.
func callerKey(who string) string {
	return callerPrefix + strings.ReplaceAll(who, "/", "_")
}
