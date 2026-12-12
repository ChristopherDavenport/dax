package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/policy"
)

// The recorded model wins. A session that is resumed goes on with the
// model its record last ran, not the one this process was configured
// with: the config file gives a new session's model, and a model is
// changed by changing it again (/model, or --model beside --resume,
// Options.ModelGiven). The same holds wherever a record is taken up:
// Resume, Reopen with an id, and a head moved to an entry
// (ContinueFrom), which takes the model in force at that entry.

// recordedModel is the model in force at sess's leaf, "" when its path
// names none.
func recordedModel(sess *agentsession.Session) string {
	return recordedModelAt(sess, sess.Leaf())
}

// recordedModelAt is the model in force at entry id of sess, the one a
// model call appended after it would go to; "" when the path to it
// names none or id is not in sess. It is the last the path names, of
// the kit's config entries (written at a run) and dax's switches
// (recordModel's dax:model, written at /model), so a switch with no run
// after it counts, and a later run's config wins over an older switch.
func recordedModelAt(sess *agentsession.Session, id string) string {
	if sess == nil || id == "" {
		return ""
	}
	c, err := sess.ContextAt(id)
	if err != nil {
		return ""
	}
	model := c.Settings.Model
	for _, e := range sess.Path(id) {
		switch e := e.(type) {
		case *agentsession.ConfigEntry:
			if e.Model != "" {
				model = e.Model
			}
		case *agentsession.CustomEntry:
			if e.NS != contextNS {
				continue
			}
			var data map[string]json.RawMessage
			if json.Unmarshal(e.Data, &data) != nil {
				continue
			}
			var next string
			if raw, has := data[recordedModelMember]; has && json.Unmarshal(raw, &next) == nil && next != "" {
				model = next
			}
		}
	}
	return model
}

// recordedModelMember is the member of a context custom entry naming
// the model id a switch put in force (recordModel), read before the kit
// records it at the next run.
const recordedModelMember = "dax:model"

// planned is plan mode's model as sess's path last recorded it put in
// force, and the model it replaced (the plan-model entry, mode.go),
// when the path has not moved off it since: a later config naming
// another model, the replaced one put back or one the person chose,
// ends it. ok is false when no plan model is still in force.
func planned(sess *agentsession.Session) (model, replaced string, ok bool) {
	for _, e := range sess.Path(sess.Leaf()) {
		switch e := e.(type) {
		case *agentsession.CustomEntry:
			if e.NS != modeNS {
				continue
			}
			var m modeEntry
			if json.Unmarshal(e.Data, &m) == nil && m.Reason == planModelReason && m.Model != "" && m.Replaced != "" {
				model, replaced, ok = m.Model, m.Replaced, true
			}
		case *agentsession.ConfigEntry:
			if ok && e.Model != "" && e.Model != model {
				ok = false
			}
		}
	}
	if !ok {
		return "", "", false
	}
	return model, replaced, true
}

// priced refuses model under a cost limit when it has no price, with
// the error a start gives for the configured model, so a model is not
// put in force that the first call to it would stop the session on.
func (s *Session) priced(model string) error {
	o := s.opts
	if o.MaxCost <= 0 || o.Price == nil || model == "" {
		return nil
	}
	if _, ok := o.Price(model, openresponses.Usage{}); !ok {
		return fmt.Errorf("a cost limit of $%.2f and no price for model %s: add it to the pricing file", o.MaxCost, model)
	}
	return nil
}

// recordedMemberAt is the string member name as the path to entry id
// of sess last carried it: the last custom entry of contextNS carrying
// it, else the header's; "" when neither does.
func recordedMemberAt(sess *agentsession.Session, id, name string) string {
	if sess == nil {
		return ""
	}
	var value string
	if raw, ok := member(sess.Header(), name); ok {
		_ = json.Unmarshal(raw, &value)
	}
	for _, e := range sess.Path(id) {
		ce, ok := e.(*agentsession.CustomEntry)
		if !ok || ce.NS != contextNS {
			continue
		}
		var data map[string]json.RawMessage
		if json.Unmarshal(ce.Data, &data) != nil {
			continue
		}
		var next string
		if raw, has := data[name]; has && json.Unmarshal(raw, &next) == nil {
			value = next
		}
	}
	return value
}

// recordedEntryAt is the catalogue entry in force at entry id of sess,
// as its header or a later switch recorded it; "" for a raw id, a
// session with no catalogue or one recorded before dax wrote it.
func recordedEntryAt(sess *agentsession.Session, id string) string {
	return recordedMemberAt(sess, id, headerModelEntry)
}

// recordedProviderAt is the provider in force at entry id of sess: the
// header's (recordedProvider), unless a switch on the path to id
// recorded another.
func recordedProviderAt(sess *agentsession.Session, id string) string {
	return recordedMemberAt(sess, id, headerProvider)
}

// recordModel writes the model id, entry and provider in force from now
// into the session's record, the three members in one custom entry, an
// entry "" for a raw id; nothing for a session not recorded. The id is
// there because the kit records it only at the next run, and a resume
// before one reads it here (recordedModelAt). A write that fails is
// said, and the model is in force all the same.
func (s *Session) recordModel(ctx context.Context, id, entry, provider string) {
	if s.Kit == nil {
		return
	}
	rec := s.Kit.Recorder()
	if rec == nil {
		return
	}
	if _, err := rec.Annotate(context.WithoutCancel(ctx), contextNS, map[string]any{recordedModelMember: id, headerModelEntry: entry, headerProvider: provider}); err != nil {
		fmt.Fprintf(warnings{}, "dax: recording the model's entry and provider: %v\n", err)
	}
}

