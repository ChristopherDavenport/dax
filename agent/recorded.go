package agent

import (
	"encoding/json"
	"fmt"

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
// names none or id is not in sess.
func recordedModelAt(sess *agentsession.Session, id string) string {
	if sess == nil || id == "" {
		return ""
	}
	c, err := sess.ContextAt(id)
	if err != nil {
		return ""
	}
	return c.Settings.Model
}

// recordedProvider is the provider h records the session ran under
// (headerProvider), "" for a session recorded before dax wrote it.
func recordedProvider(h agentsession.Header) string {
	raw, ok := member(h, headerProvider)
	if !ok {
		return ""
	}
	var name string
	if json.Unmarshal(raw, &name) != nil {
		return ""
	}
	return name
}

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

// resumedModel puts in force the model the session resumed as id goes
// on with: the one its record last ran, unless this start named one
// (Options.ModelGiven). It refuses a session recorded under another
// provider, whose model names mean nothing here, and under a cost
// limit a recorded model with no price, before anything spends.
//
// Plan mode's model is the exception to the last model run. A session
// its record left on plan mode's model goes on with it only in plan
// mode, with the model it replaced kept to put back; outside plan mode
// it goes on with the replaced one, as leaving plan mode would have
// put it.
func (s *Session) resumedModel(sess *agentsession.Session, id string) error {
	o := s.opts
	if was := recordedProvider(sess.Header()); was != "" && o.Provider != "" && was != o.Provider && !o.ModelGiven {
		return fmt.Errorf("session %s was recorded under provider %s and this is %s, to which its model %q means nothing: resume it under %s, or name a model for %s with --model",
			id, was, o.Provider, recordedModel(sess), was, o.Provider)
	}
	if o.ModelGiven {
		return nil
	}
	model := recordedModel(sess)
	if model == "" {
		return nil
	}
	if plan, replaced, ok := planned(sess); ok && plan == model {
		if mode, _ := s.Mode(); mode == policy.ModePlan {
			// Still plan mode's model: nothing to move to before the
			// next run, and the replaced model to put back.
			s.modes.mu.Lock()
			s.modes.model, s.modes.before, s.modes.planned = "", replaced, plan
			s.modes.mu.Unlock()
		} else {
			model = replaced
		}
	}
	if model == s.Model() {
		return nil
	}
	if err := s.priced(model); err != nil {
		return fmt.Errorf("session %s was recorded on model %s: %w", id, model, err)
	}
	was := s.Model()
	if err := s.setModel(model, false); err != nil {
		return fmt.Errorf("session %s was recorded on model %s: %w", id, model, err)
	}
	fmt.Fprintf(warnings{}, "dax: session goes on with model %s, as recorded, not %s; /model or --model changes it\n", model, was)
	return nil
}
