package agent

// "Yes, always": a person's approval of a call that reaches beyond it,
// for the rest of the session (a grant set under the conversation's
// grant scope) or kept for the project (a rule in the user's grants
// file, loaded as its own source). Both rank below every other source
// (policy.RankGrant), so a grant answers only what asks for want of a
// rule.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	workspace "github.com/ChristopherDavenport/agentworkspace"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/private"
	"github.com/ChristopherDavenport/dax/policy"
)

// GrantKind is how far a person's approval reaches.
type GrantKind string

const (
	// GrantOnce approves the call alone.
	GrantOnce GrantKind = ""
	// GrantSession approves it and, for the rest of the session, the
	// calls the offered rule matches.
	GrantSession GrantKind = "session"
	// GrantSaved is GrantSession kept for the project, in the user's
	// grants file, for the sessions after this one too.
	GrantSaved GrantKind = "saved"
)

// GrantOffer is what dax offers beside a permission: Rule, the rule an
// approval "always" would grant ("" offers only once), and Saved,
// whether it can be kept for the project: false for a session that keeps
// none, and for a tool of an MCP server dax cannot identify (one a
// program connects over a transport of its own). Words, set for an
// extension's pass of a folder (extension.Pass), is what the rule lets
// through as the person reads it; such a grant is the session's alone.
type GrantOffer struct {
	Rule  string
	Saved bool
	Words string
}

// Says is what the person is offered in place of once: Words, or the rule.
func (o GrantOffer) Says() string {
	if o.Words != "" {
		return o.Words
	}
	return o.Rule
}

// grants are the rules granted for the session, which each grant
// activates again as one set: the conversation's, and, by grant scope,
// the sub-agents' that keep their grants (extension.WithOwnGrants).
type grants struct {
	mu      sync.Mutex
	session []string
	own     map[string][]string
	// passed are the folders' passes granted for the session (passes.go),
	// passGen counts the changes of them and of the policy they are made
	// from, and passedAt is the count each sub-agent's scope was last
	// activated at.
	passed   []string
	passGen  uint64
	passedAt map[string]uint64
	// bound is whose tools each MCP server's rule named when it was
	// granted under a scope, and active the rules of each scope in the
	// engine now, those that still mean that (grantssession.go).
	bound  map[grantedRule]ruleOwner
	active map[string][]string
}

// GrantOffer is the grant dax offers for the pending call callID: a rule
// when the policy asked about it for want of one (its deferred verdict
// names no rule and no hook: a grant never answers a rule's ask, nor a
// hook's), in the words of the tool's extension
// (extension.Extension.GrantRule), or the tool's bare name for a tool no
// extension's GrantRule speaks for. When a rule did ask, and it is one its
// extension lets a person answer for a folder (extension.Pass,
// dax-coding's ask for a file named like a secret), the folder's rule is
// offered, with Words, if it is the only thing the call asks about. A call
// not pending, or one the engine did not defer in the run that left it, is
// offered nothing.
func (s *Session) GrantOffer(ctx context.Context, callID string) GrantOffer {
	if s.Kit == nil || s.Kit.Engine() == nil {
		return GrantOffer{}
	}
	st := s.State()
	i := slices.IndexFunc(st.Pending, func(p agentturn.PendingCall) bool { return p.Call != nil && p.Call.CallID == callID })
	if i < 0 {
		return GrantOffer{}
	}
	call := st.Pending[i].Call
	eng := s.Kit.Engine()
	v, ok := eng.Deferred(st.RunID, callID)
	switch {
	case !ok:
		return GrantOffer{}
	case offerable(v):
		return offerGrant(ctx, s.grantRules[call.Name], call.Name, json.RawMessage(call.Arguments), s.mcpIDs.owner, s.opts.grantsFile())
	}
	info := agentturn.ToolCallInfo{RunID: st.RunID, Call: call, Args: json.RawMessage(call.Arguments)}
	info.Tool, _ = s.Kit.LookupToolFor(ctx, call.Name)
	rule, words := s.passFor(agentpolicy.ContextWithGrantScope(ctx, s.Kit.GrantScope(ctx)), eng, info, v)
	return GrantOffer{Rule: rule, Words: words}
}

