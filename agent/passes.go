package agent

// Passes: a person's "yes, for this folder, this session" to an ask of an
// extension's (extension.Pass). A grant shadows an ask only from a set
// ranked no lower than the ask's source, so a pass is not one of the
// session's grants, which rank below every source, but a set of its own
// (policy.PassSet), with a copy of every other ask it would shadow. The
// copy is made from the policy in force, so the set is made anew whenever
// that changes. It is activated under the conversation's grant scope, and,
// since what a sub-agent inherits shadows nothing, under the scope of each
// sub-agent's and made agent's call too; never for an A2A caller's.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// passer is one extension's Pass in the session: its rules' source, the
// specifiers of its asks a pass answers, and the names its rules may name.
type passer struct {
	source string
	asks   []string
	tools  []string
	rule   func(context.Context, string, json.RawMessage) string
	words  func(string) string
}

// answers says whether r is an ask p's passes answer.
func (p passer) answers(r agentpolicy.Rule) bool {
	return r.Source.Name == p.source && slices.Contains(p.asks, r.Spec)
}

// passerOf is the extension whose passes answer the ask r.
func (s *Session) passerOf(r agentpolicy.Rule) (passer, bool) {
	i := slices.IndexFunc(s.passers, func(p passer) bool { return p.answers(r) })
	if i < 0 {
		return passer{}, false
	}
	return s.passers[i], true
}

// passSet is the set the rules passed make under the policy p.
func (s *Session) passSet(p agentpolicy.Policy, passed []string) (agentpolicy.RuleSet, error) {
	var allow []agentpolicy.Rule
	for _, rule := range passed {
		r, err := agentpolicy.ParseRules(rule)
		if err != nil {
			return agentpolicy.RuleSet{}, err
		}
		allow = append(allow, r...)
	}
	return policy.PassSet(p, allow, func(r agentpolicy.Rule) bool { _, ok := s.passerOf(r); return ok }), nil
}

// passFor is the pass offered for the call of info, which the policy
// deferred as v says, decided under the scopes ctx carries: the allow
// rule and what it lets through, both "" for none. One is offered only for
// a call an ask that passes answer deferred, no hook among its reasons,
// whose subjects give one rule between them, and only when eng's rules
// with that rule passed would let the whole call run: whether a name is the
// only reason the call asks is the engine's own answer.
func (s *Session) passFor(ctx context.Context, eng *agentpolicy.Engine, info agentturn.ToolCallInfo, v agentpolicy.Verdict) (rule, words string) {
	if v.Action != agentturn.Defer || v.Rule == nil || v.Hooked || v.Held || info.Call == nil {
		return "", ""
	}
	p, ok := s.passerOf(*v.Rule)
	if !ok {
		return "", ""
	}
	subjects := []agentpolicy.Subject{{Args: info.Args}}
	if split := s.matchers[info.Call.Name].Subjects; split != nil {
		var err error
		if subjects, err = split(ctx, info.Args); err != nil {
			return "", ""
		}
	}
	for _, sub := range subjects {
		tool := sub.Tool
		if tool == "" {
			tool = info.Call.Name
		}
		got := p.rule(ctx, tool, sub.Args)
		switch {
		case got == "" || got == rule:
		case rule == "":
			rule = got
		default:
			return "", "" // two folders: no one pass runs the call
		}
	}
	if !p.mayPass(rule) || !s.wouldRun(ctx, eng, info, rule) {
		return "", ""
	}
	return rule, view.CleanLine(p.words(rule))
}

// mayPass says whether rule is one a Pass of p may give: one rule with a
// specifier, no carve-out, of a tool or an alias of the extension's, that
// its words know.
func (p passer) mayPass(rule string) bool {
	r, err := agentpolicy.ParseRules(rule)
	if err != nil || len(r) != 1 || r[0].Spec == "" || ruleString(r[0]) != rule || !slices.Contains(p.tools, r[0].Tool) {
		return false
	}
	_, carve := r[0].CarveOut()
	return !carve && p.words(rule) != ""
}

