package agents

// The prompt of a created peer.

import (
	"strings"

	"github.com/ChristopherDavenport/dax/extension"
)

// peerPreamble is what a created peer is told on top of the main agent's
// prompt and the project's AGENTS.md, after "You are a sub-agent of
// <program>.".
const peerPreamble = "The agent that created you gives you work in messages. Carry the last one out " +
	"with the tools, then end with a short report it can act on: what you changed (files and what in " +
	"them), what you ran and its result, and anything left undone or uncertain. Others may be working in " +
	"the same project at the same time; change only the files your work is about."

// ownInstructions is a created peer's own prompt: the instructions the
// agent that creates it gives, then the line that holds the peer to its
// own tools, which is not the creator's to drop; none given, the
// preamble, that line and dax's prompt (without the guides on dividing
// work, mainGuides). The kit's parts, the memory block and the AGENTS.md
// chain, follow it in both cases.
func ownInstructions(env extension.Env, given string) string {
	if strings.TrimSpace(given) != "" {
		return strings.TrimSpace(given) + "\n\n" + onlyYourTools + " " + sentFiles
	}
	return "You are a sub-agent of " + env.Name() + ". " + peerPreamble + " " + onlyYourTools + " " + sentFiles + "\n\n" + env.SystemPrompt(mainGuides...)
}

// sentFiles is what a peer is told of a file a message carries (agent_send's files).
const sentFiles = "A file sent with a message is the sender's copy as it was when sent, not the file of that name in your own workspace."

// mainGuides are the extensions whose instructions guide the main agent
// in dividing its work, left out of a peer's prompt: dax-a2a's guide to
// peers. A peer is given peer tools only by name, with their
// descriptions; the guide speaks to the agent that converses with the
// person.
var mainGuides = []string{"dax-a2a"}
