package dax

import (
	wsbox "github.com/ChristopherDavenport/workspace-mcp/box"
	wslanguage "github.com/ChristopherDavenport/workspace-mcp/language"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/internal/boxconfig"
)

// What a session was set up to use and the workspace it connected to does not serve,
// as the lines the model reads under "Not available:" (agent.Unavailable). A set
// nobody configured is no line. serves says whether the workspace offers a set.
// resolved is the box's resolved host config, nil outside a box.
func unavailableSets(serves func(set string) bool, languageAsked bool, resolved *boxconfig.Resolved) []agent.Unavailable {
	var out []agent.Unavailable
	if languageAsked && !serves(wslanguage.ID) {
		reason := "asked for, but this workspace does not serve them"
		if resolved != nil {
			reason = "the box host config asks for them, but the box lists no language set"
		}
		out = append(out, agent.Unavailable{Name: "language servers", Reason: reason})
	}
	if resolved == nil {
		return out
	}
	if len(resolved.Checks) > 0 && !serves(wsbox.CheckSetID) {
		out = append(out, agent.Unavailable{Name: "checks", Reason: "the box host config names checks, but the box does not serve the check set"})
	}
	if resolved.Services != nil && !serves(wsbox.ServiceSetID) {
		out = append(out, agent.Unavailable{Name: "services", Reason: "the box host config names services, but the box does not serve the service set"})
	}
	if !serves(wsbox.PeerSetID) || !serves(wsbox.PeerPlaceSetID) {
		out = append(out, agent.Unavailable{Name: "peers' own places", Reason: "the box does not serve them, so a peer made with place clone is refused and created peers share this place"})
	}
	return out
}
