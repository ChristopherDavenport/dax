package a2a

// A created peer in a place of its own (peer_create, place clone): a copy of the
// session's place, derived the first time the peer is sent a message and opened as a
// session of the place's server (extension.Places), where the peer's tools run. The
// peer works in it across messages. Its work reaches the session's place only when
// the model brings it (dax-peer's bring); an idle peer's place is handed over first,
// and the next message derives a fresh copy.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/ext/boxpeer"
	"github.com/ChristopherDavenport/dax/extension"
)

// The places a created peer may have.
const (
	PlaceShared = "shared"
	PlaceClone  = "clone"
)

// cloneState is a created peer's own place, which may be open, handed over or not yet
// made. Its fields are guarded by mu.
type cloneState struct {
	p    *peer
	cell *extension.PlaceCell

	mu    sync.Mutex
	place extension.Place
	// handle is the open place's, or the last one's.
	handle string
	// prev is the handle of the place handed over, which the next message to the peer says,
	// in the fresh copy it opens.
	prev string
	// held says the last place was handed over.
	held bool
	// again is the handle of a place left resting on a record the session was resumed
	// from: the next opening has it reissued and opens it again.
	again string
	// restFails counts the consecutive times the place on the record was refused while
	// resting; in memory, and reset when a place opens. At maxRestFails the peer is
	// given a fresh place, so a place that never opens does not strand it.
	restFails int
	// lost is a place from the earlier session that could not be opened again and is
	// not kept for a retry: the fresh place's first message says what became of it.
	lost *lostPlace
	// unkept says the peer is on a record that holds no place for it: the session's
	// store was not private or its places do not persist, so its earlier place is not
	// to be found.
	unkept bool
	// note is said to the main agent once, with the result of the next message.
	note string

	// emu guards earlier alone, so that peers can list it while mu is held over a derive.
	emu sync.Mutex
	// earlier are the handles of the places the peer had before its present one that
	// were not brought or gone when it moved on, oldest first: each may hold work and a
	// slot, and only peer_close drops one.
	earlier []string
}

// earlierPlaces is a copy of earlier.
func (k *cloneState) earlierPlaces() []string {
	k.emu.Lock()
	defer k.emu.Unlock()
	return slices.Clone(k.earlier)
}

// reopens says handle is a place left resting that the next message to the peer opens.
func (k *cloneState) reopens(handle string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.place == nil && k.again == handle
}

// spent says a place in state holds no unbrought work and no slot, so it is not one to
// remember.
func spent(state string) bool {
	return state == extension.PlaceStateBrought || state == extension.PlaceStateGone
}

// addEarlier remembers handle as a place the peer had, once.
func (k *cloneState) addEarlier(handle string) {
	k.emu.Lock()
	defer k.emu.Unlock()
	if handle != "" && !slices.Contains(k.earlier, handle) {
		k.earlier = append(k.earlier, handle)
	}
}

// forgetEarlier takes handle off earlier.
func (k *cloneState) forgetEarlier(handle string) {
	k.emu.Lock()
	defer k.emu.Unlock()
	k.earlier = slices.DeleteFunc(k.earlier, func(h string) bool { return h == handle })
}

// earlierText is what peers says of the earlier places, "" for none.
func (k *cloneState) earlierText() string {
	if e := k.earlierPlaces(); len(e) > 0 {
		return "; earlier places " + strings.Join(e, ", ")
	}
	return ""
}

// maxRestFails is how many consecutive refusals of a resting place fail a message; the
// next one gives the peer a fresh place.
const maxRestFails = 3

// lostPlace is the handle of a place that was not given back, and the state the box
// told of it.
type lostPlace struct{ handle, state string }

