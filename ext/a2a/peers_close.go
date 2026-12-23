package a2a

// peer_close: ends a peer the main agent created, so its name is free again and, for a
// peer in a place of its own, the place's slot too. Its conversations end and stay on the
// record; the peer is not brought back by a resume. What is claimed to the policy are
// two subjects, peer:close:<name> and, with drop_work, peer:drop:<name>: the first is
// allowed unasked wherever a message to a created peer is, the second is asked of the
// person, since dropping a place loses the work in it.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/extension"
)

// CloseTool ends a created peer.
const CloseTool = "peer_close"

// The subjects peer_close claims, which a rule's specifier matches as a prefix when it
// ends in ":*": peer_close(peer:close:*).
const (
	closeSubject = "peer:close:"
	dropSubject  = "peer:drop:"
	// CloseSpec is the specifier of the rule that allows closing a peer, which loses
	// nothing: no rule allows dropping work.
	CloseSpec = closeSubject + "*"
)

type closeArgs struct {
	Name     string `json:"name" desc:"The created peer's name, as peers lists it"`
	DropWork bool   `json:"drop_work,omitempty" desc:"Close the peer even while it is working, which cancels its work, and drop the work in its own places that was not brought, which is lost for good. The person is asked first. Leave out to close an idle peer whose work is brought or that has none"`
}

// closeDescription is the tool's own description.
const closeDescription = "End a peer you created with " + CreateTool + ": its conversations end, and its name is free for " + CreateTool + " again. " +
	"A peer in a place of its own (place clone) gives up its places too, which frees their slots. " +
	"A peer that is still working is not closed: wait for it or cancel its task. " +
	"A command it left running in your workspace is not stopped by the close: it goes on until it is stopped or the session ends, " +
	"and nobody is told of its end; read it in `tasks`. " +
	"A peer whose places hold work you have not brought (`bring <handle>` brings it) is not closed either; " +
	"drop_work: true closes it anyway, cancels what it is doing and loses that work for good, and the person is asked first. " +
	"A peer the user configured cannot be closed."

// closeRules is the rule the extension ships for peer_close: closing loses nothing.
func closeRules() []string { return []string{CloseTool + "(" + CloseSpec + ")"} }

// closeSubjectMatcher matches a rule's specifier against a claim's subject: a specifier
// that ends in :* is a prefix of it, any other is the whole.
func closeSubjectMatcher(spec string, args json.RawMessage) bool {
	var m struct {
		Subject *string `json:"subject"`
	}
	if err := json.Unmarshal(args, &m); err != nil || m.Subject == nil {
		return false
	}
	if p, ok := strings.CutSuffix(spec, "*"); ok && strings.HasSuffix(p, ":") {
		return strings.HasPrefix(*m.Subject, p)
	}
	return *m.Subject == spec
}

func closeMatchers() map[string]agentpolicy.ToolMatcher {
	return map[string]agentpolicy.ToolMatcher{CloseTool: {Match: closeSubjectMatcher}}
}

