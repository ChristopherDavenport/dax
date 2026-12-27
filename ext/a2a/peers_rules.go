package a2a

// What a call claims to the policy: a message to a configured agent by its name
// (PeerCall), a created peer's model; the limits of a created peer's definition
// and of a caller's loops; and the lines that tell the user of a rule that names
// a tool that is gone.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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

// The removed tools: the sub-agent tools task, removed in v0.0.80, explore,
// removed in v0.0.69, and fork; and peer_create, peer_close, peer_send and
// peers, which have other names now (newNames). task_model was task's model
// claim, as a rule of the user's or a project's may still have it.
const (
	retiredTask      = "task"
	retiredExplore   = "explore"
	retiredFork      = "fork"
	retiredCreate    = "peer_create"
	retiredClose     = "peer_close"
	retiredSend      = "peer_send"
	retiredList      = "peers"
	retiredModelCall = "task_model"
)

var retired = []string{retiredTask, retiredExplore, retiredFork, retiredCreate, retiredClose, retiredSend, retiredList}

// newNames are the names that the tools once called otherwise have now.
var newNames = map[string]string{retiredCreate: CreateTool, retiredClose: CloseTool, retiredSend: AgentSendTool, retiredList: AgentsTool}

// renamed gives those of tools that have another name now that name, and says
// of each what it is.
func renamed(tools []string) (was []string) {
	for i, n := range tools {
		if now, ok := newNames[strings.TrimSpace(n)]; ok {
			was = append(was, strings.TrimSpace(n)+" is "+now)
			tools[i] = now
		}
	}
	return was
}

// modelField is the argument agent_create names the model in.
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
		return errors.New("description: say in a line what the agent is for")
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
// over the agent's name for a PeerCall, and over the id for a ModelCall and the
// removed task_model, which no call is matched against.
func matchers() map[string]agentpolicy.ToolMatcher {
	model := agentpolicy.ToolMatcher{Match: agentpolicy.GlobMatcher(modelField)}
	return map[string]agentpolicy.ToolMatcher{
		PeerCall:  {Match: agentpolicy.GlobMatcher(nameField)},
		CloseTool: {Match: closeSubjectMatcher}, peerFilesCall: {Match: matchPeerFiles},
		ModelCall: model, retiredModelCall: model,
	}
}

// staleRules logs, once at the session's start, each rule that names a
// tool that is gone, so matches nothing with no word of why. It only
// says so: what a call gets is the policy's to decide.
//
// One is a configured agent's own tool, which each agent was until
// v0.0.71: the rule text is the agent's name, or the name with a
// specifier. The others are the retired tools a rule could name, and the task
// tool's model claim, task_model, in the user's rules, the
// project's and the ones "yes, always" saved; a name a configured agent
// has is the first's.
func staleRules(env extension.Env, names []string) {
	for _, r := range env.Rules() {
		where := r.Layer
		if r.Path != "" {
			where += ", " + r.Path
		}
		for _, n := range names {
			if namesTool(r.Text, n) {
				env.Log("[%s rule %q (%s) names the tool the agent %s was before v0.0.71, which no longer exists, so it matches nothing: write %s(%s) instead]",
					r.Effect, r.Text, where, n, PeerCall, n)
			}
		}
		i := slices.IndexFunc(retired, func(n string) bool { return namesTool(r.Text, n) && !slices.Contains(names, n) })
		var gone, instead string
		switch {
		case namesTool(r.Text, retiredModelCall) && !slices.Contains(names, retiredModelCall):
			gone, instead = "the task tool, removed in v0.0.80", "write "+ModelCall+strings.TrimPrefix(r.Text, retiredModelCall)+" instead"
			// A saved rule is not one the user wrote: it is told as what
			// will happen now, not as what to write.
			if r.Layer == "saved" {
				instead = `it was saved by "yes, always": you are asked again before an agent runs that model`
			}
		case i < 0 || retired[i] == retiredExplore || newNames[retired[i]] != "":
			continue // one with another name now is an alias of it (New)
		default:
			gone = "the " + retired[i] + " tool, which has been removed"
			if retired[i] == retiredTask {
				gone = "the task tool, removed in v0.0.80"
			}
			instead = insteadOf(r.Effect, r.Layer == "saved")
		}
		env.Log("[%s rule %q (%s) names %s, so it matches nothing: %s]", r.Effect, r.Text, where, gone, instead)
	}
}

// insteadOf is what a rule of effect that names a removed sub-agent tool is told: a
// created peer does such work now.
func insteadOf(effect string, saved bool) string {
	switch {
	case saved:
		return `it was saved by "yes, always": nothing replaces it, since the agent tools are allowed`
	case effect == "allow":
		return "nothing is needed in its place, since the agent tools are allowed"
	}
	return "write " + CreateTool + " instead"
}

// namesTool reports whether the rule text names the tool name, bare or
// with a specifier.
func namesTool(text, name string) bool {
	return text == name || strings.HasPrefix(text, name+"(")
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