// offerable says whether a call deferred as v says may be offered a grant: the
// policy asked for want of a rule, and no hook did.
func offerable(v agentpolicy.Verdict) bool {
	return v.Action == agentturn.Defer && v.Rule == nil && !v.Hooked
}

// grantRuleFor is the one rule a grant of a call of the tool name with args is
// made of, in the words of fn, the tool's GrantRule, or with no fn the tool's
// bare name; "" for none.
func grantRuleFor(ctx context.Context, fn func(context.Context, string, json.RawMessage) string, name string, args json.RawMessage) string {
	rule := name
	if fn != nil {
		rule = fn(ctx, name, args)
	}
	if r, err := agentpolicy.ParseRules(rule); rule == "" || err != nil || len(r) != 1 {
		return ""
	}
	return rule
}

// offerGrant is what is offered beside such a call, once it may be offered a
// grant at all: the rule, and whether it can be kept in the grants file file,
// "" for never, by whose tools owner says the rule names.
func offerGrant(ctx context.Context, fn func(context.Context, string, json.RawMessage) string, name string, args json.RawMessage, owner func(rule string) ruleOwner, file string) GrantOffer {
	rule := grantRuleFor(ctx, fn, name, args)
	if rule == "" {
		return GrantOffer{}
	}
	return GrantOffer{Rule: rule, Saved: canKeep(rule, owner, file)}
}

// canKeep says whether rule can be kept for the project in file: a rule of an
// MCP server's tool only while dax can say which server it is, and never one
// of a made workspace's.
func canKeep(rule string, owner func(rule string) ruleOwner, file string) bool {
	if file == "" {
		return false
	}
	if !namesMCPTool(rule) {
		return true
	}
	id := owner(rule).identity()
	return id != nil && id.Origin != originWorkspace
}

// keepable says whether rule can be kept for the project.
func (s *Session) keepable(rule string) bool {
	return canKeep(rule, s.mcpIDs.owner, s.opts.grantsFile())
}

// Grant makes the grant a person chose with their approval of the
// pending call callID: rule must be the one GrantOffer offers for it.
// GrantSession activates the session's grants as one set under the
// conversation's grant scope (agentpolicy's GrantSet, recorded with its
// scope), which a mode switch leaves in force and which ends with the
// conversation. GrantSaved keeps the rule in the user's grants file
// for the project and rebuilds the policy with it (SetPolicy, its
// reason the rule). A rule of an MCP server's tool is kept with the
// server it was granted for. GrantOnce does nothing. Make it before the Resume
// that answers the call, while the engine still holds its verdict.
func (s *Session) Grant(ctx context.Context, callID string, kind GrantKind, rule string) error {
	if kind == GrantOnce {
		return nil
	}
	offer := s.GrantOffer(ctx, callID)
	switch {
	case offer.Rule == "" || offer.Rule != rule:
		return fmt.Errorf("dax offers no grant of %s for this call", rule)
	case kind == GrantSaved && !offer.Saved:
		return fmt.Errorf("this session cannot keep %s for the project", rule)
	}
	eng := s.Kit.Engine()
	switch kind {
	case GrantSession:
		if offer.Words != "" {
			return s.grantPass(ctx, rule)
		}
		return s.grantSession(ctx, rule)
	case GrantSaved:
		server := s.ruleServer(rule).identity()
		if err := saveGrant(s.opts.grantsFile(), s.ws.Descriptor(), rule, server); err != nil {
			return fmt.Errorf("%s was not kept: %w", rule, err)
		}
		s.modes.mu.Lock()
		defer s.modes.mu.Unlock()
		if s.modes.settings == nil {
			return ErrNoPolicy
		}
		s.modes.kept.add(rule, server)
		return s.applySaved(ctx, eng, "kept "+rule+" for the project")
	}
	return fmt.Errorf("grant %q: want session or saved", kind)
}

// grantSession activates the session's grants, rule among them, as one
// set under the conversation's grant scope.
func (s *Session) grantSession(ctx context.Context, rule string) error {
	return s.grantUnder(ctx, "", rule)
}

