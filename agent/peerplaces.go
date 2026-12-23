package agent

// The places a peer may be given (extension.Places), over what the program that
// serves the session's place gives (Options.PeerPlaces): a session in a box whose
// server keeps peers' places.

import (
	"context"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/workspace-mcp/connect"

	"github.com/ChristopherDavenport/dax/extension"
)

// PeerPlaces derives places for a session's peers. The program that serves the
// session's place implements it: it opens one more session of the place's server
// and has that session's place be one derived from the session's, so a peer's own
// place is the executor of that session.
type PeerPlaces interface {
	// Derive derives a place from the session's and opens it.
	Derive(ctx context.Context) (PeerPlace, error)
	// Reopen opens again the place a peer left resting. A place that cannot be
	// opened again is an *extension.PlaceUnavailableError.
	Reopen(ctx context.Context, handle string) (PeerPlace, error)
	// Keep says the place's handle may be put on the record.
	Keep() bool
	// State is the state of the derived place with the handle: working,
	// resting, held or gone.
	State(ctx context.Context, handle string) (string, error)
	// Drop drops the derived place with the handle, which no session holds. A
	// place that is gone is no error.
	Drop(ctx context.Context, handle string) error
	// Derived lists the places derived from the session's.
	Derived(ctx context.Context) ([]workspace.DerivedChild, error)
	// Bring writes the held work of the place with the handle into the
	// session's place, and ends that place.
	Bring(ctx context.Context, handle string) (workspace.Brought, error)
}

// PeerPlace is a derived place, open as a session of its own.
type PeerPlace interface {
	Handle() string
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
	PeerPlaces
	route *routeExec
}

func (e *sessionEnv) Places() extension.Places {
	if e.s.opts.PeerPlaces == nil || e.a == nil || e.a.route == nil {
		return nil
	}
	return &places{PeerPlaces: e.s.opts.PeerPlaces, route: e.a.route}
}

func (s *places) Open(ctx context.Context, cell *extension.PlaceCell) (extension.Place, error) {
	pp, err := s.PeerPlaces.Derive(ctx)
	if err != nil {
		return nil, err
	}
	return s.attach(cell, pp), nil
}

func (s *places) Reopen(ctx context.Context, cell *extension.PlaceCell, handle string) (extension.Place, error) {
	pp, err := s.PeerPlaces.Reopen(ctx, handle)
	if err != nil {
		return nil, err
	}
	return s.attach(cell, pp), nil
}

// attach routes the cell's calls to pp's executor.
func (s *places) attach(cell *extension.PlaceCell, pp PeerPlace) extension.Place {
	key := s.route.add(pp.Executor())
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

// Return implements extension.Place: the place's own session returns, which ends
// it, and the cell has no place until the peer is given another.
func (r *routedPlace) Return(ctx context.Context) error { return r.end(r.PeerPlace.Return(ctx)) }

// Drop implements extension.Place.
func (r *routedPlace) Drop(ctx context.Context) error { return r.end(r.PeerPlace.Drop(ctx)) }

// end ends the routing and the place's own session once the place is over. A
// return or drop that failed leaves both, so that it can be made again.
func (r *routedPlace) end(err error) error {
	if err == nil {
		r.Close()
	}
	return err
}

func (r *routedPlace) Close() error {
	r.s.route.detach(r.key)
	if r.cell.Key() == r.key {
		r.cell.Set("")
	}
	return r.PeerPlace.Close()
}
