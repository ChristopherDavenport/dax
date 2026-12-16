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
	"strings"
	"sync"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"

	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
)

// loopNote is what a loop that is not the main conversation's is given
// by the run of its conversation (peer.record, or the call of a caller's
// conversation): for a created peer's conversation the names of the
// tools the peer was given and the level its runs are at, which are what
// it may hand on; and the recorder and session its records go to.
type loopNote struct {
	held  []string
	level int
	rec   *session.Recorder
	sid   string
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
	// bare serves a peer with no tasks and no task tools of its own
	// (peers_unnamed.go).
	bare bool

	// ending is how the peers end with the session (peers_end.go).
	ending

	remotes []remotePeer

	// origins are the contexts of the calls that last sent to each
	// created peer's conversation, by the owner its runs carry
	// (startedBy): where a question a peer's own call asks is put.
	originMu sync.Mutex
	origins  map[string]context.Context

	// setsMu guards sets, notes, and each set's note.
	setsMu sync.Mutex
	sets   map[string]*peerSet
	// notes are the loops of created peers' conversations, by key, as
	// their last run left them.
	notes map[string]loopNote
}

// newHub is the peers of the session env is, ending with it.
func newHub(env extension.Env, sub agents.Options) *hub {
	h := &hub{env: env, sub: sub, sets: map[string]*peerSet{}, notes: map[string]loopNote{}}
	h.stop, h.end = context.WithCancel(context.Background())
	env.OnClose(h.close)
	// Gap three: the main agent's background note lists each mirrored
	// task as one item (peers_moving.go).
	env.InMotion(h.moving)
	return h
}

// newCreated is the main conversation's set of a hub of the session env
// is, with no configured peer.
func newCreated(env extension.Env, sub agents.Options) *peerSet {
	return newHub(env, sub).main()
}

// main is the main conversation's set, made when first asked for. The
// configured peers are known by then (a2a.go's New).
func (h *hub) main() *peerSet {
	h.setsMu.Lock()
	defer h.setsMu.Unlock()
	return h.setLocked("", loopNote{})
}

// of is the set of the loop a call on ctx is made in.
func (h *hub) of(ctx context.Context) (*peerSet, error) {
	key := extension.OwnerFrom(ctx)
	var note loopNote
	if who, ok := h.env.Caller(ctx); ok && key == "" {
		// An A2A caller's conversation has a set of its own, apart from the
		// person's. Its peers' runs carry who the caller is
		// (Env.CarryCaller), so every check that reads the caller sees
		// them as the caller's.
		key = callerKey(who)
		// The loop's session is the conversation's, the recorder's own,
		// whichever of its runs calls first: a fork's or a sub-agent's
		// session is not where the conversation's peers are recorded. The
		// recorder is read before setsMu is taken.
		if rec := agentkit.RecorderFromContext(ctx); rec != nil {
			note.rec, note.sid = rec, rec.SessionID()
		}
	}
	h.setsMu.Lock()
	defer h.setsMu.Unlock()
	if nestedKey(key) {
		var ok bool
		if note, ok = h.notes[key]; !ok {
			return nil, errNoNote
		}
	}
	c := h.setLocked(key, note)
	// A caller's conversation is recorded by a recorder of each task's
	// own: the set goes by the one of the latest call.
	if key != "" && !nestedKey(key) && note.rec != nil {
		c.noted = note
	}
	return c, nil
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
	return agents.Holding(ctx, n.held, n.level)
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
// they hold are cancelled.
func (h *hub) endLoop(key string) {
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
	for _, c := range ended {
		c.loopEnd()
	}
	for _, m := range h.mirrored() {
		if m.loop == key || strings.HasPrefix(m.loop, key+"/") {
			ctx, cancel := context.WithTimeout(context.Background(), closeWait)
			_ = m.task.Cancel(ctx)
			cancel()
		}
	}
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
		p.c.endLoop(p.c.ownerOf(SpawnID(p.name, label)))
	}
}

// Routes: each peer tool is the loop's set's, picked by the call's
// context.

func (h *hub) createCall(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	c, err := h.of(ctx)
	if err != nil {
		return agenttool.Result{}, err
	}
	return c.create(ctx, call)
}

func (h *hub) sendCall(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	c, err := h.of(ctx)
	if err != nil {
		return agenttool.Result{}, err
	}
	return c.send(ctx, call)
}

func (h *hub) listCall(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	c, err := h.of(ctx)
	if err != nil {
		return agenttool.Result{}, err
	}
	return c.list(ctx, call)
}

func (h *hub) factsCall(ctx context.Context, args json.RawMessage) (agenttool.Facts, error) {
	c, err := h.of(ctx)
	if err != nil {
		return agenttool.Facts{}, err
	}
	return c.facts(ctx, args)
}

func (h *hub) resumeCall(ctx context.Context, started agenttool.Background) (agenttool.Task, error) {
	c, err := h.of(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", agenttool.ErrTaskLost, err)
	}
	return c.resume(ctx, started)
}

// startedBy notes the context of the call that sends to the
// conversation label, without its cancellation, for the run the message
// starts (originOf) and for the questions the peer's calls put up
// (asking).
func (p *peer) startedBy(ctx context.Context, label string) {
	if p.choose == nil || p.outlives {
		return
	}
	o := context.WithoutCancel(ctx)
	p.c.originMu.Lock()
	if p.c.origins == nil {
		p.c.origins = map[string]context.Context{}
	}
	p.c.origins[p.c.ownerOf(SpawnID(p.name, label))] = o
	p.c.originMu.Unlock()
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

// asking is the elicitor of a created peer's runs: a question a call
// of the peer's puts up (a peer's own peer_send, relaying what a peer of
// its asks of the person) goes to the elicitor of the call that sent the
// message the run answers, and so up through each level to the person.
// The question keeps the call it is about (agentturn.AskedCall), which
// names the peer that asks.
func (h *hub) asking(ctx context.Context, q agenttool.Elicitation) (agenttool.Answer, error) {
	origin := h.originCtx(extension.OwnerFrom(ctx))
	if origin == nil {
		return agenttool.Answer{Action: agenttool.ActionCancel}, errors.New("no call is waiting for this peer's question")
	}
	elicit, ok := agenttool.ElicitorFrom(origin)
	if !ok {
		return agenttool.Answer{Action: agenttool.ActionCancel}, errors.New("nobody can be asked: the call that sent the message has no one to put a question to")
	}
	if asked, ok := agentturn.AskedCallFrom(ctx); ok {
		origin = agentturn.ContextWithAskedCall(origin, asked)
	}
	octx, cancel := context.WithCancel(origin)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	return elicit(octx, q)
}

// callerPrefix starts the key of a loop that is an A2A caller's
// conversation, or a peer's under one.
const callerPrefix = "caller:"

// callerKey is the key of the caller's conversation who names (the
// caller and its session, extension.Env.Caller). It holds no "/", which
// joins the owners below it.
func callerKey(who string) string {
	return callerPrefix + strings.ReplaceAll(who, "/", "_")
}
