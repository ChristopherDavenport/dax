package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentskill"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/facts/factspolicy"
	"github.com/ChristopherDavenport/dax/internal/config"
	"github.com/ChristopherDavenport/dax/internal/prompt"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/place"
)

// assembly is a session's extensions, built: their tools in order, as
// the executor's adapters, and what the policy and the sub-agents need
// of them.
type assembly struct {
	// bound are the IDs of the sets with a tool the session has: what an
	// extension's InstructWhenBound asks.
	bound map[string]bool
	// route is the executor under the binding, which sends a peer's calls to
	// the place of its own (route.go).
	route           *routeExec
	set             *connect.Set
	tools, readOnly []agenttool.Tool
	// unclaimed are the tools of a set no extension claims, offered under
	// their prefixed names (unclaimed.go). They are the kit's and the
	// policy's, not the extensions' (Env.Tools), and no rule of an
	// extension names them.
	unclaimed []agenttool.Tool
	matchers  map[string]agentpolicy.ToolMatcher
	aliases   map[string][]string
	shipped   []policy.Shipped
	hooks     []func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error)
	// kit is the session's kit once agentkit.New has built it, which
	// is after the policy's matchers are: a tool an extension Owns is
	// the kit's (skill), and whether its calls are decided on a facts
	// claim is known only through it (ownedSubjects).
	kit atomic.Pointer[agentkit.Kit]
	// owned are the names the extensions own: whose each is, and
	// whether its matcher gives subjects of its own (bind).
	owned map[string]ownedName
	// retired are the names the extensions declare removed
	// (extension.Extension.Retired).
	retired map[string]bool
	// grantRules are the extensions' GrantRule, by tool: the rule "yes,
	// always" grants for a call of it. An extension's tool with none is
	// offered its bare name.
	grantRules map[string]func(context.Context, string, json.RawMessage) string
	// personOnly are the extensions' PersonOnly tools, which an A2A
	// caller is refused (Session.personOnlyRefusal).
	personOnly map[string]bool
	// forkRefused are the names the extensions own and do not give a
	// fork (extension.Extension.ForkTools), sorted.
	forkRefused []string
	// peerRefused are the names the extensions own and give neither a
	// fork nor a created peer (ForkTools, PeerTools), sorted.
	peerRefused []string
	// frames are the extensions' FrameEvent, by the name of each of
	// their tools, and consenting the sources of the rules of the
	// extensions that set EventConsent.
	frames     map[string]eventFramer
	consenting []string
	// words are the extensions' TaskWords, by the name of each of their
	// tools.
	words map[string]func(string, json.RawMessage) string
}

// eventFramer is extension.Extension.FrameEvent.
type eventFramer = func(string, agenttool.EventOccurrence) (extension.FramedEvent, bool)

// ownedName is a name an extension owns: whose it is, and whether its
// matcher gives subjects of its own.
type ownedName struct {
	ext      string
	subjects bool
}

// mcpPrefixLower is the prefix of every MCP server's tools, which no
// extension may take, so the user's mcp__* rules reach only servers.
const mcpPrefixLower = "mcp__"

// build builds the extensions' tools over env, in this process, and
// checks what each claims (buildFrom). On an error the tools built are
// closed.
func build(exts []extension.Extension, env extension.ToolEnv) (*assembly, error) {
	x, err := inProcess(exts, env.Workspace, env.MaxReadBytes, sessionTools{files: env.Files, deliver: env.Deliver})
	if err != nil {
		return nil, err
	}
	a, err := buildFrom(context.Background(), exts, env, x, false, nil, nil)
	if err != nil {
		x.Close()
		return nil, err
	}
	return a, nil
}

