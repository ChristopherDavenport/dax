package dax

// Created peers in a place of their own (peer_create, place clone), in a --box
// session: the box server derives a copy of the session's place for each, and the
// peer's own session of the same server opens it with a token this harness made and
// keeps in memory (the box is given only its verifier). agent routes the peer's calls to that session's executor
// (agent/route.go); what the peer commits reaches the session's place only when the
// model brings it (workspace-mcp's bring).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	wsbox "github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/boxplace"
)

// boxAskedSets are the harness sets a box session's own connection to its box
// server asks for: derive and reissue (a clone peer's place) and the sweep at the
// session's start. No maker set is asked for: nothing here calls connect.Maker.
var boxAskedSets = []string{wsbox.PeerPlaceSetID, wsbox.SweepSetID}

// boxHiddenSets are the sets a box session keeps out of every model's tools: the
// place's lifecycle and each harness set it asks for. connect.MakerSetID is
// hidden too, though nothing asks for it, so that a later change cannot show it.
var boxHiddenSets = []string{wsbox.PlaceSetID, wsbox.PeerPlaceSetID, wsbox.SweepSetID, connect.MakerSetID}

// sessionOpener opens one more session of the box server this process runs, which
// *boxplace.Server and the library's box.Server both do.
type sessionOpener interface {
	// ConnectDerived opens a session of the derived place the token opens.
	ConnectDerived(ctx context.Context, t mcp.Transport, token string) (*mcp.ServerSession, error)
}

// boxPeers is agent.PeerPlaces over a box server this process runs.
type boxPeers struct {
	srv    sessionOpener
	parent *boxplace.Lifecycle
	// failure is the box server's StartFailure, and client what the session is
	// to its own connection to the box: a peer's connection is given both.
	failure func(name string) error
	client  agent.Client
	// keep says the place's handle may go on the record: the session's store is
	// private to the user and the place persists. No token ever does.
	keep bool
	// rand is where tokens' randomness comes from; nil is crypto/rand.
	rand io.Reader
}

func (b *boxPeers) Keep() bool { return b.keep }

// State implements agent.PeerPlaces: the box's own word for the place with the handle,
// "gone" for one it no longer lists.
func (b *boxPeers) State(ctx context.Context, handle string) (string, error) {
	views, err := b.parent.Derived(ctx)
	if err != nil {
		return "", err
	}
	for _, v := range views {
		if v.Handle == handle {
			return derivedWord(v.State), nil
		}
	}
	return "gone", nil
}

// derivedWord is the state word of a derived listing's entry: the box adds a note in
// brackets to one it acts in ("working (open in this session)"), which is no other state.
func derivedWord(s string) string {
	if i := strings.Index(s, " ("); i > 0 {
		s = s[:i]
	}
	return s
}

// Drop implements agent.PeerPlaces: a place that is gone is no error.
func (b *boxPeers) Drop(ctx context.Context, handle string) error {
	if st, err := b.State(ctx, handle); err == nil && st == "gone" {
		return nil
	}
	return b.parent.Drop(ctx, handle)
}

// DropIf implements agent.PeerPlaces: the state is read again and compared, then the
// drop is made. The box has no compare-and-drop, so a place that changes between the
// read and the drop (a peer's place returning in that instant) is still lost; the
// window is the one call to the box's drop.
func (b *boxPeers) DropIf(ctx context.Context, handle, expected string) error {
	st, err := b.State(ctx, handle)
	if err != nil {
		return err
	}
	if st == "gone" {
		return nil
	}
	if st != expected {
		return fmt.Errorf("%w: %s is %s, not %s", extension.ErrPlaceChanged, handle, st, expected)
	}
	return b.parent.Drop(ctx, handle)
}

