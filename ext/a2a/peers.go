package a2a

// The agents a loop makes with agent_create, each served in this process by
// agentturn's front/a2a, one Executor a peer, and reached as any agent is
// (agents.go, peers_ids.go). a2a-mcp has the tools, the names and the agents' state,
// and asks its Maker, the loop's set, for each (Make).
//
// A created peer's definition is on the main session's record (a custom
// entry in PeerNS, keep), the definitions on the session's path are read as the
// agents are first reached (restore), a peer is built when it is first
// sent to, and a conversation nothing in memory holds is read from its
// child session (recordedConversations).

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	a2amcp "github.com/ChristopherDavenport/a2a-mcp"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	"github.com/ChristopherDavenport/agentturn/session"
	tasktools "github.com/ChristopherDavenport/agentturn/tools/tasks"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/a2aproject/a2a-go/a2a"
	a2av2 "github.com/a2aproject/a2a-go/v2/a2a"
	a2av2client "github.com/a2aproject/a2a-go/v2/a2aclient"

	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/cutcall"
)

// CreateTool establishes a peer and runs nothing.
const CreateTool = "agent_create"

// sessionPrincipal is who a created peer's every request comes from:
// the session that created it.
const sessionPrincipal = "session"

// peerName is a created peer's name and a conversation's label:
// lowercase letters, digits and hyphens. Neither holds an underscore,
// which joins them in a spawn ID (SpawnIDGen).
var peerName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// SpawnIDGen is the spawn ID of a conversation of the created peer called peer,
// which links its session from the record of the loop that made the peer, and the
// A2A context ID the conversation is served under. A name is free again once
// its peer is closed, and the peer made under it then is the next generation,
// whose conversations are not the closed peer's: 0 is the first's, whose IDs
// have no generation, and a later one adds "G<generation>" to the name. A spawn
// ID is ASCII letters, digits, "_" and "-" (agentsession), and a name and a label
// are lowercase, so no name holds a "G". The label is chosen for each new
// conversation (peer.begin); on an earlier dax's record it is the one a model
// gave, or main.
func SpawnIDGen(peer string, generation int, conversation string) string {
	if generation <= 0 {
		return "peer_" + peer + "_" + conversation
	}
	return "peer_" + peer + "G" + strconv.Itoa(generation) + "_" + conversation
}

// ParseSpawnID is SpawnIDGen read back, for
// a client that lists a session's children. ok is false for any other
// spawn ID, and for one whose name or label is not one a peer or a
// conversation can have, or whose generation is not a positive number
// written plainly (generation 0 has no "G").
func ParseSpawnID(spawnID string) (peer string, generation int, conversation string, ok bool) {
	rest, found := strings.CutPrefix(spawnID, "peer_")
	if !found {
		return "", 0, "", false
	}
	head, conversation, found := strings.Cut(rest, "_")
	if !found || !peerName.MatchString(conversation) {
		return "", 0, "", false
	}
	peer, gen, hasGen := strings.Cut(head, "G")
	if !peerName.MatchString(peer) {
		return "", 0, "", false
	}
	if hasGen {
		n, err := strconv.Atoi(gen)
		if err != nil || n < 1 || strconv.Itoa(n) != gen {
			return "", 0, "", false
		}
		generation = n
	}
	return peer, generation, conversation, true
}

// PeerNS is the namespace of the custom entry agent_create writes in the
// main session: a created peer's Definition.
const PeerNS = "dax.peer"

// Definition is what the record keeps of a created peer: agent_create's
// arguments as given, from which the peer is built again on a resume,
// and the model they resolved to when it was created, which is for a
// reader and is not what a rebuilt peer runs on (the arguments are
// resolved again).
type Definition struct {
	Name         string `json:"name"`
	Description  string `json:"description"`
	Instructions string `json:"instructions,omitempty"`
	// Model is the model argument as given: "", an entry's name or an
	// id.
	Model string `json:"model"`
	// ResolvedModel is the model Model named when the peer was created.
	ResolvedModel string `json:"resolved_model"`
	// Tools are the tool names as given; none is the default set.
	Tools []string `json:"tools,omitempty"`
	// Events are the event types that wake the peer (peers_watch.go).
	Events []string `json:"events,omitempty"`
	// Workdir is the directory the peer works from, relative to the
	// workspace's root, resolved when the peer was created; empty is the
	// session's own.
	Workdir string `json:"workdir,omitempty"`
	// Workspace is the made workspace the peer was created to work in, which no
	// resumed session has open.
	Workspace string `json:"workspace,omitempty"`
	// Made are the names in Tools that were a made workspace's, which no resumed
	// session has.
	Made []string `json:"made,omitempty"`
	// Closed says the peer was closed (agent_close): the last entry of a name on the
	// path being a closed one, a resumed session has no such peer, and the name is free.
	Closed bool `json:"closed,omitempty"`
	// Generation is how many peers of the name were closed before this one was
	// made: 0 for the first, and the next number for a peer made under a closed
	// one's name, whose conversations are its own (SpawnIDGen).
	Generation int `json:"generation,omitempty"`
	// Handed are the agents the creator handed on to this peer, which may talk
	// to them (peers_handed.go): one the user configured by its name, Configured,
	// and a made one as it was created, with the tools that resolved to named, of
	// which the peer has one like it.
	Handed     []Definition `json:"handed,omitempty"`
	Configured bool         `json:"configured,omitempty"`
	// given marks one of Handed in the set of the peer that was given it, and why
	// says why the peer is not run. Neither is recorded.
	given bool
	why   string
}

// madeByOlder is why an agent is not run whose definition this dax cannot follow.
const madeByOlder = "it was made by an older dax, whose agents of that kind do not run any more; its session is still readable"

// readDefinition is the definition data holds. One with a field this dax does not
// know, a copy of the place to work in, or that names a model or a tool in a way that
// is gone, is not run (why): built without that it would be another agent.
func readDefinition(data json.RawMessage) (d Definition, ok bool) {
	if json.Unmarshal(data, &d) != nil || !peerName.MatchString(d.Name) {
		return d, false
	}
	strict := json.NewDecoder(bytes.NewReader(data))
	strict.DisallowUnknownFields()
	if strict.Decode(&Definition{}) != nil || d.Model == "main" || d.Model == "subagent" ||
		slices.ContainsFunc(d.Tools, func(n string) bool { return retired[strings.TrimSpace(n)] != "" }) {
		d.why = madeByOlder
	}
	return d, true
}

