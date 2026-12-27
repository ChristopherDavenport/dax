package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
)

// A side unit's call names its model (dax-a2a's agent_create): an entry
// of the user's catalogue (Options.Models) by its name, or a model id as
// the provider spells it, for work that wants another model, a review
// pass say. A call naming none gets the sub-agent default: the
// catalogue's Default entry, or with no catalogue the configured
// sub-agent model (Options.Model, or the session's /model subagent).
// The entries, and the sub-agent model, are what the user chose and
// priced; any other id is the model's own choice of where the user's
// money goes, so the call claims it to the policy (dax-a2a's
// peer_model). There are no roles: main and subagent are refused, naming
// the entries, since the primary's model runs a side unit only when the
// user lists it.

// roles are the names a call once took for the session's two
// models, refused now with the entries named.
var roles = []string{"main", "subagent"}

// modelField is the argument a call names the model in.
const modelField = "model"

// ModelDescription is the description of a created peer's model argument
// (dax-a2a's agent_create): the
// catalogue's entries, sorted by name, each "name (provider): use" with
// the default marked, or with no catalogue the sub-agent model as the
// default, then any other id. It is fixed when the session is
// assembled and the same for the same configuration, so the prefix
// stays cached; /model moves on without it.
func (o Options) ModelDescription(env extension.Env) string {
	var b strings.Builder
	if len(o.Models) > 0 {
		b.WriteString("The model the agent runs, by the name of one of these entries: ")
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
	} else if sub := o.SubagentDefault(env); sub != "" {
		b.WriteString("The model the agent runs: " + sub + " (default), the sub-agent model. ")
	}
	b.WriteString("Or a model id as the provider spells it, which asks the user first")
	return b.String()
}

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

// SubagentDefault is the sub-agent default as the session has it at assembly:
// the catalogue's Default entry's name, else the session's sub-agent
// model (/model subagent, a record's), else Options.Model; "" for none,
// when no peer is created and agent_create is not offered.
func (o Options) SubagentDefault(env extension.Env) string {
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

// ModelOf is the model a call's arguments name, "" for none, as agent_create's
// claim and run read it. It refuses a key that is model in another case, which the tool's
// decoder would take for it: the claim and the run read the same
// argument or neither does.
func ModelOf(args json.RawMessage) (string, error) {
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

// Configured reports whether id is one the user chose, any other being claimed
// to the policy by the call that names it: none (the
// default), an entry's name or model id, or with no catalogue the
// sub-agent model. A role is counted too: the call is refused when it
// runs (pick), with nothing to ask. The primary's model is not counted
// unless the catalogue lists it.
func (o Options) Configured(env extension.Env, id string) bool {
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

// pick is the model id one sub-agent call runs and the reasoning it asks for:
// an entry by its name runs its model id with its effort and think, anything
// else the id with the effort /think sets now fitted to it. The
// streamer stays the session's, which routes by id. An id the session's
// provider does not know fails the child's first request with the
// provider's own error, at once and at no cost. Under a cost limit an
// id with no price is refused here, before the child starts: one call
// to an unpriced model would stop every later call of the session.
func (o Options) pick(ctx context.Context, env extension.Env, id string) (string, openresponses.ReasoningConfig, error) {
	var none openresponses.ReasoningConfig
	if slices.Contains(roles, id) {
		return "", none, o.roleRefused(id)
	}
	sub, think := o.now(env)
	if id == "" {
		id = sub
	}
	if id == "" {
		return "", none, errors.New("no sub-agent model is configured; name a model id as the provider spells it")
	}
	if e, ok := o.entry(id); ok {
		return e.Model, reasoning(ctx, env, e, think), nil
	}
	if strings.TrimSpace(id) != id || strings.ContainsAny(id, " \t\r\n") {
		return "", none, fmt.Errorf("model %q: want an entry's name or a model id as the provider spells it", id)
	}
	if err := env.Priced(id); err != nil {
		return "", none, err
	}
	return id, env.Reasoning(ctx, id, think), nil
}

// reasoning is what an entry's model is asked for: its think, when it sets one,
// in place of the session's, and its effort in place of /think's, fitted
// to the model as /think's is.
func reasoning(ctx context.Context, env extension.Env, e ModelEntry, think bool) openresponses.ReasoningConfig {
	if e.Think != nil {
		think = *e.Think
	}
	if !think || e.Effort == "" {
		return env.Reasoning(ctx, e.Model, think)
	}
	r := openresponses.ReasoningConfig{Summary: openresponses.ReasoningSummaryAuto}
	if e.Effort == "max" {
		r.SetExtendedEffort(e.Effort)
	} else {
		r.Effort = openresponses.ReasoningEffort(e.Effort)
	}
	return env.Fit(ctx, e.Model, r)
}