// words are the two sentences told of the place: to the peer called name, which has just
// been given a fresh copy taken at now, and to the main agent, with the next result.
func (l lostPlace) words(name, now string) (peer, note string) {
	var told, why, still string
	// A place that rests or cannot be told of stays until the peer is closed.
	holds := fmt.Sprintf(". The old place still holds its work and a slot; closing the peer (`%s %s` with drop_work: true) drops it, and the present place too, so `bring` that one first", CloseTool, name)
	switch l.state {
	case extension.PlaceStateHeld:
		told = fmt.Sprintf("Your earlier work is in %s, which was handed over and waits to be brought", l.handle)
		why = fmt.Sprintf("its earlier work is in %s, which was handed over and can be brought with `bring %s`", l.handle, l.handle)
	case extension.PlaceStateResting, extension.PlaceStateOffered:
		told = fmt.Sprintf("Your place from the earlier session (%s) rests and could not be opened", l.handle)
		why = fmt.Sprintf("its earlier place %s rests and could not be given back", l.handle)
		still = holds
	case extension.PlaceStateWorking:
		told = fmt.Sprintf("Your place from the earlier session (%s) is still open in another session", l.handle)
		why = fmt.Sprintf("its earlier place %s is still open in another session", l.handle)
	case extension.PlaceStateBrought:
		told = fmt.Sprintf("Your earlier work in %s was already brought to the main agent", l.handle)
		why = fmt.Sprintf("its earlier work in %s was already brought, and there is no handle left to bring", l.handle)
	case extension.PlaceStateGone:
		told = fmt.Sprintf("Your earlier work is gone: %s no longer exists, so nothing can be brought", l.handle)
		why = fmt.Sprintf("its earlier work is gone: %s no longer exists, so there is nothing to bring", l.handle)
	default:
		// A state this code does not know (the box's own "kept", or a new word) is not
		// described as gone: it is said as it is.
		told = fmt.Sprintf("Your place from the earlier session (%s) could not be opened (the box says it is %q)", l.handle, l.state)
		why = fmt.Sprintf("its earlier place %s could not be given back (the box says it is %q)", l.handle, l.state)
		still = holds
	}
	return fmt.Sprintf("[%s; you are in a fresh copy of the main agent's files, taken at %s, and none of that work is in it.]\n\n", told, now),
		why + ", so it works in a fresh copy" + still
}

func newClone(p *peer, cell *extension.PlaceCell) *cloneState {
	return &cloneState{p: p, cell: cell}
}

// The cloneState is what dax-peer's step before bring sees (boxpeer.Clone).
var _ boxpeer.Clone = (*cloneState)(nil)

// Handle implements boxpeer.Clone.
func (k *cloneState) Handle() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.handle
}

// HasPlace implements boxpeer.Clone.
func (k *cloneState) HasPlace() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.place != nil
}

// Busy implements boxpeer.Clone: a message to the peer is being answered, or a task of
// it is in flight.
func (k *cloneState) Busy() bool { return k.p.busy() }

// Handover implements boxpeer.Clone: the peer's own session returns, which holds its work
// (what it left uncommitted is committed for it), and the peer has no place.
func (k *cloneState) Handover(ctx context.Context) error {
	k.mu.Lock()
	place, handle := k.place, k.handle
	k.mu.Unlock()
	if place == nil {
		return nil
	}
	if err := place.Return(ctx); err != nil {
		return err
	}
	k.mu.Lock()
	k.place, k.prev, k.held = nil, handle, true
	k.mu.Unlock()
	return nil
}

// closePlace ends the peer's own session at the session's close, leaving the place
// to the box, which keeps or drops it as the session's end says.
func (k *cloneState) closePlace() {
	k.mu.Lock()
	place := k.place
	k.place = nil
	k.mu.Unlock()
	if place != nil {
		place.Close()
	}
}

// busy says a message to the peer is being answered or a task of it is in flight.
func (p *peer) busy() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, ch := range p.turns {
		if len(ch) > 0 {
			return true
		}
	}
	return len(p.flights) > 0
}

// placeOf reads peer_create's place argument: whether the peer is to have a place of its
// own. A place of its own needs a session whose place can derive one, and a peer that
// works in a place of its own derives none.
func (c *peerSet) placeOf(ctx context.Context, given string) (clone bool, err error) {
	switch strings.TrimSpace(given) {
	case "", PlaceShared:
		return false, nil
	case PlaceClone:
	default:
		return false, fmt.Errorf("place %q: want %s or %s", given, PlaceShared, PlaceClone)
	}
	if extension.PlaceCellFrom(ctx) != nil {
		return false, errors.New("place clone: a peer that works in a place of its own may create only shared peers, since a copy derives no copy")
	}
	if c.env.Places() == nil {
		return false, errors.New("place clone: a peer's own place needs a box session whose server keeps them (a box with peers_max not off); this session's peers share its place")
	}
	return true, nil
}