// toolList is the tools argument of agent_create. A list that was given
// is not nil, even when empty, so a call that names no tool is told
// from one that leaves tools out. A model that sends the list as a JSON
// string holding the array is taken as if it had sent the array.
type toolList []string

// UnmarshalJSON reads an array of names, or a string holding one; null
// is left out.
func (l *toolList) UnmarshalJSON(b []byte) error {
	*l = nil
	if string(bytes.TrimSpace(b)) == "null" {
		return nil
	}
	var names []string
	if err := json.Unmarshal(b, &names); err != nil {
		var inner string
		if json.Unmarshal(b, &inner) != nil {
			return err
		}
		if err := json.Unmarshal([]byte(inner), &names); err != nil {
			return fmt.Errorf("a string must hold a JSON array of names: %w", err)
		}
	}
	if names == nil {
		names = []string{}
	}
	*l = names
	return nil
}

// plainLists is args, agent_create's, with each list as an array, as the server's
// schema has it, and nothing that is null.
func plainLists(args json.RawMessage) (json.RawMessage, error) {
	var m map[string]json.RawMessage
	if json.Unmarshal(args, &m) != nil {
		return args, nil // not an object: the server refuses it
	}
	for k, v := range m {
		if slices.Contains([]string{"tools", "events", "agents"}, k) {
			var l toolList
			if err := json.Unmarshal(v, &l); err != nil {
				return nil, fmt.Errorf("%s: %w", k, err)
			}
			v, _ = json.Marshal([]string(l))
			m[k] = v
		}
		if string(bytes.TrimSpace(v)) == "null" {
			delete(m, k)
		}
	}
	return json.Marshal(m)
}

// createArgs are the arguments of agent_create that a2a-mcp leaves to dax. The model's
// description is of the session (Arguments).
type createArgs struct {
	Model     string   `json:"model,omitempty"`
	Workspace string   `json:"workspace,omitempty" desc:"A workspace that workspaces lists, for the agent to work in: it is given that workspace's coding and check tools, and none of your own unless tools names them. Not with workdir"`
	Tools     toolList `json:"tools,omitempty" desc:"The tools the agent is given, by name, any of your own. Leave out for your own default set: the coding tools, or, if an agent made you, those of them you hold. It gets exactly the tools you name, and each call it makes is decided by the same policy as yours. An agent given this tool and agent_send makes and uses agents of its own; neither is in the default set, and only an agent that holds them can give them. With agent_send alone it reaches nobody: name them in agents"`
	Events    toolList `json:"events,omitempty" desc:"Event types that are to wake the agent, of those you hold, by name as the agents tool lists them. It watches them from the first message you send it: that message's task then stays open, what the agent answers to an event reaches you as a report, and cancelling that task ends the watching"`
	Peers     toolList `json:"agents,omitempty" desc:"Agents you reach that the new one may talk to. One the user configured is the same agent, and a message to it asks as yours does. Of one you made it gets one like it, of its own and with the original's tools: your conversations with yours stay yours, and closing yours does not end its own. For this it is given agent_send and what goes with it"`
}

// peerSet are the agents of one loop: the main conversation's, or a
// created peer's conversation's. A tool call picks its loop's set by the
// owner its run carries (hub.of), so two loops may each have a peer of
// one name, and what a loop creates is recorded in its own conversation.
type peerSet struct {
	*hub
	// key names the loop: "" for the main conversation, and for a peer's
	// conversation the owner its runs carry (ownerOf), which is unique
	// down the tree; callerKey names an A2A caller's.
	key string
	// noted is what the loop's conversation gives it, when it is not the
	// main conversation's (loopNote): guarded by the hub's setsMu.
	noted loopNote
	// calls and runs count the extension's calls going in the loop and
	// the runs of the peers it created, and used is when a call was last
	// made in it (hub.seq): a caller's loop with neither, and no mirror,
	// may be dropped for another (hub.roomLocked). Guarded by setsMu.
	calls, runs int
	used        uint64
	// loopCtx ends when the loop ends for good: its conversation's task
	// was cancelled, or the session closed. A run of a peer this loop
	// created is cut by it.
	loopCtx context.Context
	loopEnd context.CancelFunc
	// reaches are the configured agents the loop reaches. It is filled when the set is
	// made and not changed.
	reaches []*entry

	// Which agents there are, and what is asked of their names, contexts and tasks,
	// is a2a-mcp's to know (link). mu guards what dax knows of the made ones, by name:
	// defs are their definitions, those the loop was given among them, peers those
	// built, and calling the loop's calls going on at one, by number (at), of which
	// there were called.
	mu      sync.Mutex
	defs    map[string]Definition
	peers   map[string]*peer
	calling map[string]*agentCall
	called  int
	// link is the loop's way to its agents (agents.go), nil until
	// its first use; agentsMu guards it, apart from mu, since making it
	// connects.
	agentsMu sync.Mutex
	link     *agentLink
}

// peer is an agent a loop made. The fields down to events are set when it is
// established (serveDefined) and not changed after.
type peer struct {
	c    *peerSet
	name string
	// gen is the peer's generation, and def the definition it was built from.
	gen int
	def Definition
	// was is the definition of the name before it, one with no name for none.
	was Definition
	// client and card are how its loop's server reaches it, kit what its agents are
	// built from, one for all its conversations, and exec the executor it is
	// served by.
	client *a2av2client.Client
	card   *a2av2.AgentCard
	kit    *agentkit.Kit
	exec   *fronta2a.Executor
	store  *recordedConversations
	// has is what the peer was given, narrowed to what its creator has: its Tools
	// are those it is offered. holder is what it holds
	// of the made workspaces, and level the sub-agent calls its runs are below the
	// main agent's: what a conversation of it may hand on (loopNote).
	has    agentkit.Definition
	holder *extension.Holder
	level  int
	// events are the event types that wake a created peer: those of its
	// definition that its loop holds.
	events []string

	// live counts the peer's runs going (record).
	live atomic.Int64

	mu sync.Mutex
	// unopened is what the latest task of a conversation could not watch,
	// and why, and cursors are the conversations' own, so an event between
	// two tasks of one is read by the next; both by context ID
	// (peers_watch.go).
	unopened map[string]string
	cursors  map[string]*agentturn.MemoryCursors
	// scopes are the contexts its conversations ran under, by context ID, for
	// what each was granted to end with the peer (end).
	scopes map[string]context.Context
	// stop ends every run of the peer when it is closed (agent_close); endRuns
	// cancels it.
	stop    context.Context
	endRuns context.CancelFunc
}