// grantUnder grants rule under scope: scope "" is the conversation's,
// any other a sub-agent's own (extension.WithOwnGrants), which decides
// that sub-agent's calls alone. A rule of an MCP server's tool is bound
// to the server that has the name now, which the record says too for the
// conversation's, so that a resume binds it to no other.
func (s *Session) grantUnder(ctx context.Context, scope, rule string) error {
	s.grants.mu.Lock()
	defer s.grants.mu.Unlock()
	rules := s.grants.session
	if scope != "" {
		rules = s.grants.own[scope]
	}
	if !slices.Contains(rules, rule) {
		rules = append(slices.Clone(rules), rule)
	}
	key := grantedRule{scope, rule}
	was, had := s.grants.bound[key]
	if namesMCPTool(rule) {
		s.bind(key, s.ruleServer(rule))
	}
	refused, err := s.activate(ctx, scope, rules)
	for _, r := range refused {
		if ruleString(r.Rule) == rule {
			err = fmt.Errorf("%s was not granted: %s", rule, r.Reason)
		}
	}
	if err != nil {
		if delete(s.grants.bound, key); had {
			s.grants.bound[key] = was
		}
		return err
	}
	if scope == "" {
		s.grants.session = rules
		if namesMCPTool(rule) {
			s.recordGrantServers(ctx)
		}
		return nil
	}
	if s.grants.own == nil {
		s.grants.own = map[string][]string{}
	}
	s.grants.own[scope] = rules
	return nil
}

// regrant makes the session's grants again on a resume (#186): the set
// policy.SourceSession held under exactly the resumed conversation's
// grant scope when the record ends, rebuilt from the activations and
// revocations the record holds (agentpolicy RFC 0001, The record), and
// the rules dax's record says were granted but not in force then, is
// granted again under the resumed conversation's scope, and the person is
// told which rules came back. A sub-agent's own grants
// (extension.WithOwnGrants) are not: its scope is the call's, which a
// resume does not keep.
//
// A rule of an MCP server's tool keeps the server the record says it was
// granted for, and is in force while the server that has the name is that
// one (grantssession.go): one not there yet, an editor's or /mcp add's,
// brings it back when it comes, at this resume or a later one. A rule the
// record names no server for, or one that can name a tool of a server
// whose name means another one now (movedNames), is left out of the set
// made again, so no later resume brings it back, and the person is asked
// again.
func (s *Session) regrant(ctx context.Context) {
	if s.Kit == nil || s.Kit.Engine() == nil || s.Kit.Session() == nil {
		return
	}
	sess := s.Kit.Session()
	path, scope := sess.Path(sess.Leaf()), s.Kit.GrantScope(ctx)
	s.resumePasses(ctx, path, scope)
	rules, servers := sessionGrantsOf(path, scope)
	if len(rules) == 0 {
		return
	}
	s.grants.mu.Lock()
	defer s.grants.mu.Unlock()
	var keep, moved, unnamed []string
	ofMCP := false
	for _, rule := range rules {
		named := namesMCPTool(rule)
		ofMCP = ofMCP || named
		server, ok := servers[rule]
		switch {
		case named && ok && server.Origin == originWorkspace:
			// The workspace it was granted in ended with its session.
			continue
		case namesAny(rule, s.moved):
			moved = append(moved, rule)
			continue
		case named && !ok:
			unnamed = append(unnamed, rule)
			continue
		case named:
			s.bind(grantedRule{rule: rule}, ruleOwner{state: serverIdentified, server: server})
		}
		keep = append(keep, rule)
	}
	// With none to keep, the empty set is recorded, so the one before is
	// not read again.
	refused, err := s.activate(ctx, "", keep)
	if err != nil {
		fmt.Fprintf(warnings{}, "dax: the session's grants were not made again: %v\n", err)
		return
	}
	for _, r := range refused {
		rule := ruleString(r.Rule)
		if i := slices.Index(keep, rule); i >= 0 {
			fmt.Fprintf(warnings{}, "dax: %s was not granted again for the session: %s\n", rule, r.Reason)
			keep = slices.Delete(keep, i, i+1)
		}
	}
	s.grants.session = keep
	if ofMCP {
		s.recordGrantServers(ctx)
	}
	say := func(line string, rules []string) {
		if len(rules) > 0 {
			fmt.Fprintf(warnings{}, "dax: %s: %s\n", line, view.CleanLine(strings.Join(rules, ", ")))
		}
	}
	say("granted again for the session, as before the resume", s.grantedNow("", keep))
	say("not granted again for the session, since the server it named is not the one it was granted for, and you will be asked", moved)
	say("not granted again for the session, since the record does not say which server it was granted for, and you will be asked", unnamed)
	say(boundElsewhereLine, s.boundElsewhere("", keep, ""))
}

