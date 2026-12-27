package a2a

// What a message claims to the policy: a configured agent's by its name
// (PeerCall, which agent_send and agent_cancel claim, agents.go), and a
// created peer's its files.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/openresponses"
)

// PeerCall is the call a message to a configured agent, or a cancel of its
// task, is decided as, beside the call itself: its one argument is name, the
// agent's, which a rule's specifier matches as a glob (peer(staging),
// peer(*)). It is a name dax-a2a owns, not a tool the model is offered.
// dax-a2a's rules ask about it, so every message to a configured agent
// asks unless the user allowed that agent.
const PeerCall = "peer"

// The argument a PeerCall names the agent in, and the one peer_send names a
// peer in.
const (
	nameField = "name"
	peerField = "peer"
)

// peerMatchers are how a rule's specifier matches a PeerCall, a glob
// over the peer's name, and a peerFilesCall.
func peerMatchers() map[string]agentpolicy.ToolMatcher {
	return map[string]agentpolicy.ToolMatcher{PeerCall: {Match: agentpolicy.GlobMatcher(nameField)}, peerFilesCall: {Match: matchPeerFiles}}
}

// remember gives the peers the conversations the session's path records:
// each spawn ID of a subsession, for the peer that chooses that ID for its
// label. The caller holds c.mu.
func (c *peerSet) remember(spawned []string) {
	for _, id := range spawned {
		name, gen, label, ok := ParseSpawnID(id)
		if !ok {
			continue
		}
		p := c.peers[name]
		if p == nil || p.gen != gen || p.choose(label) != id {
			continue
		}
		p.mu.Lock()
		p.contexts[label], p.recorded[label] = id, true
		p.mu.Unlock()
	}
}

// peerArg is the peer a peer_send call names, "" for none (namedArg).
func peerArg(args json.RawMessage) (string, error) { return namedArg(args, peerField) }

// namedArg is the string a call's argument field names a peer or an agent in,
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

// facts is the claim of a peer_send call: nothing for a message with no file,
// since a peer acts under this session's policy and each call it makes is
// decided there, and else the call itself and what its files claim
// (fileCalls).
//
// A message to sender claims nothing, and nor does one a loop that reaches
// sender alone cannot send: nobody is asked before the tool refuses it.
// Arguments that cannot be read claim nothing, and the tool refuses the call.
func (c *peerSet) facts(ctx context.Context, args json.RawMessage) (agenttool.Facts, error) {
	name, err := peerArg(args)
	if err != nil {
		return agenttool.Facts{}, err
	}
	if name == SenderPeer || c.senderOnly() {
		return agenttool.Facts{}, nil
	}
	a, err := agenttool.Decode[sendArgs](args)
	if err != nil || len(a.Files) == 0 {
		return agenttool.Facts{}, nil
	}
	files, _, err := c.fileCalls(ctx, a.Files)
	if err != nil {
		return agenttool.Facts{}, err
	}
	return agenttool.Facts{Calls: append([]agenttool.FactCall{{Args: args}}, files...)}, nil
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