// Arguments implements a2amcp.Maker: what agent_create takes beside a name and a
// description. The schema is one for every loop, so it names no event types.
func (c *peerSet) Arguments() a2amcp.Arguments {
	var ours struct{ Properties map[string]json.RawMessage }
	// Of a struct of this file: neither fails.
	schema, _ := agenttool.SchemaFor[createArgs]()
	_ = json.Unmarshal(schema, &ours)
	ours.Properties[modelField], _ = json.Marshal(map[string]string{"type": "string", "description": c.sub.ModelDescription(c.env)})
	events := ""
	if len(c.env.EventTypes()) == 0 {
		delete(ours.Properties, "events")
	} else {
		events = " An agent given events is woken by them, as the main agent is. The agents that watch are together woken about " + strconv.Itoa(maxWatchRuns) + " times for each time the person writes, and then stop watching; " + AgentsTool + " lists the types you may give."
	}
	return a2amcp.Arguments{Instructions: true, Workdir: true, Extra: ours.Properties, Describe: map[string]string{
		"instructions": "The agent's instructions, written by you: who it is and how it works. Given, they stand in place of the default sub-agent preamble and prompt; the project's AGENTS.md still follows them. Leave out and the agent has the default",
		"workdir":      "A directory of the workspace for the agent to work from, relative to yours (or absolute inside the workspace); it must exist. Its relative paths and the commands it runs start there. This is focus and not isolation: it shares the same workspace and policy and can still read and write the whole of it. Leave out to work where you do",
	}, Create: "You converse with it, each conversation kept between your messages, and an idle one costs nothing. " +
		"An " + AgentSendTool + " to it may follow in the same response: the two run in that order. " +
		"It carries out a piece of work in this project, a change or an investigation: it reads, writes and edits files and runs commands under the same policy, " +
		"then reports what it did or found. Brief it completely. " +
		"Its tools, unless you name others in tools: " + strings.Join(toolNames(c.env.Tools()), ", ") + ". " +
		"That is your own default set: an agent that makes another hands on those of them it holds, and only one that holds " + CreateTool + " and " + AgentSendTool + " can give those. " +
		"For a question or an investigation that should change nothing, give it only the tools that look: tools: " + quotedNames(toolNames(c.env.ReadOnlyTools())) + ". Its bash can still write where commands run unasked, as in a box, so tell it to change nothing. " +
		"Several agents may work at once; give them separate files. Review what an agent reports before relying on it. " +
		"Its agents argument names those you reach that the new one may talk to." + events,
		Close: "The person is asked before drop_work cancels what it does. " +
			"A command it left running in your workspace is not stopped by the close: it goes on until it is stopped or the session ends, " +
			"and nobody is told of its end; read it in `tasks`."}
}

// create is agent_create: what is refused before a2a-mcp takes the name and has the
// peer made (Make).
func (c *peerSet) create(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	name, err := namedArg(call.Args, nameField)
	if err != nil {
		return agenttool.Result{}, err
	}
	if name == SenderPeer {
		return agenttool.Result{}, fmt.Errorf("the name %s means whoever sent you your message; choose another name", SenderPeer)
	}
	// A peer's loop is one level below its creator's: past
	// max_subagent_depth it creates none, as a sub-agent starts none.
	if err := agents.Deeper(c.holding(ctx), CreateTool, c.env.SubagentDepth()); err != nil {
		return agenttool.Result{}, err
	}
	// The call's claim read the model from these arguments (createFacts):
	// a key it refused is refused again here.
	if _, err := agents.ModelOf(call.Args); err != nil {
		return agenttool.Result{}, err
	}
	t, err := c.agentTool(ctx, CreateTool)
	if err != nil {
		return agenttool.Result{}, err
	}
	if call.Args, err = plainLists(call.Args); err != nil {
		return agenttool.Result{}, err
	}
	ctx, done := c.at(ctx, &agentCall{ctx: ctx, name: name})
	defer done()
	return t.Execute(ctx, call)
}