// namesAny says whether rule can name a tool of one of the servers called
// names: one that names a server's prefix, or a glob whose fixed start a
// tool of it can have.
func namesAny(rule string, names []string) bool {
	parsed, err := agentpolicy.ParseRules(rule)
	return err == nil && slices.ContainsFunc(names, func(server string) bool {
		prefix := "mcp__" + server + "__"
		return slices.ContainsFunc(parsed, func(r agentpolicy.Rule) bool {
			if !r.Glob() {
				return strings.HasPrefix(r.Tool, prefix)
			}
			lit, _, _ := strings.Cut(r.Tool, "*")
			return strings.HasPrefix(prefix, lit) || strings.HasPrefix(lit, prefix)
		})
	})
}

// sessionGrantsOf is the allow rules granted for the session under the
// grant scope target, the resumed conversation's (Kit.GrantScope), at the
// end of path: the set policy.SourceSession held after its last
// activation under exactly that scope, and the rules of the last list
// dax recorded under it, which holds those of MCP servers' tools that
// were not in force too. servers is, by rule, the server that list says
// each was granted for. A revocation of the source or of the scope ends
// both. A set activated under another scope, a sub-agent's own (target, a
// slash, and more: the memory pass's "yes, always"), is that sub-agent's
// and never comes back as the conversation's, as agentkit's replay of
// skill grants keeps to its target scope.
func sessionGrantsOf(path []agentsession.Entry, target string) (rules []string, servers map[string]grantServer) {
	type verdict struct {
		Grant  string `json:"grant"`
		Source string `json:"source"`
		Scope  string `json:"scope"`
		Set    *struct {
			Allow []string `json:"allow"`
		} `json:"set"`
	}
	var listed []mcpGrant
	for _, e := range path {
		c, ok := e.(*agentsession.CustomEntry)
		if !ok {
			continue
		}
		if c.NS == contextNS {
			var data grantServersEntry
			if json.Unmarshal(c.Data, &data) == nil && data.Kind == kindGrantServers && data.Scope == target {
				listed = data.Grants
			}
			continue
		}
		if c.NS != agentpolicy.VerdictNS {
			continue
		}
		var v verdict
		if json.Unmarshal(c.Data, &v) != nil || v.Grant == "" || v.Scope != target {
			continue
		}
		switch agentpolicy.GrantKind(v.Grant) {
		case agentpolicy.KindActivate:
			if v.Source == policy.SourceSession {
				rules = nil
				if v.Set != nil {
					rules = slices.Clone(v.Set.Allow)
				}
			}
		case agentpolicy.KindRevoke:
			if v.Source == policy.SourceSession {
				rules, listed = nil, nil
			}
		case agentpolicy.KindRevokeScope:
			rules, listed = nil, nil
		}
	}
	servers = map[string]grantServer{}
	for _, g := range listed {
		servers[g.Rule] = g.Server
		if !slices.Contains(rules, g.Rule) {
			rules = append(rules, g.Rule)
		}
	}
	return rules, servers
}

