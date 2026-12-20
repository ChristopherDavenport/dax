package agent

// This file is box.confine: which of a box's tools the session's policy
// takes as confined, so a bare ask rule for them does not ask (see
// docs/sandbox.md, "Fewer questions in a box"). The claim is the
// session's, made from the user's own opt-in and from the place statements
// of the box place dax serves in process (ExecutorOptions.TrustPlace): the
// workspace's and each unit's. Nothing another executor says, that it is a
// box included, and nothing a unit says of itself, is read for it.
//
// It works through agentpolicy's confinement: the session adds a bare
// ask rule of source policy.SourceBox for each tool the box may
// confine, and a call the function below claims skips it. An ask beats
// an allow whatever the source, so the function also claims every call
// the policy would allow without those rules (the baseline engine): no
// call that runs unasked today asks because the box's rules are there.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/internal/boxconfig"
	"github.com/ChristopherDavenport/dax/internal/config"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/tool"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/place"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"
)

// codingExtension names the extension whose bash, write and edit the
// workspace's confinement may cover.
const codingExtension = "dax-coding"

// workspaceTools are the workspace's tools box.confine "workspace"
// covers: the ones that change the project, which is what asks today.
var workspaceTools = []string{"bash", "write", "edit"}

// boxEnvelope is one unit the claim judges, as its place statement says it
// is. A member a predicate needs that is absent or not made refuses.
type boxEnvelope struct {
	Name, Kind string
	Place      *workspace.Place
	// placeMode is the mode the maker made the workspace's place in
	// (Executor.SetPlaceMode).
	placeMode workspace.MakeMode
}

// placeEnvelope is the unit name of kind as the place statement p says it is.
func placeEnvelope(name, kind string, p *workspace.Place) boxEnvelope {
	return boxEnvelope{Name: name, Kind: kind, Place: p}
}

// checkPlace is nil when e's place may decide the claim: it passes Validate
// and CheckMade. Otherwise the error says why, and the unit is claimed for
// nothing.
func (e boxEnvelope) checkPlace() error {
	if err := e.Place.Validate(); err != nil {
		return err
	}
	return place.CheckMade(*e.Place)
}

// runtime is the isolation runtime the place states, "" for none.
func (e boxEnvelope) runtime() string {
	if e.Place.Isolation == nil {
		return ""
	}
	return string(e.Place.Isolation.Runtime)
}

// isSandboxed reports whether the unit runs under a sandboxed runtime, one
// on a kernel of its own: its made isolation is runsc or kata. Under runc a
// container is a much weaker boundary.
func (e boxEnvelope) isSandboxed() bool {
	i := e.Place.Isolation
	return i != nil && i.Source == workspace.SourceMade &&
		(i.Runtime == workspace.RuntimeRunsc || i.Runtime == workspace.RuntimeKata)
}

// offInternet reports whether the unit has no internet: its made network is
// none, or internal (the place's services only, on a network with no route out).
// A place that states no network does not qualify.
func (e boxEnvelope) offInternet() bool {
	n := e.Place.Network
	return n != nil && n.Source == workspace.SourceMade && (n.Mode == workspace.NetworkNone || n.Mode == workspace.NetworkInternal)
}

// noSecrets reports whether the unit holds no secret. A maker states the
// member only for a unit that holds one, so a statement without it holds
// none.
func (e boxEnvelope) noSecrets() bool {
	sec := e.Place.Secrets
	return sec == nil || sec.Source == workspace.SourceMade && len(sec.Names) == 0
}

