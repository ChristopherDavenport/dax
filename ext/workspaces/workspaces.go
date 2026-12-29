// Package workspaces is dax-workspaces: workspace_create, workspaces and workspace_close.
// A workspace is an isolated place in a container, an MCP server of the session, whose
// tools run unasked once its create was approved; closing one brings its work back. So
// the box's tools that act on a place rather than in it are never offered to a model.
package workspaces

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	mcpclient "github.com/ChristopherDavenport/agenttool/mcpclient"
	"github.com/ChristopherDavenport/agentturn"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	wsbox "github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/place"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// Name is the extension's name, and so its rules' source: extension:dax-workspaces.
const Name = "dax-workspaces"

const (
	createTool = "workspace_create"
	listTool   = "workspaces"
	closeTool  = "workspace_close"
	// groupCall is no tool: it is what joining a group is decided as, its group in groupField.
	groupCall  = "workspace_group"
	groupField = "group"
)

// work are a workspace's coding and check tools, which an agent made to work in it is
// given; a peer is given any other by name.
var work = []string{"read", "write", "edit", "glob", "grep", "ls", "bash", "background", "check", "check_status", "check_output"}

// maxNotes is how many of the maker's notes on a make the answer has.
const maxNotes = 20

// harness are the tools of a box server's lifecycle, places and maker sets.
var harness = []string{"make", "return", "abandon", "status", "discards", "sweep", "derive", "reopen", "bring", "land", "drop", "derived"}

// Maker is the program's way to places.
type Maker interface {
	// Open is a new connection to the server that makes places.
	Open(ctx context.Context) (Link, error)
	// Own is the place the session itself works in and its id, nil on this machine.
	Own() (Place, string)
	// Limits are the most workspaces open at once, what else a yes covers, in words, and
	// whether one may join a group.
	Limits() (most int, terms string, groups bool)
}

// Link is a new connection for a workspace.
type Link struct {
	Transport mcp.Transport
	Options   []mcpclient.Option
	// Bind is the connection's place, over the client that was made of it.
	Bind func(ctx context.Context, r *mcpclient.Remote) Place
}

// Place is what is called over a connection that holds a place (connect.Box).
type Place interface {
	// Make makes the connection's place from the directory.
	Make(ctx context.Context, o connect.BoxMake) (connect.BoxPlace, error)
	Derive(ctx context.Context, o connect.BoxDerive) (connect.BoxPlace, error)
	Return(ctx context.Context) (connect.BoxReturned, error)
	Abandon(ctx context.Context) (connect.BoxReturned, error)
	// Bring writes the held work of the place from into this one.
	Bring(ctx context.Context, from, as string) (workspace.Brought, error)
	// Land and Drop act on a place nobody holds.
	Land(ctx context.Context, id string) (connect.BoxReturned, error)
	Drop(ctx context.Context, id string) (workspace.Dropped, error)
}

// row is one workspace of the session's.
type row struct {
	name string
	from string // what it was made from, in words
	// id, network and at are set once it is made.
	id, network string
	at          Place
	// into takes a copy's work, nil from the directory; source is into's row, if any.
	into   Place
	source *row
	// maker is the peer that made it, nil for the main agent: the server of one a peer
	// made is offered to no one but through that peer's holder.
	maker *extension.Holder
	// op is held through a close, and through a bring into this one.
	op sync.Mutex
	// returned and gone are under the table's lock.
	returned, gone bool
}

type table struct {
	env   extension.Env
	maker Maker
	mu    sync.Mutex
	rows  []*row
	// used are the names a workspace was made under, which no later one of the session
	// takes: what a peer holds of an ended one then names nothing.
	used map[string]bool
}

// find is the row called name, under mu.
func (t *table) find(name string) *row {
	if i := slices.IndexFunc(t.rows, func(r *row) bool { return r.name == name }); i >= 0 {
		return t.rows[i]
	}
	return nil
}

func (t *table) remove(r *row) {
	t.mu.Lock()
	defer t.mu.Unlock()
	r.gone = true
	t.rows = slices.DeleteFunc(t.rows, func(o *row) bool { return o == r })
}

