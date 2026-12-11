package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/extension"
)

// A sub-agent call names its model: subagent (the default), main, or a
// model id as the session's provider spells it, for work that wants
// another model, a review pass say. The two roles are the session's
// configured models, which the user chose and which are priced at
// start. Any other id is the model's own choice of where the user's
// money goes, so the call claims it (ModelCall) and dax-agents' rules
// ask; a user's rule allows a model by name, task_model(<id>).

// ModelCall is the call a task or explore call naming a model other
// than the session's two is decided as, beside the call itself: its
// one argument is model, the id, which a rule's specifier matches as a
// glob (task_model(claude-opus-*)). It is a name dax-agents owns, not a
// tool the model is offered.
const ModelCall = "task_model"

// modelField is the argument both tools name the model in.
const modelField = "model"

// modelMatchers are how a rule's specifier matches a ModelCall: a glob
// over the id.
func modelMatchers() map[string]agentpolicy.ToolMatcher {
	return map[string]agentpolicy.ToolMatcher{ModelCall: {Match: agentpolicy.GlobMatcher(modelField)}}
}

// spelled ends a sub-agent tool's description with the names of the
// models the session was configured with, so the model sees how the
// provider spells an id before it names another. It says nothing of
// which is in force: the description is fixed when the session is
// assembled, and /model moves on.
func spelled(main, sub string) string {
	if main == "" {
		return ""
	}
	if sub == "" || sub == main {
		return " A model id is spelled as this provider spells " + main + "."
	}
	return " A model id is spelled as this provider spells " + main + " and " + sub + "."
}

// modelOf is the model a call's arguments name, "" for none. It
// refuses a key that is model in another case, which the tool's
// decoder would take for it: the claim and the run read the same
// argument or neither does.
func modelOf(args json.RawMessage) (string, error) {
	if len(bytes.TrimSpace(args)) == 0 {
		return "", nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(args, &m); err != nil {
		return "", nil // not an object: the tool's decoder refuses it
	}
	for k := range m {
		if k != modelField && strings.EqualFold(k, modelField) {
			return "", fmt.Errorf("argument %q is %q in another case; write it once, as %q", k, modelField, modelField)
		}
	}
	raw, ok := m[modelField]
	if !ok {
		return "", nil
	}
	var id string
	if err := json.Unmarshal(raw, &id); err != nil {
		return "", fmt.Errorf("%s: want a string", modelField)
	}
	return id, nil
}

// configured reports whether id names one of the session's two models:
// a role, or the name either is spelled with now.
func (o Options) configured(env extension.Env, id string) bool {
	switch id {
	case "", "subagent", "main":
		return true
	}
	main, _ := env.Live()
	sub, _ := o.now(env)
	return id == main || id == sub
}

// pick is cfg for one sub-agent call on the model id names, with the
// effort /think sets now fitted to it. An id the session's provider
// does not know fails the child's first request with the provider's
// own error, at once and at no cost. Under a cost limit an id with no
// price is refused here, before the child starts: one call to an
// unpriced model would stop every later call of the session.
func (o Options) pick(ctx context.Context, env extension.Env, cfg agentturn.Config, id string) (agentturn.Config, error) {
	sub, think := o.now(env)
	main, _ := env.Live()
	switch id {
	case "", "subagent":
		return call(ctx, env, cfg, sub, think), nil
	case "main":
		return call(ctx, env, cfg, main, think), nil
	}
	if strings.TrimSpace(id) != id || strings.ContainsAny(id, " \t\r\n") {
		return cfg, fmt.Errorf("model %q: want subagent, main or a model id as the provider spells it", id)
	}
	if err := env.Priced(id); err != nil {
		return cfg, err
	}
	return call(ctx, env, cfg, id, think), nil
}

// facts is the claim of a task or explore call: the call itself and,
// when it names a model that is not one of the session's two, a
// ModelCall of that id, which is what the policy is asked about. The
// call is decided before the child starts, in the main agent's run, so
// a background call's question reaches the person as a foreground
// one's does.
func (o Options) facts(env extension.Env) func(context.Context, json.RawMessage) (agenttool.Facts, error) {
	return func(_ context.Context, args json.RawMessage) (agenttool.Facts, error) {
		if err := contextGone(args); err != nil {
			return agenttool.Facts{}, err
		}
		id, err := modelOf(args)
		if err != nil {
			return agenttool.Facts{}, err
		}
		if o.configured(env, id) {
			return agenttool.Facts{}, nil
		}
		margs, err := json.Marshal(map[string]string{modelField: id})
		if err != nil {
			return agenttool.Facts{}, err
		}
		return agenttool.Facts{Calls: []agenttool.FactCall{
			{Args: args},
			{Tool: ModelCall, Args: margs, Text: "run a sub-agent on model " + id},
		}}, nil
	}
}