// buildFrom binds x's tools, the extensions' wherever they run, and
// checks what each extension claims: its name, its tools, the names it
// owns and its aliases are unique across the session without regard to
// case; a read-only tool, a matcher and an alias name only the
// extension's own tools; a call a tool's facts claim names that is not
// one of them asks (factspolicy.SubjectsOf), unless the extension holds
// the claiming tool to it (HeldTo), and so does a subject a matcher
// gives; a tool names an extension of the session. A name an extension
// owns is a tool of the kit, decided on its facts claim once the kit is
// built and given to the assembly (bind). The extensions' matchers and
// hooks are built over env. With remote, x runs the tools elsewhere and env is this
// machine's view of it, so a matcher that gives a tool's subjects,
// which would read env, is refused: what a served call touches is the
// executor's to say, through the tool's facts claim. It closes nothing:
// x is the caller's. skip are the sets not bound, which a claim-only
// extension's set is at another version than the executor serves. hide are the sets whose tools the session keeps out
// of its tools (ExecutorOptions.Hide); an extension's set may not be one.
func buildFrom(ctx context.Context, exts []extension.Extension, env extension.ToolEnv, x connect.Executor, remote bool, hide []string, skip map[string]bool) (*assembly, error) {
	// setIDs are the IDs of the sets the session's extensions' tools are
	// in. The tools of any other set are bound under their prefixed names
	// (renaming, unclaimed.go), so the binding needs them first.
	setIDs := map[string]bool{}
	for _, e := range exts {
		id := setID(e)
		if setIDs[id] {
			return nil, fmt.Errorf("two extensions name the tool set %s", id)
		}
		setIDs[id] = true
	}
	hidden := map[string]bool{}
	for _, h := range hide {
		if setIDs[h] {
			return nil, fmt.Errorf("executor: set %s holds an extension's tools, which cannot be hidden", h)
		}
		hidden[h] = true
	}
	route := newRouteExec(x)
	rn := newRenaming(route, setIDs)
	rn.hidden = hidden
	// A call made from a peer's working directory is carried out from it.
	wd := &inDirExec{Executor: rn, rewrite: map[string]func(dir, tool string, args json.RawMessage) json.RawMessage{}}
	set, err := connect.Bind(ctx, wd)
	if err != nil {
		return nil, err
	}
	a := &assembly{bound: map[string]bool{}, route: route, set: set, frames: map[string]eventFramer{}, words: map[string]func(string, json.RawMessage) string{}, matchers: map[string]agentpolicy.ToolMatcher{}, aliases: map[string][]string{}, owned: map[string]ownedName{}, retired: map[string]bool{}, grantRules: map[string]func(context.Context, string, json.RawMessage) string{}, personOnly: map[string]bool{}}
	extNames := map[string]bool{}
	claimed := map[string]string{} // lower-case name -> the extension that has it
	claim := func(ext, name, what string) error {
		low := strings.ToLower(name)
		switch {
		case name == "":
			return fmt.Errorf("extension %s: a %s with no name", ext, what)
		case strings.HasPrefix(low, mcpPrefixLower):
			return fmt.Errorf("extension %s: %s %q: mcp__ names an MCP server's tools", ext, what, name)
		case claimed[low] != "" && !(what == "alias" && claimed[low] == ext):
			// An alias may differ from its own extension's tool only in
			// case, as dax-coding's Bash does from bash; it may not take
			// another extension's name.
			return fmt.Errorf("extension %s: %s %q: extension %s has that name", ext, what, name, claimed[low])
		}
		claimed[low] = ext
		return nil
	}
	for _, e := range exts {
		if e.Name == "" {
			return nil, errors.New("an extension with no name")
		}
		if extNames[e.Name] {
			return nil, fmt.Errorf("two extensions named %s", e.Name)
		}
		extNames[e.Name] = true
		// Not claimed: a session may have a tool by a retired name today.
		for _, n := range e.Retired {
			a.retired[n] = true
		}
		own := map[string]bool{}
		var tools []connect.Bound
		var pre func(context.Context, string, json.RawMessage) (string, error)
		if e.BeforeCall != nil {
			pre = e.BeforeCall(env)
		}
		for _, t := range set.Tools() {
			if t.Set != setID(e) || skip[t.Set] {
				continue
			}
			a.bound[t.Set] = true
			tools = append(tools, t)
			adapter := t.Adapter
			if pre != nil {
				adapter = beforeCall(adapter, pre)
			}
			a.tools = append(a.tools, adapter)
			if err := claim(e.Name, t.Name(), "tool"); err != nil {
				return nil, err
			}
			own[t.Name()] = true
		}
		// The names the set holds that this executor does not serve are
		// still the extension's, so its rules and matchers may name them.
		for _, n := range e.SetTools {
			if own[n] {
				continue
			}
			if err := claim(e.Name, n, "tool"); err != nil {
				return nil, err
			}
			own[n] = true
		}
		if e.InDir != nil {
			for n := range own {
				wd.rewrite[n] = e.InDir
			}
		}
		if e.GrantRule != nil {
			if fn := e.GrantRule(env); fn != nil {
				for _, t := range tools {
					a.grantRules[t.Name()] = fn
				}
				for _, n := range e.Owns {
					a.grantRules[n] = fn
				}
			}
		}
		listed := map[string]bool{}
		readOnly := func(t connect.Bound) error {
			// The annotations are hints, never enough to allow; they
			// may make a decision stricter, as refusing this one does.
			if an := t.Annotations; !an.ReadOnly && an.Destructive {
				return fmt.Errorf("extension %s: %q is read-only but annotated destructive", e.Name, t.Name())
			}
			listed[t.Name()] = true
			a.readOnly = append(a.readOnly, t.Adapter)
			return nil
		}
		for _, n := range e.ReadOnly {
			i := slices.IndexFunc(tools, func(t connect.Bound) bool { return t.Name() == n })
			if i < 0 && slices.Contains(e.SetTools, n) {
				continue
			}
			if i < 0 {
				return nil, fmt.Errorf("extension %s: read-only %q is not one of its tools", e.Name, n)
			}
			if err := readOnly(tools[i]); err != nil {
				return nil, err
			}
		}
		// An executor may say a tool is read-only that the extension's
		// list does not name; it is checked as one the list names.
		for _, t := range tools {
			if t.ReadOnly && !listed[t.Name()] {
				if err := readOnly(t); err != nil {
					return nil, err
				}
			}
		}
		for _, n := range e.Owns {
			if err := claim(e.Name, n, "tool"); err != nil {
				return nil, err
			}
			own[n] = true
		}
		if e.FrameEvent != nil {
			for n := range own {
				a.frames[n] = e.FrameEvent
			}
		}
		if e.TaskWords != nil {
			for n := range own {
				a.words[n] = e.TaskWords
			}
		}
		if e.EventConsent {
			a.consenting = append(a.consenting, policy.SourceExtension(e.Name))
		}
		ruleNames := slices.Collect(maps.Keys(own))
		for alias, targets := range e.Aliases {
			if err := claim(e.Name, alias, "alias"); err != nil {
				return nil, err
			}
			for _, t := range targets {
				if !own[t] {
					return nil, fmt.Errorf("extension %s: alias %s names %q, which is not one of its tools", e.Name, alias, t)
				}
			}
			a.aliases[alias] = targets
			ruleNames = append(ruleNames, alias)
		}
		var ms map[string]agentpolicy.ToolMatcher
		if e.Matchers != nil {
			ms = e.Matchers(env)
		}
		for name, m := range ms {
			if !own[name] {
				return nil, fmt.Errorf("extension %s: matcher for %q, which is not one of its tools", e.Name, name)
			}
			if remote && m.Subjects != nil && slices.ContainsFunc(tools, func(t connect.Bound) bool { return t.Name() == name }) {
				return nil, fmt.Errorf("extension %s: the matcher for %q gives its subjects, which would read this machine; with an executor a served tool's subjects come from its facts claim", e.Name, name)
			}
		}
		for name, targets := range e.HeldTo {
			if !own[name] {
				return nil, fmt.Errorf("extension %s: holds %q to another tool's rules, which is not one of its tools", e.Name, name)
			}
			for _, t := range targets {
				if t == "" || own[t] {
					return nil, fmt.Errorf("extension %s: holds %q to %q, which is not another extension's tool", e.Name, name, t)
				}
			}
		}
		// What a call of a tool that claims is matched as comes from its
		// facts claim, whichever extension's it is: the policy reads the
		// machine only through the tools. A claim, and a matcher's own
		// subjects, may name only this extension's own names, so they
		// cannot borrow another's rules; a claim may name the tools
		// HeldTo holds the claiming tool to, whose asks and denies alone
		// then apply.
		adapters := make([]agenttool.Tool, len(tools))
		for i, t := range tools {
			adapters[i] = t.Adapter
		}
		ms, err = factspolicy.Matchers(adapters, ruleNames, e.HeldTo, ms)
		if err != nil {
			return nil, fmt.Errorf("extension %s: %w", e.Name, err)
		}
		// A name the extension owns is a tool its kit options add, which
		// exists once the kit is built, after the policy's matchers: its
		// subjects are looked up at each decision.
		for _, n := range e.ForkTools {
			if !slices.Contains(e.Owns, n) {
				return nil, fmt.Errorf("extension %s: gives a fork %q, which is not a tool it owns", e.Name, n)
			}
		}
		for _, n := range e.PeerTools {
			if !slices.Contains(e.Owns, n) {
				return nil, fmt.Errorf("extension %s: gives a created peer %q, which is not a tool it owns", e.Name, n)
			}
		}
		for _, n := range e.Owns {
			if !slices.Contains(e.ForkTools, n) {
				a.forkRefused = append(a.forkRefused, n)
				if !slices.Contains(e.PeerTools, n) {
					a.peerRefused = append(a.peerRefused, n)
				}
			}
		}
		for _, n := range e.Owns {
			m := ms[n]
			a.owned[n] = ownedName{ext: e.Name, subjects: m.Subjects != nil}
			m.Subjects = a.ownedSubjects(n, ruleNames, e.HeldTo[n], m.Subjects)
			ms[n] = m
		}
		maps.Copy(a.matchers, ms)
		for _, n := range e.Lifts {
			if !own[n] {
				return nil, fmt.Errorf("extension %s: lifts %q, which is not one of its tools", e.Name, n)
			}
		}
		for _, n := range e.PersonOnly {
			// An extension whose tools are only its Set's (Tools nil) may name
			// one the executor does not serve: the name is then offered to no
			// one, so nothing is refused by it.
			if !own[n] && (e.Tools != nil || e.Set.ID == "") {
				return nil, fmt.Errorf("extension %s: keeps %q to the person, which is not one of its tools", e.Name, n)
			}
			a.personOnly[n] = true
		}
		if p := e.Policy; len(p.Allow)+len(p.Ask)+len(p.Deny)+len(e.Lifts)+len(e.ModeRules) > 0 {
			slices.Sort(ruleNames)
			a.shipped = append(a.shipped, policy.Shipped{Name: e.Name, Rules: p, Owns: ruleNames, Lifts: e.Lifts, Modes: e.ModeRules})
		}
		if e.BeforeToolCall != nil {
			if h := e.BeforeToolCall(env); h != nil {
				a.hooks = append(a.hooks, h)
			}
		}
	}
	// The tools of a set no extension claims are offered under their
	// prefixed names, and refused where a name is taken (unclaimed.go).
	seen := map[string]string{}
	for _, t := range set.Tools() {
		if setIDs[t.Set] {
			continue
		}
		if err := checkUnclaimed(claimed, seen, t); err != nil {
			return nil, err
		}
		a.unclaimed = append(a.unclaimed, t.Adapter)
	}
	// The rewrite a call runs with if allowed comes from its tool's facts
	// claim, as its subjects do, a tool an extension owns included, and
	// one of an unclaimed set too.
	if factspolicy.Hook(a.allTools()) != nil || len(a.owned) > 0 {
		h := factspolicy.HookFor(a.lookup)
		a.hooks = append([]func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error){h}, a.hooks...)
	}
	return a, nil
}

