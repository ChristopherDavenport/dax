package boxplace

// This file is the mode a made place was made in. It is not in the make's
// answer, and a found persistent place keeps its own whatever a session asks,
// so it is read from the record the place maker keeps of the place.

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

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

// placeDirExists says whether the maker's state directory still holds the place's
// directory (<state dir>/<id>), as workspace-mcp's own box command does: an error
// other than absence counts as present, so a record is never removed on a doubt, and
// so does an id that is no plain name (nothing is looked up below or outside the
// state directory). With no state directory it is nil.
func placeDirExists(state string) func(string) bool {
	if state == "" {
		return nil
	}
	return func(id string) bool {
		if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\`+"\x00") || filepath.Base(id) != id {
			return true
		}
		_, err := os.Stat(filepath.Join(state, id))
		return err == nil || !errors.Is(err, fs.ErrNotExist)
	}
}
