package agent

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/ChristopherDavenport/workspace-mcp/connect"

	"github.com/ChristopherDavenport/dax/extension"
)

// placeExec is a place's executor that only has to be told from another.
type placeExec struct {
	connect.Executor
	name string
}

// fakePeerPlace is a derived place over a placeExec.
type fakePeerPlace struct {
	handle string
	x      *placeExec
}

func (p *fakePeerPlace) Handle() string               { return p.handle }
func (p *fakePeerPlace) Secret() string               { return "" }
func (p *fakePeerPlace) Executor() connect.Executor   { return p.x }
func (p *fakePeerPlace) Return(context.Context) error { return nil }
func (p *fakePeerPlace) Drop(context.Context) error   { return nil }
func (p *fakePeerPlace) Close() error                 { return nil }

// fakePeerPlaces derives p1, p2, ... each with an executor of its own.
type fakePeerPlaces struct {
	PeerPlaces
	n int
}

func (f *fakePeerPlaces) Derive(context.Context) (PeerPlace, error) {
	f.n++
	h := fmt.Sprintf("p%d", f.n)
	return &fakePeerPlace{handle: h, x: &placeExec{name: h}}, nil
}

// TestEachPeersPlaceHasARouteOfItsOwn opens places the way created peers do,
// each through its own extension.Places of the one session: a peer's calls
// reach its own place, and a place that ends takes down no other's route.
func TestEachPeersPlaceHasARouteOfItsOwn(t *testing.T) {
	ctx := context.Background()
	route := newRouteExec(&placeExec{name: "session"})
	derived := &fakePeerPlaces{}
	// sessionEnv.Places builds one of these a call, and a peer calls it for
	// its first message.
	open := func() (*extension.PlaceCell, extension.Place) {
		t.Helper()
		cell := &extension.PlaceCell{}
		pl, err := (&places{p: derived, route: route}).Open(ctx, cell)
		if err != nil {
			t.Fatal(err)
		}
		return cell, pl
	}
	reached := func(cell *extension.PlaceCell) string {
		t.Helper()
		x, err := route.to(extension.WithPlaceCell(ctx, cell))
		if err != nil {
			return "error: " + err.Error()
		}
		return x.(*placeExec).name
	}

	cell1, _ := open()
	cell2, place2 := open()
	cell3, _ := open()
	if cell1.Key() == cell2.Key() || cell2.Key() == cell3.Key() || cell1.Key() == cell3.Key() {
		t.Fatalf("places share a route key: %q, %q, %q", cell1.Key(), cell2.Key(), cell3.Key())
	}
	for i, cell := range []*extension.PlaceCell{cell1, cell2, cell3} {
		if got, want := reached(cell), fmt.Sprintf("p%d", i+1); got != want {
			t.Errorf("peer %d's call reached %s, want %s", i+1, got, want)
		}
	}

	// The second place returns: its peer has no place, the others keep theirs.
	if err := place2.Return(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := route.to(extension.WithPlaceCell(ctx, cell2)); !errors.Is(err, errNoPlace) {
		t.Errorf("a call for the returned place: err = %v, want errNoPlace", err)
	}
	if got := reached(cell1); got != "p1" {
		t.Errorf("after place 2 returned, peer 1's call reached %s, want p1", got)
	}
	if got := reached(cell3); got != "p3" {
		t.Errorf("after place 2 returned, peer 3's call reached %s, want p3", got)
	}

	// A place opened after one ended does not take a key still in use.
	cell4, _ := open()
	if got := reached(cell4); got != "p4" {
		t.Errorf("peer 4's call reached %s, want p4", got)
	}
	if got := reached(cell1); got != "p1" {
		t.Errorf("after place 4 opened, peer 1's call reached %s, want p1", got)
	}
	if got := reached(nil); got != "session" {
		t.Errorf("a call with no cell reached %s, want the session's executor", got)
	}
}
