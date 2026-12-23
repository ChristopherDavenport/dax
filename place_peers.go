package dax

// Created peers in a place of their own (peer_create, place clone), in a --box
// session: the harness opens one more session of the box server for each, and
// has its place derived from a snapshot of the session's (box.PlacesSetID,
// which no model is shown). agent routes the peer's calls to that session's
// executor (agent/route.go); what the peer commits reaches the session's place
// only when the model brings it (dax-peer's bring). A place's id is its handle.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	wsbox "github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/boxplace"
)

// boxAskedSets are the harness sets a box session asks its box server for, on
// its own connection and on a peer's: the places set (derive, reopen, bring,
// drop, derived and the sweep). No maker set is asked for: nothing here calls
// connect.Maker.
var boxAskedSets = []string{wsbox.PlacesSetID}

// boxHiddenSets are the sets a box session keeps out of every model's tools: the
// place's lifecycle and the places set. connect.MakerSetID is hidden too,
// though nothing asks for it, so that a later change cannot show it.
var boxHiddenSets = []string{wsbox.PlaceSetID, wsbox.PlacesSetID, connect.MakerSetID}

// boxPeers is agent.PeerPlaces over a box server this process runs.
type boxPeers struct {
	srv *wsbox.Server
	// parent is the session's own lifecycle client, and main its place's id.
	parent *boxplace.Lifecycle
	main   string
	// failure is the box server's StartFailure, and client what the session is
	// to its own connection to the box: a peer's connection is given both.
	failure func(name string) error
	client  agent.Client
	// keep says a place's handle may go on the record: the session's store is
	// private to the user and the place persists.
	keep bool
}

func (b *boxPeers) Keep() bool { return b.keep }

// Derived implements agent.PeerPlaces.
func (b *boxPeers) Derived(ctx context.Context) ([]workspace.DerivedChild, error) {
	return b.parent.Derived(ctx, b.main)
}

// State implements agent.PeerPlaces: the maker's word for the place with the
// handle, "gone" for one that is not listed as derived from the session's.
func (b *boxPeers) State(ctx context.Context, handle string) (string, error) {
	list, err := b.Derived(ctx)
	if err != nil {
		return "", err
	}
	for _, d := range list {
		if d.ID == handle {
			return string(d.State), nil
		}
	}
	return extension.PlaceStateGone, nil
}

// Bring implements agent.PeerPlaces.
func (b *boxPeers) Bring(ctx context.Context, handle string) (workspace.Brought, error) {
	return b.parent.Bring(ctx, handle, handle)
}

// Drop implements agent.PeerPlaces: a place that is gone is no error. The server
// refuses to drop a place a session holds.
func (b *boxPeers) Drop(ctx context.Context, handle string) error {
	err := b.parent.Drop(ctx, handle)
	if connect.Reason(err) == wsbox.ReasonGone {
		return nil
	}
	return err
}

// Derive implements agent.PeerPlaces.
func (b *boxPeers) Derive(ctx context.Context) (agent.PeerPlace, error) {
	p, err := b.session(ctx, func(ctx context.Context, lc *boxplace.Lifecycle) (workspace.Made, error) {
		return lc.Derive(ctx, b.main)
	})
	if err != nil {
		return nil, err
	}
	return p, nil
}