// kitTool is the tool of an owned name in the session's kit, once the
// kit is built.
func (a *assembly) kitTool(name string) (agenttool.Tool, bool) {
	if _, ok := a.owned[name]; !ok {
		return nil, false
	}
	k := a.kit.Load()
	if k == nil {
		return nil, false
	}
	return k.LookupTool(name)
}

// ownedSubjects is the subjects splitter of name, a tool an extension
// owns: the tool's facts claim when the kit's tool makes one (own the
// extension's names, held the tools HeldTo holds it to); otherwise its
// matcher's own subjects, inner, or the call itself.
func (a *assembly) ownedSubjects(name string, own, held []string, inner agentpolicy.Subjects) agentpolicy.Subjects {
	return func(ctx context.Context, args json.RawMessage) ([]agentpolicy.Subject, error) {
		if t, ok := a.kitTool(name); ok {
			if s := factspolicy.Subjects(t, own, held); s != nil {
				return s(ctx, args)
			}
		}
		if inner != nil {
			return inner(ctx, args)
		}
		return []agentpolicy.Subject{{Args: args}}, nil
	}
}

// lookup finds a tool whose claim's rewrite the facts hook applies:
// one of the extensions' Tools, or a name they own, in the kit.
func (a *assembly) lookup(name string) (agenttool.Tool, bool) {
	for _, t := range a.allTools() {
		if t.Name() == name {
			return t, true
		}
	}
	return a.kitTool(name)
}

