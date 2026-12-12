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
	maxCreated         = 16
)

// createFacts is the claim of a peer_create call: the call itself and,
// when it names a model the user did not choose (not an entry, by name
// or id, nor the sub-agent model: agents.Options.Configured), a
// ModelCall of that id, asked about as task's task_model is, since it
// can raise what the session spends. A key that is model in another
// case is refused (agents.ModelOf), and the tool refuses it again.
func (c *peerSet) createFacts(_ context.Context, args json.RawMessage) (agenttool.Facts, error) {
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

// subDefault is the sub-agent default as the session has it at
// assembly, decided as dax-agents decides whether task is offered: the
// catalogue's Default entry's name, else with no catalogue the session's
// sub-agent model (/model subagent, a record's), else o.Model; "" for
// none, when peer_create is not offered.
func subDefault(o agents.Options, env extension.Env) string {
	for _, e := range o.Models {
		if e.Default {
			return e.Name
		}
	}
	if len(o.Models) > 0 {
		return ""
	}
	if sub := env.SubagentLive(); sub != "" {
		return sub
	}
	return o.Model
}

// modelDesc is the description of peer_create's model argument, the
// same text task's has (dax-agents' modelDesc): the catalogue's
// entries, sorted by name, each "name (provider): use" with the default
// marked, or with no catalogue the sub-agent model as the default, then
// any other id. It is fixed when the session is assembled and the same
// for the same configuration, so the prefix stays cached.
func modelDesc(o agents.Options, env extension.Env) string {
	var b strings.Builder
	if len(o.Models) > 0 {
		es := slices.Clone(o.Models)
		slices.SortFunc(es, func(a, b agents.ModelEntry) int { return strings.Compare(a.Name, b.Name) })
		b.WriteString("The model the sub-agent runs, by the name of one of these entries: ")
		for i, e := range es {
			if i > 0 {
				b.WriteString("; ")
			}
			b.WriteString(e.Name)
			if e.Provider != "" {
				b.WriteString(" (" + e.Provider + ")")
			}
			b.WriteString(": " + e.Use)
			if e.Default {
				b.WriteString(" (default)")
			}
		}
		b.WriteString(". ")
	} else if sub := subDefault(o, env); sub != "" {
		b.WriteString("The model the sub-agent runs: " + sub + " (default), the sub-agent model. ")
	}
	b.WriteString("Or a model id as the provider spells it, which asks the user first")
	return b.String()
}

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

// mainOnly refuses tool in a run that is not the session's main
// conversation: an A2A caller's, a peer's own (its runs carry the
// conversation as their owner, peers_end.go's record), a sub-agent's or
// a fork's (agents.Nested). peer_create and peer_send are the main
// conversation's: a created peer lasts for the session, a conversation
// is one sequence the session keeps, and a held or background task is
// mirrored by a task of the main agent's, which no child has.
func (c *peerSet) mainOnly(ctx context.Context, tool string) error {
	const why = "peers are the session's main conversation's to create and converse with"
	if _, caller := c.env.Caller(ctx); caller {
		return fmt.Errorf("%s is refused to an A2A caller's conversation: %s", tool, why)
	}
	if extension.OwnerFrom(ctx) != "" {
		return fmt.Errorf("%s is refused in a peer's own run: %s; say in your answer what you need of another peer", tool, why)
	}
	if agents.Nested(ctx) {
		return fmt.Errorf("%s is refused to a sub-agent and a fork: %s; say in your answer what to send or create", tool, why)
	}
	return nil
}

// created counts the created peers. The caller holds c.mu.
func (c *peerSet) created() int {
	n := 0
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