// Reopen implements agent.PeerPlaces. A place that is not listed as derived from
// the session's is not asked for: the server opens any place at rest, another
// project's too, and refuses an older record's handle with no reason. A place
// that is gone, held, or open in another session is an
// *extension.PlaceUnavailableError with its state; any other error leaves the
// handle for the next message.
func (b *boxPeers) Reopen(ctx context.Context, handle string) (agent.PeerPlace, error) {
	st, err := b.State(ctx, handle)
	if err != nil {
		return nil, err
	}
	if st == extension.PlaceStateGone {
		return nil, &extension.PlaceUnavailableError{State: st, Err: errors.New("the box lists no such place")}
	}
	p, err := b.session(ctx, func(ctx context.Context, lc *boxplace.Lifecycle) (workspace.Made, error) {
		return lc.Reopen(ctx, handle)
	})
	switch connect.Reason(err) {
	case wsbox.ReasonGone:
		return nil, &extension.PlaceUnavailableError{State: extension.PlaceStateGone, Err: err}
	case wsbox.ReasonInUse:
		if st, serr := b.State(ctx, handle); serr == nil && (st == extension.PlaceStateWorking || st == extension.PlaceStateHeld) {
			return nil, &extension.PlaceUnavailableError{State: st, Err: err}
		}
	}
	if err != nil {
		return nil, err
	}
	return p, nil
}

// session is one more session of the box server, whose place get gives it. An
// error closes the session, at which the server puts a place it had already got
// at rest. A refusal for the cap is said in the model's tools' words.
func (b *boxPeers) session(ctx context.Context, get func(context.Context, *boxplace.Lifecycle) (workspace.Made, error)) (*boxPeer, error) {
	st, ct := mcp.NewInMemoryTransports()
	if _, err := b.srv.Connect(ctx, st); err != nil {
		return nil, err
	}
	// The peer's entry is written out, so that a field a box's entry gains is
	// not a peer's unseen: the same hidden sets and the same trust in the
	// place's statement as the session's own.
	ex, err := agent.OpenWorkspace(ctx, agent.Workspace{
		Dial: func(context.Context) (mcp.Transport, error) { return ct, nil }, Once: true,
		Made: true, Ask: boxAskedSets, Hide: boxHiddenSets,
		// The units are the box server's, offered to every connection of it:
		// this says why the last start of the unit of that name failed,
		// whether the session or one of its peers started it.
		ServerFailure: b.failure,
	}, b.client)
	if err != nil {
		return nil, err
	}
	lc := boxplace.NewLifecycle(ex)
	made, err := get(ctx, lc)
	if err != nil {
		ex.Close()
		if connect.Reason(err) == wsbox.ReasonCap {
			err = errors.New("no place for this peer: as many places are in use as may be. `bring` a peer's work, or close a peer with peer_close, then send the message again")
		}
		return nil, err
	}
	return &boxPeer{handle: made.ID, ex: ex, lc: lc}, nil
}

// sayLeft says to w how many peers' places are left. It is called once the
// session's own place has been returned or abandoned, and not for a persistent
// place left running.
func (b *boxPeers) sayLeft(ctx context.Context, w io.Writer) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	// The box answers an error when the ended place had derived nothing.
	list, _ := b.Derived(ctx)
	n := 0
	for _, d := range list {
		if d.State != workspace.StateGone {
			n++
		}
	}
	if n > 0 {
		fmt.Fprintf(w, "peers' places left with work that may not be brought: %d; later dax --box runs land it as branches in your repository\n", n)
	}
}

// boxPeer is a peer's own place, open.
type boxPeer struct {
	handle string
	ex     *agent.Executor
	lc     *boxplace.Lifecycle
}

func (p *boxPeer) Handle() string             { return p.handle }
func (p *boxPeer) Executor() connect.Executor { return p.ex.Backend() }

// Close closes the connection to the peer's place, which has the box settle
// the place: not where dax is exiting (exitNow), which starts no return.
func (p *boxPeer) Close() error {
	if atExit.exiting.Load() {
		return nil
	}
	return p.ex.Close()
}

// Return implements agent.PeerPlace: the place's own session returns, holding its
// work, which the session's place then brings.
func (p *boxPeer) Return(ctx context.Context) error {
	if _, err := p.lc.Return(ctx); err != nil {
		return fmt.Errorf("handing over %s: %w", p.handle, err)
	}
	return nil
}

// Drop implements agent.PeerPlace: the place's own session abandons it.
func (p *boxPeer) Drop(ctx context.Context) error {
	_, err := p.lc.Abandon(ctx)
	return err
}