// allTools are the tools the kit offers from the assembly: the
// extensions' in order, then those of the unclaimed sets.
func (a *assembly) allTools() []agenttool.Tool {
	return append(slices.Clone(a.tools), a.unclaimed...)
}

// bind gives the assembly the session's kit, and checks what the
// extensions own against it: a matcher that gives subjects of its own
// for a tool the kit's claims, as one for a tool of Tools does, is an
// error.
func (a *assembly) bind(k *agentkit.Kit) error {
	a.kit.Store(k)
	for name, o := range a.owned {
		if !o.subjects {
			continue
		}
		if t, ok := a.kitTool(name); ok && agenttool.IsFactual(t) {
			return fmt.Errorf("extension %s: matcher for %q: the tool's facts claim gives its subjects", o.ext, name)
		}
	}
	return nil
}

// hook is the extensions' BeforeToolCall hooks as one, nil for none.
func (a *assembly) hook() func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
	if len(a.hooks) == 0 {
		return nil
	}
	return agentturn.ChainBeforeToolCall(a.hooks...)
}

// env is the session as the extensions' kit options see it.
type sessionEnv struct {
	s        *Session
	a        *assembly
	te       extension.ToolEnv
	agentsMD string
	eng      *atomic.Pointer[agentpolicy.Engine]
	// sub are the extensions' SubagentTools, built before their kit
	// options (buildSubagentTools).
	sub []agenttool.Tool
}