// entryNamed is the catalogue entry called name, by its name alone; nil when
// there is none or name is "".
func (o Options) entryNamed(name string) *ModelEntry {
	if name == "" {
		return nil
	}
	if i := slices.IndexFunc(o.Models, func(e ModelEntry) bool { return e.Name == name }); i >= 0 {
		return &o.Models[i]
	}
	return nil
}

// startEntry is the catalogue entry the session starts on: the one
// ModelEntry names, when it runs Model, else the one Model names (by
// name or else id); nil for a raw id or no catalogue.
func (o Options) startEntry() *ModelEntry {
	if e := o.entryNamed(o.ModelEntry); e != nil && (e.Model == o.Model || e.Name == o.Model) {
		return e
	}
	return o.entry(o.Model)
}

// naming is the first catalogue entry whose model id is id; nil when
// there is none or id is "".
func (o Options) naming(id string) *ModelEntry {
	if id == "" {
		return nil
	}
	if i := slices.IndexFunc(o.Models, func(e ModelEntry) bool { return e.Model == id }); i >= 0 {
		return &o.Models[i]
	}
	return nil
}

// resumedModel puts in force the model the session resumed as id goes
// on with (takeRecordedModel), then records the entry and provider it
// goes on under when they are not those the record last had: a
// provider a catalogue's entry moved to, or one a model named with the
// resume is reached through, so the next resume reads where the
// session went on.
func (s *Session) resumedModel(sess *agentsession.Session, id string) error {
	if err := s.takeRecordedModel(sess, id); err != nil {
		return err
	}
	leaf := sess.Leaf()
	if model, entry, provider := s.Model(), s.ModelEntry(), s.ModelProvider(); (model != recordedModel(sess) && len(s.opts.Models) > 0) || entry != recordedEntryAt(sess, leaf) || provider != recordedProviderAt(sess, leaf) {
		s.recordModel(context.Background(), model, entry, provider)
	}
	return nil
}

// takeRecordedModel puts in force the model the session resumed as id
// goes on with: the one its record last ran, unless this start named
// one (Options.ModelGiven), and under a cost limit refuses a recorded
// model with no price, before anything spends.
//
// With a catalogue (Options.Models) the record's entry is found by its
// recorded name, else by the recorded model id, and put in force as the
// catalogue now has it: an entry that names another id or provider is
// warned of, not refused, since the person's config moved it. A record
// no entry names goes on with its raw id on the live provider, and is
// refused when it was another provider's. Without a catalogue a session
// whose path last ran under another provider is refused, whose model
// names mean nothing here.
//
// Plan mode's model is the exception to the last model run. A session
// its record left on plan mode's model goes on with it only in plan
// mode, with the model it replaced kept to put back; outside plan mode
// it goes on with the replaced one, as leaving plan mode would have
// put it.
func (s *Session) takeRecordedModel(sess *agentsession.Session, id string) error {
	o := s.opts
	if o.ModelGiven {
		return nil
	}
	leaf := sess.Leaf()
	model, was := recordedModel(sess), recordedProviderAt(sess, leaf)
	var found *ModelEntry
	if len(o.Models) > 0 {
		if found = o.entryNamed(recordedEntryAt(sess, leaf)); found == nil {
			found = o.naming(model)
		}
		if found == nil && was != "" && was != s.ModelProvider() {
			return fmt.Errorf("session %s was recorded on model %s under provider %s, which no entry of models names: add an entry for it, or name a model with --model",
				id, model, was)
		}
	} else if was != "" && o.Provider != "" && was != o.Provider {
		return fmt.Errorf("session %s was recorded under provider %s and this is %s, to which its model %q means nothing: resume it under %s, or name a model for %s with --model",
			id, was, o.Provider, model, was, o.Provider)
	}
	if model == "" && found == nil {
		return nil
	}
	target := model
	if found != nil {
		target = found.Name
	}
	if plan, replaced, ok := planned(sess); ok && plan == model {
		if mode, _ := s.Mode(); mode == policy.ModePlan {
			// Still plan mode's model: nothing to move to before the
			// next run, and the replaced model to put back.
			s.modes.mu.Lock()
			s.modes.model, s.modes.before, s.modes.planned = "", replaced, plan
			s.modes.mu.Unlock()
		} else {
			// The replaced model is put back as leaving plan mode would
			// name it; setModel finds its entry, if it is one.
			model, target, found = replaced, replaced, nil
		}
	}
	modelID := model
	if found != nil {
		modelID = found.Model
		if found.Model != model && model != "" {
			fmt.Fprintf(warnings{}, "dax: entry %s now names model %s, not %s as recorded; the session goes on with %s\n", found.Name, found.Model, model, found.Model)
		}
		if was != "" && found.Provider != was {
			fmt.Fprintf(warnings{}, "dax: entry %s is now reached through provider %s, not %s as recorded; the session goes on there, where nothing of it is cached\n", found.Name, found.Provider, was)
		}
		if found.Name == s.ModelEntry() && found.Model == s.Model() {
			return nil
		}
	} else if model == s.Model() {
		return nil
	}
	if err := s.priced(modelID); err != nil {
		return fmt.Errorf("session %s was recorded on model %s: %w", id, modelID, err)
	}
	before := s.Model()
	if err := s.setModel(target, false); err != nil {
		return fmt.Errorf("session %s was recorded on model %s: %w", id, modelID, err)
	}
	if modelID != before {
		fmt.Fprintf(warnings{}, "dax: session goes on with model %s, as recorded, not %s; /model or --model changes it\n", modelID, before)
	}
	return nil
}
