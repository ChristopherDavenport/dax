package boxplace

// This file is the places the place maker keeps, read from its state
// directory: the maker has no method that lists them.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/checkout"
)

// placeID is the form of the maker's place IDs.
var placeID = regexp.MustCompile(`^[0-9a-f]{12}$`)

// The states of a place, as its record says.
const (
	PlaceMade       = "made"
	PlaceUnmade     = "unmade"
	PlaceReturning  = "returning"
	PlaceAbandoning = "abandoning"
	PlaceEnded      = "ended"
	PlaceUnreadable = "unreadable"
)

// PlaceRecord is one place in the maker's state directory.
type PlaceRecord struct {
	ID, Location string
	Mode         agentworkspace.MakeMode
	Runtime      agentworkspace.Runtime
	Persistent   bool
	// Held is whether a process holds the place: a session over it that runs.
	Held bool
	// State is one of the Place constants.
	State string
	// Made is when the place was first held, about when it was made; zero when
	// that cannot be told.
	Made time.Time
	// Err is why an unreadable place's record cannot be read.
	Err string
}

// StateDir is where the place maker keeps its places' records with no state
// directory given, "" when there is no home directory to find it under.
func StateDir() string { return placeStateDir(Options{}) }

// Places is every place recorded in stateDir, oldest first. A directory that is
// not there holds none. A record that cannot be read is listed as unreadable.
func Places(stateDir string) ([]PlaceRecord, error) {
	entries, err := os.ReadDir(stateDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("box: the place maker's state directory: %w", err)
	}
	var out []PlaceRecord
	for _, e := range entries {
		if !e.IsDir() || !placeID.MatchString(e.Name()) {
			continue
		}
		out = append(out, placeRecord(filepath.Join(stateDir, e.Name()), e.Name()))
	}
	slices.SortStableFunc(out, func(a, b PlaceRecord) int { return a.Made.Compare(b.Made) })
	return out, nil
}

func placeRecord(dir, id string) PlaceRecord {
	p := PlaceRecord{ID: id}
	// The lock file is made when the place is first held and never written, so
	// its time is the place's. It is only tried when it is there: trying it
	// otherwise would make it.
	if info, err := os.Stat(filepath.Join(dir, "lock")); err == nil {
		p.Made = info.ModTime()
		lock, err := checkout.LockDir(dir)
		switch {
		case errors.Is(err, checkout.ErrLocked):
			p.Held = true
		case err == nil:
			_ = lock.Unlock()
		}
	}
	m, err := checkout.ReadManifest(dir)
	if err == nil && m.ID != id {
		err = errors.New("its record names another place")
	}
	if err != nil {
		p.State, p.Err = PlaceUnreadable, err.Error()
		return p
	}
	p.Location, p.Runtime, p.Persistent = m.Location, m.Runtime, m.Persistent
	p.Mode = agentworkspace.ModeClone
	if m.Mode == string(agentworkspace.ModeRW) || m.RW != nil {
		p.Mode = agentworkspace.ModeRW
	}
	switch {
	case m.Ended:
		p.State = PlaceEnded
	case !m.Made:
		p.State = PlaceUnmade
	case m.Abandoning:
		p.State = PlaceAbandoning
	case m.Returning || m.Rerun:
		p.State = PlaceReturning
	default:
		p.State = PlaceMade
	}
	return p
}