// ownGrantsHeld activates again the grants of the sub-agent's own scope
// on ctx (extension.WithOwnGrants) when the engine no longer holds them:
// under skill grants (--trust-skills) agentkit ends every child scope at
// each new message of the person's, while the person's "yes, always"
// to the sub-agent lasts the session. The child's policy calls it
// before each decision.
func (s *Session) ownGrantsHeld(ctx context.Context) {
	if !extension.OwnGrants(ctx) || s.Kit == nil || s.Kit.Engine() == nil {
		return
	}
	scope := agentpolicy.GrantScopeFromContext(ctx)
	if scope == "" {
		return
	}
	s.grants.mu.Lock()
	defer s.grants.mu.Unlock()
	rules := s.grants.own[scope]
	if len(s.grantedNow(scope, rules)) == 0 {
		return
	}
	eng := s.Kit.Engine()
	unscoped := len(eng.GrantsFor(context.Background()))
	sets := eng.GrantsFor(agentpolicy.ContextWithGrantScope(ctx, scope))
	for _, set := range sets[min(unscoped, len(sets)):] {
		if set.Source.Name == policy.SourceSession {
			return
		}
	}
	if _, err := s.activate(ctx, scope, rules); err != nil {
		fmt.Fprintf(warnings{}, "dax: a sub-agent's grant for the session was not made again: %v\n", err)
	}
}

// childAsked are the sub-agents' calls the policy asked about for want
// of a rule, by call ID, as their questions name them: what "yes,
// always" may be offered for (QuestionOffer). At most maxChildAsked are
// kept, the oldest forgotten.
type childAsked struct {
	mu    sync.Mutex
	order []string
	calls map[string]askedFor
}

// askedFor is a sub-agent's call asked about: its tool and arguments,
// and the grant scope "yes, always" grants under, "" for the
// conversation's (a sub-agent that keeps its grants names its own). pass
// and words are the folder's pass offered for it, "" for none (passFor).
type askedFor struct {
	name        string
	args        json.RawMessage
	scope       string
	pass, words string
}

// sameArgs says whether a and b are the same arguments, however written;
// none at all is an empty object.
func sameArgs(a, b json.RawMessage) bool {
	parse := func(raw json.RawMessage) (v any, ok bool) {
		if len(raw) == 0 {
			raw = json.RawMessage("{}")
		}
		return v, json.Unmarshal(raw, &v) == nil
	}
	x, ok := parse(a)
	y, too := parse(b)
	return ok && too && reflect.DeepEqual(x, y)
}

const maxChildAsked = 256

func (c *childAsked) add(callID string, a askedFor) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.calls == nil {
		c.calls = map[string]askedFor{}
	}
	if _, ok := c.calls[callID]; !ok {
		c.order = append(c.order, callID)
	}
	c.calls[callID] = a
	if len(c.order) > maxChildAsked {
		delete(c.calls, c.order[0])
		c.order = c.order[1:]
	}
}

func (c *childAsked) get(callID string) (askedFor, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a, ok := c.calls[callID]
	return a, ok
}

// QuestionOffer is the grant dax offers with a question a sub-agent's
// call put (a background memory pass's write among them): a rule, for
// this session alone, when the policy asked about the call for want of
// one, in the words of the tool's extension (GrantRule) or the tool's
// bare name, or, with Words, a folder's pass (extension.Pass) when that
// is all the call asks about; nothing for any other question, an A2A
// caller's sub-agent's among them. A session grant, and a pass, reaches
// the session's sub-agents and made agents (childPolicy), those made
// later too, as it does the main agent, but for a sub-agent that keeps
// its grants (extension.WithOwnGrants), whose grant is its own alone.
func (s *Session) QuestionOffer(ctx context.Context, q agentturn.Question) GrantOffer {
	if s.Kit == nil || s.Kit.Engine() == nil || q.Call == nil {
		return GrantOffer{}
	}
	a, ok := s.childAsked.get(q.Call.CallID)
	// Two agents' calls may have one ID, and the last is the one kept: a
	// grant is offered only of the call the person reads.
	if !ok || a.name != q.Call.Name || !sameArgs(a.args, q.Call.Args) {
		return GrantOffer{}
	}
	if a.pass != "" {
		return GrantOffer{Rule: a.pass, Words: a.words}
	}
	// Kept in no file: a question's grant is the session's alone.
	return offerGrant(ctx, s.grantRules[a.name], a.name, a.args, s.mcpIDs.owner, "")
}

