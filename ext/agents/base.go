package agents

// What a side unit is built from: a created peer's configuration
// (dax-a2a's agent_create, through PeerConfig in peer.go) before its name,
// prompt, model and tools are set on it.

import (
	"strings"

	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/extension"
)

// peerPreamble is what a created peer is told on top of the main agent's
// prompt and the project's AGENTS.md, after "You are a sub-agent of
// <program>.".
const peerPreamble = "The agent that created you gives you work in messages. Carry the last one out " +
	"with the tools, then end with a short report it can act on: what you changed (files and what in " +
	"them), what you ran and its result, and anything left undone or uncertain. Others may be working in " +
	"the same project at the same time; change only the files your work is about."

// maxTurns bounds a side unit's run, a peer's answer to a message; a
// coding task takes many turns.
const maxTurns = 100

// base is the configuration a created peer is built from: a coding agent
// of its own, with every extension's tools under the parent's policy.
// peerConfig sets what is the peer's own on it: the name, the
// instructions, the model, the tools when the call names them and the
// policy hook.
//
// Its tools are the session's coding tools and the extensions'
// sub-agent tools (of memory, memory_search alone). The skill catalogue
// is left out, since the skill tool is the main agent's.
func (o Options) base(env extension.Env) agentturn.Config {
	return agentturn.Config{
		Model:           env.SubagentModel(),
		Tools:           append(env.Tools(), env.SubagentTools()...),
		MaxTurns:        maxTurns,
		Retry:           agentturn.Retry{MaxAttempts: 3},
		AfterToolCall:   env.ChildAfterToolCall(),
		BeforeTurn:      lastTurn(maxTurns, env.ChildBeforeTurn()),
		BeforeModelCall: env.ChildBeforeModelCall(),
	}
}

// ownInstructions is a created peer's own prompt: the instructions the
// agent that creates it gives, then the line that holds the peer to its
// own tools, which is not the creator's to drop; none given, the
// preamble, that line and dax's prompt (without the guides on dividing
// work, mainGuides). The kit's parts, the memory block and the AGENTS.md
// chain, are added after it in both cases, by dax-a2a.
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