// buildSubagentTools builds every extension's SubagentTools over e,
// and checks each: one of the names its extension owns, given once,
// and annotated read-only and not destructive, since a sub-agent is
// given it beside the tools that only look.
func (e *sessionEnv) buildSubagentTools(exts []extension.Extension) error {
	seen := map[string]bool{}
	for _, x := range exts {
		if x.SubagentTools == nil {
			continue
		}
		ts, err := x.SubagentTools(e)
		if err != nil {
			return fmt.Errorf("extension %s: %w", x.Name, err)
		}
		for _, t := range ts {
			name := t.Name()
			an := agenttool.AnnotationsOf(t)
			switch {
			case !slices.Contains(x.Owns, name):
				return fmt.Errorf("extension %s: sub-agent tool %q is not one of the names it owns", x.Name, name)
			case seen[name]:
				return fmt.Errorf("extension %s: sub-agent tool %q is given twice", x.Name, name)
			case !an.ReadOnly || an.Destructive:
				return fmt.Errorf("extension %s: sub-agent tool %q is not annotated read-only", x.Name, name)
			}
			seen[name] = true
			e.sub = append(e.sub, t)
		}
	}
	return nil
}

var _ extension.Env = (*sessionEnv)(nil)

// capped are ts with their results cut to their caps, as the main
// agent's are, for a sub-agent's configuration.
func (e *sessionEnv) capped(ts []agenttool.Tool) []agenttool.Tool {
	out := make([]agenttool.Tool, len(ts))
	for i, t := range ts {
		out[i] = e.s.capTool(t)
	}
	return out
}

