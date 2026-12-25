package a2a

// What peer_create and peer_send take and who may call them: the model
// claim of a created peer, the limits of its definition and of a caller's
// loops, and the lines that tell the user of a rule that names a tool
// that is gone.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
)

// ModelCall is the call a peer_create naming a model other than the
// session's two is decided as, beside the call itself: its one argument
// is model, the id, which a rule's specifier matches as a glob
// (peer_model(claude-opus-*)). It is a name dax-a2a owns, not a tool the
// model is offered.
const ModelCall = "peer_model"

// The removed sub-agent tools: task, removed in v0.0.80, explore, removed
// in v0.0.69, and fork. task_model was task's model claim, as a rule of
// the user's or a project's may still have it.
const (
	retiredTask      = "task"
	retiredExplore   = "explore"
	retiredFork      = "fork"
	retiredModelCall = "task_model"
)

// modelField is the argument peer_create names the model in.
const modelField = "model"

// The limits of a created peer.
const (
	maxPeerDescription = 200
	maxInstructions    = 32 << 10
	maxCreated         = 256
)

// What an A2A caller's conversation may have, since its caller, not the
// person, asks for it: the peers it creates, and the conversations with
// peers kept in memory over every caller (hub.roomLocked).
const (
	maxCallerCreated = 16
	maxCallerSets    = 64
)

// createFacts is the claim of a peer_create call: the call itself and,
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
		Peers  toolList `json:"peers"`
	}
	if json.Unmarshal(args, &a) == nil {
		var what []string
		if len(a.Events) > 0 {
			what = append(what, "woken by the events "+quotedNames(a.Events))
		}
		if len(a.Peers) > 0 {
			what = append(what, "given the peers "+quotedNames(a.Peers))
		}
		if what != nil {
			self.Text = "create a peer " + strings.Join(what, " and ")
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
		{Tool: ModelCall, Args: margs, Text: "run a peer on model " + id},
	}}, nil
}

// roles are the names a created peer's model once took for the
// session's two models. A call naming one is refused (ext/agents'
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

// withoutProperty is schema without the property name.
func withoutProperty(schema json.RawMessage, name string) json.RawMessage {
	var s map[string]any
	if json.Unmarshal(schema, &s) != nil {
		return schema
	}
	if props, ok := s["properties"].(map[string]any); ok {
		delete(props, name)
	}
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

// withModelMatchers adds to ms how a rule's specifier matches a
// ModelCall, and the removed task_model, which no call is matched
// against: a glob over the id.
func withModelMatchers(ms map[string]agentpolicy.ToolMatcher) map[string]agentpolicy.ToolMatcher {
	ms[ModelCall] = agentpolicy.ToolMatcher{Match: agentpolicy.GlobMatcher(modelField)}
	ms[retiredModelCall] = ms[ModelCall]
	return ms
}

// staleRules logs, once at the session's start, each rule that names a
// tool that is gone, so matches nothing with no word of why. It only
// says so: what a call gets is the policy's to decide.
//
// One is a configured peer's own tool, which each peer was until
// v0.0.71: the rule text is the peer's name, or the name with a
// specifier. The others are the fork tool, and the task tool, removed in
// v0.0.80, with its model claim, task_model, in the user's rules, the
// project's and the ones "yes, always" saved; a name a configured peer
// has is the first's.
func staleRules(env extension.Env, names []string) {
	for _, r := range env.Rules() {
		where := r.Layer
		if r.Path != "" {
			where += ", " + r.Path
		}
		for _, n := range names {
			if namesTool(r.Text, n) {
				env.Log("[%s rule %q (%s) names the tool the peer %s was before v0.0.71, which no longer exists, so it matches nothing: write %s(%s) instead]",
					r.Effect, r.Text, where, n, PeerCall, n)
			}
		}
		// A saved rule is not one the user wrote: it is told as what
		// will happen now, not as what to write.
		saved := r.Layer == "saved"
		gone := "the task tool, removed in v0.0.80"
		var instead string
		switch {
		case namesTool(r.Text, retiredModelCall) && !slices.Contains(names, retiredModelCall):
			instead = "write " + ModelCall + strings.TrimPrefix(r.Text, retiredModelCall) + " instead"
			if saved {
				instead = `it was saved by "yes, always": you are asked again before a peer runs that model`
			}
		case namesTool(r.Text, retiredTask) && !slices.Contains(names, retiredTask):
			instead = insteadOfSubAgent(r.Effect, saved)
		case namesTool(r.Text, retiredFork) && !slices.Contains(names, retiredFork):
			gone = "the fork tool, which has been removed"
			instead = insteadOfSubAgent(r.Effect, saved)
		default:
			continue
		}
		env.Log("[%s rule %q (%s) names %s, so it matches nothing: %s]", r.Effect, r.Text, where, gone, instead)
	}
}

// insteadOfSubAgent is what a rule of effect that names a removed
// sub-agent tool is told: a created peer does such work now.
func insteadOfSubAgent(effect string, saved bool) string {
	switch {
	case saved:
		return `it was saved by "yes, always": nothing replaces it, since the peer tools are allowed`
	case effect == "allow":
		return "nothing is needed in its place, since the peer tools are allowed"
	}
	return "write " + CreateTool + " instead"
}

// namesTool reports whether the rule text names the tool name, bare or
// with a specifier.
func namesTool(text, name string) bool {
	return text == name || strings.HasPrefix(text, name+"(")
}
