package a2a

// What peer_create and peer_send take and who may call them: the model
// claim of a created peer, the limits of its definition, the runs that
// may not create or send, and the line that tells the user of a rule
// that names a configured peer's tool of before v0.0.71.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
)

// ModelCall is the call a peer_create naming a model other than the
// session's two is decided as, beside the call itself: its one argument
// is model, the id, which a rule's specifier matches as a glob
// (peer_model(claude-opus-*)). It is dax-a2a's own name, as task_model
// is dax-agents': a claim names only its own extension's tools, so a
// user's task_model(...) allow does not cover a peer, nor peer_model(...)
// a task.
const ModelCall = "peer_model"

// modelField is the argument peer_create names the model in.
const modelField = "model"

// The limits of a created peer.
const (
	maxPeerDescription = 200
	maxInstructions    = 32 << 10
	maxCreated         = 256
)

// createFacts is the claim of a peer_create call: the call itself and,
// when it names a model the user did not choose (not an entry, by name
// or id, nor the sub-agent model: agents.Options.Configured), a
// ModelCall of that id, asked about as task's task_model is, since it
// can raise what the session spends. A key that is model in another
// case is refused (agents.ModelOf), and the tool refuses it again.
func (c *hub) createFacts(_ context.Context, args json.RawMessage) (agenttool.Facts, error) {
	id, err := agents.ModelOf(args)
	if err != nil {
		return agenttool.Facts{}, err
	}
	if c.sub.Configured(c.env, id) {
		return agenttool.Facts{}, nil
	}
	margs, err := json.Marshal(map[string]string{modelField: id})
	if err != nil {
		return agenttool.Facts{}, err
	}
	return agenttool.Facts{Calls: []agenttool.FactCall{
		{Args: args},
		{Tool: ModelCall, Args: margs, Text: "run a peer on model " + id},
	}}, nil
}

// roles are the names a created peer's model once took for the
// session's two models. A call naming one is refused (dax-agents'
// pick); a definition on the record naming one is built again on the
// model it resolved to (restore).
var roles = []string{"main", "subagent"}

// withModelDesc is schema with its model property's description set to
// desc, which a struct tag cannot say.
func withModelDesc(schema json.RawMessage, desc string) json.RawMessage {
	var s map[string]json.RawMessage
	if json.Unmarshal(schema, &s) != nil {
		return schema
	}
	var props map[string]json.RawMessage
	if json.Unmarshal(s["properties"], &props) != nil {
		return schema
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(props[modelField], &m) != nil {
		return schema
	}
	m["description"], _ = json.Marshal(desc)
	props[modelField], _ = json.Marshal(m)
	s["properties"], _ = json.Marshal(props)
	out, err := json.Marshal(s)
	if err != nil {
		return schema
	}
	return out
}

// checkDefinition refuses a definition past the limits.
func checkDefinition(a createArgs) error {
	switch d := strings.TrimSpace(a.Description); {
	case d == "":
		return errors.New("description: say in a line what the peer is for")
	case strings.ContainsAny(d, "\r\n"):
		return errors.New("description: one line; put the rest in instructions")
	case len(d) > maxPeerDescription:
		return fmt.Errorf("description: %d bytes, at most %d; put the rest in instructions", len(d), maxPeerDescription)
	}
	if len(a.Instructions) > maxInstructions {
		return fmt.Errorf("instructions: %d bytes, at most %d", len(a.Instructions), maxInstructions)
	}
	return nil
}

// allowed refuses tool in a run that may not create peers or converse
// with them: an A2A caller's conversation. A peer's own run is a loop of
// its own, with the peers it created (peers_loops.go).
func (c *peerSet) allowed(ctx context.Context, tool string) error {
	if _, caller := c.env.Caller(ctx); caller {
		return fmt.Errorf("%s is refused to an A2A caller's conversation: peers are the session's own conversations' to create and converse with", tool)
	}
	return nil
}

// created counts the created peers, built or not. The caller holds c.mu.
func (c *peerSet) created() int {
	n := len(c.defs)
	for _, p := range c.peers {
		if !p.outlives {
			n++
		}
	}
	return n
}

// withModelMatcher adds to ms how a rule's specifier matches a ModelCall: a
// glob over the id.
func withModelMatcher(ms map[string]agentpolicy.ToolMatcher) map[string]agentpolicy.ToolMatcher {
	ms[ModelCall] = agentpolicy.ToolMatcher{Match: agentpolicy.GlobMatcher(modelField)}
	return ms
}

// staleRules logs, once at the session's start, each rule of the user's
// or the project's that names a configured peer's own tool, which each
// peer was until v0.0.71: the rule text is the peer's name, or the name
// with a specifier. Nothing has that name now, so the rule matches
// nothing and the peer asks with no word of why. It only says so: what
// a call gets is the policy's to decide.
func staleRules(env extension.Env, names []string) {
	for _, r := range env.Rules() {
		for _, n := range names {
			if r.Text != n && !strings.HasPrefix(r.Text, n+"(") {
				continue
			}
			where := r.Layer
			if r.Path != "" {
				where += ", " + r.Path
			}
			env.Log("[%s rule %q (%s) names the tool the peer %s was before v0.0.71, which no longer exists, so it matches nothing: write %s(%s) instead]",
				r.Effect, r.Text, where, n, PeerCall, n)
		}
	}
}
