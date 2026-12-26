package a2a

// One set of peers a loop. A loop is a conversation that calls the peer
// tools: the session's main conversation, and each conversation of a
// created peer, which may hold the peer tools too (peer_create's tools
// argument names them like any other). A peer a loop creates, its
// conversations, flights, mirrored tasks and definitions are that loop's
// alone: two loops may each have a peer of one name, a peer's peer is
// recorded under the peer and found again when the peer is resumed, and
// what ends a loop for good ends what it created.
//
// The hub is what the session shares: its env, the sub-agent options,
// the configured peers (each loop has its own conversations with them),
// and the ending of everything (peers_end.go). A loop is named by the
// owner its runs carry (extension.OwnerFrom): "" for the main
// conversation, and for a peer's conversation the owner chain down the
// tree, so the conversation main of a peer x created by the peer a is
// another loop than the one of an x the main agent created.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
// conversation): for a created peer's conversation the names of the
// tools the peer was given and the level its runs are at, which are what
// it may hand on; and the recorder and session its records go to.
type loopNote struct {
	held []string
	// holder is what the peer of the loop holds of the made workspaces.
	holder *extension.Holder
	level  int
	rec    *session.Recorder
	sid    string
	// events are the event types the peer was given (peers_watch.go).
	events []string
	// handed are the peers the peer was given (peers_handed.go).
	handed []Definition
	// workspace is the made workspace the peer was made to work in.
	workspace string
}

// errNoNote is what a peer tool gets in a created peer's conversation the
// hub has no note of, which is none peer_send started: it is never taken
// for the main conversation, whose rights it has not.
var errNoNote = errors.New("the peer tools are not available here: there is no note of what this conversation was given")

// nestedKey reports whether key is a created peer's conversation's: the
// main conversation and an A2A caller's own hold what the session and the
// caller do.
func nestedKey(key string) bool {
	return key != "" && (!strings.HasPrefix(key, callerPrefix) || strings.Contains(key, "/"))
}

// errLoopEnded is what a call gets in a conversation whose task was
// cancelled: the peers it created ended with it.
var errLoopEnded = errors.New("this conversation was cancelled: the peers it created have ended")

// off says why the session creates and runs no peer of its own, "" when
// it does: dax's agents setting is off (Options.NoCreate), or there is
// no sub-agent default for one to run on. The configured peers are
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

// remotePeer is a configured peer as the session started with it, which
// each loop's set is given its own peer of: connected, or absent with the
// reason.
type remotePeer struct {
	r   Remote
	l   link
	err error
}

// hub is what the loops' sets share.
type hub struct {
	env extension.Env
	sub agents.Options
	// noCreate is Options.NoCreate (off).
	noCreate bool
	// creates says peer_create is offered (Options.creates). It implies
	// that off is "", not the other way: a session may have a sub-agent
	// model the options the extension was made with do not name.
	creates bool

	// ending is how the peers end with the session (peers_end.go).
	ending
	// watches is the count of the watching peers' runs (peers_watch.go).
	watches watchCount

	remotes []remotePeer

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
	env.OnClose(h.close)
	return h
}

// main is the main conversation's set, made when first asked for. The
// configured peers are known by then (a2a.go's New).
func (h *hub) main() *peerSet {
	h.setsMu.Lock()
	defer h.setsMu.Unlock()
	return h.setLocked("", loopNote{})
}

// errCallersFull is what a caller's conversation that has no set gets
// when every set kept is at work.
var errCallersFull = fmt.Errorf("this session keeps the peers of %d callers' conversations, and all of them are at work: try again later", maxCallerSets)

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
		peers: map[string]*peer{}, lost: map[string]string{}, reserved: map[string]bool{}}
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
	// configure and absent take c.mu while setsMu is held, the reverse of
	// the order a call takes them in (of, then the set's mu). That cannot
	// deadlock: c is not in h.sets yet, so nothing else can hold or wait
	// for its mu.
	for _, r := range h.remotes {
		if strings.HasPrefix(key, callerPrefix) {
			// A caller's peers are created ones: the person's configured
			// peers are the person's.
			break
		}
		if r.err != nil {
			c.absent(r.r, r.err)
		} else {
			c.configure(r.r, r.l)
		}
	}
	// The peers the loop was given, their names taken; one the config names
	// by now is the configured one's.
	c.handed = map[string]Definition{}
	for _, d := range note.handed {
		if !c.reserved[d.Name] {
			d.given = true
			c.handed[d.Name], c.reserved[d.Name] = d, true
		}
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
	made := slices.DeleteFunc(n.holder.Tools(), func(t string) bool { return slices.Contains(n.held, t) })
	return agents.Holding(ctx, slices.Concat(n.held, made), n.level)
}