// openClone has the peer's place open, deriving or reopening one when it has none,
// and gives what the peer is told with its next message: where it is and when the
// copy was taken, and that its earlier work was handed over when it was.
func (c *peerSet) openClone(ctx context.Context, p *peer) (preamble string, err error) {
	k := p.clone
	k.mu.Lock()
	defer k.mu.Unlock()
	// peer_close sets closing before it reads the handle under k.mu, so no place is derived after that read.
	if p.closing.Load() {
		return "", p.errClosing()
	}
	if k.place != nil {
		return "", nil
	}
	places := c.env.Places()
	if places == nil {
		return "", errors.New("this session has no place to derive a peer's own from")
	}
	var place extension.Place
	reopened := false
	if k.again != "" {
		place, err = places.Reopen(ctx, k.cell, k.again)
		var gone *extension.PlaceUnavailableError
		switch {
		case err == nil:
			reopened = true
			k.again, k.restFails = "", 0
		case errors.As(err, &gone):
			c.env.Log("peer %s: its place %s cannot be opened again: %v", p.name, k.again, err)
			switch gone.State {
			case extension.PlaceStateResting, extension.PlaceStateOffered:
				// Kept as it was: the box refused this time (a lost race, a record it could
				// not write). The handle stays and the next message tries again, up to
				// maxRestFails in a row.
				if k.restFails++; k.restFails < maxRestFails {
					return "", fmt.Errorf("the peer %s's place %s from the earlier session could not be opened this time; it is kept as it was, so send the message again", p.name, k.again)
				}
			}
			// Held, in use elsewhere, brought, gone, or resting for the third time: the
			// peer gets a fresh place and is told what became of the old one.
			// Remembered now, so that it is kept though the fresh place is refused below.
			if !spent(gone.State) {
				k.addEarlier(k.again)
			}
			k.lost, k.again, k.restFails = &lostPlace{handle: k.again, state: gone.State}, "", 0
		default:
			// Not known to be final: the handle stays, and the next message tries again.
			return "", fmt.Errorf("the peer %s's place %s from the earlier session could not be opened again: %w", p.name, k.again, err)
		}
	}
	if place == nil {
		// A refusal here (the peers_max cap, with the box's words) leaves k.lost for the
		// next message.
		if place, err = places.Open(ctx, k.cell); err != nil {
			return "", err
		}
	}
	before := k.handle
	k.place, k.handle, k.held = place, place.Handle(), false
	k.forgetEarlier(k.handle)
	if before != "" && before != k.handle {
		// The place handed over is an earlier one now, unless it was brought; a state
		// that cannot be read says nothing of that, so it is remembered.
		if state, err := places.State(ctx, before); err != nil || !spent(state) {
			k.addEarlier(before)
		}
	}
	if files := c.env.ToolEnv().Files; files != nil && c.clones != nil {
		if before != "" && before != k.handle {
			// bring of the earlier place must not hand over this one.
			c.clones.Remove(files, before)
		}
		c.clones.Add(files, k.handle, k)
	}
	// The handle goes on the record only where the store is private and the place
	// persists: then a resumed session has the place a closed session left resting
	// reissued and opens it. No credential is on the record.
	if places.Keep() {
		if rec, _ := c.where(ctx); rec != nil {
			d := p.def
			d.PlaceHandle, d.EarlierPlaces = place.Handle(), k.earlierPlaces()
			if _, err := rec.Annotate(context.WithoutCancel(ctx), PeerNS, d); err != nil {
				c.env.Log("peer %s: recording its place: %v", p.name, err)
			}
		}
	}
	prev := k.prev
	k.prev = ""
	unkept := k.unkept && !reopened
	k.unkept = false
	now := time.Now().UTC().Format(time.RFC3339)
	lost := k.lost
	k.lost = nil
	switch {
	case lost != nil:
		var told string
		told, k.note = lost.words(p.name, now)
		return told, nil
	case reopened:
		return fmt.Sprintf("[You are back in your place, %s, as you left it; the main agent's files are as they stood when it was copied.]\n\n", k.handle), nil
	case unkept:
		k.note = "its place from the earlier session was not kept (this session's places are not recorded for a resume), so its work there is gone"
		return fmt.Sprintf("[Your place from the earlier session was not kept, and the work in it is gone; you are in a fresh copy of the main agent's files, taken at %s.]\n\n", now), nil
	case prev != "":
		return fmt.Sprintf("[Your earlier work was handed over as %s; you are in a fresh copy of the main agent's files, taken at %s, and none of that work is in it.]\n\n", prev, now), nil
	}
	return fmt.Sprintf("[You work in a copy of the main agent's files as they stood at %s. The main agent cannot read it. Commit your work on the current branch; what you leave uncommitted is committed for you when your work is handed over.]\n\n", now), nil
}

// footer is the line a result of a message to a peer in a place of its own ends with: the
// handle, its state, and what bringing does.
func (p *peer) footer() string {
	k := p.clone
	k.mu.Lock()
	handle, state, note := k.handle, "working", k.note
	k.note = ""
	if k.place == nil {
		state = "handed over"
	}
	k.mu.Unlock()
	if handle == "" {
		return ""
	}
	if note != "" {
		note = "[Note: " + note + ".]\n"
	}
	return note + fmt.Sprintf("[place %s (%s): `bring %s` writes its work to refs/remotes/derived/%s/..., then merge it yourself; unbrought work is dropped when this session ends.]", handle, state, handle, handle)
}

// cloned is res with the peer's footer, for a result of a message to a clone peer.
func (p *peer) cloned(res agenttool.Result, err error) (agenttool.Result, error) {
	if p.clone == nil || err != nil {
		return res, err
	}
	if f := p.footer(); f != "" {
		appendText(&res, f)
	}
	return res, err
}