// Derive implements agent.PeerPlaces: the token is made here, the box is given its
// verifier alone, and the place is opened with the token as a Go argument.
func (b *boxPeers) Derive(ctx context.Context) (agent.PeerPlace, error) {
	tok, err := boxplace.MintToken(b.rand)
	if err != nil {
		return nil, err
	}
	d, err := b.parent.Derive(ctx, tok.Verifier())
	if err != nil {
		return nil, err
	}
	p, err := b.open(ctx, d.Handle, tok)
	if err != nil {
		// A place nobody can open is dropped, not left offered.
		_ = b.parent.Drop(context.WithoutCancel(ctx), d.Handle)
		return nil, err
	}
	return p, nil
}

// Reopen implements agent.PeerPlaces: a new token is made and the box has the place
// take it (reissue), then the place is opened with it. A connect that says the token
// opens nothing (another process reissued in between) is tried once more with a
// new token. A refusal of the reissue, or a second token that opens nothing, is read
// again for the place's state, and is an *extension.PlaceUnavailableError carrying it:
// the caller acts on the state (a resting place is kept and retried; a held, working or
// gone one is not given back).
func (b *boxPeers) Reopen(ctx context.Context, handle string) (agent.PeerPlace, error) {
	for attempt := 0; ; attempt++ {
		tok, err := boxplace.MintToken(b.rand)
		if err != nil {
			return nil, err
		}
		if _, err := b.parent.Reissue(ctx, handle, tok.Verifier()); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// The box's refusals are fixed sentences of its own that no exported value
			// tells apart; the place's state, read now, says what kind it was.
			return nil, b.unavailable(ctx, handle, err)
		}
		p, err := b.open(ctx, handle, tok)
		if err == nil {
			return p, nil
		}
		if !errors.Is(err, wsbox.ErrSecret) {
			return nil, err
		}
		if attempt == 1 {
			return nil, b.unavailable(ctx, handle, err)
		}
	}
}

// unavailable is cause as a place that cannot be opened again, with the state the box
// tells of it now. A state that cannot be read is no final answer: the cause stands.
func (b *boxPeers) unavailable(ctx context.Context, handle string, cause error) error {
	st, err := b.State(ctx, handle)
	if err != nil {
		return fmt.Errorf("the place %s could not be opened again and its state could not be read: %w", handle, cause)
	}
	return &extension.PlaceUnavailableError{State: st, Err: cause}
}

// open is a session of the box server of its own for the derived place the token
// opens (ConnectDerived). The token is kept in the place's value, in memory,
// and no error it gives holds it.
func (b *boxPeers) open(ctx context.Context, handle string, tok boxplace.Token) (*boxPeer, error) {
	st, ct := mcp.NewInMemoryTransports()
	if _, err := b.srv.ConnectDerived(ctx, st, tok.Reveal()); err != nil {
		return nil, err
	}
	// The peer's entry is written out, so that a field a box's entry gains is
	// not a peer's unseen: the same hidden sets and the same trust in the
	// place's statement as the session's own, and no harness set asked for,
	// since a peer's session refuses derive and sweep.
	ex, err := agent.OpenWorkspace(ctx, agent.Workspace{
		Dial: func(context.Context) (mcp.Transport, error) { return ct, nil }, Once: true,
		Made: true, Hide: boxHiddenSets,
		// The units are the box server's, offered to every connection of it:
		// this says why the last start of the unit of that name failed,
		// whether the session or one of its peers started it.
		ServerFailure: b.failure,
	}, b.client)
	if err != nil {
		return nil, err
	}
	return &boxPeer{b: b, handle: handle, ex: ex, lc: boxplace.NewLifecycle(ex)}, nil
}

// boxPeer is a peer's own place, open.
type boxPeer struct {
	b      *boxPeers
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
	_, err := p.lc.Return(ctx)
	if err != nil {
		return fmt.Errorf("handing over %s: %w", p.handle, err)
	}
	return nil
}

// Drop implements agent.PeerPlace.
func (p *boxPeer) Drop(ctx context.Context) error {
	if p.b == nil {
		return errors.New("no place")
	}
	return p.b.parent.Drop(ctx, p.handle)
}
