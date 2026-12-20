package dax

// Created peers in a place of their own (peer_create, place clone), in a --box
// session: the box server derives a copy of the session's place for each, and the
// peer's own session of the same server opens it with a redeem secret that goes to
// this harness alone. agent routes the peer's calls to that session's executor
// (agent/route.go); what the peer commits reaches the session's place only when the
// model brings it (workspace-mcp's bring).

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/boxplace"
)

// sessionOpener opens one more session of the box server this process runs, which
// *boxplace.Server and the library's box.Server both do.
type sessionOpener interface {
	Connect(ctx context.Context, t mcp.Transport) (*mcp.ServerSession, error)
}

// boxPeers is agent.PeerPlaces over a box server this process runs.
type boxPeers struct {
	srv    sessionOpener
	parent *boxplace.Lifecycle
	// xo are the options the session's own connection to the box has, so a peer's
	// is the same: the same hidden sets, the same trust in the place's statement.
	xo agent.ExecutorOptions
	// keep says the redeem secret may go on the record: the session's store is
	// private to the user and the place persists.
	keep bool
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

// Derive implements agent.PeerPlaces.
func (b *boxPeers) Derive(ctx context.Context) (agent.PeerPlace, error) {
	d, err := b.parent.Derive(ctx)
	if err != nil {
		return nil, err
	}
	p, err := b.open(ctx, d.Handle, d.Secret)
	if err != nil {
		// A place nobody can open is dropped, not left offered.
		_ = b.parent.Drop(context.WithoutCancel(ctx), d.Handle)
		return nil, err
	}
	return p, nil
}

// Reopen implements agent.PeerPlaces.
func (b *boxPeers) Reopen(ctx context.Context, handle, secret string) (agent.PeerPlace, error) {
	return b.open(ctx, handle, secret)
}

// open is a session of the box server of its own, with the derived place the secret
// names opened in it. No error it gives holds the secret.
func (b *boxPeers) open(ctx context.Context, handle, secret string) (*boxPeer, error) {
	st, ct := mcp.NewInMemoryTransports()
	if _, err := b.srv.Connect(ctx, st); err != nil {
		return nil, err
	}
	ex, err := agent.ConnectExecutor(ctx, ct, b.xo)
	if err != nil {
		return nil, err
	}
	lc := boxplace.NewLifecycle(ex)
	if _, err := lc.OpenDerived(ctx, secret); err != nil {
		ex.Close()
		return nil, err
	}
	return &boxPeer{b: b, handle: handle, secret: secret, ex: ex, lc: lc}, nil
}

// boxPeer is a peer's own place, open.
type boxPeer struct {
	b      *boxPeers
	handle string
	secret string
	ex     *agent.Executor
	lc     *boxplace.Lifecycle
}

func (p *boxPeer) Handle() string             { return p.handle }
func (p *boxPeer) Secret() string             { return p.secret }
func (p *boxPeer) Executor() connect.Executor { return p.ex.Backend() }
func (p *boxPeer) Close() error               { return p.ex.Close() }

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
