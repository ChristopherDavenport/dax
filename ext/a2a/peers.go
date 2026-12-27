package a2a

// The agents a loop makes with agent_create, each served in this process by
// agentturn's front/a2a, one Executor a peer, and reached as any agent is
// (agents.go, peers_ids.go).
//
// A created peer's definition is on the main session's record (a custom
// entry in PeerNS), the definitions on the session's path are read at the first
// call of a process that needs them (restore), a peer is built when it is first
// sent to (ensure), and a conversation nothing in memory holds is read from its
// child session (recordedConversations).

import (
	"bytes"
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

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	"github.com/ChristopherDavenport/agentturn/session"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/a2aproject/a2a-go/a2a"

	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/workspace-mcp/tools/taskguide"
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
	// id; subagent or main on a peer created before the catalogue, which
	// is built again on ResolvedModel.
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
	// Place and Cloned are on the record of a peer an earlier dax gave a copy of the
	// session's place, its own or its creator's: no session opens that again.
	Place  string `json:"place,omitempty"`
	Cloned bool   `json:"cloned,omitempty"`
	// PlaceHandle names such a peer's own copy, where the record kept it. It is read and
	// never written.
	PlaceHandle string `json:"place_handle,omitempty"`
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
	// given marks one of Handed in the set of the peer that was given it, why
	// says why that set does not have it, and order is where a definition stands
	// on the path, later being more recent. None is recorded.
	given bool
	why   string
	order int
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

// A struct tag names no constant, so none of these names the tool or agent_close.
type createArgs struct {
	Name         string   `json:"name" desc:"The agent's name, for messages to it: lowercase letters, digits and hyphens, a letter first. Unique in this session"`
	Description  string   `json:"description" desc:"What the agent is for, in one line of at most 200 bytes"`
	Instructions string   `json:"instructions,omitempty" desc:"The agent's instructions, written by you: who it is and how it works. Given, they stand in place of the default sub-agent preamble and prompt; the project's AGENTS.md still follows them. Leave out and the agent has the default"`
	Model        string   `json:"model,omitempty" desc:"The model the agent runs: an entry's name, or a model id as the provider spells it, which asks the user first. Leave out for the sub-agent default"`
	Workdir      string   `json:"workdir,omitempty" desc:"A directory of the workspace for the agent to work from, relative to yours (or absolute inside the workspace); it must exist. Its relative paths and the commands it runs start there. This is focus and not isolation: it shares the same workspace and policy and can still read and write the whole of it. Leave out to work where you do"`
	Workspace    string   `json:"workspace,omitempty" desc:"A workspace that workspaces lists, for the agent to work in: it is given that workspace's coding and check tools, and none of your own unless tools names them. Not with workdir"`
	Tools        toolList `json:"tools,omitempty" desc:"The tools the agent is given, by name, any of your own. Leave out for your own default set: the coding tools, or, if an agent made you, those of them you hold. It gets exactly the tools you name, and each call it makes is decided by the same policy as yours. An agent given this tool and agent_send makes and uses agents of its own; neither is in the default set, and only an agent that holds them can give them. With agent_send alone it reaches nobody: name them in agents"`
	// Left out of the schema where the session has no event types (makingTools).
	// The schema is one for every loop, so it names none.
	Events toolList `json:"events,omitempty" desc:"Event types that are to wake the agent, of those you hold, by name as the agents tool lists them. It watches them from the first message you send it: that message's task then stays open, what the agent answers to an event reaches you as a report, and cancelling that task ends the watching"`
	Peers  toolList `json:"agents,omitempty" desc:"Agents you reach that the new one may talk to. One the user configured is the same agent, and a message to it asks as yours does. Of one you made it gets one like it, of its own and with the original's tools: your conversations with yours stay yours, and closing yours does not end its own. For this it is given agent_send and what goes with it"`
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
	// reaches are the configured agents the loop reaches, and handed the made
	// ones it was given (Definition.Handed), by name, each built in this set when
	// first sent to. No created peer takes a name of either. Both are filled when
	// the set is made and not changed.
	reaches []*entry
	handed  map[string]Definition

	mu    sync.Mutex
	peers map[string]*peer
	// restored says the session's path was read (restore), and lost are the
	// created peers it defines that could not be built from it, by name, with why:
	// they are still on the record to be closed.
	restored bool
	lost     map[string]string
	// defs are the created peers the record holds a definition of and
	// that are not built yet, by name, and spawned the spawn IDs of the
	// conversations on the path, which a peer built later is given (serveDefined).
	defs    map[string]Definition
	spawned []string
	// closed counts, by name, the peers closed on the path and in this
	// process: the generation the next peer of the name has.
	closed map[string]int
	// closingNames are the peers agent_close has taken out of the set and not yet
	// ended or put back: a send or a create naming one is told so.
	closingNames map[string]bool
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
	// entry is the peer as an agent of its loop's set, kit what its agents are
	// built from, one for all its conversations, and exec the executor it is
	// served by.
	entry *entry
	kit   *agentkit.Kit
	exec  *fronta2a.Executor
	store *recordedConversations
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

	// closing says agent_close is ending the peer: a send it cuts says why.
	closing atomic.Bool
	// live counts the peer's runs going (record).
	live atomic.Int64

	mu sync.Mutex
	// contexts are the peer's conversations with the loop, in the order they
	// began, tasks the tasks its executor named to the loop, with the context of
	// each, and working how many messages it is at work on (peers_ids.go).
	contexts []string
	tasks    map[string]string
	working  int
	// from is the agent_send call sending into each context now (sending).
	from map[string]string
	// unopened is what the latest task of a conversation could not watch,
	// and why, and cursors are the conversations' own, so an event between
	// two tasks of one is read by the next; both by context ID
	// (peers_watch.go).
	unopened map[string]string
	cursors  map[string]*agentturn.MemoryCursors
	// scopes are the contexts its conversations ran under, by context ID, for
	// what each was granted to end with the peer (finishClose).
	scopes map[string]context.Context
	// stop ends every run of the peer when it is closed (agent_close); endRuns
	// cancels it.
	stop    context.Context
	endRuns context.CancelFunc
}

// makingTools are agent_create and agent_close.
func (h *hub) makingTools() ([]agenttool.Tool, error) {
	createSchema, err := agenttool.SchemaFor[createArgs]()
	if err != nil {
		return nil, err
	}
	closeSchema, err := agenttool.SchemaFor[closeArgs]()
	if err != nil {
		return nil, err
	}
	// What agent_create says of events is in a session that takes some.
	createParams, createEvents := withModelDesc(createSchema, h.sub.ModelDescription(h.env)), ""
	if len(h.env.EventTypes()) == 0 {
		createParams = withoutProperty(createParams, "events")
	} else {
		createEvents = " An agent given events is woken by them, as the main agent is. The agents that watch are together woken about " + strconv.Itoa(maxWatchRuns) + " times for each time the person writes, and then stop watching; " + AgentsTool + " lists the types you may give."
	}
	return []agenttool.Tool{
		agenttool.NewFunc(CreateTool,
			"Make an agent, which you converse with through "+AgentSendTool+", each conversation kept between your messages. "+
				"It runs nothing until you send it a message, and an idle one costs nothing. It lasts for this session. "+
				"An "+AgentSendTool+" to it may follow in the same response: the two run in that order. "+
				"It carries out a piece of work in this project, a change or an investigation: it reads, writes and edits files and runs commands under the same policy, "+
				"then reports what it did or found. It sees only what you send it, so brief it completely. "+
				"Its tools, unless you name others in tools: "+strings.Join(toolNames(h.env.Tools()), ", ")+". "+
				"That is your own default set: an agent that makes another hands on those of them it holds, and only one that holds "+CreateTool+" and "+AgentSendTool+" can give those. "+
				"For a question or an investigation that should change nothing, give it only the tools that look: tools: "+quotedNames(toolNames(h.env.ReadOnlyTools()))+". Its bash can still write where commands run unasked, as in a box, so tell it to change nothing. "+
				"Several agents may work at once; give them separate files. Review what an agent reports before relying on it. "+
				"Its agents argument names those you reach that the new one may talk to."+createEvents,
			// The model argument lists the session's entries, which a
			// struct tag cannot.
			createParams, h.in((*peerSet).create), agenttool.WithCallResource(resourceOf(nameField)),
			// A model the user did not choose is asked about (ModelCall,
			// peers_rules.go).
			agenttool.WithFacts(h.createFacts)),
		agenttool.NewFunc(CloseTool, closeDescription, closeSchema, h.in((*peerSet).closePeer), agenttool.WithCallResource(resourceOf(nameField)),
			// What closing claims, and drop_work too (peers_close.go).
			agenttool.WithFacts(h.closeFacts)),
	}, nil
}

// create is agent_create: it builds the peer's configuration, serves it
// and runs nothing.
func (c *peerSet) create(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	a, err := agenttool.Decode[createArgs](call.Args)
	if err != nil {
		return agenttool.Result{}, err
	}
	if a.Tools != nil && !slices.ContainsFunc(a.Tools, func(n string) bool { return strings.TrimSpace(n) != "" }) {
		return agenttool.Result{}, errors.New(agents.NoToolsNamed)
	}
	if !peerName.MatchString(a.Name) {
		return agenttool.Result{}, fmt.Errorf("name %q: want lowercase letters, digits and hyphens, a letter first, at most 32", a.Name)
	}
	if a.Name == SenderPeer {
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
	if err := checkDefinition(a); err != nil {
		return agenttool.Result{}, err
	}
	a.Description = strings.TrimSpace(a.Description)
	// Each event type is one the creating loop holds, and the error names
	// no other.
	var events []string
	for _, n := range a.Events {
		if n = strings.TrimSpace(n); n == "" || slices.Contains(events, n) {
			continue
		}
		switch held := c.eventTypes(); {
		case len(held) == 0:
			return agenttool.Result{}, fmt.Errorf("events: %q: you hold no event type, so an agent you make is given none", n)
		case !slices.Contains(held, n):
			return agenttool.Result{}, fmt.Errorf("events: %q is not an event type you hold; you hold %s", n, strings.Join(held, ", "))
		}
		events = append(events, n)
	}
	if err := c.ended(); err != nil {
		return agenttool.Result{}, err
	}
	// The name and the limit are checked before the tools are resolved, so
	// that a call they refuse starts nothing, and again after: a tool may
	// be of a server that has to be started, which takes a while, and the
	// loop's other calls wait on c.mu. refused is called with it held.
	refused := func() error {
		if _, given := c.handed[a.Name]; given {
			return fmt.Errorf("the name %s is an agent you were given; send to it with %s, or choose another name", a.Name, AgentSendTool)
		}
		if _, ok := c.configured(a.Name); ok {
			return fmt.Errorf("the name %s is an agent the user configured; send to it with %s, or choose another name", a.Name, AgentSendTool)
		}
		if c.closingNames[a.Name] {
			return fmt.Errorf("the agent %s is being closed; create one of that name once it is", a.Name)
		}
		d, recorded := c.defs[a.Name]
		if why := d.gone(); why != "" {
			return fmt.Errorf("the agent %s on the record is not available: %s. Close it with %s first", a.Name, why, CloseTool)
		}
		if recorded || c.peers[a.Name] != nil {
			return fmt.Errorf("an agent named %s exists; send to it with %s, or choose another name", a.Name, AgentSendTool)
		}
		most, whose := maxCreated, "this session"
		if strings.HasPrefix(c.key, callerPrefix) {
			most, whose = maxCallerCreated, "this conversation"
		}
		if n := len(c.defs) + len(c.peers); n >= most {
			return fmt.Errorf("%s has created %d agents, the most it may; send to one of them with %s", whose, n, AgentSendTool)
		}
		return nil
	}
	if err = c.open(ctx); err != nil {
		return agenttool.Result{}, err
	}
	var handed []Definition
	if err = refused(); err == nil {
		handed, err = c.originals(ctx, a.Name, a.Peers)
	}
	c.mu.Unlock()
	if err != nil {
		return agenttool.Result{}, err
	}
	if a.Workspace != "" && a.Workdir != "" {
		return agenttool.Result{}, errors.New("workdir is a directory of your own workspace, where an agent given workspace does not work: leave one of them out")
	}
	workdir, err := c.workdirOf(ctx, a.Workdir)
	if err != nil {
		return agenttool.Result{}, err
	}
	def := Definition{Name: a.Name, Description: a.Description, Instructions: a.Instructions, Model: a.Model, Tools: []string(a.Tools), Events: events, Workdir: workdir, Workspace: a.Workspace}
	// Before the tools are resolved, so that a workspace that closes meanwhile is still
	// recorded as one.
	for _, n := range def.Tools {
		if _, made := c.env.Workspaces().Tool(strings.TrimSpace(n)); made {
			def.Made = append(def.Made, strings.TrimSpace(n))
		}
	}
	def.Handed = handed
	made, err := c.define(ctx, def, "")
	if err != nil {
		return agenttool.Result{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ended(); err != nil {
		return agenttool.Result{}, err
	}
	// A server started for a create refused here stays running until the
	// session ends, as any server does once started.
	if err := refused(); err != nil {
		return agenttool.Result{}, err
	}
	def.Generation = c.closed[a.Name]
	p, err := c.serveDefined(ctx, def, made)
	if err != nil {
		return agenttool.Result{}, err
	}
	// The definition goes on the creating conversation's record before
	// the peer can be sent to, so a peer that answers is one a resume
	// finds. A session that records nothing has the peer for this
	// process alone.
	def.ResolvedModel = p.has.Model
	if rec, _ := c.where(); rec != nil {
		if _, err := rec.Annotate(context.WithoutCancel(ctx), PeerNS, def); err != nil {
			return agenttool.Result{}, fmt.Errorf("recording the agent %s: %w", a.Name, err)
		}
	}
	if def.Workspace != "" {
		who := a.Name
		if c.key != "" {
			who = nestedWho
		}
		c.env.Workspaces().Occupy(def.Workspace, who, p.atWork)
	}
	c.peers[a.Name] = p
	delete(c.lost, a.Name)
	out := fmt.Sprintf("Created the agent %s on %s with the tools %s. It also has %s, %s and %s for its own background work. It has run nothing: send it a message with %s.",
		a.Name, p.has.Model, strings.Join(p.has.Tools, ", "), taskguide.ListTool, taskguide.OutputTool, taskguide.CancelTool, AgentSendTool)
	if missing := p.missing(made.Tools); len(def.Tools) > 0 && len(missing) > 0 {
		out += fmt.Sprintf(" It does not have %s, which is not there now.", strings.Join(missing, ", "))
	}
	if len(p.events) > 0 {
		out += fmt.Sprintf(" It will watch %s from the first message you send it, and what it answers to an event reaches you as a report.", strings.Join(p.events, ", "))
	}
	if len(def.Handed) > 0 {
		out += " It may talk to " + handedNames(def.Handed) + "."
	}
	return text(out), nil
}

// open locks c.mu with the loop's record read (restore), for the caller to
// unlock; on an error it is not locked.
func (c *peerSet) open(ctx context.Context) error {
	if c.env.Kit() == nil {
		return errors.New("the session is not built")
	}
	c.mu.Lock()
	err := c.restore(ctx)
	if err != nil {
		c.mu.Unlock()
	}
	return err
}

// restore reads, once a process, the definitions the path to the
// session's leaf holds: the session as the store has it now, read at
// the first call that needs it, since the kit is not built when
// the extension's tools are. A definition on a branch the session left
// is not on the path, and is not kept. The last definition of a name is
// the one in force. It builds no peer: each is built when it is first
// sent to (ensure), so a session with many created peers costs what the
// ones it uses cost. The caller holds c.mu.
func (c *peerSet) restore(ctx context.Context) error {
	if c.restored {
		return nil
	}
	rec, sid := c.where()
	if rec == nil {
		c.restored = true
		return nil
	}
	sess, err := rec.Store().Open(context.WithoutCancel(ctx), sid)
	if errors.Is(err, agentsession.ErrNoSession) {
		c.restored = true
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading the agents this session made: %w", err)
	}
	for i, e := range sess.Path(sess.Leaf()) {
		if l, ok := e.(*agentsession.LinkEntry); ok && l.Rel == agentsession.RelSubsession && l.SpawnID != "" {
			c.spawned = append(c.spawned, l.SpawnID)
			continue
		}
		ce, ok := e.(*agentsession.CustomEntry)
		if !ok || ce.NS != PeerNS {
			continue
		}
		var d Definition
		if json.Unmarshal(ce.Data, &d) != nil || !peerName.MatchString(d.Name) {
			continue
		}
		if d.Closed {
			c.closed[d.Name]++
			delete(c.defs, d.Name)
			continue
		}
		// A peer created before the catalogue may name a role, which a
		// call may no longer: it goes on with the model the role
		// resolved to then.
		if slices.Contains(roles, d.Model) && d.ResolvedModel != "" {
			d.Model = d.ResolvedModel
		}
		d.order = i
		c.defs[d.Name] = d
	}
	for name, d := range c.defs {
		_, given := c.handed[name]
		if _, ok := c.configured(name); ok || given {
			delete(c.defs, name)
			continue
		}
		if was := renamed(d.Tools); was != nil {
			c.env.Log("agent %s: tools it was given have other names now, and it is given those: %s", name, strings.Join(was, ", "))
		}
		for _, h := range d.Handed {
			renamed(h.Tools)
		}
	}
	c.restored = true
	return nil
}

// ensure is the created peer name: the one built, or the one its
// definition on the record builds now, and why not when it cannot be
// (a tool it was given is gone, its model is no longer one of the
// session's): that is kept in lost, as a peer that cannot be connected
// is. A peer the loop was given (handed) is built here too. nil and "" for
// no peer of the name. The caller holds c.mu.
func (c *peerSet) ensure(ctx context.Context, name string) (*peer, string) {
	if p := c.peers[name]; p != nil {
		return p, ""
	}
	d, ok := c.defs[name]
	if !ok {
		d, ok = c.handed[name]
	}
	if !ok {
		return nil, c.lost[name]
	}
	// A given one may be in a workspace of this process: why says when not.
	if d.why != "" {
		return nil, fmt.Sprintf("the agent %s is not run: %s", name, d.why)
	}
	if why := d.gone(); !d.given && why != "" {
		return nil, fmt.Sprintf("the agent %s is not run: %s. Its conversations are kept; to make another of the name, close this one with %s first", name, why, CloseTool)
	}
	// With sub-agents off, one recorded is not run: its definition is
	// kept, for agents to list.
	if off := c.off(); off != "" {
		return nil, fmt.Sprintf("the agent %s is not run: %s", name, off)
	}
	var p *peer
	var err error
	if d.given {
		p, err = c.instance(ctx, d)
	} else {
		delete(c.defs, name)
		// Its tools are the names the record gave it, resolved again.
		p, err = c.establish(extension.Restoring(ctx), d)
	}
	if err != nil && d.given {
		// Not kept: the loop can neither close it nor make it again, so the
		// next message tries again.
		c.env.Log("agent %s: not built: %v", name, err)
		return nil, fmt.Sprintf("the agent %s could not be built: %v", name, err)
	}
	if err != nil {
		c.lost[name] = fmt.Sprintf("the agent %s could not be built again from its definition on the record: %v; its conversations are kept: create it again with %s", name, err, CreateTool)
		c.env.Log("agent %s: not built again from its definition: %v", name, err)
		return nil, c.lost[name]
	}
	if p.has.Model != d.ResolvedModel {
		c.env.Log("agent %s: created on model %s, goes on with %s", name, d.ResolvedModel, p.has.Model)
	}
	c.peers[name] = p
	return p, ""
}

// establish builds and serves the peer d defines, and runs nothing:
// restore's work for a definition on the record, and agent_create's in its
// two halves. ctx is the context of the call that makes it, which says
// whose call it is (agents.Options.Define).
func (c *peerSet) establish(ctx context.Context, d Definition) (*peer, error) {
	var lost []string
	d.Tools = slices.DeleteFunc(slices.Clone(d.Tools), func(n string) bool {
		made := slices.Contains(d.Made, strings.TrimSpace(n))
		if made {
			lost = append(lost, n)
		}
		return made
	})
	// What it was given is looked at again, against what this loop holds now.
	handed := d.Handed
	d.Handed = nil
	for _, h := range handed {
		d.Handed = append(d.Handed, c.handOn(ctx, h))
	}
	note := ""
	if lost != nil {
		note = "\n\nYou no longer have " + strings.Join(lost, ", ") + ", of a workspace made before."
	}
	made, err := c.define(ctx, d, note)
	if err != nil {
		return nil, err
	}
	return c.serveDefined(ctx, d, made)
}

// nestedWho is who works in a workspace, as its close says it, when an agent that
// another agent made does: its name is that one's to know.
const nestedWho = "an agent made by another agent"

// instance builds and serves the loop's own peer of d, which it was given:
// as agent_create builds one, its workspace occupied.
func (c *peerSet) instance(ctx context.Context, d Definition) (*peer, error) {
	made, err := c.define(ctx, d, "")
	if err != nil {
		return nil, err
	}
	p, err := c.serveDefined(ctx, d, made)
	if err != nil {
		return nil, err
	}
	if d.Workspace != "" {
		c.env.Workspaces().Occupy(d.Workspace, nestedWho, p.atWork)
	}
	return p, nil
}

// copyID is the form of the name a place has, which an older record's handle may not.
var copyID = regexp.MustCompile(`^[0-9a-f]{12}$`)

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
	case copyID.MatchString(d.PlaceHandle):
		// A sweep of the box server's, of any later run, returns a copy at rest once it
		// is past the bound, and the next lands what it holds (agentworkspace's checkout).
		return "its copy " + d.PlaceHandle + " of the session's place is not opened again: about a day after that session ended, " +
			"later `dax --box` runs land what work it still holds as branches in the repository"
	case d.Place != "" || d.Cloned:
		return "it worked in a copy of the session's place, which is not opened again"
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
// not hold is refused. note ends its prompt. Resolving a
// tool may start a server, so agent_create calls this without c.mu.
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
// its agents behind front/a2a. The conversations the path records of its
// generation are its own to go on with, also those of one that could not be built
// again and was made anew. The caller holds c.mu.
func (c *peerSet) serveDefined(ctx context.Context, d Definition, made agents.Made) (*peer, error) {
	p := &peer{c: c, name: d.Name, gen: d.Generation, def: d, level: 1, holder: c.noteOf().holder.Under(),
		contexts: d.contexts(c.spawned), tasks: map[string]string{}, from: map[string]string{}, unopened: map[string]string{}, cursors: map[string]*agentturn.MemoryCursors{}, scopes: map[string]context.Context{}}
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
	// given, and the one late result it would queue for a peer (a task
	// ended without a run) is never produced here, since front/a2a keeps
	// an aborted run's tasks and closes them with the A2A task.
	cfg.RedeliverLate = nil
	// The consent is from the verdicts of the peer's own calls
	// (Env.ChildPolicy): what an agent it sends to says while its task works
	// wakes this peer as one wakes the main agent.
	cfg.Consent = peerConsent(c.env.ChildConsent())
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
		// What the peer gave agents of its own ends with its task, a cancelled
		// one's among them; a command it left running does not. The session's
		// close ends itself what ends with it, and nothing at an agent the user
		// configured (hub.close).
		fronta2a.WithEndedTasks(func(k agentturn.KeptTask) bool { return k.Tool == AgentSendTool && p.c.hub.ended() == nil }),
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
	// Of one it was given, a peer is not told what it was established with.
	detail := ""
	if !d.given {
		detail = fmt.Sprintf("model %s; tools %s", p.has.Model, strings.Join(toolNames(cfg.ResolveTools(ctx)), ", "))
		for _, of := range [][2]string{{"working directory ", d.Workdir}, {"may talk to ", handedNames(d.Handed)}, {wokenBy, strings.Join(p.events, ", ")}} {
			if of[1] != "" {
				detail += "; " + of[0] + of[1]
			}
		}
	}
	if p.entry, err = p.join(ctx, detail); err != nil {
		return nil, fmt.Errorf("serving %s: %w", d.Name, err)
	}
	return p, nil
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
	items, _, heard, err := session.TranscriptMarks(child, rec.ReadOptions()...)
	if err != nil {
		return nil, nil, fmt.Errorf("the conversation %s on the record: %w", contextID, err)
	}
	// A call cut with its run has no output on the record and none will come: a created
	// peer has no call its caller answers, and what it asked was held in memory alone. It
	// is dropped, as front/a2a drops one of a tool the peer still has (closeOwnPending),
	// which would else take it for the caller's and refuse every later message.
	answered := map[string]bool{}
	for _, item := range items {
		if o, ok := item.(*openresponses.FunctionCallOutput); ok {
			answered[o.CallID] = true
		}
	}
	return slices.DeleteFunc(agentturn.Transcript(items), func(item openresponses.Item) bool {
		c, ok := item.(*openresponses.FunctionCall)
		return ok && !answered[c.CallID]
	}), heard, nil
}

// errClosing is what a message to a peer that is being closed gets.
func errClosing(name string) error {
	return fmt.Errorf("the agent %s is being closed (%s); it takes no message", name, CloseTool)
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