// restore is what the path to the session's leaf holds of the loop's peers, for
// a2a-mcp: those made and not closed, each with the conversations of its
// generation, and how many of a name were closed. It is read as the loop's agents
// are first reached, since the kit is not built when the extension's tools are. A
// definition on a branch the session left is not on the path, and is not kept. The last
// of a name is the one in force. It builds no peer: each is built when it is first
// sent to, so a session with many costs what the ones it uses cost.
func (c *peerSet) restore(ctx context.Context) ([]a2amcp.Entry, error) {
	if c.env.Kit() == nil {
		return nil, errors.New("the session is not built")
	}
	var entries []a2amcp.Entry
	var spawned []string
	defs, closed := map[string]Definition{}, map[string]int{}
	var path []agentsession.Entry
	if rec, sid := c.where(); rec != nil {
		sess, err := rec.Store().Open(context.WithoutCancel(ctx), sid)
		switch {
		case err == nil:
			path = sess.Path(sess.Leaf())
		case !errors.Is(err, agentsession.ErrNoSession):
			return nil, fmt.Errorf("reading the agents this session made: %w", err)
		}
	}
	for _, e := range path {
		if l, ok := e.(*agentsession.LinkEntry); ok && l.Rel == agentsession.RelSubsession && l.SpawnID != "" {
			spawned = append(spawned, l.SpawnID)
			continue
		}
		ce, ok := e.(*agentsession.CustomEntry)
		if !ok || ce.NS != PeerNS {
			continue
		}
		d, ok := readDefinition(ce.Data)
		if !ok {
			continue
		}
		if d.Closed {
			entries = append(entries, a2amcp.Entry{Spec: a2amcp.Spec{Name: d.Name}, Generation: closed[d.Name], Closed: true})
			closed[d.Name]++
			delete(defs, d.Name)
			continue
		}
		defs[d.Name] = d
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for name, d := range defs {
		if _, ok := c.configured(name); !ok && !c.defs[name].given {
			c.defs[name] = d
		}
	}
	for _, d := range c.defs {
		if d.why != "" && !d.given {
			c.env.Log("agent %s: %s", d.Name, d.why)
		}
		says := strings.Trim(d.Description+"; "+c.detail(d, cmp.Or(d.ResolvedModel, d.Model), d.Tools), "; ")
		entries = append(entries, a2amcp.Entry{Spec: a2amcp.Spec{Name: d.Name, Description: says}, Generation: d.Generation, Contexts: d.contexts(spawned), Given: d.given})
	}
	return entries, nil
}

// keep is a2amcp.Options.Keep: the definition goes on the creating conversation's
// record before the peer can be sent to, so a peer that answers is one a resume
// finds, and that it is closed after. A session that records nothing has the peer
// for this process alone.
func (c *peerSet) keep(ctx context.Context, e a2amcp.Entry) error {
	name := e.Spec.Name
	c.mu.Lock()
	d := c.defs[name]
	if w := callOf(ctx); w != nil {
		ctx = w.ctx
	}
	if e.Closed {
		d = Definition{Name: name, Closed: true}
		delete(c.defs, name)
	}
	c.mu.Unlock()
	rec, _ := c.where()
	if rec == nil {
		return nil
	}
	_, err := rec.Annotate(context.WithoutCancel(ctx), PeerNS, d)
	return err
}

// Make implements a2amcp.Maker: it builds the peer, serves it and runs nothing.
// The call it is for, whose context does not cross MCP, says whose it is.
func (c *peerSet) Make(ctx context.Context, e a2amcp.Entry, again bool) (*a2amcp.Made, error) {
	name, w, d := e.Spec.Name, callOf(ctx), c.def(e.Spec.Name)
	if w == nil {
		return nil, errors.New("the call was given up")
	}
	if err := c.ended(); err != nil {
		return nil, err
	}
	var made agents.Made
	var err error
	if again {
		if why := c.unrun(d); why != "" {
			return nil, errors.New(why)
		}
		if d, made, err = c.redefine(w.ctx, d); err != nil {
			c.env.Log("agent %s: not built again from its definition: %v", name, err)
			err = fmt.Errorf("%w; its conversations are kept", err)
		}
	} else {
		d, made, err = c.defineNew(w.ctx, e)
	}
	if err != nil {
		return nil, err
	}
	p, err := c.serveDefined(w.ctx, d, made)
	if err != nil {
		return nil, err
	}
	if again && !d.given && p.has.Model != d.ResolvedModel {
		c.env.Log("agent %s: created on model %s, goes on with %s", name, d.ResolvedModel, p.has.Model)
	}
	d.ResolvedModel = p.has.Model
	c.mu.Lock()
	p.was = c.defs[name]
	c.defs[name], c.peers[name] = d, p
	c.mu.Unlock()
	if d.Workspace != "" {
		who := name
		if d.given || c.key != "" {
			who = nestedWho
		}
		c.env.Workspaces().Occupy(d.Workspace, who, p.atWork)
	}
	says := fmt.Sprintf("It runs %s with the tools %s. It also has %s, %s and %s for its own background work.",
		p.has.Model, strings.Join(p.has.Tools, ", "), tasktools.ListTool, tasktools.OutputTool, tasktools.CancelTool)
	if missing := p.missing(made.Tools); len(d.Tools) > 0 && len(missing) > 0 {
		says += fmt.Sprintf(" It does not have %s, which is not there now.", strings.Join(missing, ", "))
	}
	if len(p.events) > 0 {
		says += fmt.Sprintf(" It will watch %s from the first message you send it, and what it answers to an event reaches you as a report.", strings.Join(p.events, ", "))
	}
	if len(d.Handed) > 0 {
		says += " It may talk to " + handedNames(d.Handed) + "."
	}
	return &a2amcp.Made{Client: p.client, Card: p.card, Metadata: p.origin, NewContext: p.begin,
		Busy: func() bool { return p.live.Load() > 0 }, End: p.end, Says: says}, nil
}

// defineNew is the peer an agent_create asks for in e, and what it is and has.
func (c *peerSet) defineNew(ctx context.Context, e a2amcp.Entry) (Definition, agents.Made, error) {
	fail := func(err error) (Definition, agents.Made, error) { return Definition{}, agents.Made{}, err }
	var a createArgs
	raw, err := json.Marshal(e.Spec.Extra)
	if err = errors.Join(err, json.Unmarshal(raw, &a)); err != nil {
		return fail(err)
	}
	switch {
	case a.Tools != nil && !slices.ContainsFunc(a.Tools, func(n string) bool { return strings.TrimSpace(n) != "" }):
		return fail(errors.New(agents.NoToolsNamed))
	case len(e.Spec.Instructions) > maxInstructions:
		return fail(fmt.Errorf("instructions: %d bytes, at most %d", len(e.Spec.Instructions), maxInstructions))
	case a.Workspace != "" && e.Spec.Workdir != "":
		return fail(errors.New("workdir is a directory of your own workspace, where an agent given workspace does not work: leave one of them out"))
	}
	// Another in the place of one that could not be built again goes on with its
	// conversations: not one of an agent that worked where this one does not.
	had := c.def(e.Spec.Name)
	if why := cmp.Or(had.why, had.gone()); why != "" {
		return fail(fmt.Errorf("the one of that name on the record is not available: %s. Close it with %s first", why, CloseTool))
	}
	d := Definition{Name: e.Spec.Name, Description: e.Spec.Description, Instructions: e.Spec.Instructions, Generation: e.Generation,
		Model: a.Model, Tools: a.Tools, Workspace: a.Workspace}
	// Each event type is one the creating loop holds, and the error names no other.
	for _, n := range a.Events {
		if n = strings.TrimSpace(n); n == "" || slices.Contains(d.Events, n) {
			continue
		}
		switch held := c.eventTypes(); {
		case len(held) == 0:
			return fail(fmt.Errorf("events: %q: you hold no event type, so an agent you make is given none", n))
		case !slices.Contains(held, n):
			return fail(fmt.Errorf("events: %q is not an event type you hold; you hold %s", n, strings.Join(held, ", ")))
		}
		d.Events = append(d.Events, n)
	}
	if d.Handed, err = c.originals(ctx, a.Peers); err != nil {
		return fail(err)
	}
	if d.Workdir, err = c.workdirOf(ctx, e.Spec.Workdir); err != nil {
		return fail(err)
	}
	// Before the tools are resolved, so that a workspace that closes meanwhile is still
	// recorded as one.
	for _, n := range d.Tools {
		if _, made := c.env.Workspaces().Tool(strings.TrimSpace(n)); made {
			d.Made = append(d.Made, strings.TrimSpace(n))
		}
	}
	made, err := c.define(ctx, d, "")
	return d, made, err
}

// redefine is the peer d, of the record or given to the loop, as this process can
// have it now, and what it is and has. Of its own tools a made workspace's are
// gone, and what it was given is looked at again, against what this loop holds.
func (c *peerSet) redefine(ctx context.Context, d Definition) (Definition, agents.Made, error) {
	note := ""
	if !d.given {
		ctx = extension.Restoring(ctx)
		kept := slices.DeleteFunc(slices.Clone(d.Tools), func(n string) bool { return slices.Contains(d.Made, strings.TrimSpace(n)) })
		if len(kept) < len(d.Tools) {
			note = "\n\nYou no longer have " + strings.Join(d.Made, ", ") + ", of a workspace made before."
		}
		d.Tools = kept
		handed := d.Handed
		d.Handed = nil
		for _, h := range handed {
			d.Handed = append(d.Handed, c.handOn(ctx, h))
		}
	}
	made, err := c.define(ctx, d, note)
	return d, made, err
}

// unrun says why the peer d defines, which this process has not built, is not to be:
// "" for one a message builds.
func (c *peerSet) unrun(d Definition) string {
	// A given one may be in a workspace of this process: why says when not.
	if d.why == "" && !d.given {
		d.why = d.gone()
	}
	return cmp.Or(d.why, c.off())
}

// nestedWho is who works in a workspace, as its close says it, when an agent that
// another agent made does: its name is that one's to know.
const nestedWho = "an agent made by another agent"

// gone says why the peer d defines is not built again from the record, "" when it is:
// it was made to work where it cannot now, and it never works in the shared workspace
// in that place's stead.
func (d Definition) gone() string {
	switch {
	case d.Workspace != "":
		return "it no longer has its workspace " + d.Workspace
	case len(d.Made) > 0 && !slices.ContainsFunc(d.Tools, func(n string) bool { return !slices.Contains(d.Made, strings.TrimSpace(n)) }):
		// It never falls back to the default tools.
		return "it no longer has any tool it was given, each of them a workspace's"
	}
	return ""
}

// workspaceGone says the workspace the peer was made to work in is over or on its way
// to it, "" while it is open or for a peer made to work in none.
func (p *peer) workspaceGone() string {
	if p.def.Workspace == "" {
		return ""
	}
	if _, ok := p.c.env.Workspaces().Find(p.def.Workspace); ok {
		return ""
	}
	return "its workspace " + p.def.Workspace + " has ended or is being closed"
}

// define is what the peer d defines is and has, never more than the loop has,
// whichever call ctx is of (holding); a definition naming a tool the loop does
// not hold is refused. note ends its prompt. Resolving a tool may start a server.
//
// A peer the loop was given has its original's grant, not the loop's, at the
// loop's level, and holds a workspace's tools as the original did. A peer
// that is given agents has the tools that reach them, and is told of them.
func (c *peerSet) define(ctx context.Context, d Definition, note string) (agents.Made, error) {
	var held context.Context
	if d.given {
		holder := &extension.Holder{}
		holder.Add(d.Made...)
		held = extension.WithHolder(agents.Holding(ctx, agents.Having(c.env.AgentDefault(ctx), d.Tools), c.noteOf().level), holder)
	} else {
		held = c.holding(ctx)
	}
	var reach []string
	if len(d.Handed) > 0 {
		reach = agentTools()
	}
	return c.sub.Define(held, c.env, agents.PeerSpec{
		Name: d.Name, Description: d.Description, Instructions: d.Instructions, Model: d.Model, Tools: d.Tools, Beside: reach, Workdir: d.Workdir, Workspace: d.Workspace,
		// Every peer is told of sender.
		Note: senderNote + handedNote(d.Handed) + note,
	})
}

// serveDefined builds the kit of the peer d defines, made (define), and serves
// its agents behind front/a2a.
func (c *peerSet) serveDefined(ctx context.Context, d Definition, made agents.Made) (*peer, error) {
	p := &peer{c: c, name: d.Name, gen: d.Generation, def: d, level: 1, holder: c.noteOf().holder.Under(),
		unopened: map[string]string{}, cursors: map[string]*agentturn.MemoryCursors{}, scopes: map[string]context.Context{}}
	p.stop, p.endRuns = context.WithCancel(context.Background())
	if nestedKey(c.key) {
		p.level = c.noteOf().level + 1
	}
	p.events = c.wakes(d)
	own, after := madeTools(c.env, made.Tools)
	var err error
	if p.kit, err = made.Build(ctx, c.env, own, after); err != nil {
		return nil, err
	}
	cfg := p.kit.Config()
	// The tools the peer was given, without what comes with being one.
	offered := toolNames(cfg.ResolveTools(ctx))
	p.has = made.Definition
	p.has.Tools = slices.DeleteFunc(slices.Clone(made.Tools), func(n string) bool { return !slices.Contains(offered, n) })
	for _, n := range p.has.Tools {
		if _, made := c.env.Workspaces().Tool(n); made {
			p.holder.Add(n)
		}
	}
	p.holder.Session = slices.ContainsFunc(c.env.Tools(), func(t agenttool.Tool) bool { return slices.Contains(p.has.Tools, t.Name()) })
	// What depends on who serves the peer, which no kit knows.
	//
	// A call the peer's policy asks about is not put to anyone from
	// here: it is escalated to the caller over A2A, as an agent elsewhere
	// escalates one (front/a2a's WithEscalation), and comes to the loop's
	// approve (agents.go). The ToolElicitor is for a permission a call of the
	// peer's puts up itself (its own agent_send, which relays the asks of the
	// agents it sends to), or a held task of its, which goes to the call that
	// sent it its message (peers_loops.go, asking).
	cfg.ToolElicitor, cfg.AskTaskQuestions = c.asking, cfg.Tasks
	// The recorder's Redeliver writes into the ROOT session whatever context it is
	// given. What it would queue for a peer is the answer of work the peer had given
	// that completes as the peer's own task ends: it stays with the peer's agent.
	cfg.RedeliverLate = nil
	// The user's yes to a call of its is held to the rules in force when it
	// comes.
	cfg.BeforeRelease = c.env.ChildRelease()
	// The consent is from the verdicts of the peer's own calls
	// (Env.ChildPolicy): what an agent it sends to says while its task works
	// wakes this peer as one wakes the main agent.
	cfg.Consent = peerConsent(c.env.ChildConsent())
	cfg.ToolRecorder = c.endedWith(cfg.ToolRecorder)
	cfg = withMade(cfg, c.env, p.holder)
	// The session says who decided an approval (WithChosenBy), and the peer and
	// its tasks end with the session.
	p.store = &recordedConversations{MemoryStore: &fronta2a.MemoryStore{}, p: p}
	p.exec = fronta2a.New(cfg, fronta2a.WithRecorderFor(p.record),
		// A message to a conversation whose task is working is delivered
		// into the task when it names it, as dax serve's would be.
		fronta2a.WithDeliverWhileBusy(),
		// A task stays open while the peer watches (peers_watch.go).
		fronta2a.WithHoldForWatches(),
		// A conversation is read from its child session when nothing in
		// memory holds it, which is the case after a resume.
		fronta2a.WithConversationStore(p.store),
		// What the peer gave agents dax made ends with its task, however that
		// ends; a command it left running does not, nor work at an agent the user
		// configured.
		fronta2a.WithEndedTasks(c.endsWith),
		// Escalation needs a principal for each request. The handler is
		// reachable from this process alone, through the client below,
		// so every request is the session's: no scheme, no token.
		fronta2a.WithAuthenticator(fronta2a.Authenticator{Principal: func(*http.Request) (string, error) { return sessionPrincipal, nil }}),
		// The session is the one caller, and its approvals come from
		// agentturn.Ask on this side: it may say who decided, so a
		// person's answer is recorded as a person's.
		fronta2a.WithChosenBy(func(_ context.Context, principal string) bool { return principal == sessionPrincipal }),
		// Both sides are recorded in the one store, so each says where its
		// words are written there (origin, and record's entries).
		fronta2a.WithOrigins(func(_ context.Context, principal string) bool { return principal == sessionPrincipal }),
		fronta2a.WithEscalation())
	return p, p.serve(ctx, c.detail(d, p.has.Model, toolNames(cfg.ResolveTools(ctx))))
}

// detail is what agents says of the peer d defines beside its description: what it was
// established with, "" for one the loop was given, which is not told.
func (c *peerSet) detail(d Definition, model string, tools []string) string {
	if d.given {
		return ""
	}
	detail := "model " + model + "; tools " + cmp.Or(strings.Join(tools, ", "), "the default tools")
	for _, of := range [][2]string{{"workspace ", d.Workspace}, {"working directory ", d.Workdir}, {"may talk to ", handedNames(d.Handed)}, {wokenBy, strings.Join(c.wakes(d), ", ")}} {
		if of[1] != "" {
			detail += "; " + of[0] + of[1]
		}
	}
	return detail
}

// missing are the tools named that the peer's kit does not have: one of a server
// that is gone, or that the server no longer lists.
func (p *peer) missing(named []string) []string {
	has := p.kit.Tools()
	return slices.DeleteFunc(slices.Clone(named), func(n string) bool {
		return slices.ContainsFunc(has, func(t agentkit.ToolOrigin) bool { return t.Name == n })
	})
}

// peerConsent is the consent a created peer's agent decides its calls'
// events by: the session's for a sub-agent's calls (consent,
// Env.ChildConsent), for agent_send's alone, so what an agent it sends to says
// may wake it and no other tool's event may. consent is asked of every call,
// since it forgets what it kept of one only when asked. nil for a session with
// none.
func peerConsent(consent func(context.Context, agentturn.ConsentCall) string) func(context.Context, agentturn.ConsentCall) string {
	if consent == nil {
		return nil
	}
	return func(ctx context.Context, call agentturn.ConsentCall) string {
		c := consent(ctx, call)
		if call.Tool != AgentSendTool {
			return ""
		}
		return c
	}
}

// recordedConversations is a created peer's conversation store:
// front/a2a's MemoryStore, which answers for a conversation it holds,
// and for one it does not, once, the transcript at the leaf of the
// conversation's child session, when the main session's path links it.
// So a conversation goes on after a resume from what the record holds
// of it. The calls a task put to its caller and the task a conversation
// waits on are the MemoryStore's and are in memory alone.
type recordedConversations struct {
	*fronta2a.MemoryStore
	p *peer

	// reading is held while a conversation is read from the record, which may
	// write it (endCut): once, and before any run of it.
	reading sync.Mutex

	mu   sync.Mutex
	read map[string]bool
	// heard are, of the conversations read from the record, the messages the
	// peer's caller wrote, for the first agent to go on with one (record): a fold
	// keeps them word for word.
	heard map[string]agentturn.PersonMessages
}

// errNotServed is what a peer says of a context that is not one of its own: no
// more than of one there is none of.
var errNotServed = fmt.Errorf("%w: there is no such conversation here", a2a.ErrTaskNotFound)

// serves says whether contextID is of a conversation of this peer's, of its name
// and its generation. It is the executor's own check, whatever let the ID
// through: a context ID is a spawn ID of the record, which links other peers'
// sessions, a closed one's of the same name, and the memory pass's.
func (p *peer) serves(contextID string) bool {
	name, gen, _, ok := ParseSpawnID(contextID)
	return ok && name == p.name && gen == p.gen
}

// Load is the conversation in memory, else the one on the record, and
// errNotServed for one the peer does not serve.
func (s *recordedConversations) Load(ctx context.Context, contextID string) (agentturn.Transcript, error) {
	if !s.p.serves(contextID) {
		return nil, errNotServed
	}
	t, err := s.MemoryStore.Load(ctx, contextID)
	if err != nil || t != nil {
		return t, err
	}
	s.reading.Lock()
	defer s.reading.Unlock()
	// Read while this one waited.
	if t, err := s.MemoryStore.Load(ctx, contextID); err != nil || t != nil {
		return t, err
	}
	s.mu.Lock()
	done := s.read[contextID]
	s.mu.Unlock()
	if done {
		return nil, nil
	}
	t, heard, err := s.recorded(ctx, contextID)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.read == nil {
		s.read, s.heard = map[string]bool{}, map[string]agentturn.PersonMessages{}
	}
	s.read[contextID], s.heard[contextID] = true, heard
	s.mu.Unlock()
	if len(t) == 0 {
		return nil, nil
	}
	if err := s.MemoryStore.Save(ctx, contextID, t); err != nil {
		return nil, err
	}
	return t, nil
}

// take is what the record says the peer's caller wrote in the conversation
// contextID, once: the executor knows it from its agent after that.
func (s *recordedConversations) take(contextID string) agentturn.PersonMessages {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer delete(s.heard, contextID)
	return s.heard[contextID]
}

// Owner is the MemoryStore's, and for a conversation it names no owner
// of that the record holds, the session: the owners are in memory, and
// under an authenticator front/a2a refuses, as task not found, a
// conversation the store holds that nobody owns (its mayWrite), which
// is every recorded conversation after a resume. A created peer has one
// principal, so the owner it lost is known.
func (s *recordedConversations) Owner(ctx context.Context, key string) (string, bool, error) {
	owner, ok, err := s.MemoryStore.Owner(ctx, key)
	if err != nil || ok {
		return owner, ok, err
	}
	id, isContext := strings.CutPrefix(key, "context:")
	if !isContext {
		return "", false, nil
	}
	// Load refuses one the peer does not serve.
	if t, err := s.Load(ctx, id); err != nil || len(t) == 0 {
		return "", false, err
	}
	owner, err = s.MemoryStore.Claim(ctx, key, sessionPrincipal)
	return owner, err == nil, err
}

// recorded is the transcript at the leaf of the child session of the
// conversation contextID, which is its spawn ID, and those of its messages the
// peer's caller wrote: nil when the session
// records nothing, the main session's path holds no link of that spawn
// ID (a conversation of a branch the session left), or the child has no
// session yet.
func (s *recordedConversations) recorded(ctx context.Context, contextID string) (agentturn.Transcript, agentturn.PersonMessages, error) {
	rec, sid := s.p.c.where()
	if rec == nil {
		return nil, nil, nil
	}
	ctx = context.WithoutCancel(ctx)
	main, err := rec.Store().Open(ctx, sid)
	if errors.Is(err, agentsession.ErrNoSession) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	linked := false
	for _, e := range main.Path(main.Leaf()) {
		if l, ok := e.(*agentsession.LinkEntry); ok && l.Rel == agentsession.RelSubsession && l.SpawnID == contextID && l.Cancel == "" && l.URL == "" {
			linked = true
		}
	}
	if !linked {
		return nil, nil, nil
	}
	child, err := rec.Store().Open(ctx, agentsession.SpawnedSessionID(sid, contextID))
	if errors.Is(err, agentsession.ErrNoSession) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if child, err = s.endCut(ctx, rec.Store(), child); err != nil {
		return nil, nil, err
	}
	items, _, heard, err := session.TranscriptMarks(child, rec.ReadOptions()...)
	if err != nil {
		return nil, nil, fmt.Errorf("the conversation %s on the record: %w", contextID, err)
	}
	return cutCalls(ctx, child, agentturn.Transcript(items), rec.ReadOptions()), heard, nil
}

// endCut is child with its last run ended, as a dax that died in the agent's
// reply left it open: session.Resume writes what that cut, the note that the
// reply may have asked for more among it, which cutCalls then says. A child it
// cannot resume is read as it stands, which must not refuse the conversation.
func (s *recordedConversations) endCut(ctx context.Context, store agentsession.Store, child *agentsession.Session) (*agentsession.Session, error) {
	if child.Leaf() == "" {
		return child, nil
	}
	runs, err := child.Runs(child.Leaf())
	if err != nil || len(runs) == 0 || runs[len(runs)-1].End != nil {
		return child, nil
	}
	if _, _, err := session.Resume(ctx, store, child.ID()); err != nil {
		s.p.c.env.Log("agent %s: the session %s was not resumed, and the agent may not hear what was cut: %v", s.p.name, child.ID(), err)
		return child, nil
	}
	// The run that goes on is the executor's recorder's, not this one's.
	if r, ok := store.(agentsession.Releaser); ok {
		if err := r.Release(child.ID()); err != nil {
			s.p.c.env.Log("agent %s: letting go of the session %s: %v", s.p.name, child.ID(), err)
		}
	}
	return store.Open(ctx, child.ID())
}

// cutCalls is items with an output for each call that has none. A call cut
// with its run has no output on the record and none will come: a created peer
// has no call its caller answers, and what it asked was held in memory alone.
// The peer reads what the main agent reads of its own (cutcall), so it does
// not run again what may have run; front/a2a would else take the call for the
// caller's and refuse every later message. What the record holds to say behind
// those calls follows their outputs, as the loop says it: of a reply that was
// cut off, that it may have asked for more. Neither is written on the record,
// so each dax that reads the conversation gives them again.
func cutCalls(ctx context.Context, child *agentsession.Session, items agentturn.Transcript, opts []session.ReadOption) agentturn.Transcript {
	answered := map[string]bool{}
	for _, item := range items {
		if o, ok := item.(*openresponses.FunctionCallOutput); ok {
			answered[o.CallID] = true
		}
	}
	// A record that cannot say what is pending says nothing of any call: that
	// must not refuse the conversation for ever.
	pending, _ := session.Pending(child, append(slices.Clone(opts), session.WithContext(ctx))...)
	known := map[string]agentturn.PendingCall{}
	for _, p := range pending {
		known[p.Call.CallID] = p
	}
	notes := heldNotes(child, pending)
	out := make(agentturn.Transcript, 0, len(items))
	// owed are the outputs of the calls just read, which go after the whole
	// response, before the next message that is not the model's; made are the
	// calls read since the last such message, which the notes are behind.
	var owed []openresponses.Item
	var made []string
	// pay appends what is owed before rest, the items still to come.
	pay := func(rest []openresponses.Item) {
		if len(owed) > 0 {
			out = append(out, owed...)
			for _, id := range made {
				for _, n := range notes[id] {
					if !saidAt(rest, n) {
						out = append(out, n)
					}
				}
			}
		}
		owed, made = nil, nil
	}
	for i, item := range items {
		switch c := item.(type) {
		case *openresponses.FunctionCall:
			made = append(made, c.CallID)
			if !answered[c.CallID] {
				owed = append(owed, cutOutput(c, known[c.CallID]))
			}
		case *openresponses.Message:
			if c.Role != openresponses.RoleAssistant {
				pay(items[i:])
			}
		}
		out = append(out, item)
	}
	pay(nil)
	return out
}

// heldNotes is what the record holds to say behind each call, by the call. Of
// every held-notes entry on the path and not the last alone, which is what
// pending has: a conversation read from the record that goes on leaves an empty
// one, and its calls have no output on the record still.
func heldNotes(s *agentsession.Session, pending []agentturn.PendingCall) map[string][]openresponses.Item {
	notes := map[string][]openresponses.Item{}
	add := func(call string, item openresponses.Item) {
		if !slices.ContainsFunc(notes[call], func(have openresponses.Item) bool { return sameSaid(have, item) }) {
			notes[call] = append(notes[call], item)
		}
	}
	for _, e := range s.Path(s.Leaf()) {
		c, ok := e.(*agentsession.CustomEntry)
		if !ok || c.NS != session.HeldNotesNS {
			continue
		}
		var held session.HeldNotes
		if json.Unmarshal(c.Data, &held) != nil {
			continue
		}
		for _, n := range held.Notes {
			if item, err := openresponses.UnmarshalItem(n.Item); err == nil && item != nil && n.CallID != "" {
				add(n.CallID, item)
			}
		}
	}
	if n := len(pending); n > 0 {
		// One about no call waits with the last of them.
		for _, note := range pending[n-1].Notes {
			add(cmp.Or(note.CallID, pending[n-1].Call.CallID), note.Item)
		}
	}
	return notes
}

// saidAt reports whether one of the developer messages rest begins with says what
// note says: the record holds it as an item already.
func saidAt(rest []openresponses.Item, note openresponses.Item) bool {
	for _, item := range rest {
		if m, ok := item.(*openresponses.Message); !ok || m.Role != openresponses.RoleDeveloper {
			return false
		}
		if sameSaid(item, note) {
			return true
		}
	}
	return false
}

// sameSaid reports whether two items say the same: a message by its role and
// text, as the loop compares notes, any other item by its JSON.
func sameSaid(a, b openresponses.Item) bool {
	am, aok := a.(*openresponses.Message)
	bm, bok := b.(*openresponses.Message)
	if aok && bok {
		return am.Role == bm.Role && am.Text() == bm.Text()
	}
	ja, errA := json.Marshal(a)
	jb, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(ja, jb)
}

// cutOutput is the output of the call c, which p says what the record knows
// of, the zero one when it says nothing.
func cutOutput(c *openresponses.FunctionCall, p agentturn.PendingCall) openresponses.Item {
	switch {
	case p.Call == nil:
		return openresponses.NewFunctionCallOutput(c.CallID, cutcall.Unknown)
	case p.Reason == agentturn.PendingDeferred && !p.Dispatched,
		p.Reason == agentturn.PendingUndispatched && p.Question != nil:
		return openresponses.NewFunctionCallOutput(c.CallID, cutcall.Waiting)
	}
	return cutcall.Answer(p)
}

// text is a result of one text.
func text(s string) agenttool.Result {
	return agenttool.Result{Output: openresponses.FunctionCallOutputData{Text: s}}
}

// ownTools are agent_create and the agent tools.
func ownTools() []string { return append([]string{CreateTool}, agentTools()...) }

// toolNames are the names of ts.
func toolNames(ts []agenttool.Tool) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = t.Name()
	}
	return out
}