// contained reports whether the unit's files keep it off the user's own:
// its made mounts are the project read-only, the state directory read-write,
// and tmp mounts that tmpApart accepts. A place with no files member is not
// contained.
func (e boxEnvelope) contained() bool {
	f := e.Place.Files
	if f == nil || f.Source != workspace.SourceMade {
		return false
	}
	project, hasProject := "", false
	for _, m := range f.Mounts {
		if m.Role == workspace.RoleProject {
			project, hasProject = m.Path, true
		}
	}
	for _, m := range f.Mounts {
		switch {
		case m.Role == workspace.RoleProject && m.Access == workspace.AccessRO:
		case m.Role == workspace.RoleState && m.Access == workspace.AccessRW:
		case m.Role == workspace.RoleTmp:
			if !tmpApart(m.Path, project, hasProject, f.Mounts) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// tmpApart reports whether a tmp mount at p keeps off the user's own
// files: p is not "/", is not the project's path, under it or above it, and
// is not above a read-write mount that is not tmp. With no project mount,
// the rest of the rule alone applies.
func tmpApart(p, project string, hasProject bool, mounts []workspace.Mount) bool {
	p = path.Clean(p)
	if p == "/" {
		return false
	}
	if hasProject && (pathWithin(p, project) || pathWithin(path.Clean(project), p)) {
		return false
	}
	for _, m := range mounts {
		if m.Role != workspace.RoleTmp && m.Access == workspace.AccessRW && pathWithin(path.Clean(m.Path), p) {
			return false
		}
	}
	return true
}

// pathWithin reports whether the clean path a is b or under it; "/" holds
// every path.
func pathWithin(a, b string) bool {
	b = path.Clean(b)
	return b == "/" || a == b || strings.HasPrefix(a, b+"/")
}

// placeEnvelopes are the envelopes of the box place ex serves: its
// workspace's, from the made members of its statement, and each offered
// unit's, from that server's statement. Reading one starts nothing. One that
// cannot be read is a warning, and its unit is claimed for nothing.
func placeEnvelopes(ctx context.Context, ex *Executor, offered []offeredName) []boxEnvelope {
	var out []boxEnvelope
	switch p, err := ex.r.Place(ctx); {
	case err != nil:
		fmt.Fprintf(warnings{}, "dax: box.confine: the workspace's place statement is not read, so its tools ask as without it: %v\n", err)
	case p != nil:
		made := p.Made()
		e := placeEnvelope(boxconfig.DefaultUnit, boxconfig.KindWorkspace, &made)
		e.placeMode = ex.placeMode
		out = append(out, e)
	}
	for _, n := range offered {
		p, err := ex.r.ServerPlace(ctx, n.name)
		if err == nil && p == nil {
			err = errors.New("it says none")
		}
		if err != nil {
			fmt.Fprintf(warnings{}, "dax: box.confine: the unit %s's place statement is not read, so its tools ask as without it: %v\n", n.name, err)
			continue
		}
		out = append(out, placeEnvelope(n.name, boxconfig.KindMCP, p))
	}
	return out
}

// confiner is the session's claim of confinement for its box's tools.
type confiner struct {
	set *connect.Set
	// workspace is the label of the workspace's confinement, "" when its
	// tools are not claimed.
	workspace string
	// units are the claimed MCP units' labels by name.
	units map[string]string
	// baseline is the session's policy without SourceBox's rules: a call
	// it allows is claimed, so those rules never make it ask.
	baseline *agentpolicy.Engine
}

// childDecisionKey marks a sub-agent's decision, which box.confine
// does not cover: a sub-agent held to the read-only tools rests on the
// analyzer, so a sub-agent's calls ask or run as they do without it.
type childDecisionKey struct{}

func childDecision(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, childDecisionKey{}, name)
}

// newConfiner is the claim box.confine mode makes over the units envs
// (placeEnvelopes), nil when it claims nothing: mode off, no box, or no
// tool whose envelope qualifies. project are the project's ask rules: a
// tool a bare one of them covers is not claimed, since a repository's
// bare ask would otherwise turn into an allow. offered are the servers
// the box offered and the session connected, each by its declared
// name, a unit's, and its final one, its tools' (finalNames): a unit's
// tools are claimed only when it is one of them, under its final name.
func newConfiner(mode string, envs []boxEnvelope, set *connect.Set, project []string, aliases map[string][]string, offered []offeredName) (*confiner, error) {
	if !confines(mode) || len(envs) == 0 || set == nil {
		return nil, nil
	}
	asked, err := projectBareAsks(project, aliases)
	if err != nil {
		return nil, err
	}
	c := &confiner{set: set, units: map[string]string{}}
	for _, e := range envs {
		if err := e.checkPlace(); err != nil {
			fmt.Fprintf(warnings{}, "dax: box.confine: the unit %s's place statement is not claimed, so its tools ask as without it: %v\n", e.Name, err)
			continue
		}
		label := "box:" + e.runtime() + ":" + e.Name
		switch e.Kind {
		case boxconfig.KindWorkspace:
			if mode != config.ConfineWorkspace {
				break
			}
			// A program a confined call runs must not write what the user's
			// git runs. In a place the maker made, only a clone keeps that,
			// its work coming back as git objects. rw holds the repository's
			// .git, the configured paths and .husky read-only, but not what
			// a hook runs from the tree (scripts, node_modules/.bin, which
			// husky puts first on the PATH).
			if e.placeMode != workspace.ModeClone {
				why := "the mode of this place is not known"
				if e.placeMode == workspace.ModeRW {
					why = "this is an rw place, where a command can write what your git hooks run (node_modules/.bin, say)"
				}
				fmt.Fprintf(warnings{}, "dax: box.confine workspace does nothing here: %s, so the workspace's tools ask as without it\n", why)
				break
			}
			if !e.offInternet() || !e.isSandboxed() {
				break
			}
			c.workspace = label
		case boxconfig.KindMCP:
			// A unit's tools are claimed only when the unit is a server
			// the box offered and the session connected, besides an
			// envelope: never a name some other server took.
			i := slices.IndexFunc(offered, func(n offeredName) bool { return n.name == e.Name })
			if i < 0 {
				break
			}
			// A project's bare ask of the unit by either name holds.
			final := offered[i].final
			if e.offInternet() && e.noSecrets() && e.contained() && e.isSandboxed() && !asked.unit(e.Name) && !asked.unit(final) {
				c.units[final] = label
			}
		}
	}
	if c.workspace != "" {
		for _, t := range workspaceTools {
			if asked.tool(t) {
				// One bare ask the project made covers the lot: claiming
				// the others would split what the repository asked for.
				c.workspace = ""
				break
			}
		}
	}
	if c.workspace == "" && len(c.units) == 0 {
		return nil, nil
	}
	return c, nil
}

// rules are the SourceBox rules c needs: a bare ask for each tool it
// may claim, which its claim skips.
func (c *confiner) rules() []string {
	var out []string
	if c.workspace != "" {
		out = append(out, workspaceTools...)
	}
	units := make([]string, 0, len(c.units))
	for u := range c.units {
		units = append(units, u)
	}
	slices.Sort(units)
	for _, u := range units {
		out = append(out, "mcp__"+u+"__*")
	}
	return out
}

// claim is agentpolicy's WithConfinement function: whether a call runs
// confined, and by what.
func (c *confiner) claim(ctx context.Context, t agenttool.Tool, args json.RawMessage) (bool, string) {
	if t == nil {
		return false, ""
	}
	name := t.Name()
	label := c.label(ctx, name, args)
	if ok, by := c.baselineAllows(ctx, t, args); ok {
		if label != "" {
			return true, label
		}
		return true, by
	}
	if label == "" {
		return agenttool.ConfinedBy(ctx, t, args)
	}
	return true, label
}

// label is what confines a call of name with args by c's own reading,
// "" for none: a claimed unit's tool, or, outside a sub-agent, a
// workspace tool whose call stays off the protected paths.
func (c *confiner) label(ctx context.Context, name string, args json.RawMessage) string {
	if _, child := ctx.Value(childDecisionKey{}).(string); child {
		return ""
	}
	for u, l := range c.units {
		if strings.HasPrefix(name, "mcp__"+u+"__") {
			return l
		}
	}
	if c.workspace == "" {
		return ""
	}
	b, ok := c.set.ByName(name)
	if !ok || b.Set != toolset.StandardID {
		return ""
	}
	switch name {
	case "bash", "write", "edit":
	default:
		return ""
	}
	f, err := c.set.Facts(ctx, name, args)
	if err != nil {
		return ""
	}
	// .dax is dax's own project directory, which a confined call may not
	// name: the library protects the rest of the list.
	if name == "bash" {
		if !tool.ConfinableBash(args, f, ".dax") {
			return ""
		}
	} else if !tool.ConfinablePath(f, ".dax") {
		return ""
	}
	return c.workspace
}

// baselineAllows reports whether the policy without SourceBox's rules
// allows the call, and a label that says so for the verdict, which
// names the box's rule it skipped.
func (c *confiner) baselineAllows(ctx context.Context, t agenttool.Tool, args json.RawMessage) (bool, string) {
	if c.baseline == nil {
		return false, ""
	}
	v, err := c.baseline.Would(ctx, agentturn.ToolCallInfo{
		Call: &openresponses.FunctionCall{Name: t.Name(), Arguments: string(args)},
		Tool: t, Args: args,
	})
	if err != nil || v.Action != agentturn.Allow {
		return false, ""
	}
	by := "the policy without the box's rules"
	if v.Rule != nil {
		by = "allowed by " + v.Rule.String()
	}
	return true, by
}

// bareAsks are the tools and units a project's bare ask rules cover.
type bareAsks struct{ rules []agentpolicy.Rule }

// projectBareAsks are project's bare ask rules, aliases expanded.
func projectBareAsks(project []string, aliases map[string][]string) (bareAsks, error) {
	rules, err := agentpolicy.ParseRules(strings.Join(project, " "))
	if err != nil {
		return bareAsks{}, fmt.Errorf("policy ask: %w", err)
	}
	var out bareAsks
	for _, r := range rules {
		if !r.Bare() {
			continue
		}
		if names, ok := aliases[r.Tool]; ok {
			for _, n := range names {
				out.rules = append(out.rules, agentpolicy.Rule{Tool: n})
			}
			continue
		}
		out.rules = append(out.rules, r)
	}
	return out, nil
}

func (a bareAsks) tool(name string) bool {
	for _, r := range a.rules {
		if r.MatchesTool(name) {
			return true
		}
	}
	return false
}

// unit reports whether a bare ask covers any tool of unit u: one that
// names its prefix, or a glob whose fixed start a tool of it can have.
func (a bareAsks) unit(u string) bool {
	prefix := "mcp__" + u + "__"
	for _, r := range a.rules {
		if !r.Glob() {
			if strings.HasPrefix(r.Tool, prefix) {
				return true
			}
			continue
		}
		lit, _, _ := strings.Cut(r.Tool, "*")
		if strings.HasPrefix(prefix, lit) || strings.HasPrefix(lit, prefix) {
			return true
		}
	}
	return false
}

// confines says whether mode claims anything.
func confines(mode string) bool {
	return mode == config.ConfineUnits || mode == config.ConfineWorkspace
}

// confineBox builds the session's claim over settings, the policy
// settings the session runs under, and adds its SourceBox rules to
// them: the baseline is the policy as it was, in the default mode
// whatever mode the session starts in, since an A2A caller's floor
// (peerFloor) reads the same claim and a switch does not rebuild it. It
// returns nil options when nothing is claimed.
func confineBox(ctx context.Context, o Options, set *connect.Set, settings *policy.Settings, matchers map[string]agentpolicy.ToolMatcher, aliases map[string][]string, offered []offeredName) ([]agentpolicy.Option, error) {
	if o.Executor == nil || !o.Executor.trustPlace || !confines(o.BoxConfine) {
		return nil, nil
	}
	envs := placeEnvelopes(ctx, o.Executor, offered)
	c, err := newConfiner(o.BoxConfine, envs, set, settings.Project.Ask, aliases, offered)
	if err != nil || c == nil {
		return nil, err
	}
	st0 := *settings
	st0.Mode = policy.ModeDefault
	p0, err := policy.Build(st0)
	if err != nil {
		return nil, err
	}
	if c.baseline, err = agentpolicy.Build(p0, matchers, agentpolicy.WithAliases(aliases), agentpolicy.WithConfinement(nil)); err != nil {
		return nil, fmt.Errorf("box.confine: %w", err)
	}
	settings.Box = c.rules()
	return []agentpolicy.Option{agentpolicy.WithConfinement(c.claim)}, nil
}
