package boxplace

// This file is the mode a made place was made in. It is not in the make's
// answer, and a found persistent place keeps its own whatever a session asks,
// so it is read from the record the place maker keeps of the place.

import (
	"os"
	"path/filepath"

	agentworkspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/checkout"
)

// placeStateDir is where the place maker keeps its places' records:
// o.StateDir, or for an empty one the maker's own default, which checkout does
// not export. A default worked out wrongly finds no record, and a place with
// none is of no known mode.
func placeStateDir(o Options) string {
	if o.StateDir != "" {
		return o.StateDir
	}
	if v := os.Getenv("XDG_STATE_HOME"); v != "" && filepath.IsAbs(v) {
		return filepath.Join(v, "agentworkspace", "checkout")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "state", "agentworkspace", "checkout")
}

// PlaceMode is the mode the maker made the place id in, clone or rw, as its
// record says, and "" when that cannot be read or says another.
func (s *Server) PlaceMode(id string) agentworkspace.MakeMode {
	if s.stateDir == "" || id == "" || id == "." || id == ".." || id != filepath.Base(id) {
		return ""
	}
	m, err := checkout.ReadManifest(filepath.Join(s.stateDir, id))
	if err != nil || m.ID != id {
		return ""
	}
	switch m.Mode {
	// The record names rw alone: a clone's says nothing, and has no rw plan.
	case "", string(agentworkspace.ModeClone):
		if m.RW != nil {
			return agentworkspace.ModeRW
		}
		return agentworkspace.ModeClone
	case string(agentworkspace.ModeRW):
		return agentworkspace.ModeRW
	}
	return ""
}