// quotedNames is names as the JSON array a call's tools argument takes.
func quotedNames(names []string) string {
	b, err := json.Marshal(names)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// workdirOf is the directory a peer created by the call on ctx works from,
// relative to the workspace's root: the one the call names, relative to the
// creator's own (the session's directory for the main agent) or absolute inside
// the workspace, or, naming none, the creator's. It must be a directory of the
// workspace, which is asked through the session's files and so is whatever
// workspace the session's tools act in. "" is the session's own.
func (c *peerSet) workdirOf(ctx context.Context, given string) (string, error) {
	parent := extension.WorkdirFrom(ctx)
	given = strings.TrimSpace(given)
	if given == "" {
		return parent, nil
	}
	files := c.env.ToolEnv().Files
	if files == nil {
		return "", errors.New("workdir: the session's files are not known")
	}
	p := given
	if !filepath.IsAbs(p) {
		p = path.Join(parent, filepath.ToSlash(p))
	}
	rel, err := files.Rel(p)
	if err != nil {
		return "", fmt.Errorf("workdir %q: %s", given, strings.TrimPrefix(err.Error(), "tools: "))
	}
	info, err := files.Stat(rel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", fmt.Errorf("workdir %q: no such directory in the workspace", given)
	case err != nil:
		return "", fmt.Errorf("workdir %q: %w", given, err)
	case !info.IsDir():
		return "", fmt.Errorf("workdir %q: not a directory", given)
	}
	if rel == "." {
		rel = ""
	}
	return rel, nil
}
