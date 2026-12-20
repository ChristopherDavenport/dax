package agent

// The places a peer may be given (extension.Places), over what the program that
// serves the session's place gives (Options.PeerPlaces): a session in a box whose
// server keeps peers' places.

import (
	"context"
	"fmt"
	"sync/atomic"

	"github.com/ChristopherDavenport/workspace-mcp/connect"

	"github.com/ChristopherDavenport/dax/extension"
)

// PeerPlaces derives places for a session's peers. The program that serves the
// session's place implements it: it asks the place's server for a derived place and
// opens it from a second session of that server, so a peer's own place is the
// executor of that session.
type PeerPlaces interface {
	// Derive derives a place from the session's and opens it.
	Derive(ctx context.Context) (PeerPlace, error)
	// Reopen opens again the place a peer left resting, from the redeem secret.
	Reopen(ctx context.Context, handle, secret string) (PeerPlace, error)
	// Keep says the redeem secret may be put on the record.
	Keep() bool
	// State is the state the box tells of the derived place with the handle:
	// offered, working, resting, held, brought or gone.
	State(ctx context.Context, handle string) (string, error)
	// Drop drops the derived place with the handle, whatever state it is in.
	Drop(ctx context.Context, handle string) error
	// DropIf drops the derived place with the handle if its state, read again
	// immediately before, is still expected; else it returns
	// extension.ErrPlaceChanged and drops nothing. A place that is gone is no error.
	DropIf(ctx context.Context, handle, expected string) error
}

// PeerPlace is a derived place, open as a session of its own.
type PeerPlace interface {
	Handle() string
	// Secret is the redeem secret, for the record where Keep says it may go.
	Secret() string
	// Executor runs the tools in the place.
	Executor() connect.Executor
	// Return has the place's own session return: the work is held for the
	// session to bring.
	Return(ctx context.Context) error
	// Drop ends the place and drops what it holds.
	Drop(ctx context.Context) error
	// Close ends the place's own session, leaving the place resting.
	Close() error
}

// places is extension.Places over the session's PeerPlaces and its routing.
type places struct {
	p     PeerPlaces
	route *routeExec
	seq   atomic.Int64
}

func (e *sessionEnv) Places() extension.Places {
	if e.s.opts.PeerPlaces == nil || e.a == nil || e.a.route == nil {
		return nil
	}
	return &places{p: e.s.opts.PeerPlaces, route: e.a.route}
}

func (s *places) Open(ctx context.Context, cell *extension.PlaceCell) (extension.Place, error) {
	pp, err := s.p.Derive(ctx)
	if err != nil {
		return nil, err
	}
	return s.attach(cell, pp), nil
}

func (s *places) Reopen(ctx context.Context, cell *extension.PlaceCell, handle, secret string) (extension.Place, error) {
	pp, err := s.p.Reopen(ctx, handle, secret)
	if err != nil {
		return nil, err
	}
	return s.attach(cell, pp), nil
}

func (s *places) Keep() bool { return s.p.Keep() }

func (s *places) State(ctx context.Context, handle string) (string, error) {
	return s.p.State(ctx, handle)
}

func (s *places) Drop(ctx context.Context, handle string) error { return s.p.Drop(ctx, handle) }

func (s *places) DropIf(ctx context.Context, handle, expected string) error {
	return s.p.DropIf(ctx, handle, expected)
}

// attach routes the cell's calls to pp's executor.
func (s *places) attach(cell *extension.PlaceCell, pp PeerPlace) extension.Place {
	key := fmt.Sprintf("place-%d", s.seq.Add(1))
	s.route.attach(key, pp.Executor())
	cell.Set(key)
	return &routedPlace{PeerPlace: pp, s: s, cell: cell, key: key}
}

// routedPlace is a PeerPlace with its routing, which ends with the place's session.
type routedPlace struct {
	PeerPlace
	s    *places
	cell *extension.PlaceCell
	key  string
}

func (r *routedPlace) unroute() {
	r.s.route.detach(r.key)
	if r.cell.Key() == r.key {
		r.cell.Set("")
	}
}

// Return implements extension.Place: the place's own session returns, which ends
// it, and the cell has no place until the peer is given another.
func (r *routedPlace) Return(ctx context.Context) error {
	err := r.PeerPlace.Return(ctx)
	r.unroute()
	r.PeerPlace.Close()
	return err
}

func (r *routedPlace) Drop(ctx context.Context) error {
	err := r.PeerPlace.Drop(ctx)
	r.unroute()
	r.PeerPlace.Close()
	return err
}

func (r *routedPlace) Close() error {
	r.unroute()
	return r.PeerPlace.Close()
}