// offered keeps a workspace's harness tools from every model, and every tool of one a
// peer made from the session's (agentkit.WithToolFilter).
func (t *table) offered(_ string, tl agenttool.Tool) bool {
	rest, ok := strings.CutPrefix(tl.Name(), "mcp__")
	name, tool, cut := strings.Cut(rest, "__")
	if !ok || !cut {
		return true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.find(name)
	return r == nil || r.maker == nil && !slices.Contains(harness, tool)
}

// holds says the agent on ctx holds a tool of r: a peer one it was handed or made, the
// main agent the session's tools, which are every workspace's that no peer made.
func holds(ctx context.Context, r *row) bool {
	h := extension.HolderFrom(ctx)
	if h == nil {
		return r.maker == nil
	}
	return slices.ContainsFunc(h.Tools(), func(n string) bool { return strings.HasPrefix(n, "mcp__"+r.name+"__") })
}

// ofSession says the agent on ctx holds a tool of the session's own workspace.
func ofSession(ctx context.Context) bool {
	h := extension.HolderFrom(ctx)
	return h == nil || h.Session
}

// create makes the workspace a asks for.
func (t *table) create(ctx context.Context, a createArgs) (agenttool.Result, error) {
	name, from := a.Name, a.From
	// The group's name for the place is the workspace's.
	member := ""
	if a.Group != "" {
		member = name
	}
	working, machine := t.env.WorkspaceNames()
	own, ownID := t.maker.Own()
	most, _, _ := t.maker.Limits()
	maker := extension.HolderFrom(ctx)
	r := &row{name: name, from: "the directory dax was started in, on " + machine, maker: maker}
	var sourceID string
	session := ofSession(ctx)
	none := fmt.Errorf("no workspace %q: %s lists those there are", from, listTool)
	t.mu.Lock()
	err := func() error {
		switch {
		// One answer, so that it tells nothing of a workspace the caller holds none of.
		case t.find(name) != nil || t.used[name] || name == working || name == machine:
			return fmt.Errorf("the name %s cannot be used: choose another", name)
		case len(t.rows) >= most:
			return fmt.Errorf("at most %d workspaces may be open at once: one has to be closed first", most)
		case from == working && own != nil:
			if !session {
				return none
			}
			r.into, sourceID, r.from = own, ownID, "the workspace "+from
		case from != "" && from != machine:
			if r.source = t.find(from); r.source == nil || r.source.at == nil || r.source.returned || !holds(ctx, r.source) {
				return none
			}
			r.into, sourceID, r.from = r.source.at, r.source.id, "the workspace "+from
		}
		t.rows = append(t.rows, r)
		return nil
	}()
	t.mu.Unlock()
	if err != nil {
		return agenttool.Result{}, err
	}
	// agent_close of the maker ends it, which never drops.
	if maker != nil {
		maker.Made(func(ctx context.Context) (string, error) { return t.end(ctx, r, false) })
	}
	link, err := t.maker.Open(ctx)
	if err != nil {
		t.remove(r)
		return agenttool.Result{}, err
	}
	var made connect.BoxPlace
	var at Place
	var tools []string
	var statement string
	err = t.env.Workspaces().Join(ctx, extension.NewWorkspace{
		Name: name, Transport: link.Transport, Options: link.Options,
		Make: func(ctx context.Context, c *mcpclient.Remote) (extension.Joined, error) {
			at = link.Bind(ctx, c)
			var err error
			if r.into != nil {
				made, err = at.Derive(ctx, connect.BoxDerive{From: sourceID, Group: a.Group, Member: member})
			} else {
				made, err = at.Make(ctx, connect.BoxMake{Mode: workspace.ModeClone, Group: a.Group, Member: member})
			}
			if err != nil {
				// A place beside the error is one the box could not undo, as the error
				// says. No connection holds it, so nothing here can end it: the box's
				// next sweep does.
				return extension.Joined{}, plainly(err, r.into != nil || a.Group != "")
			}
			// Its tools run unasked, which only a container's copy may.
			if made.Descriptor.Kind != workspace.KindContainer {
				return extension.Joined{}, fmt.Errorf("the maker made a %q, not a container: it is not used", made.Descriptor.Kind)
			}
			as := extension.Joined{ID: made.ID, Statement: place.Render(made.Place)}
			statement = as.Statement
			for _, tl := range c.Tools() {
				if !slices.Contains(harness, strings.TrimPrefix(tl.Name(), "mcp__"+name+"__")) {
					tools = append(tools, tl.Name())
					if slices.Contains(work, strings.TrimPrefix(tl.Name(), "mcp__"+name+"__")) {
						as.Tools = append(as.Tools, tl.Name())
					}
				}
			}
			return as, nil
		},
	})
	if err != nil {
		t.remove(r)
		return agenttool.Result{}, err
	}
	// The maker holds every tool of it, from here.
	if maker != nil {
		maker.Add(tools...)
	}
	t.mu.Lock()
	r.id, r.at = made.ID, at
	t.used[name] = true
	if n := made.Place.Network; n != nil {
		r.network = strings.Replace("; network "+string(n.Mode), "network none", "no network", 1)
	}
	if a.Group != "" {
		r.network += fmt.Sprintf("; %s.internal in the group %s", name, a.Group)
	}
	t.mu.Unlock()
	var b strings.Builder
	fmt.Fprintf(&b, "Workspace %s is made, a copy of %s", name, r.from)
	for _, repo := range made.Repos {
		fmt.Fprintf(&b, "\n- %s at %.12s %s", repo.Path, repo.Head, repo.Branch)
	}
	// What did not go along, by name: the maker's words.
	for i, note := range made.Notes {
		if i == maxNotes {
			fmt.Fprintf(&b, "\n- and %d more notes", len(made.Notes)-i)
			break
		}
		b.WriteString("\n- " + view.CleanLine(note))
	}
	// The maker copies ignored files from the directory, and none from a workspace.
	holds := "It holds the working tree as it stood, ignored files too, but for those whose names look like a secret's. Ignored files do not come back."
	if r.into != nil {
		holds = "Its uncommitted edits and untracked files went along, not its ignored files."
	}
	load := ""
	if kit := t.env.Kit(); maker == nil && kit != nil && kit.ToolSearch() != nil {
		load = " (load with " + agentkit.ToolSearchTool + " any that are not offered)"
	}
	fmt.Fprintf(&b, "\n%s %s brings the work back.\nIts tools, from your next turn%s: %s\n\n%s", holds, closeTool, load, strings.Join(tools, ", "), statement)
	return agenttool.Text(b.String()), nil
}

// plainly is err in the caller's words; asIs, for a copy or a group, whose refusals say why.
func plainly(err error, asIs bool) error {
	switch connect.Reason(err) {
	case wsbox.ReasonCap:
		return errors.New("as many places are in use as may be: close a workspace or an agent first")
	case wsbox.ReasonNotDerivable:
		return errors.New("this workspace cannot be copied: one with submodules or nested repositories, in mode rw, or not running cannot")
	}
	if asIs {
		return err
	}
	return fmt.Errorf("no workspace could be made of the directory (a repository with submodules or nested repositories cannot be copied): %w", err)
}

// list is the workspaces the caller holds a tool of, and this machine.
func (t *table) list(ctx context.Context) (agenttool.Result, error) {
	working, machine := t.env.WorkspaceNames()
	session := ofSession(ctx)
	var lines []string
	if session {
		lines = append(lines, "- "+working+": the session's own")
	}
	if machine != working || !session {
		lines = append(lines, "- "+machine+": this machine, the directory dax was started in")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, r := range t.rows {
		if r.at == nil || !holds(ctx, r) {
			continue
		}
		line := fmt.Sprintf("- %s: a copy of %s; its tools are mcp__%s__*%s", r.name, r.from, r.name, r.network)
		if r.returned {
			line += "; returned, its work not yet brought back: " + closeTool + " it again"
		}
		lines = append(lines, line)
	}
	return agenttool.Text(strings.Join(lines, "\n")), nil
}

// close is workspace_close: it ends the workspace name, if the caller holds it.
func (t *table) close(ctx context.Context, name string, drop bool) (agenttool.Result, error) {
	t.mu.Lock()
	r := t.find(name)
	held := r != nil && r.at != nil && holds(ctx, r)
	t.mu.Unlock()
	var said string
	var err error
	if held {
		said, err = t.end(ctx, r, drop)
	}
	if said == "" && err == nil {
		err = fmt.Errorf("no workspace %q: %s lists those there are", name, listTool)
	}
	return agenttool.Text(said), err
}

// end ends r, bringing its work back, or dropping it, and says what became of it; ""
// with no error for one already ended.
func (t *table) end(ctx context.Context, r *row, drop bool) (string, error) {
	name := r.name
	r.op.Lock()
	defer r.op.Unlock()
	t.mu.Lock()
	gone, made, returned := r.gone, r.at != nil, r.returned
	t.mu.Unlock()
	switch {
	case gone:
		return "", nil
	case !made:
		return "", fmt.Errorf("%s is not closed: it is still being made", name)
	}
	// No agent starts in it from here, unless it is left open: not one returned, whose
	// tools have ended.
	who, reopen := t.env.Workspaces().Closing(name)
	defer func() {
		if !returned {
			reopen()
		}
	}()
	if len(who) > 0 {
		return "", fmt.Errorf("%s is not closed: working in it: %s; wait for that work, or cancel its task", name, strings.Join(who, ", "))
	}
	var back connect.BoxReturned
	var err error
	said := "its work is dropped"
	switch {
	case drop && returned:
		_, err = r.at.Drop(ctx, r.id)
	case drop:
		back, err = r.at.Abandon(ctx)
	case !returned:
		if back, err = r.at.Return(ctx); err == nil {
			returned = true
			t.mu.Lock()
			r.returned = true
			t.mu.Unlock()
		}
	}
	switch {
	case err != nil:
	case drop:
		said += after(back)
	case r.into == nil:
		said = back.Summary()
	default:
		var brought string
		if brought, err = t.bringBack(ctx, r); err == nil {
			said = back.Summary() + "\n" + brought
		}
	}
	// A held place that is gone was ended by a call whose answer was lost.
	if returned && connect.Reason(err) == wsbox.ReasonGone {
		said, err = "the box holds its place no more: its work was already brought back, landed or dropped", nil
	}
	switch {
	case err != nil && returned:
		return "", fmt.Errorf("%s is returned and its work is held, but was not brought back or dropped; close it again: %w", name, err)
	case err != nil:
		return "", fmt.Errorf("%s is not closed: %w\nIts tools have ended and its work is held: close it again%s", name, err, after(back))
	}
	err = t.env.Workspaces().Leave(name)
	t.remove(r)
	if err != nil {
		said += "\nclosing its connection: " + err.Error()
	}
	return "Workspace " + name + " is closed: " + said, nil
}

// after is what a return or an abandon answered, on lines of its own, "" for nothing.
func after(r connect.BoxReturned) string {
	if s := r.Summary(); s != "nothing to return" {
		return "\n" + s
	}
	return ""
}

// bringBack brings a copy's held work into its source, or lands it when that is closed.
func (t *table) bringBack(ctx context.Context, r *row) (string, error) {
	if src := r.source; src != nil {
		src.op.Lock()
		defer src.op.Unlock()
		t.mu.Lock()
		closed := src.gone || src.returned
		t.mu.Unlock()
		if closed {
			landed, err := r.at.Land(ctx, r.id)
			if err != nil {
				return "", fmt.Errorf("%w%s", err, after(landed))
			}
			return r.from + " is closed, so its work went to the directory:" + after(landed), nil
		}
	}
	brought, err := r.into.Bring(ctx, r.id, r.name)
	if err != nil {
		// The maker moves a branch forward only.
		other := ""
		if r.source != nil {
			other = ", or close " + r.source.name + " and this work lands in the directory instead"
		}
		return "", fmt.Errorf("%w\nIf a branch brought/%s/... is already in %s, merge, rename or delete it there first%s", err, r.name, r.from, other)
	}
	var lines []string
	for _, repo := range brought.Repos {
		for _, ref := range repo.Refs {
			lines = append(lines, fmt.Sprintf("%s: %s at %.12s", repo.Path, ref.Name, ref.OID))
		}
	}
	if lines == nil {
		return "there was no new work", nil
	}
	return "brought into " + r.from + ", to be merged with git there:\n" + strings.Join(lines, "\n"), nil
}

type createArgs struct {
	Name  string `json:"name" desc:"The workspace's name, which its tools carry: lowercase letters, digits and hyphens, a letter first, at most 20; one used before in the session is refused"`
	From  string `json:"from,omitempty" desc:"A workspace that workspaces lists, to copy; left out, the directory dax was started in"`
	Group string `json:"group,omitempty" desc:"Join this group, where workspaces made with the same one reach each other's servers at http://<workspace name>.internal:<port>, whatever network each has besides: lowercase letters, digits and hyphens, a letter first, at most 20. Only where the person's config allows groups"`
}

type closeArgs struct {
	Name     string `json:"name" desc:"The workspace to close"`
	DropWork bool   `json:"drop_work,omitempty" desc:"Throw its work away instead of bringing it back"`
}

// createFacts is the claim of a workspace_create call: the call itself, and the joining of a
// group as a call of its own name, so that a rule for the making alone does not cover it.
func createFacts(_ context.Context, args json.RawMessage) (agenttool.Facts, error) {
	var a createArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return agenttool.Facts{}, fmt.Errorf("arguments: %w", err)
	}
	if a.Group == "" {
		return agenttool.Facts{}, nil
	}
	group, err := json.Marshal(map[string]string{groupField: a.Group})
	if err != nil {
		return agenttool.Facts{}, err
	}
	return agenttool.Facts{Calls: []agenttool.FactCall{{Args: args}, {Tool: groupCall, Args: group, Text: fmt.Sprintf("join the group %q", a.Group)}}}, nil
}

func (t *table) tools() []agenttool.Tool {
	// run makes a task of what may take long.
	run := func(ctx context.Context, doing string, fn agenttool.TaskFunc) (agenttool.Result, error) {
		return agenttool.RunAsTaskFunc(agenttool.ContextWithTaskAbout(ctx, doing), fn, func(k agenttool.Task) agenttool.Result {
			return agenttool.Text(fmt.Sprintf("%s is running as task %s. Its result comes to you by itself.", doing, k.ID()))
		})
	}
	return []agenttool.Tool{
		agenttool.New(createTool, "Make a workspace: an isolated copy in a container, with its own tools mcp__<name>__bash, read and the rest, which run unasked once the person allows this call. Without from it copies the directory dax was started in, even in a --box session, whose own tools act in the box: the working tree as it stands, ignored files included (each up to 1 MiB, 64 MiB in all), but for those whose names look like a secret's, such as .env. A copy of a workspace holds its commits, uncommitted edits and untracked files, not its ignored ones. "+closeTool+" brings the work back, uncommitted edits inside the returned commit; ignored files do not come back. An agent given this tool wants workspaces and workspace_close named too.",
			func(ctx context.Context, a createArgs) (agenttool.Result, error) {
				return run(ctx, "Making the workspace "+a.Name, func(ctx context.Context) (agenttool.Result, error) { return t.create(ctx, a) })
			}, agenttool.WithFacts(createFacts)),
		agenttool.New(listTool, "List the workspaces you work in, made or hold a tool of, by name.",
			func(ctx context.Context, _ agenttool.NoArgs) (agenttool.Result, error) {
				return t.list(ctx)
			}, agenttool.WithAnnotations(agenttool.Annotations{ReadOnly: true})),
		agenttool.New(closeTool, "Close a workspace and bring its work back as git branches, which nothing merges: one made from the directory lands there, a copy of a workspace is brought into it. Commands still running in it end.",
			func(ctx context.Context, a closeArgs) (agenttool.Result, error) {
				return run(ctx, "Closing the workspace "+a.Name, func(ctx context.Context) (agenttool.Result, error) { return t.close(ctx, a.Name, a.DropWork) })
			}),
	}
}

// probe marks the decision decide asks the engine for, which it sits out.
type probe struct{}

// decide asks before a drop, whatever the rules allow, and says what a yes to a create
// covers where the engine asks: a rule or mode of the person's that allows it approves.
func decide(ctx context.Context, env extension.Env, m Maker, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
	var why string
	_, terms, groups := m.Limits()
	var a closeArgs
	var c createArgs
	switch kit := env.Kit(); {
	case info.Call.Name == closeTool && json.Unmarshal(info.Args, &a) == nil && a.DropWork:
		why = "this throws away the work of " + a.Name
	case info.Call.Name == createTool && json.Unmarshal(info.Args, &c) == nil && c.Group != "" && !groups:
		return &agentturn.ToolDecision{Action: agentturn.Block, Reason: `the person's box host config allows no groups: it takes "groups": true (box-host.json)`, By: agentpolicy.ByPolicy}, nil
	case info.Call.Name == createTool && ctx.Value(probe{}) == nil && kit != nil && kit.Engine() != nil:
		if v, err := kit.Engine().Would(context.WithValue(ctx, probe{}, true), info); err == nil && v.Action == agentturn.Defer {
			why = "after a yes every tool in the workspace runs unasked, " + terms
			if c.Group != "" {
				// Quoted: the name is the model's, and is not checked yet.
				why += fmt.Sprintf("; it and the other workspaces of the group %q reach each other on every port", c.Group)
			}
		}
	}
	if why == "" {
		return nil, nil
	}
	return &agentturn.ToolDecision{Action: agentturn.Defer, Reason: why, By: agentpolicy.ByPolicy}, nil
}

func (t *table) left() {
	t.mu.Lock()
	defer t.mu.Unlock()
	var names []string
	for _, r := range t.rows {
		names = append(names, r.name)
	}
	if len(names) > 0 {
		t.env.Log("workspaces left open: %s. Their work is kept and comes back as branches, now or by a later dax --box run or workspace_create (a copy's after about a day).", strings.Join(names, ", "))
	}
}

// New builds dax-workspaces over m.
func New(m Maker) extension.Extension {
	return extension.Extension{
		Name: Name,
		Owns: []string{createTool, listTool, closeTool, groupCall},
		// An A2A caller is offered none of them.
		PersonOnly: []string{createTool, listTool, closeTool},
		PeerTools:  []string{createTool, listTool, closeTool},
		Policy:     policy.Rules{Allow: []string{listTool, closeTool}},
		Matchers:   extension.FixedMatchers(map[string]agentpolicy.ToolMatcher{groupCall: {Match: agentpolicy.GlobMatcher(groupField)}}),
		Origins:    extension.Harness(createTool, listTool, closeTool),
		ModeRules:  map[string]policy.Rules{policy.ModePlan: {Deny: []string{createTool, closeTool}}},
		// No "yes, always": each workspace asks.
		GrantRule: func(extension.ToolEnv) func(context.Context, string, json.RawMessage) string {
			return func(context.Context, string, json.RawMessage) string { return "" }
		},
		PolicyHooks: func(env extension.Env) (extension.PolicyHooks, error) {
			return extension.PolicyHooks{Decide: func(ctx context.Context, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
				return decide(ctx, env, m, info)
			}}, nil
		},
		Kit: func(env extension.Env) ([]agentkit.Option, error) {
			t := &table{env: env, maker: m, used: map[string]bool{}}
			env.OnClose(t.left)
			return []agentkit.Option{agentkit.WithTools(t.tools()...), agentkit.WithToolFilter(t.offered)}, nil
		},
	}
}
