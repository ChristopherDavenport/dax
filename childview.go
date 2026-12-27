package dax

// This file is what dax tells the terminal client of a session's
// children, which it lists (ctrl+x) and opens to watch.

import (
	"strconv"

	"github.com/ChristopherDavenport/agentconsole/view"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/memory"
)

// childLabel is dax's name for the child session l links
// (console.WithChildLabel), shared by the local client and dax attach: a
// created peer's conversation by its peer and what is its own of the context
// ID, and the memory
// pass. "" leaves the name to the client, which names any other child,
// such as a recorded fork's, by the call that made it. A configured
// remote peer publishes no session, and its link says no name. It runs
// at each layout, so it reads only l.
func childLabel(l view.Link) string {
	if peer, generation, conversation, ok := daxa2a.ParseSpawnID(l.SpawnID); ok {
		if generation > 0 {
			peer += " (" + strconv.Itoa(generation+1) + ")"
		}
		return peer + " · " + conversation
	}
	if l.SpawnID == memory.PassSpawnID {
		return "memory pass"
	}
	return ""
}