func (e *sessionEnv) ToolEnv() extension.ToolEnv      { return e.te }
func (e *sessionEnv) Name() string                    { return e.s.opts.Name }
func (e *sessionEnv) HostEnv() []string               { return slices.Clone(e.s.env) }
func (e *sessionEnv) Dir() string                     { return e.s.opts.Dir }
func (e *sessionEnv) UserDir() string                 { return e.s.opts.UserDir }
func (e *sessionEnv) Tools() []agenttool.Tool         { return e.capped(e.a.tools) }
func (e *sessionEnv) ReadOnlyTools() []agenttool.Tool { return e.capped(e.a.readOnly) }
func (e *sessionEnv) SubagentTools() []agenttool.Tool { return e.capped(e.sub) }

func (e *sessionEnv) ReloadSkills() { e.s.skillsStale.Store(true) }

// OwnSkills implements extension.Env (skills.go).
func (e *sessionEnv) OwnSkills(own func(*agentskill.Skill) bool) { e.s.ownSkill = own }

// Deliver implements extension.Env (deliver.go).
func (e *sessionEnv) Deliver(d extension.Delivery) error { return e.s.deliver(d) }

// DeferMCP implements extension.Env.
func (e *sessionEnv) DeferMCP(source string, tools []agenttool.Tool) bool {
	return e.s.deferMCP(source, tools)
}

// SetMode implements extension.Env.
func (e *sessionEnv) SetMode(ctx context.Context, mode, reason string) error {
	_, err := e.s.setMode(ctx, mode, reason)
	return err
}

// Tool implements extension.Env: the kit's, as it offers it outside
// any run, else a deferred server's that is not loaded.
func (e *sessionEnv) Tool(name string) (agenttool.Tool, bool) {
	if t, ok := e.s.Kit.LookupTool(name); ok {
		return t, true
	}
	return e.s.heldTool(name)
}

// StartTool implements extension.Env (firstuse.go).
func (e *sessionEnv) StartTool(ctx context.Context, name string) (agenttool.Tool, error) {
	// A name a record gave, resolved again, is not given where it is now
	// another server's than the one it was (movedNames), there or not.
	if server, ok := serverOfTool(name); ok && extension.IsRestoring(ctx) && slices.Contains(e.s.moved, server) {
		return nil, fmt.Errorf("%s: the record does not show that the server of that name is the one it was given from; a peer you create now may be given it", view.CleanLine(name))
	}
	if t, ok := e.Tool(name); ok {
		return t, nil
	}
	server, ok := e.s.serverToStart(ctx, name)
	if !ok {
		return nil, nil
	}
	if err := e.s.startServer(ctx, server); err != nil {
		return nil, err
	}
	if t, ok := e.Tool(name); ok {
		return t, nil
	}
	return nil, fmt.Errorf("the MCP server %s has no tool %s", server, view.CleanLine(name))
}