// closeArgsOf reads peer_close's arguments; a key that is name or drop_work in another
// case is refused, since the tool's decoder would take it and the claim would not.
func closeArgsOf(args json.RawMessage) (closeArgs, error) {
	var a closeArgs
	if len(bytes.TrimSpace(args)) == 0 {
		return a, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(args, &m); err != nil {
		return a, nil // not an object: the tool's decoder refuses it
	}
	for k := range m {
		for _, f := range []string{"name", "drop_work"} {
			if k != f && strings.EqualFold(k, f) {
				return a, fmt.Errorf("argument %q is %q in another case; write it once, as %q", k, f, f)
			}
		}
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return closeArgs{}, fmt.Errorf("arguments: %w", err)
	}
	return a, nil
}

// closeFacts is the claim of a peer_close call: peer:close:<name>, and with drop_work
// peer:drop:<name> too, every subject of which a policy must allow.
func (c *hub) closeFacts(_ context.Context, args json.RawMessage) (agenttool.Facts, error) {
	a, err := closeArgsOf(args)
	if err != nil {
		return agenttool.Facts{}, err
	}
	subjects := []string{closeSubject + a.Name}
	if a.DropWork {
		subjects = append(subjects, dropSubject+a.Name)
	}
	calls := make([]agenttool.FactCall, len(subjects))
	for i, s := range subjects {
		raw, err := json.Marshal(map[string]string{"subject": s})
		if err != nil {
			return agenttool.Facts{}, err
		}
		calls[i] = agenttool.FactCall{Args: raw, Text: s}
	}
	return agenttool.Facts{Calls: calls}, nil
}

func (h *hub) closeCall(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	c, done, err := h.of(ctx)
	if err != nil {
		return agenttool.Result{}, err
	}
	defer done()
	return c.closePeer(ctx, call)
}

// closePeer is peer_close.
func (c *peerSet) closePeer(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	a, err := closeArgsOf(call.Args)
	if err != nil {
		return agenttool.Result{}, err
	}
	kit := c.env.Kit()
	if kit == nil {
		return agenttool.Result{}, errors.New("the session is not built")
	}
	if err := c.ended(); err != nil {
		return agenttool.Result{}, err
	}
	c.mu.Lock()
	if err := c.restore(ctx, kit); err != nil {
		c.mu.Unlock()
		return agenttool.Result{}, err
	}
	p, why := c.ensure(ctx, kit, a.Name)
	switch {
	case p == nil && why != "":
		c.mu.Unlock()
		return agenttool.Result{}, errors.New(why)
	case p == nil:
		c.mu.Unlock()
		return agenttool.Result{}, fmt.Errorf("no peer named %q: %s lists them", a.Name, ListTool)
	case p.outlives || p.choose == nil:
		c.mu.Unlock()
		return agenttool.Result{}, fmt.Errorf("the peer %s is one the user configured: only a peer you created can be closed", a.Name)
	}
	// The busy check and the peer's leaving the set are one step: no send can reach
	// the peer after the check, and one that took its turn before it is seen as busy.
	working, err := p.beginClose(a.DropWork)
	if err != nil {
		c.mu.Unlock()
		return agenttool.Result{}, fmt.Errorf("the peer %s %w", a.Name, err)
	}
	delete(c.peers, a.Name)
	if c.closingNames == nil {
		c.closingNames = map[string]bool{}
	}
	c.closingNames[a.Name] = true
	c.mu.Unlock()
	// A refusal puts the peer back as it was.
	refuse := func(err error) (agenttool.Result, error) {
		c.putBack(p)
		return agenttool.Result{}, err
	}
	if working {
		if !c.cancelWork(ctx, p) {
			return refuse(fmt.Errorf("the peer %s's work did not stop in time; call %s again", a.Name, CloseTool))
		}
	}
	// What the peer's own places hold decides whether closing loses work; they are read
	// once the peer's runs have ended, all before any drop, and each drop is made only if
	// its place is still so.
	var handle, state string
	var open bool
	var earlier []placeState
	if p.clone != nil {
		if handle, state, open, err = c.cloneStateOf(ctx, p); err != nil {
			return refuse(err)
		}
		if earlier, err = c.earlierStates(ctx, p); err != nil {
			return refuse(err)
		}
	}
	// A working place this session does not have open is open in another, whose it is:
	// it is neither lost by this close nor dropped by it.
	elsewhere := state == extension.PlaceStateWorking && !open
	loses := unbrought(state) && !elsewhere
	// A place left resting is brought once a message to the peer has opened it again.
	reopens := (state == extension.PlaceStateResting || state == extension.PlaceStateOffered) && p.clone.reopens(handle)
	var drop, left []placeState
	var lose []string // what a refusal names
	for _, e := range earlier {
		switch {
		case e.state == extension.PlaceStateGone:
			p.clone.forgetEarlier(e.handle)
		case e.state == extension.PlaceStateWorking:
			// Open in another session, whose it is now.
			left = append(left, e)
		default:
			drop = append(drop, e)
			if unbrought(e.state) {
				lose = append(lose, e.brings(e.state == extension.PlaceStateHeld))
			}
		}
	}
	if !a.DropWork && len(lose) > 0 {
		switch now := (placeState{handle, state}); {
		case reopens:
			lose = append(lose, fmt.Sprintf("%s is %s (send the peer a message to open it again, then `bring %s` brings it)", handle, state, handle))
		case loses:
			lose = append(lose, now.brings(state == extension.PlaceStateHeld || open))
		}
		return refuse(fmt.Errorf("the peer %s has work that is not brought: %s; drop_work: true closes it and loses that work", a.Name, strings.Join(lose, ", ")))
	}
	if loses && !a.DropWork {
		switch {
		case open || state == extension.PlaceStateHeld:
			return refuse(fmt.Errorf("the peer %s's place %s is %s, and its work is not brought: `bring %s` first, or pass drop_work: true, which loses the work", a.Name, handle, state, handle))
		case reopens:
			return refuse(fmt.Errorf("the peer %s's place %s is %s, and its work is not brought: send the peer a message to open it again and then `bring %s`, or pass drop_work: true, which loses the work", a.Name, handle, state, handle))
		}
		return refuse(fmt.Errorf("the peer %s's place %s is %s, and its work is not brought and cannot be: pass drop_work: true to close it, which loses the work", a.Name, handle, state))
	}
	// The earlier places go first, each forgotten as it goes, so that a close refused
	// half way can be made again.
	var dropped []string
	refuseDrop := func(at string, err error) (agenttool.Result, error) {
		already := ""
		if len(dropped) > 0 {
			already = "; already dropped: " + strings.Join(dropped, ", ")
		}
		if errors.Is(err, extension.ErrPlaceChanged) {
			return refuse(fmt.Errorf("the peer %s's place %s changed state while it was being closed; call %s again%s", a.Name, at, CloseTool, already))
		}
		return refuse(fmt.Errorf("dropping the place %s of the peer %s: %w; the peer stays%s", at, a.Name, err, already))
	}
	for _, e := range drop {
		if err := c.env.Places().DropIf(context.WithoutCancel(ctx), e.handle, e.state); err != nil {
			return refuseDrop(e.handle, err)
		}
		p.clone.forgetEarlier(e.handle)
		dropped = append(dropped, e.String())
	}
	if handle != "" && state != extension.PlaceStateGone && !elsewhere {
		if err := c.dropPlace(ctx, p, handle, state); err != nil {
			return refuseDrop(handle, err)
		}
	}
	// A task left waiting on the peer's question is cancelled while the
	// peer is still served.
	p.closeTools()
	p.cutRuns()
	c.finishClose(ctx, p, handle)
	c.mu.Lock()
	delete(c.closingNames, a.Name)
	c.mu.Unlock()
	const leftOpen = " was left: it is open in another session, keeps its slot while this session's place lasts, and `derived` lists it."
	var out string
	switch {
	case loses:
		out = fmt.Sprintf("Closed the peer %s. The work in %s (%s) was dropped.", a.Name, handle, state)
	case elsewhere:
		out = fmt.Sprintf("Closed the peer %s. Its place %s%s", a.Name, placeState{handle, state}, leftOpen)
	case state == extension.PlaceStateGone:
		out = fmt.Sprintf("Closed the peer %s; its place %s was already gone.", a.Name, handle)
	case handle != "":
		out = fmt.Sprintf("Closed the peer %s and dropped its place %s (%s).", a.Name, handle, state)
	default:
		out = fmt.Sprintf("Closed the peer %s.", a.Name)
	}
	if len(dropped) > 0 {
		out += " Dropped its earlier places: " + strings.Join(dropped, ", ") + "."
	}
	for _, e := range left {
		out += fmt.Sprintf(" Its earlier place %s%s", e, leftOpen)
	}
	if working {
		out += " Its running work was cancelled; what it answers from now on is discarded."
	}
	if c.leftRunning(ctx, a.Name) {
		out += " A command it left running goes on until it is stopped or the session ends, and nobody is told of its end: read it in `tasks`."
	}
	return text(out), nil
}

// leftRunning says whether a command that the peer called name started is
// still running, as the session's list shows it to the agent on ctx. One in
// a place of the peer's own is not shown to it.
func (c *peerSet) leftRunning(ctx context.Context, name string) bool {
	every := func(string) bool { return true }
	return slices.ContainsFunc(c.env.SharedTasks(ctx, every), func(t extension.SharedTask) bool {
		if t.Agent != name {
			return false
		}
		select {
		case <-t.Task.Done():
			return false
		default:
			return true
		}
	})
}

// beginClose marks the peer closing, which no send gets past, unless it is working and
// force is not set, or a close has begun. It says whether the peer was working. The
// check and the mark are made under the lock a send takes its turn under (turn), so a
// send that took its turn is seen here and one that did not is refused there.
func (p *peer) beginClose(force bool) (working bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closing.Load() {
		return false, errors.New("is being closed already")
	}
	for _, ch := range p.turns {
		if len(ch) > 0 {
			working = true
		}
	}
	working = working || len(p.flights) > 0 || len(p.since) > 0
	if working && !force {
		return false, errors.New("is still working: wait for it or cancel its task")
	}
	p.closing.Store(true)
	return working, nil
}

// putBack returns a peer whose close was refused to the set as it was: it takes
// messages again, and its runs may start.
func (c *peerSet) putBack(p *peer) {
	p.mu.Lock()
	if p.stop.Err() != nil {
		p.stop, p.endRuns = context.WithCancel(context.Background())
	}
	p.mu.Unlock()
	p.closing.Store(false)
	c.mu.Lock()
	delete(c.closingNames, p.name)
	if c.peers[p.name] == nil {
		c.peers[p.name] = p
	}
	c.mu.Unlock()
}

// stopCtx is the context that ends the peer's runs.
func (p *peer) stopCtx() context.Context {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stop
}

// cutRuns cuts the peer's runs.
func (p *peer) cutRuns() {
	p.mu.Lock()
	end := p.endRuns
	p.mu.Unlock()
	end()
}

// cloneStateOf is the handle of the peer's own place, the state the box tells of it, and
// whether this session has it open; all are zero for a peer that never had one. open is
// read before the box is asked: a bring that hands the place over in between is then not
// taken for another session that has it open.
func (c *peerSet) cloneStateOf(ctx context.Context, p *peer) (handle, state string, open bool, err error) {
	k := p.clone
	k.mu.Lock()
	handle = k.handle
	if handle == "" {
		handle = k.again
	}
	open = k.place != nil
	k.mu.Unlock()
	if handle == "" {
		return "", "", false, nil
	}
	places := c.env.Places()
	if places == nil {
		return "", "", false, fmt.Errorf("the peer %s has the place %s, and this session has no place server to ask its state of", p.name, handle)
	}
	if state, err = places.State(ctx, handle); err != nil {
		return "", "", false, fmt.Errorf("the state of the peer %s's place %s: %w", p.name, handle, err)
	}
	return handle, state, open, nil
}

// placeState is a place's handle and the state the box told of it.
type placeState struct{ handle, state string }

func (s placeState) String() string { return fmt.Sprintf("%s (%s)", s.handle, s.state) }

// brings is what a refusal says of the place: its state, and how its work is brought,
// which bringable says it can be.
func (s placeState) brings(bringable bool) string {
	if bringable {
		return fmt.Sprintf("%s is %s (`bring %s` brings it)", s.handle, s.state, s.handle)
	}
	return fmt.Sprintf("%s is %s (it cannot be brought, and only drop_work: true ends it)", s.handle, s.state)
}

// unbrought says a place in state may hold work that was not brought: any state but
// none, brought and gone, so that a word this code does not know loses nothing.
func unbrought(state string) bool {
	switch state {
	case "", extension.PlaceStateBrought, extension.PlaceStateGone:
		return false
	}
	return true
}

// earlierStates is the state the box tells of each of the peer's earlier places.
func (c *peerSet) earlierStates(ctx context.Context, p *peer) ([]placeState, error) {
	var out []placeState
	for _, handle := range p.clone.earlierPlaces() {
		places := c.env.Places()
		if places == nil {
			return nil, fmt.Errorf("the peer %s had the place %s, and this session has no place server to ask its state of", p.name, handle)
		}
		state, err := places.State(ctx, handle)
		if err != nil {
			return nil, fmt.Errorf("the state of the peer %s's place %s: %w", p.name, handle, err)
		}
		out = append(out, placeState{handle, state})
	}
	return out, nil
}

// dropPlace drops the peer's own place, open or not, if its state is still the one read,
// and forgets it. The box has no compare-and-drop: extension.Places.DropIf re-reads the
// state immediately before, which makes the window one call wide, not nothing.
func (c *peerSet) dropPlace(ctx context.Context, p *peer, handle, state string) error {
	k := p.clone
	k.mu.Lock()
	place := k.place
	k.mu.Unlock()
	places := c.env.Places()
	if places == nil {
		return errors.New("this session has no place server")
	}
	if err := places.DropIf(context.WithoutCancel(ctx), handle, state); err != nil {
		return err
	}
	if place != nil {
		// The place is dropped; its own session ends and its routing with it.
		_ = place.Close()
	}
	k.mu.Lock()
	k.place, k.again = nil, ""
	k.mu.Unlock()
	return nil
}

// closeStopWait is how long a close waits for the peer's runs and tasks to end after
// it cancelled them.
var closeStopWait = 5 * time.Second

// cancelWork cancels the tasks of the main agent's that mirror or run the peer's work
// and cuts its runs, and waits for them to end, at most closeStopWait: false says they
// had not (or ctx ended), and nothing is to be dropped.
func (c *peerSet) cancelWork(ctx context.Context, p *peer) bool {
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeStopWait)
	defer cancel()
	for _, m := range c.mirrored() {
		if m.peer == p.name && m.loop == c.key {
			_ = m.task.Cancel(wctx)
		}
	}
	p.mu.Lock()
	flights := make([]*flight, 0, len(p.flights))
	for _, f := range p.flights {
		flights = append(flights, f)
	}
	p.mu.Unlock()
	for _, f := range flights {
		if f.task != nil {
			_ = f.task.Cancel(wctx)
		}
	}
	p.cutRuns()
	for p.live.Load() > 0 || p.busy() || p.working() {
		select {
		case <-wctx.Done():
			return false
		case <-time.After(20 * time.Millisecond):
		case <-ctx.Done():
			return false
		}
	}
	return true
}

