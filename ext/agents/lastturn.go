package agents

import (
	"context"

	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
)

// lastTurnSource is the instructions layer source of the last-turn
// note on a sub-agent's record, so the note reads as composed by dax
// and never as the main agent's words. Records hold it, so it keeps the
// name of the extension that wrote it first.
const lastTurnSource = "dax.agents"

// lastTurnNote is what a sub-agent is told as its last turn starts. A
// run that calls a tool on its last turn stops with max_turns and no
// answer, and what it read is lost to the main agent; told so, it
// answers with what it has.
const lastTurnNote = "This is your last turn: after it you get no more. Call no tool. " +
	"Answer now with what you found or did, and say what is unfinished."

// lastTurn is the BeforeTurn hook of an agent whose run has max turns, which
// tells it on the last. A max of 0 is no limit.
func lastTurn(max int) func(context.Context, agentturn.TurnStartInfo) (openresponses.Items, error) {
	return func(_ context.Context, info agentturn.TurnStartInfo) (openresponses.Items, error) {
		if max <= 0 || info.Turn != max {
			return nil, nil
		}
		note, err := agentturn.WithProvenance(openresponses.UserText(lastTurnNote), agentturn.Provenance{
			Layers: []agentturn.Layer{{ID: "last-turn", Source: lastTurnSource}},
			Trust:  &agentturn.Trust{},
		})
		return openresponses.Items{note}, err
	}
}
