package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/ChristopherDavenport/agentsession"
)

// The sub-agent model is the session's, as the main model is: it starts
// as Options.SubagentModel, /model subagent changes it
// (SetSubagentModel), every extension reads it the same way
// (extension.Env's SubagentLive), and the record holds it, so a resumed
// session goes on with the one it last named (the recorded model wins,
// recorded.go). The header holds the one a session starts with and a
// custom entry each change, under the header member's name.

// SubagentModel is the sub-agent default in force, a model id or, with
// a catalogue, an entry's name; "" when the session names none, and the
// sub-agent default is then the catalogue's Default entry or, with
// none, there are no side units.
func (s *Session) SubagentModel() string {
	s.live.mu.Lock()
	defer s.live.mu.Unlock()
	return s.live.sub
}

// SetSubagentModel changes the model the sub-agents run from their
// next call, and records the change. Like SetModel it waits for a run
// to end, so the sub-agents of one run are on one model; under a cost
// limit it refuses a model with no price, which the first call to
// would stop the session on.
func (s *Session) SetSubagentModel(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("no model named")
	}
	if name == "main" || name == "subagent" {
		return s.noRoles(name)
	}
	if !s.sideUnits() {
		return errors.New("there are no side units: no sub-agent default is configured (set subagent_default, naming an entry of models, or subagent_model)")
	}
	if s.ag.State().Running {
		return errors.New("the sub-agent model waits for the run to end")
	}
	if err := s.subagentPriced(name); err != nil {
		return err
	}
	s.live.mu.Lock()
	was := s.live.sub
	s.live.sub = name
	s.live.mu.Unlock()
	if was != name {
		s.recordSubagentModel(context.Background(), name)
	}
	return nil
}

// sideUnits reports whether the session has a sub-agent default, and so
// side units: with a catalogue, an entry marked default; without one, a
// sub-agent model of its own (Options.SubagentModel, a record's). With
// none, task is not offered and /model subagent has nothing to change.
func (s *Session) sideUnits() bool {
	if len(s.opts.Models) > 0 {
		for _, e := range s.opts.Models {
			if e.Default {
				return true
			}
		}
		return false
	}
	return s.SubagentModel() != ""
}

// subagentPriced is priced for the model a sub-agent name runs: an
// entry of the catalogue by its name runs the entry's model id, any
// other name is an id.
func (s *Session) subagentPriced(name string) error {
	for _, e := range s.opts.Models {
		if e.Name == name {
			return s.priced(e.Model)
		}
	}
	return s.priced(name)
}

// noRoles is the error of a sub-agent model named by a role: there are
// none, the entries (or a model id) are named instead.
func (s *Session) noRoles(name string) error {
	var names []string
	for _, e := range s.opts.Models {
		names = append(names, e.Name)
	}
	if len(names) == 0 {
		return fmt.Errorf("model %q: there are no roles; name a model id as the provider spells it", name)
	}
	return fmt.Errorf("model %q: there are no roles; name one of the entries %s, or a model id as the provider spells it", name, strings.Join(names, ", "))
}

// recordSubagentModel writes the sub-agent model in force from now
// into the session's record; nothing for a session not recorded. A
// write that fails is said, and the model is in force all the same.
func (s *Session) recordSubagentModel(ctx context.Context, name string) {
	if s.Kit == nil {
		return
	}
	rec := s.Kit.Recorder()
	if rec == nil {
		return
	}
	if _, err := rec.Annotate(context.WithoutCancel(ctx), contextNS, map[string]any{headerSubagentModel: name}); err != nil {
		fmt.Fprintf(warnings{}, "dax: recording the sub-agent model: %v\n", err)
	}
}

// recordedSubagentModel is the sub-agent model the path to entry id of
// sess last named: the last custom entry carrying the member, else the
// header's; "" when neither names one.
func recordedSubagentModel(sess *agentsession.Session, id string) string {
	if sess == nil {
		return ""
	}
	var name string
	if raw, ok := member(sess.Header(), headerSubagentModel); ok {
		_ = json.Unmarshal(raw, &name)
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
		if raw, has := data[headerSubagentModel]; has && json.Unmarshal(raw, &next) == nil {
			name = next
		}
	}
	return name
}

// resumedSubagentModel puts in force the sub-agent model the session
// resumed as id goes on with: the one its record last named, unless
// this start named one (Options.SubagentModelGiven) or the record is
// another provider's, whose names mean nothing here (a resume
// resumedModel let through because a model was named). Under a cost
// limit a recorded model with no price is refused, as the main one is.
func (s *Session) resumedSubagentModel(sess *agentsession.Session, id string) error {
	o := s.opts
	if o.SubagentModelGiven {
		return nil
	}
	if was := recordedProvider(sess.Header()); was != "" && o.Provider != "" && was != o.Provider {
		return nil
	}
	name := recordedSubagentModel(sess, sess.Leaf())
	if name == "" || name == s.SubagentModel() {
		return nil
	}
	if err := s.subagentPriced(name); err != nil {
		return fmt.Errorf("session %s's sub-agents were recorded on model %s: %w", id, name, err)
	}
	s.live.mu.Lock()
	was := s.live.sub
	s.live.sub = name
	s.live.mu.Unlock()
	if was != "" {
		fmt.Fprintf(warnings{}, "dax: session's sub-agents go on with model %s, as recorded, not %s; /model subagent or --subagent-model changes it\n", name, was)
	}
	return nil
}