// Kit implements extension.Env: nil until open has built it.
func (e *sessionEnv) Kit() *agentkit.Kit { return e.s.Kit }

func (e *sessionEnv) ChildBeforeTurn() func(context.Context, agentturn.TurnStartInfo) (openresponses.Items, error) {
	return e.s.nestedMD
}

func (e *sessionEnv) ChildBeforeModelCall() func(context.Context, *openresponses.Request) error {
	return e.s.beforeModelCall
}

func (e *sessionEnv) SearchScope(ctx context.Context, q *agentsession.Query) error {
	return e.s.SearchScope(ctx, q)
}

func (e *sessionEnv) Caller(ctx context.Context) (string, bool) { return callerOf(ctx) }

// ChildConsent implements extension.Env.
func (e *sessionEnv) ChildConsent() func(context.Context, agentturn.ConsentCall) string {
	return e.s.childConsent
}

// CarryCaller implements extension.Env.
func (e *sessionEnv) CarryCaller(from, to context.Context) context.Context {
	if who, ok := callerOf(from); ok {
		return context.WithValue(to, peerKey{}, who)
	}
	return to
}
func (e *sessionEnv) Model() openresponses.Streamer        { return e.s.opts.Streamer }
func (e *sessionEnv) Omit(o agentkit.Omission)             { e.s.refused = append(e.s.refused, o) }
func (e *sessionEnv) Log(format string, args ...any)       { e.s.opts.log("%s", logText(format, args...)) }
func (e *sessionEnv) SystemPrompt(except ...string) string { return e.s.systemPrompt(except...) }

// Rules implements extension.Env: the user's, the project's and the
// saved rules, those of the session's options and those the user kept for
// this project that are in force now (grantsInForce).
func (e *sessionEnv) Rules() []extension.Rule {
	p := e.s.opts.Policy
	if p == nil {
		return nil
	}
	var out []extension.Rule
	layer := func(name, path string, r policy.Rules) {
		for _, t := range r.Allow {
			out = append(out, extension.Rule{Text: t, Effect: "allow", Layer: name, Path: path})
		}
		for _, t := range r.Ask {
			out = append(out, extension.Rule{Text: t, Effect: "ask", Layer: name, Path: path})
		}
		for _, t := range r.Deny {
			out = append(out, extension.Rule{Text: t, Effect: "deny", Layer: name, Path: path})
		}
	}
	layer("user", p.UserPath, p.User)
	layer("project", p.ProjectPath, p.Project)
	// The rules "yes, always" kept are in the grants file, which the
	// session reads into its policy after the extensions' Kit has run, so
	// it is read here too. What is wrong with it is said then.
	path, saved := p.SavedPath, p.Saved
	if f := e.s.opts.grantsFile(); f != "" {
		kept, _ := readGrants(f, e.s.ws.Descriptor())
		path, saved = f, e.s.savedRules(saved, kept)
	}
	layer("saved", path, policy.Rules{Allow: saved})
	return out
}

// AgentsMD implements extension.Env: on an A2A caller's context, the
// chain without the person's own files, as the caller's requests carry
// it (caller.go).
func (e *sessionEnv) AgentsMD(ctx context.Context) string {
	if _, peer := callerOf(ctx); peer {
		return e.s.callerMD.caller
	}
	return e.agentsMD
}

func (e *sessionEnv) SubagentModel() openresponses.Streamer {
	if s := e.s.opts.SubagentStreamer; s != nil {
		return s
	}
	return e.s.opts.Streamer
}

// Priced implements extension.Env (recorded.go).
func (e *sessionEnv) Priced(model string) error { return e.s.priced(model) }

// SubagentLive implements extension.Env.
func (e *sessionEnv) SubagentLive() string { return e.s.SubagentModel() }