// wouldRun says whether the call of info would run with rule passed too: an
// engine of its own, with the policy and the grants in force on ctx, so
// asking decides, records and changes nothing.
func (s *Session) wouldRun(ctx context.Context, eng *agentpolicy.Engine, info agentturn.ToolCallInfo, rule string) bool {
	p := eng.Policy()
	trial, err := agentpolicy.Build(p, s.matchers, agentpolicy.WithAliases(s.aliases))
	if err != nil {
		return false
	}
	// The first set of a source is the scope's own, ahead of one it inherits.
	seen := map[string]bool{}
	for _, set := range eng.GrantsFor(ctx) {
		if !seen[set.Source.Name] {
			seen[set.Source.Name] = true
			trial.GrantSet(ctx, set)
		}
	}
	s.grants.mu.Lock()
	passed := append(slices.Clone(s.grants.passed), rule)
	s.grants.mu.Unlock()
	set, err := s.passSet(p, passed)
	if err != nil {
		return false
	}
	if _, refused := trial.GrantSet(ctx, set); len(refused) > 0 {
		return false
	}
	v, err := trial.Would(ctx, info)
	return err == nil && v.Action == agentturn.Allow
}

// activatePasses makes passed the set of passes under scope, from the
// policy in force. A rule refused is its error. s.grants.mu is held.
func (s *Session) activatePasses(ctx context.Context, scope string, passed []string) error {
	eng := s.Kit.Engine()
	set, err := s.passSet(eng.Policy(), passed)
	if err != nil {
		return err
	}
	_, refused := eng.GrantSet(agentpolicy.ContextWithGrantScope(ctx, scope), set)
	var errs []error
	for _, r := range refused {
		errs = append(errs, fmt.Errorf("%s was not granted: %s", ruleString(r.Rule), r.Reason))
	}
	return errors.Join(errs...)
}

// grantPass passes rule for the rest of the session: the conversation's set
// now, and each sub-agent's from its next call (passesHeld).
func (s *Session) grantPass(ctx context.Context, rule string) error {
	s.grants.mu.Lock()
	defer s.grants.mu.Unlock()
	passed := s.grants.passed
	if !slices.Contains(passed, rule) {
		passed = append(slices.Clone(passed), rule)
	}
	scope := s.Kit.GrantScope(ctx)
	if err := s.activatePasses(ctx, scope, passed); err != nil {
		return errors.Join(err, s.activatePasses(ctx, scope, s.grants.passed))
	}
	s.grants.passed, s.grants.passGen = passed, s.grants.passGen+1
	return nil
}

// repass makes the sets of passes anew after the policy changed, so their
// copies of its asks are the new one's: the conversation's now, and each
// sub-agent's from its next call.
func (s *Session) repass(ctx context.Context) {
	s.grants.mu.Lock()
	defer s.grants.mu.Unlock()
	if len(s.grants.passed) == 0 {
		return
	}
	s.grants.passGen++
	ctx = context.WithoutCancel(ctx)
	if err := s.activatePasses(ctx, s.Kit.GrantScope(ctx), s.grants.passed); err != nil {
		fmt.Fprintf(warnings{}, "dax: a folder let through for the session asks again: %v\n", err)
	}
}

// passesHeld activates the session's passes under the grant scope of a
// sub-agent's or a made agent's call on ctx, when the engine does not hold
// them there as they are now: what the call inherits from the conversation
// shadows no ask. Never for an A2A caller's, and never with no scope of the
// call's own, whose set would decide every conversation's calls. The
// child's policy calls it before each decision.
func (s *Session) passesHeld(ctx context.Context) {
	if _, peer := ctx.Value(peerKey{}).(string); peer || s.Kit == nil || s.Kit.Engine() == nil {
		return
	}
	scope := agentpolicy.GrantScopeFromContext(ctx)
	if scope == "" || scope == s.Kit.GrantScope(context.Background()) {
		return
	}
	s.grants.mu.Lock()
	defer s.grants.mu.Unlock()
	if len(s.grants.passed) == 0 {
		return
	}
	eng := s.Kit.Engine()
	unscoped := len(eng.GrantsFor(context.Background()))
	sets := eng.GrantsFor(agentpolicy.ContextWithGrantScope(context.Background(), scope))
	held := slices.ContainsFunc(sets[min(unscoped, len(sets)):], func(set agentpolicy.RuleSet) bool { return set.Source.Name == policy.SourcePass })
	if held && s.grants.passedAt[scope] == s.grants.passGen {
		return
	}
	if err := s.activatePasses(ctx, scope, s.grants.passed); err != nil {
		fmt.Fprintf(warnings{}, "dax: a folder let through for the session asks a sub-agent again: %v\n", err)
		return
	}
	if s.grants.passedAt == nil {
		s.grants.passedAt = map[string]uint64{}
	}
	s.grants.passedAt[scope] = s.grants.passGen
}