// GrantQuestion makes the session grant a person chose with their yes to
// the question q: rule must be the one QuestionOffer offers. It is the
// conversation's, or, for a sub-agent that keeps its grants
// (extension.WithOwnGrants), that sub-agent's alone. Make it before the
// Reply that answers q.
func (s *Session) GrantQuestion(ctx context.Context, q agentturn.Question, rule string) error {
	o := s.QuestionOffer(ctx, q)
	if o.Rule == "" || o.Rule != rule {
		return fmt.Errorf("dax offers no grant of %s for this question", rule)
	}
	if o.Words != "" {
		return s.grantPass(ctx, rule)
	}
	a, _ := s.childAsked.get(q.Call.CallID)
	return s.grantUnder(ctx, a.scope, rule)
}

// ruleString is a rule as it is written.
func ruleString(r agentpolicy.Rule) string {
	if r.Spec == "" {
		return r.Tool
	}
	return r.Tool + "(" + r.Spec + ")"
}

// DefaultGrantsFile is where the rules the user kept for each project
// are: grants.json in dir, the user's dax directory.
func DefaultGrantsFile(dir string) string { return filepath.Join(dir, "grants.json") }

// grantsFile is where o's saved grants are, "" for none: a session with
// no user directory (--bare) keeps none.
func (o Options) grantsFile() string {
	if o.UserDir == "" || o.Bare != nil {
		return ""
	}
	return DefaultGrantsFile(o.UserDir)
}

// grantsFileData is the grants file: per project, by its workspace (its
// identity, as dax sessions list has it), the allow rules kept for it.
type grantsFileData struct {
	Projects []savedGrants `json:"projects"`
}

// savedGrants are one project's: Allow the rules of no MCP server's
// tools, MCP those of an MCP server's, each with the server it was
// granted for, and Held those of an MCP server's saved by name, which
// are in force nowhere and kept for /permissions to list. A dax older
// than mcp ignores it and held, so asks again rather than apply such a
// grant by name, and drops them when it saves.
type savedGrants struct {
	Workspace recordedWorkspace `json:"workspace"`
	Allow     []string          `json:"allow"`
	MCP       []mcpGrant        `json:"mcp,omitempty"`
	Held      []string          `json:"held,omitempty"`
}

// mcpGrant is a rule of an MCP server's tool and the server it was
// granted for.
type mcpGrant struct {
	Rule   string      `json:"rule"`
	Server grantServer `json:"server"`
}

// keptGrants is what the grants file keeps for one project. A rule in
// allow that names an MCP server's tool is one saved before grants
// recorded the server, or one written there by hand; a start moves it to
// held.
type keptGrants struct {
	allow []string
	mcp   []mcpGrant
	held  []string
}

// add keeps rule, with server for a rule of an MCP server's tool, which
// takes the place of the same rule saved with none, one in held too.
func (k *keptGrants) add(rule string, server *grantServer) {
	k.held = slices.DeleteFunc(k.held, func(r string) bool { return r == rule })
	if server == nil {
		if !slices.Contains(k.allow, rule) {
			k.allow = append(k.allow, rule)
		}
		return
	}
	k.allow = slices.DeleteFunc(k.allow, func(r string) bool { return r == rule })
	if m := (mcpGrant{Rule: rule, Server: *server}); !slices.Contains(k.mcp, m) {
		k.mcp = append(k.mcp, m)
	}
}

// savedByName says whether allow holds a rule of an MCP server's tool,
// saved with no server.
func (k keptGrants) savedByName() bool {
	return slices.ContainsFunc(k.allow, func(r string) bool { return granting(r) && namesMCPTool(r) })
}

// retire moves the rules of allow saved by name to held.
func (k *keptGrants) retire() {
	k.allow = slices.DeleteFunc(k.allow, func(r string) bool {
		if !granting(r) || !namesMCPTool(r) {
			return false
		}
		if !slices.Contains(k.held, r) {
			k.held = append(k.held, r)
		}
		return true
	})
}

// granting says whether r is one rule that can allow something.
func granting(r string) bool {
	parsed, err := agentpolicy.ParseRules(r)
	return err == nil && len(parsed) == 1 && !strings.HasPrefix(parsed[0].Spec, "!")
}

