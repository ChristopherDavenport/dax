package agent

// A grant for the session is its MCP server's too, as a saved one is
// (grantsinforce.go). The session keeps every rule granted and the server
// each was granted for, and the engine holds those whose server still has
// the name: /mcp remove takes a rule out, another server of the name does
// not get it, and the same one added back has it again. The record keeps
// the conversation's list with their servers, those not in force too,
// which a resume goes by.

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentpolicy"

	"github.com/ChristopherDavenport/dax/policy"
)

// grantedRule is a rule granted under a scope, "" for the conversation's.
type grantedRule struct{ scope, rule string }

// kindGrantServers is the kind of dax's entry that keeps the
// conversation's session grants of MCP servers' tools, each with the
// server it was granted for.
const kindGrantServers = "grant_servers"

// grantServersEntry is that entry's data: the whole list under the grant
// scope, which takes the place of the one before. A rule dax could name
// no server for is not in it, and a resume gives it back to none.
type grantServersEntry struct {
	Kind   string     `json:"kind"`
	Scope  string     `json:"scope"`
	Grants []mcpGrant `json:"grants"`
}

// recordGrantServers writes that list into the record: the engine's
// record holds only the rules in force, and a resume keeps the others
// too. s.grants.mu is held.
func (s *Session) recordGrantServers(ctx context.Context) {
	rec := s.Kit.Recorder()
	if rec == nil {
		return
	}
	data := grantServersEntry{Kind: kindGrantServers, Scope: s.Kit.GrantScope(ctx), Grants: []mcpGrant{}}
	for _, r := range s.grants.session {
		if id := s.grants.bound[grantedRule{rule: r}].identity(); id != nil {
			data.Grants = append(data.Grants, mcpGrant{Rule: r, Server: *id})
		}
	}
	if _, err := rec.Annotate(context.WithoutCancel(ctx), contextNS, data); err != nil {
		fmt.Fprintf(warnings{}, "dax: recording the servers the session's grants were made for: %v\n", err)
	}
}

// bind keeps owner as whose tools key's rule named when it was granted.
// s.grants.mu is held.
func (s *Session) bind(key grantedRule, owner ruleOwner) {
	if s.grants.bound == nil {
		s.grants.bound = map[grantedRule]ruleOwner{}
	}
	s.grants.bound[key] = owner
}

// boundElsewhereLine says why a grant of boundElsewhere is not in force.
const boundElsewhereLine = "not in force for the session, since another server has the name now, and you will be asked"

// boundElsewhere are those of scope's rules that were granted for a
// server whose name another server has now, of the server called name,
// or of any for "", a made workspace's aside, which is gone for good.
// s.grants.mu is held.
func (s *Session) boundElsewhere(scope string, rules []string, name string) []string {
	var out []string
	for _, r := range rules {
		bound := s.grants.bound[grantedRule{scope, r}]
		of, _ := serverOfRule(r)
		if bound.state != serverIdentified || bound.server.Origin == originWorkspace || name != "" && of != name {
			continue
		}
		if now := s.ruleServer(r); now.state != serverAbsent && now != bound {
			out = append(out, r)
		}
	}
	return out
}

// grantedNow is those of scope's rules in force now: every rule of no MCP
// server's tool, and an MCP server's while the server that has its name is
// the one it was granted for. s.grants.mu is held.
func (s *Session) grantedNow(scope string, rules []string) []string {
	var out []string
	for _, r := range rules {
		if !namesMCPTool(r) || s.grants.bound[grantedRule{scope, r}] == s.ruleServer(r) {
			out = append(out, r)
		}
	}
	return out
}

// activate makes scope's grant set those of rules in force now, as one
// set. s.grants.mu is held.
func (s *Session) activate(ctx context.Context, scope string, rules []string) ([]agentpolicy.Refusal, error) {
	now := s.grantedNow(scope, rules)
	parsed, err := agentpolicy.ParseRules(strings.Join(now, " "))
	if err != nil {
		return nil, err
	}
	in := scope
	if in == "" {
		in = s.Kit.GrantScope(ctx)
	}
	_, refused := s.Kit.Engine().GrantSet(agentpolicy.ContextWithGrantScope(ctx, in), agentpolicy.RuleSet{
		Source: agentpolicy.Source{Name: policy.SourceSession, Trusted: true, Rank: policy.RankGrant},
		Allow:  parsed,
	})
	if s.grants.active == nil {
		s.grants.active = map[string][]string{}
	}
	s.grants.active[scope] = now
	return refused, nil
}

// regrantServers puts each scope's session grants in force again after an
// MCP server came or went. came is the name of one that came, "" for
// none: a grant of that name made for another server is said to be held.
func (s *Session) regrantServers(ctx context.Context, came string) error {
	s.grants.mu.Lock()
	defer s.grants.mu.Unlock()
	scopes := map[string][]string{"": s.grants.session}
	for scope, rules := range s.grants.own {
		scopes[scope] = rules
	}
	var elsewhere []string
	for scope, rules := range scopes {
		if came != "" {
			elsewhere = append(elsewhere, s.boundElsewhere(scope, rules, came)...)
		}
		if len(rules) == 0 || slices.Equal(s.grantedNow(scope, rules), s.grants.active[scope]) {
			continue
		}
		if _, err := s.activate(ctx, scope, rules); err != nil {
			return err
		}
	}
	if len(elsewhere) > 0 {
		slices.Sort(elsewhere)
		fmt.Fprintf(warnings{}, "dax: %s: %s\n", boundElsewhereLine, view.CleanLine(strings.Join(slices.Compact(elsewhere), ", ")))
	}
	return nil
}