// resumePasses makes the session's passes again on a resume, as regrant
// does its grants: those the record's last set under the resumed
// conversation's scope held. The record is a file, so each rule is held to
// mayPass again, and one no Pass would give is dropped.
func (s *Session) resumePasses(ctx context.Context, path []agentsession.Entry, scope string) {
	passed := slices.DeleteFunc(passesOf(path, scope), func(rule string) bool {
		ok := slices.ContainsFunc(s.passers, func(p passer) bool { return p.mayPass(rule) })
		if !ok {
			fmt.Fprintf(warnings{}, "dax: not granted again, being no folder's pass: %s\n", view.CleanLine(rule))
		}
		return !ok
	})
	if len(passed) == 0 {
		return
	}
	s.grants.mu.Lock()
	defer s.grants.mu.Unlock()
	if err := s.activatePasses(ctx, scope, passed); err != nil {
		fmt.Fprintf(warnings{}, "dax: a folder let through for the session was not let through again: %v\n", err)
		return
	}
	s.grants.passed, s.grants.passGen = passed, s.grants.passGen+1
	fmt.Fprintf(warnings{}, "dax: granted again for the session, as before the resume: %s\n", view.CleanLine(strings.Join(s.passedWords(passed), ", ")))
}

// passedWords is what the person reads for the rules passed, each said once.
func (s *Session) passedWords(passed []string) []string {
	var out []string
	for _, rule := range passed {
		words := rule
		if r, err := agentpolicy.ParseRules(rule); err == nil && len(r) == 1 {
			for _, p := range s.passers {
				// The record names each tool the rule was expanded to.
				if slices.Contains(p.tools, r[0].Tool) {
					words = p.words(rule)
					break
				}
			}
		}
		if !slices.Contains(out, words) {
			out = append(out, words)
		}
	}
	return out
}

// passesOf is the allow rules of the set policy.SourcePass held under
// exactly the grant scope target at the end of path.
func passesOf(path []agentsession.Entry, target string) (rules []string) {
	for _, e := range path {
		c, ok := e.(*agentsession.CustomEntry)
		if !ok || c.NS != agentpolicy.VerdictNS {
			continue
		}
		var v struct {
			Grant  string `json:"grant"`
			Source string `json:"source"`
			Scope  string `json:"scope"`
			Set    *struct {
				Allow []string `json:"allow"`
			} `json:"set"`
		}
		if json.Unmarshal(c.Data, &v) != nil || v.Scope != target {
			continue
		}
		switch agentpolicy.GrantKind(v.Grant) {
		case agentpolicy.KindActivate:
			if v.Source == policy.SourcePass && v.Set != nil {
				rules = slices.Clone(v.Set.Allow)
			}
		case agentpolicy.KindRevoke:
			if v.Source == policy.SourcePass {
				rules = nil
			}
		case agentpolicy.KindRevokeScope:
			rules = nil
		}
	}
	return rules
}

// passerFor is e's Pass built over env, for the names its rules may name.
func passerFor(e extension.Extension, env extension.ToolEnv, names []string) (passer, error) {
	p := e.Pass
	if len(p.Asks) == 0 || p.Rule == nil || p.Words == nil {
		return passer{}, fmt.Errorf("extension %s: a pass wants its asks, its rule and its words", e.Name)
	}
	return passer{source: policy.SourceExtension(e.Name), asks: p.Asks, tools: names, rule: p.Rule(env), words: p.Words}, nil
}