// readGrants is what file keeps for the project in d; a missing file
// keeps none, and so does one another account could have written, with an
// error that says so. A rule that does not parse is left out.
func readGrants(file string, d workspace.Descriptor) (keptGrants, error) {
	var out keptGrants
	g, err := readGrantsFile(file)
	if err != nil {
		return out, err
	}
	key := recordedWorkspace{Kind: d.Kind, Ref: d.Ref, Root: d.Root}
	for _, p := range g.Projects {
		if p.Workspace != key {
			continue
		}
		for _, r := range p.Allow {
			if granting(r) {
				out.allow = append(out.allow, r)
			}
		}
		for _, m := range p.MCP {
			if granting(m.Rule) {
				out.mcp = append(out.mcp, m)
			}
		}
		for _, r := range p.Held {
			if granting(r) {
				out.held = append(out.held, r)
			}
		}
	}
	return out, nil
}

func readGrantsFile(file string) (grantsFileData, error) {
	var g grantsFileData
	if err := checkPrivate(file); err != nil {
		return g, fmt.Errorf("the grants file %s: %w; keeping no grants from it", file, err)
	}
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return g, nil
	}
	if err != nil {
		return g, fmt.Errorf("the grants file: %w", err)
	}
	if err := json.Unmarshal(b, &g); err != nil {
		return grantsFileData{}, fmt.Errorf("the grants file %s: %w; keeping no grants from it", file, err)
	}
	return g, nil
}

// saveGrant adds rule to what file keeps for the project in d. A rule of
// an MCP server's tool is kept with server, which it then needs, and
// takes the place of the same rule saved with none.
func saveGrant(file string, d workspace.Descriptor, rule string, server *grantServer) error {
	if namesMCPTool(rule) != (server != nil) {
		return fmt.Errorf("%s: a rule of an MCP server's tool, and no other, is kept with its server", rule)
	}
	key := recordedWorkspace{Kind: d.Kind, Ref: d.Ref, Root: d.Root}
	return updateGrants(file, func(g *grantsFileData) bool {
		if !slices.ContainsFunc(g.Projects, func(p savedGrants) bool { return p.Workspace == key }) {
			g.Projects = append(g.Projects, savedGrants{Workspace: key})
		}
		first := true
		for i := range g.Projects {
			p := &g.Projects[i]
			if p.Workspace != key {
				continue
			}
			// The first of the project's entries keeps the rule, and every
			// one drops the same rule saved by name.
			k := keptGrants{allow: p.Allow, mcp: p.MCP, held: p.Held}
			if first {
				k.add(rule, server)
				first = false
			} else if server != nil {
				same := func(r string) bool { return r == rule }
				k.allow, k.held = slices.DeleteFunc(k.allow, same), slices.DeleteFunc(k.held, same)
			}
			p.Allow, p.MCP, p.Held = k.allow, k.mcp, k.held
		}
		return true
	})
}

// retireGrants moves the rules file keeps by name for the project in d's
// MCP servers' tools to held, where they are told of no more.
func retireGrants(file string, d workspace.Descriptor) error {
	key := recordedWorkspace{Kind: d.Kind, Ref: d.Ref, Root: d.Root}
	return updateGrants(file, func(g *grantsFileData) bool {
		changed := false
		for i := range g.Projects {
			p := &g.Projects[i]
			k := keptGrants{allow: p.Allow, held: p.Held}
			if p.Workspace != key || !k.savedByName() {
				continue
			}
			k.retire()
			p.Allow, p.Held, changed = k.allow, k.held, true
		}
		return changed
	})
}

// updateGrants has change edit what file keeps, under the file's lock,
// in a private directory, and replaces the file whole when change says
// it changed something.
func updateGrants(file string, change func(*grantsFileData) bool) error {
	if err := private.SecureDir(filepath.Dir(file)); err != nil {
		return err
	}
	unlock, err := lockBeside(file)
	if err != nil {
		return err
	}
	defer unlock()
	g, err := readGrantsFile(file)
	if err != nil {
		return err
	}
	if !change(&g) {
		return nil
	}
	for i := range g.Projects {
		if g.Projects[i].Allow == nil {
			g.Projects[i].Allow = []string{}
		}
	}
	b, err := json.MarshalIndent(g, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".grants-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}
