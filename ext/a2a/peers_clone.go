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
	// secret and again are a place left resting on a record the session was resumed from:
	// the next opening reopens it.
	secret, again string
	// unkept says the peer is on a record that holds no place for it: the session's
	// store was not private or its places do not persist, so its earlier place is not
	// to be found.
	unkept bool
	// note is said to the main agent once, with the result of the next message.
	note string
}

// reopenError is the failure to open again a place a record holds: the place is gone,
// and so is the peer's work in it.
type reopenError struct {
	msg string
	err error
}

func (e *reopenError) Error() string { return e.msg + ": " + e.err.Error() }
func (e *reopenError) Unwrap() error { return e.err }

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
	if k.place != nil {
		return "", nil
	}
	places := c.env.Places()
	if places == nil {
		return "", errors.New("this session has no place to derive a peer's own from")
	}
	var place extension.Place
	reopened := false
	if k.secret != "" {
		place, err = places.Reopen(ctx, k.cell, k.again, k.secret)
		k.secret, k.again = "", ""
		if err != nil {
			return "", &reopenError{msg: fmt.Sprintf("the peer %s's place from the earlier session is gone, and cannot be opened again: its work there is lost; create the peer again", p.name), err: err}
		}
		reopened = true
	} else if place, err = places.Open(ctx, k.cell); err != nil {
		return "", err
	}
	k.place, k.handle, k.held = place, place.Handle(), false
	if files := c.env.ToolEnv().Files; files != nil && c.clones != nil {
		c.clones.Add(files, k.handle, k)
	}
	// The secret goes on the record only where the store is private and the place
	// persists: then a resumed session reopens the place a closed session left resting.
	if places.Keep() {
		if rec, _ := c.where(ctx); rec != nil {
			d := p.def
			d.PlaceHandle, d.PlaceSecret = place.Handle(), place.Secret()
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
	switch {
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

// loseClone has the peer whose place is gone listed as not available, as one that could
// not be built again is: a peer created with its name gets a place of its own.
func (c *peerSet) loseClone(ctx context.Context, p *peer, why error) {
	c.mu.Lock()
	if c.peers[p.name] == p {
		delete(c.peers, p.name)
		if c.lost == nil {
			c.lost = map[string]string{}
		}
		c.lost[p.name] = why.Error()
	}
	c.mu.Unlock()
	if p.exec != nil {
		if err := p.exec.Close(context.WithoutCancel(ctx)); err != nil {
			c.env.Log("peer %s: ending it after its place was lost: %v", p.name, err)
		}
	}
}
