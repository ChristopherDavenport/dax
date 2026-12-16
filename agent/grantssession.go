package agent

// A grant for the session is its MCP server's too, as a saved one is
// (grantsinforce.go). The session keeps every rule granted and the server
// each was granted for, and the engine holds those whose server still has
// the name: /mcp remove takes a rule out, another server of the name does
// not get it, and the same one added back has it again. The record names
// the server of each of the conversation's, which a resume goes by.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"

	"github.com/ChristopherDavenport/dax/policy"
)

// grantedRule is a rule granted under a scope, "" for the conversation's.
type grantedRule struct{ scope, rule string }

// kindGrantServer is the kind of dax's entry that says which server a
// rule granted for the session was granted for.
const kindGrantServer = "grant_server"

// grantServerEntry is that entry's data. Server is null for one dax could
// not identify.
type grantServerEntry struct {
	Kind   string       `json:"kind"`
	Rule   string       `json:"rule"`
	Server *grantServer `json:"server"`
}

// recordGrantServer writes into the record which server rule was granted
// for.
func (s *Session) recordGrantServer(ctx context.Context, rule string, server *grantServer) {
	rec := s.Kit.Recorder()
	if rec == nil {
		return
	}
	if _, err := rec.Annotate(context.WithoutCancel(ctx), contextNS, grantServerEntry{Kind: kindGrantServer, Rule: rule, Server: server}); err != nil {
		fmt.Fprintf(warnings{}, "dax: recording the server %s was granted for: %v\n", rule, err)
	}
}

// grantServersOf is the server the record says each rule was last granted
// for, a key with nil for one dax could not identify.
func grantServersOf(path []agentsession.Entry) map[string]*grantServer {
	out := map[string]*grantServer{}
	for _, e := range path {
		ce, ok := e.(*agentsession.CustomEntry)
		if !ok || ce.NS != contextNS {
			continue
		}
		var data grantServerEntry
		if json.Unmarshal(ce.Data, &data) == nil && data.Kind == kindGrantServer {
			out[data.Rule] = data.Server
		}
	}
	return out
}

// sameGrantServer says whether a and b are one server, or both none that
// can be identified.
func sameGrantServer(a, b *grantServer) bool {
	return a == b || a != nil && b != nil && *a == *b
}

// grantedNow is those of scope's rules in force now: every rule of no MCP
// server's tool, and an MCP server's while the server that has its name is
// the one it was granted for. s.grants.mu is held.
func (s *Session) grantedNow(scope string, rules []string) []string {
	var out []string
	for _, r := range rules {
		if !namesMCPTool(r) || sameGrantServer(s.grants.bound[grantedRule{scope, r}], s.ruleServer(r)) {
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
// MCP server came or went.
func (s *Session) regrantServers(ctx context.Context) error {
	s.grants.mu.Lock()
	defer s.grants.mu.Unlock()
	scopes := map[string][]string{"": s.grants.session}
	for scope, rules := range s.grants.own {
		scopes[scope] = rules
	}
	for scope, rules := range scopes {
		if len(rules) == 0 || slices.Equal(s.grantedNow(scope, rules), s.grants.active[scope]) {
			continue
		}
		if _, err := s.activate(ctx, scope, rules); err != nil {
			return err
		}
	}
	return nil
}