// where is the recorder and the session the loop's records go to: the
// kit's for the main conversation, and the conversation's own for any
// other loop. A nil recorder is a session that records nothing.
func (c *peerSet) where(context.Context) (*session.Recorder, string) {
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

// ended is the error a peer_create or peer_send gets once the session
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
	if len(ended) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), closeWait)
		if err := closeExecutors(ctx, ended); err != nil {
			h.env.Log("created peers: agents parked for an answer had not ended %v after their loop did: %v", closeWait, err)
		}
		cancel()
	}
	// One whose message was being sent as the first were cancelled.
	h.cancelUnder(ctx, key)
}

// cancelUnder cancels the tasks of the loops under key, and returns once
// the calls they left waiting are settled, ctx ended, or the session closes,
// which refuses the run that settles them.
func (h *hub) cancelUnder(ctx context.Context, key string) {
	var owners []string
	for _, m := range h.mirrored() {
		if m.loop == key || strings.HasPrefix(m.loop, key+"/") {
			_ = m.task.Cancel(ctx)
			owners = append(owners, m.owner)
		}
	}
	for ctx.Err() == nil && h.ended() == nil && h.waiting(owners) {
		time.Sleep(5 * time.Millisecond)
	}
}

// waiting says whether a conversation of owners has calls its last run left
// pending.
func (h *hub) waiting(owners []string) bool {
	h.originMu.Lock()
	defer h.originMu.Unlock()
	return slices.ContainsFunc(owners, func(o string) bool { return h.originWaits[o] })
}

// landed runs when the conversation label of p's task, t, ended: a task
// cancelled ends the loop the conversation was, with the peers it
// created.
func (p *peer) landed(label string, t agenttool.Task) {
	if p.choose == nil || p.outlives || t == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), closeWait)
	defer cancel()
	if st, err := t.State(ctx); err == nil && st.Status == agenttool.TaskCancelled {
		p.c.endLoop(ctx, p.c.ownerOf(p.choose(label)))
	}
}

// Routes: each peer tool is the loop's set's, picked by the call's
// context.

func (h *hub) createCall(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	c, done, err := h.of(ctx)
	if err != nil {
		return agenttool.Result{}, err
	}
	defer done()
	return c.create(ctx, call)
}

func (h *hub) sendCall(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	c, done, err := h.of(ctx)
	if err != nil {
		return agenttool.Result{}, err
	}
	defer done()
	return c.send(ctx, call)
}

func (h *hub) listCall(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	c, done, err := h.of(ctx)
	if err != nil {
		return agenttool.Result{}, err
	}
	defer done()
	return c.list(ctx, call)
}

func (h *hub) factsCall(ctx context.Context, args json.RawMessage) (agenttool.Facts, error) {
	c, done, err := h.of(ctx)
	if err != nil {
		return agenttool.Facts{}, err
	}
	defer done()
	return c.facts(ctx, args)
}

func (h *hub) resumeCall(ctx context.Context, started agenttool.Background) (agenttool.Task, error) {
	c, done, err := h.of(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", agenttool.ErrTaskLost, err)
	}
	defer done()
	return c.resume(ctx, started)
}

// startedBy notes the context of the call that sends to the
// conversation label, without its cancellation, for the run the message
// starts (originOf) and for the questions the peer's calls put up
// (asking). rest gives up the send's hold on it, once the message is
// answered and no task of the conversation is left (originHolds,
// originWaits).
func (p *peer) startedBy(ctx context.Context, label string) (rest func()) {
	if p.choose == nil || p.outlives {
		return func() {}
	}
	o := context.WithoutCancel(ctx)
	owner := p.c.ownerOf(p.choose(label))
	p.c.originMu.Lock()
	defer p.c.originMu.Unlock()
	if p.c.origins == nil {
		p.c.origins = map[string]context.Context{}
	}
	p.c.origins[owner] = o
	p.c.holdLocked(owner)
	return func() { p.c.restOrigin(owner) }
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
// the peer's puts up (a peer's own peer_send, relaying what a peer of its
// asks to run) goes to the elicitor of the call that sent the message the
// run answers, and so up through each level to the person, the call kept
// (agentturn.AskedCall), which names the peer that asks. A page a server
// asks to be opened (a URL question) goes up the same way, with no call to
// allow and saying who asks (askedby). Anything else is a question for
// information, which only the model it is addressed to answers, as its
// conversation: it is cancelled by policy.
func (h *hub) asking(ctx context.Context, q agenttool.Elicitation) (agenttool.Answer, error) {
	asked, ok := agentturn.AskedCallFrom(ctx)
	page := q.URL != ""
	if !ok && !page {
		h.env.Log("[the peer %s: a tool asks you a question; dax does not put a tool's question to you: %s]", view.CleanLine(extension.OwnerFrom(ctx)), clip(view.CleanLine(q.Message), maxToolQuestion))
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
		return agenttool.Answer{Action: agenttool.ActionCancel}, errors.New("no call is waiting for this peer's question")
	}
	elicit, ok := agenttool.ElicitorFrom(origin)
	if !ok {
		return agenttool.Answer{Action: agenttool.ActionCancel}, errors.New("nobody can be asked: the call that sent the message has no one to put a question to")
	}
	if _, task := agentturn.TaskQuestionFrom(ctx); task || page && heldtask.Is(ctx) {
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
