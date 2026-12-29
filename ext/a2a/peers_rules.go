package a2a

// What a call claims to the policy: a message to a configured agent by its name
// (PeerCall), a created peer's model; the limits of a created peer's definition
// and of a caller's loops; and the error for a rule on a tool's old name.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
)

// PeerCall is the call a message to a configured agent, or a cancel of its
// task, is decided as, beside the call itself: its one argument is name, the
// agent's, which a rule's specifier matches as a glob (peer(staging),
// peer(*)). It is a name dax-a2a owns, not a tool the model is offered.
// dax-a2a's rules ask about it, so every message to a configured agent
// asks unless the user allowed that agent.
const PeerCall = "peer"

// nameField is the argument a PeerCall and a peerFilesCall name the agent in, and
// agent_create and agent_close the peer.
const nameField = "name"

// ModelCall is the call an agent_create naming a model other than the
// session's two is decided as, beside the call itself: its one argument
// is model, the id, which a rule's specifier matches as a glob
// (peer_model(claude-opus-*)). It is a name dax-a2a owns, not a tool the
// model is offered.
const ModelCall = "peer_model"

// retired are the tools of older records: the sub-agent tools, and those that have
// other names now (newNames).
var retired = []string{"task", "explore", "fork", "peer_create", "peer_close", "peer_send", "peers"}

// newNames are the names that the tools of up to v0.0.112 have now.
var newNames = map[string]string{"peer_create": CreateTool, "peer_close": CloseTool, "peer_send": AgentSendTool, "peers": AgentsTool}

// oldRule is an error for the first of rules that names a tool by a name it had: it
// would match nothing, a deny too. One that "yes, always" saved is no such: it only
// allows, so the call asks again.
func oldRule(rules []extension.Rule) error {
	for _, r := range rules {
		tool, spec, has := strings.Cut(r.Text, "(")
		now, old := newNames[tool]
		if !old || r.Layer == "saved" {
			continue
		}
		if has {
			spec = "(" + spec
		}
		return fmt.Errorf("the %s rule %q (%s) names a tool that is called %s now: write %s", r.Effect, r.Text, strings.TrimSuffix(r.Layer+", "+r.Path, ", "), now, now+spec)
	}
	return nil
}

// modelField is the argument agent_create names the model in.
const modelField = "model"

// The limits of a created peer.
const (
	maxInstructions = 32 << 10
	maxCreated      = 256
)

// What an A2A caller's conversation may have, since its caller, not the
// person, asks for it: the peers it creates, and the conversations with
// peers kept in memory over every caller (hub.roomLocked).
const (
	maxCallerCreated = 16
	maxCallerSets    = 64
)

// createFacts is the claim of an agent_create call: the call itself and,
// when it names a model the user did not choose (not an entry, by name
// or id, nor the sub-agent model: agents.Options.Configured), a
// ModelCall of that id, which is asked about, since it can raise what
// the session spends. A key that is model in another
// case is refused (agents.ModelOf), and the tool refuses it again.
func (c *hub) createFacts(_ context.Context, args json.RawMessage) (agenttool.Facts, error) {
	id, err := agents.ModelOf(args)
	if err != nil {
		return agenttool.Facts{}, err
	}
	// The call itself, saying the events a peer is to be woken by and the
	// peers it is handed: a question about it names them. Arguments the tool
	// cannot read it refuses itself.
	self := agenttool.FactCall{Args: args}
	var a struct {
		Events toolList `json:"events"`
		Peers  toolList `json:"agents"`
	}
	if json.Unmarshal(args, &a) == nil {
		var what []string
		if len(a.Events) > 0 {
			what = append(what, "woken by the events "+quotedNames(a.Events))
		}
		if len(a.Peers) > 0 {
			what = append(what, "given the agents "+quotedNames(a.Peers))
		}
		if what != nil {
			self.Text = "create an agent " + strings.Join(what, " and ")
		}
	}
	if c.sub.Configured(c.env, id) {
		if self.Text == "" {
			return agenttool.Facts{}, nil
		}
		return agenttool.Facts{Calls: []agenttool.FactCall{self}}, nil
	}
	margs, err := json.Marshal(map[string]string{modelField: id})
	if err != nil {
		return agenttool.Facts{}, err
	}
	return agenttool.Facts{Calls: []agenttool.FactCall{
		self,
		{Tool: ModelCall, Args: margs, Text: "run an agent on model " + id},
	}}, nil
}

// namedArg is the string a call's argument field names an agent in,
// "" for none. A key that is field, files or one of others in another case is
// refused: the tool's decoder would take it as that, and what the call claims,
// or may name, would have been read without it.
func namedArg(args json.RawMessage, field string, others ...string) (string, error) {
	if len(bytes.TrimSpace(args)) == 0 {
		return "", nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(args, &m); err != nil {
		return "", nil // not an object: the tool's decoder refuses it
	}
	for k := range m {
		for _, f := range append([]string{field, filesField}, others...) {
			if k != f && strings.EqualFold(k, f) {
				return "", fmt.Errorf("argument %q is %q in another case; write it once, as %q", k, f, f)
			}
		}
	}
	raw, ok := m[field]
	if !ok {
		return "", nil
	}
	var name string
	if err := json.Unmarshal(raw, &name); err != nil {
		return "", fmt.Errorf("%s: want a string", field)
	}
	return name, nil
}

// matchers are how a rule's specifier matches what the extension claims: a glob
// over the agent's name for a PeerCall, and over the id for a ModelCall.
func matchers() map[string]agentpolicy.ToolMatcher {
	return map[string]agentpolicy.ToolMatcher{
		PeerCall:  {Match: agentpolicy.GlobMatcher(nameField)},
		CloseTool: {Match: closeSubjectMatcher}, peerFilesCall: {Match: matchPeerFiles},
		ModelCall: {Match: agentpolicy.GlobMatcher(modelField)},
	}
}

// appendText ends res with s, as text of its own.
func appendText(res *agenttool.Result, s string) {
	switch {
	case len(res.Output.Parts) > 0:
		res.Output.Parts = append(res.Output.Parts, &openresponses.Text{Text: "\n\n" + s})
	case res.Output.Text != "":
		res.Output.Text += "\n\n" + s
	default:
		res.Output.Text = s
	}
}
