package agents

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
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
)

// A sub-agent call names its model: an entry of the user's catalogue
// (Options.Models) by its name, or a model id as the provider spells
// it, for work that wants another model, a review pass say. A call
// naming none gets the sub-agent default: the catalogue's Default
// entry, or with no catalogue the configured sub-agent model
// (Options.Model, or the session's /model subagent). The entries, and
// the sub-agent model, are what the user chose and priced; any other
// id is the model's own choice of where the user's money goes, so the
// call claims it (ModelCall) and dax-agents' rules ask; a user's rule
// allows a model by name, task_model(<id>). There are no roles: main
// and subagent are refused, naming the entries, since the primary's
// model runs a side unit only when the user lists it.

// ModelCall is the call a task call naming a model other
// than the session's two is decided as, beside the call itself: its
// one argument is model, the id, which a rule's specifier matches as a
// glob (task_model(claude-opus-*)). It is a name dax-agents owns, not a
// tool the model is offered.
const ModelCall = "task_model"

// roles are the names a sub-agent call once took for the session's two
// models, refused now with the entries named.
var roles = []string{"main", "subagent"}

// modelField is the argument both tools name the model in.
const modelField = "model"

// modelMatchers are how a rule's specifier matches a ModelCall: a glob
// over the id.
func modelMatchers() map[string]agentpolicy.ToolMatcher {
	return map[string]agentpolicy.ToolMatcher{ModelCall: {Match: agentpolicy.GlobMatcher(modelField)}}
}

// modelDesc is the description of task's model argument: the
// catalogue's entries, sorted by name, each "name (provider): use" with
// the default marked, or with no catalogue the sub-agent model as the
// default, then any other id. It is fixed when the session is
// assembled and the same for the same configuration, so the prefix
// stays cached; /model moves on without it.
func (o Options) modelDesc(env extension.Env) string {
	var b strings.Builder
	if len(o.Models) > 0 {
		b.WriteString("The model the sub-agent runs, by the name of one of these entries: ")
		for i, e := range o.sorted() {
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
	} else if sub := o.fallback(env); sub != "" {
		b.WriteString("The model the sub-agent runs: " + sub + " (default), the sub-agent model. ")
	}
	b.WriteString("Or a model id as the provider spells it, which asks the user first")
	return b.String()
}

// ModelDescription is the description of a side unit's model argument,
// task's and a created peer's alike (dax-a2a's peer_create), so the two
// read the same.
func (o Options) ModelDescription(env extension.Env) string { return o.modelDesc(env) }

// SubagentDefault is the sub-agent default as the session has it at
// assembly; "" when there is none, and so no side units: task is not
// offered, nor dax-a2a's peer_create.
func (o Options) SubagentDefault(env extension.Env) string { return o.fallback(env) }

// sorted are the catalogue's entries by name.
func (o Options) sorted() []ModelEntry {
	es := slices.Clone(o.Models)
	slices.SortFunc(es, func(a, b ModelEntry) int { return strings.Compare(a.Name, b.Name) })
	return es
}

// entry is the catalogue's entry of that name.
func (o Options) entry(name string) (ModelEntry, bool) {
	for _, e := range o.Models {
		if e.Name == name {
			return e, true
		}
	}
	return ModelEntry{}, false
}

// fallback is the sub-agent default as the session has it at assembly:
// the catalogue's Default entry's name, else the session's sub-agent
// model (/model subagent, a record's), else Options.Model; "" for none,
// when task is not offered.
func (o Options) fallback(env extension.Env) string {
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

// roleRefused is the error of a call naming a role.
func (o Options) roleRefused(id string) error {
	var names []string
	for _, e := range o.sorted() {
		names = append(names, e.Name)
	}
	if len(names) == 0 {
		return fmt.Errorf("model %q: there are no roles; leave model out for the sub-agent model, or name a model id as the provider spells it", id)
	}
	return fmt.Errorf("model %q: there are no roles; name one of the entries %s, or a model id as the provider spells it", id, strings.Join(names, ", "))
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

// configured reports whether id is one the user chose: none (the
// default), an entry's name or model id, or with no catalogue the
// sub-agent model. A role is counted too: the call is refused when it
// runs (pick), with nothing to ask. The primary's model is not counted
// unless the catalogue lists it.
func (o Options) configured(env extension.Env, id string) bool {
	if id == "" || slices.Contains(roles, id) {
		return true
	}
	for _, e := range o.Models {
		if id == e.Name || id == e.Model {
			return true
		}
	}
	if len(o.Models) > 0 {
		return false
	}
	sub, _ := o.now(env)
	return id == sub || id == o.Model
}

// pick is cfg for one sub-agent call on the model id names: an entry
// by its name runs its model id with its effort and think, anything
// else the id with the effort /think sets now fitted to it. The
// streamer stays the session's, which routes by id. An id the session's
// provider does not know fails the child's first request with the
// provider's own error, at once and at no cost. Under a cost limit an
// id with no price is refused here, before the child starts: one call
// to an unpriced model would stop every later call of the session.
func (o Options) pick(ctx context.Context, env extension.Env, cfg agentturn.Config, id string) (agentturn.Config, error) {
	if slices.Contains(roles, id) {
		return cfg, o.roleRefused(id)
	}
	sub, think := o.now(env)
	if id == "" {
		id = sub
	}
	if id == "" {
		return cfg, errors.New("no sub-agent model is configured; name a model id as the provider spells it")
	}
	if e, ok := o.entry(id); ok {
		return o.onEntry(ctx, env, cfg, e, think), nil
	}
	if strings.TrimSpace(id) != id || strings.ContainsAny(id, " \t\r\n") {
		return cfg, fmt.Errorf("model %q: want an entry's name or a model id as the provider spells it", id)
	}
	if err := env.Priced(id); err != nil {
		return cfg, err
	}
	return call(ctx, env, cfg, id, think), nil
}

// onEntry is cfg on an entry's model: its think, when it sets one, in
// place of the session's, and its effort in place of /think's, fitted
// to the model as /think's is.
func (o Options) onEntry(ctx context.Context, env extension.Env, cfg agentturn.Config, e ModelEntry, think bool) agentturn.Config {
	if e.Think != nil {
		think = *e.Think
	}
	cfg = call(ctx, env, cfg, e.Model, think)
	if think && e.Effort != "" {
		r := openresponses.ReasoningConfig{Summary: openresponses.ReasoningSummaryAuto}
		if e.Effort == "max" {
			r.SetExtendedEffort(e.Effort)
		} else {
			r.Effort = openresponses.ReasoningEffort(e.Effort)
		}
		cfg.Reasoning = env.Fit(ctx, e.Model, r)
	}
	return cfg
}

// facts is the claim of a task call: the call itself and,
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