// SubagentDepth implements extension.Env.
func (e *sessionEnv) SubagentDepth() int {
	if d := e.s.opts.MaxSubagentDepth; d != nil {
		return *d
	}
	return config.DefaultSubagentDepth
}

// ForkRefused implements extension.Env.
func (e *sessionEnv) ForkRefused() []string {
	out := slices.Clone(e.a.forkRefused)
	slices.Sort(out)
	return out
}

// PeerRefused implements extension.Env.
func (e *sessionEnv) PeerRefused() []string {
	out := slices.Clone(e.a.peerRefused)
	slices.Sort(out)
	return out
}

func (e *sessionEnv) Live() (string, bool) {
	think, main := e.s.now()
	return main, think
}

func (e *sessionEnv) Reasoning(ctx context.Context, model string, think bool) openresponses.ReasoningConfig {
	o := e.s.liveOptions()
	o.Think = think
	return o.reasoningFor(ctx, model)
}

func (e *sessionEnv) Fit(ctx context.Context, model string, r openresponses.ReasoningConfig) openresponses.ReasoningConfig {
	return e.s.opts.fit(ctx, model, r)
}

func (e *sessionEnv) ChildPolicy(name string) func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
	if e.s.opts.Policy == nil {
		return nil
	}
	return e.s.childPolicy(name, e.eng, e.a.hook(), e.a.set)
}

// systemPrompt is the main agent's part of the system prompt: dax's
// role line, the instructions of every extension but those named in
// except, in order, the user's own, the workspace's root as the
// working directory, and the session's place statement after it.
func (s *Session) systemPrompt(except ...string) string {
	o := s.opts
	var extra []string
	for _, e := range o.Extensions {
		if !slices.Contains(except, e.Name) {
			if e.InstructWhenBound && !s.bound[setID(e)] {
				continue
			}
			extra = append(extra, e.Instructions)
		}
	}
	return prompt.Build(o.Name, s.ws.Root(), place.Render(s.place), append(extra, o.Instructions)...)
}

// logText is an extension's note as the session prints it: cleaned of
// the escape sequences and control characters a remote's text it quotes
// may carry (a card's URL, a server's status line), whichever extension
// it is, since the note goes straight to the user's terminal.
func logText(format string, args ...any) string {
	return view.Clean(fmt.Sprintf(format, args...))
}

// kitEnv is the Env an extension's Kit is given: the session's, with
// WrapOwned bound to the extension's names.
type kitEnv struct {
	*sessionEnv
	own []string
}

// WrapOwned implements extension.Env for the extension's Kit.
func (k kitEnv) WrapOwned(fn func(agenttool.Tool) agenttool.Tool) {
	for _, n := range k.own {
		k.s.wraps[n] = fn
	}
}

// WrapOwned implements extension.Env: outside an extension's Kit there
// is no extension whose tools it would wrap.
func (e *sessionEnv) WrapOwned(func(agenttool.Tool) agenttool.Tool) {}

// OnClose implements extension.Env.
func (e *sessionEnv) OnClose(fn func()) {
	e.s.closeMu.Lock()
	defer e.s.closeMu.Unlock()
	e.s.onClose = append(e.s.onClose, fn)
}

// beforeCall is t with the extension's step run before each call: after the
// policy allowed it, and with the step's note said before the result.
func beforeCall(t agenttool.Tool, pre func(context.Context, string, json.RawMessage) (string, error)) agenttool.Tool {
	return agenttool.Wrap(t, func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
		note, err := pre(ctx, t.Name(), call.Args)
		if err != nil {
			return agenttool.Result{}, err
		}
		res, err := t.Execute(ctx, call)
		if err == nil && note != "" {
			switch {
			case len(res.Output.Parts) > 0:
				res.Output.Parts = append(openresponses.Contents{&openresponses.Text{Text: note + "\n\n"}}, res.Output.Parts...)
			default:
				res.Output.Text = note + "\n\n" + res.Output.Text
			}
		}
		return res, err
	})
}