// finishClose ends what is left of a peer that is out of the set: its executor, the
// loops its conversations were, its place's entry in the registry, and its record, which says it was closed.
func (c *peerSet) finishClose(ctx context.Context, p *peer, handle string) {
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeWait)
	defer cancel()
	p.mu.Lock()
	labels := make([]string, 0, len(p.contexts))
	for l := range p.contexts {
		labels = append(labels, l)
	}
	p.mu.Unlock()
	for _, l := range labels {
		c.endLoop(c.ownerOf(p.choose(l)))
	}
	if p.exec != nil {
		if err := p.exec.Close(wctx); err != nil {
			c.env.Log("peer %s: ending it after it was closed: %v", p.name, err)
		}
	}
	if p.clone != nil {
		p.clone.closePlace()
		if files := c.env.ToolEnv().Files; files != nil && c.clones != nil && handle != "" {
			c.clones.Remove(files, handle)
		}
	}
	c.mu.Lock()
	if c.closed == nil {
		c.closed = map[string]int{}
	}
	c.closed[p.name]++
	c.mu.Unlock()
	if rec, _ := c.where(ctx); rec != nil {
		d := Definition{Name: p.name, Closed: true}
		if _, err := rec.Annotate(context.WithoutCancel(ctx), PeerNS, d); err != nil {
			c.env.Log("peer %s: recording that it was closed: %v; a resumed session finds it again", p.name, err)
		}
	}
}
