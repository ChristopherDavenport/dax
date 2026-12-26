package a2a

// The session's peers and the one way to converse with them. A peer is
// an agent the session addresses by name through peer_send: one the
// user's config names, served elsewhere (peers_configured.go), or one
// the main agent establishes with peer_create, served in this process
// by agentturn's front/a2a, one Executor a peer, and reached by
// tools/a2a over the SDK's JSON-RPC client and handler joined in memory
// (a2atool.WithInProcessHTTP). How a peer came to be decides its
// transport, who assigns its conversations' context IDs and whether its
// tasks end with the session; everything after that, send and what it
// calls, is one path, and asks of a peer only what establishing set on
// it.
//
// A created peer's definition is on the main session's record (a custom
// entry in PeerNS), the peers are rebuilt from the definitions on the
// session's path at the first peer tool call of a process (restore),
// and a conversation nothing in memory holds is read from its child
// session (recordedConversations).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsmd"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	"github.com/ChristopherDavenport/agentturn/session"
	a2atool "github.com/ChristopherDavenport/agentturn/tools/a2a"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/a2aproject/a2a-go/a2a"
	"github.com/a2aproject/a2a-go/a2aclient"

	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/foreign"
	"github.com/ChristopherDavenport/workspace-mcp/tools/taskguide"
)

// The peers' tools; ListTool is in peers_list.go.
const (
	// CreateTool establishes a peer and runs nothing.
	CreateTool = "peer_create"
	// SendTool sends a message to a peer, whose answer comes by itself.
	SendTool = "peer_send"
)

// SenderPeer is the name peer_send sends to whoever sent this agent the
// message it is working on. No peer takes it.
const SenderPeer = "sender"

// senderNote is what a created peer is told of SenderPeer.
const senderNote = "\n\nSay something to whoever sent you your message, while you go on working, with " + SendTool + " to the peer `" + SenderPeer + "`: " +
	"a finding that cannot wait, or that you go another way than asked. Such a message can be lost, so say what matters in your final answer too, which reaches it by itself. Do not announce that you are waiting."

// senderOnly reports whether the loop reaches SenderPeer alone: a created
// peer not given peer_send.
func (c *peerSet) senderOnly() bool {
	return nestedKey(c.key) && !slices.Contains(c.noteOf().held, SendTool)
}

// tellSender is peer_send to SenderPeer: the message goes to whoever sent
// this agent its own, while it goes on working (front/a2a's Tell). It is
// no task, and nothing of it is recorded as one.
func tellSender(ctx context.Context, a sendArgs) (agenttool.Result, error) {
	if len(a.Files) > 0 || a.Conversation != "" {
		return agenttool.Result{}, fmt.Errorf("the peer %s takes the message alone: leave out files and conversation", SenderPeer)
	}
	switch err := fronta2a.Tell(ctx, a.Input); {
	case errors.Is(err, fronta2a.ErrNoListener):
		return agenttool.Result{}, errors.New("nobody is listening: no agent sent you a message, or your work on it has ended")
	case err != nil:
		return agenttool.Result{}, err
	}
	return text("Sent to whoever sent you your message. Go on with your work; your final answer still reaches it by itself."), nil
}

// sessionPrincipal is who a created peer's every request comes from:
// the session that created it.
const sessionPrincipal = "session"

// DefaultConversation is the label of the conversation a peer_send
// naming none is part of.
const DefaultConversation = "main"

// peerName is a created peer's name and a conversation's label:
// lowercase letters, digits and hyphens. Neither holds an underscore,
// which joins them in a spawn ID (SpawnID).
var peerName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// SpawnID is the spawn ID of a created peer's conversation, which links
// its session from the main session's record, and the A2A context ID
// the conversation is served under: the caller chooses a context ID
// (the SDK takes a first message's, a2asrv's agentexec.go), so the two
// are one string and the served side needs no table from one to the
// other.
func SpawnID(peer, conversation string) string {
	return SpawnIDGen(peer, 0, conversation)
}

// SpawnIDGen is the spawn ID of a conversation of the generation
// generation of the peer's name: a name is free again once its peer is
// closed, and the peer made under it then is the next generation, whose
// conversations are not the closed peer's. Generation 0 is SpawnID's form,
// which sessions written before generations have; a later one adds
// "G<generation>" to the name: a spawn ID is ASCII letters, digits, "_" and
// "-" (agentsession), and a name and a label are lowercase, so no name holds a "G".
func SpawnIDGen(peer string, generation int, conversation string) string {
	if generation <= 0 {
		return "peer_" + peer + "_" + conversation
	}
	return "peer_" + peer + "G" + strconv.Itoa(generation) + "_" + conversation
}

// ParseSpawnID is SpawnID read back: the created peer, its generation
// (0 for the form without one) and the conversation a spawn ID names, for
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

// PeerNS is the namespace of the custom entry peer_create writes in the
// main session: a created peer's Definition.
const PeerNS = "dax.peer"

// Definition is what the record keeps of a created peer: peer_create's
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
	// Closed says the peer was closed (peer_close): the last entry of a name on the
	// path being a closed one, a resumed session has no such peer, and the name is free.
	Closed bool `json:"closed,omitempty"`
	// Generation is how many peers of the name were closed before this one was
	// made: 0 for the first, whose conversations' spawn IDs are SpawnID's, and
	// the next number for a peer made under a closed one's name, whose
	// conversations are its own (SpawnIDGen).
	Generation int `json:"generation,omitempty"`
	// Handed are the peers the creator handed on to this one, which may talk
	// to a peer like each, of its own (peers_handed.go): each as its original
	// was created, with the tools that resolved to named.
	Handed []Definition `json:"handed,omitempty"`
	// given marks one of Handed in the set of the peer that was given it, and
	// why says why that set does not run it. Neither is recorded.
	given bool
	why   string
}

// toolList is the tools argument of peer_create. A list that was given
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

type createArgs struct {
	Name         string   `json:"name" desc:"The peer's name, which peer_send names: lowercase letters, digits and hyphens, a letter first. Unique in this session"`
	Description  string   `json:"description" desc:"What the peer is for, in one line of at most 200 bytes"`
	Instructions string   `json:"instructions,omitempty" desc:"The peer's instructions, written by you: who it is and how it works. Given, they stand in place of the default sub-agent preamble and prompt; the project's AGENTS.md still follows them. Leave out and the peer has the default"`
	Model        string   `json:"model,omitempty" desc:"The model the peer runs: an entry's name, or a model id as the provider spells it, which asks the user first. Leave out for the sub-agent default"`
	Workdir      string   `json:"workdir,omitempty" desc:"A directory of the workspace for the peer to work from, relative to yours (or absolute inside the workspace); it must exist. Its relative paths and the commands it runs start there. This is focus and not isolation: it shares the same workspace and policy and can still read and write the whole of it. Leave out to work where you do"`
	Workspace    string   `json:"workspace,omitempty" desc:"A workspace that workspaces lists, for the peer to work in: it is given that workspace's coding and check tools, and none of your own unless tools names them. Not with workdir"`
	Tools        toolList `json:"tools,omitempty" desc:"The tools the peer is given, by name, any of your own. Leave out for your own default set: the coding tools, or, if you are a peer, those of them you hold. It gets exactly the tools you name, and each call it makes is decided by the same policy as yours. A peer given peer_create, peer_send and peers creates and uses peers of its own; none of the three is in the default set, and only an agent that holds them can give them"`
	// Left out of the schema where the session has no event types (tools).
	// The schema is one for every loop, so it names none.
	Events toolList `json:"events,omitempty" desc:"Event types that are to wake the peer, of those you hold, by name as peers lists them. It watches them from the first message you send it: that message's task then stays open, what the peer answers to an event reaches you as a report, and cancelling that task ends the watching"`
	Peers  toolList `json:"peers,omitempty" desc:"Peers you created that the new peer may talk to. It gets one like each, of its own and with the original's tools: your conversations with them stay yours, and closing yours does not end its own. For this it is given peer_send and peers"`
}

type sendArgs struct {
	Peer  string `json:"peer" desc:"The peer's name: one you created or were given, as peers lists them"`
	Input string `json:"input" desc:"The message. The peer sees it after the earlier messages of the same conversation and their answers, and nothing of your own conversation"`
	// The schema is one for every loop, so it names no tool one may lack.
	Files        toolList `json:"files,omitempty" desc:"Paths of files you can read, to send beside the message; the peer gets your copy as it is now. Up to 10: text up to 1 MiB each (some 300,000 tokens, more than many models take), images up to 5 MiB, or 1 MiB where your workspace is served from elsewhere, 8 MiB in all. A peer in the same workspace is better given the path in the message"`
	Conversation string   `json:"conversation,omitempty" desc:"A label for the conversation: lowercase letters, digits and hyphens. Leave out for the peer's default conversation. The same label continues that conversation; a new label starts another, which sees nothing of the others"`
}

// peerSet are the peers of one loop: the main conversation's, or a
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
	// calls and runs count the peer tools' calls going in the loop and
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

	mu    sync.Mutex
	peers map[string]*peer
	// restored says the session's path was read (restore); lost are the
	// peers that are named and cannot be sent to, by name, with why: a
	// configured one that could not be connected, a created one that
	// could not be built again.
	restored bool
	lost     map[string]string
	// failed are the created peers the record defines and that could not be built from
	// it, which are still on the record to be closed.
	failed map[string]bool
	// defs are the created peers the record holds a definition of and
	// that are not built yet, by name: a peer is built when it is first
	// sent to (ensure), not when the session is read (restore), so a
	// session with many peers has the ones it uses. defOrder is where
	// the definition stands on the path, which says how recent it is;
	// spawned are the spawn IDs of the conversations on the path, which
	// a peer built later is given (remember).
	defs     map[string]Definition
	defOrder map[string]int
	spawned  []string
	// closed counts, by name, the peers closed on the path and in this
	// process: the generation the next peer of the name has.
	closed map[string]int
	// reserved are the names the user's config gives a peer, connected
	// or not, and those of handed, which no created peer takes.
	reserved map[string]bool
	// handed are the peers the loop was given (Definition.Handed), by name,
	// each built in this set when first sent to. It is filled when the set is
	// made and not changed.
	handed map[string]Definition
	// closingNames are the peers peer_close has taken out of the set and not yet
	// ended or put back: a send or a create naming one is told so.
	closingNames map[string]bool
	// link is the loop's way to the configured agents (agents.go), nil until
	// its first use; agentsMu guards it, apart from mu, since making it
	// connects.
	agentsMu sync.Mutex
	link     *agentLink
}

// peer is one peer: the client that reaches it, and its conversations.
// The fields down to outlives are set when the peer is established
// (configure, serve and establish) and not changed after; they are all
// that tells one kind of peer from another.
type peer struct {
	c    *peerSet
	name string
	// closing says peer_close is ending the peer: a send it cuts says why.
	closing atomic.Bool
	// live counts the peer's runs going (record).
	live atomic.Int64
	// gen is the peer's generation (Definition.Generation).
	gen int
	// remote is a configured peer as the config has it: its name, and
	// the URL it is at.
	remote Remote
	client *a2aclient.Client
	// card names the peer to tools/a2a, so a question about one of its
	// calls says whose call it is (agentturn.AskedCall.Callee).
	card *a2a.AgentCard
	// where, description and detail are what peers says of it: how it
	// came to be and where it runs, what it is for, and what it was
	// established with.
	where, description, detail string
	// opts are the tools/a2a options its transport and relation ask
	// for, beside the ones every conversation's tool has (build).
	opts []a2atool.Option
	// choose is a conversation's context ID where the session chooses
	// it; nil where the peer assigns one, which its first answer names
	// (learn).
	choose func(label string) string
	// claim is what a message to it claims to the policy beside the
	// call itself, as a PeerCall's text; "" claims nothing more.
	claim string
	// outlives says its tasks outlive the session: a task it holds is
	// not ended at the session's close, and is found again on a resume.
	outlives bool
	// cfg and exec are the configuration and executor of a peer served
	// in this process.
	cfg  agentturn.Config
	exec *fronta2a.Executor
	// given are the names of the tools a created peer was given, holder what it holds
	// of the made workspaces, and level the sub-agent calls its runs are below the
	// main agent's: what a conversation of it may hand on (loopNote).
	given  []string
	holder *extension.Holder
	level  int
	// events are the event types that wake a created peer: those of its
	// definition that its loop holds.
	events []string

	mu sync.Mutex
	// unopened is what the latest task of a conversation could not watch,
	// and why, and cursors are the conversations' own, so an event between
	// two tasks of one is read by the next; both by context ID
	// (peers_watch.go).
	unopened map[string]string
	cursors  map[string]*agentturn.MemoryCursors
	// tools are the peer's conversations, by label: one tools/a2a tool
	// each, bound to the conversation's context ID once it is known;
	// contexts are those IDs.
	tools    map[string]agenttool.Tool
	contexts map[string]string
	// turns hold one message at a time to a conversation, by label
	// (turn); since is when the message that holds the turn took it.
	turns map[string]chan struct{}
	since map[string]time.Time
	// flights are the conversations whose last message's task is working,
	// a task of the main agent's, by label;
	// flown, by label, is closed when the conversation gets one, which
	// wakes a send waiting for the turn.
	flights map[string]*flight
	flown   map[string]chan struct{}

	// used is when a message last went to the peer (touch), which peers
	// orders by. Guarded by the peer set's mu.
	used time.Time

	// def is the definition the peer was built from.
	def Definition
	// stop ends every run of the peer when it is closed (peer_close); endRuns
	// cancels it.
	stop    context.Context
	endRuns context.CancelFunc
}

// touch notes that a message goes to p now. The caller holds c.mu.
func (c *peerSet) touch(p *peer) { p.used = time.Now() }

// newPeer is a peer of the session with no conversation, for
// establishing to fill.
func (c *peerSet) newPeer(name string) *peer {
	stop, end := context.WithCancel(context.Background())
	return &peer{c: c, name: name, holder: &extension.Holder{},
		unopened: map[string]string{}, cursors: map[string]*agentturn.MemoryCursors{},
		tools: map[string]agenttool.Tool{}, contexts: map[string]string{},
		turns: map[string]chan struct{}{}, since: map[string]time.Time{},
		flights: map[string]*flight{}, flown: map[string]chan struct{}{},
		stop: stop, endRuns: end}
}

// tools are the peer tools over the session env is. open says a
// message may reach an agent served elsewhere, whose answer may say
// anything (extension.Run.OpenWorld): some peer is configured. Each
// call is the set of the loop it is made in (hub.of).
func (c *hub) tools(open bool) ([]agenttool.Tool, error) {
	createSchema, err := agenttool.SchemaFor[createArgs]()
	if err != nil {
		return nil, err
	}
	sendSchema, err := agenttool.SchemaFor[sendArgs]()
	if err != nil {
		return nil, err
	}
	listSchema, err := agenttool.SchemaFor[listArgs]()
	if err != nil {
		return nil, err
	}
	closeSchema, err := agenttool.SchemaFor[closeArgs]()
	if err != nil {
		return nil, err
	}
	// What peer_create says of events is in a session that takes some.
	createParams, createEvents := withModelDesc(createSchema, c.sub.ModelDescription(c.env)), ""
	if len(c.env.EventTypes()) == 0 {
		createParams = withoutProperty(createParams, "events")
	} else {
		createEvents = " A peer given events is woken by them, as the main agent is. The watching peers together are woken about " + strconv.Itoa(maxWatchRuns) + " times for each time the person writes, and then stop watching; " + ListTool + " lists the types you may give."
	}
	var out []agenttool.Tool
	// peer_create is offered as its guide is (Options.creates). Without
	// it, peer_send and peers stay for the configured peers.
	if c.creates {
		out = append(out, agenttool.NewFunc(CreateTool,
			"Establish a peer: an agent of its own that you converse with through "+SendTool+", which keeps each conversation between your messages. "+
				"It runs nothing until you send it a message, and an idle one costs nothing. A peer lasts for this session. "+
				"A "+SendTool+" to its default conversation may follow in the same response: the two run in that order. "+
				"A peer carries out a piece of work in this project, a change or an investigation: it reads, writes and edits files and runs commands under the same policy, "+
				"then reports what it did or found. It sees only what you send it, so brief it completely. "+
				"Its tools, unless you name others in tools: "+strings.Join(toolNames(c.env.Tools()), ", ")+". "+
				"That is your own default set: a peer that creates one hands on those of them it holds, and only an agent that holds "+CreateTool+", "+SendTool+" and "+ListTool+" can give those three. "+
				"For a question or an investigation that should change nothing, give it only the tools that look: tools: "+quotedNames(toolNames(c.env.ReadOnlyTools()))+". Its bash can still write where commands run unasked, as in a box, so tell it to change nothing. "+
				"Several peers may work at once; give them separate files. Review what a peer reports before relying on it. "+
				"Name peers you created in peers, and the new one may talk to a peer like each, of its own."+createEvents,
			// The model argument lists the session's entries, which a
			// struct tag cannot.
			createParams, c.createCall,
			// The state a send to the peer's default conversation names
			// (conversationOf), so a create and that send written in one
			// response run in that order.
			agenttool.WithCallResource(createResource),
			// A model the user did not choose is asked about (ModelCall,
			// peers_rules.go).
			agenttool.WithFacts(c.createFacts)))
	}
	if c.creates {
		out = append(out, agenttool.NewFunc(CloseTool, closeDescription, closeSchema, c.closeCall,
			// Closing a peer touches the peer's conversations, in order with a message to it.
			agenttool.WithCallResource(closeResource),
			// What closing claims, and drop_work too (peers_close.go).
			agenttool.WithFacts(c.closeFacts)))
	}
	// Only a session with a configured agent has agent_send to name.
	notPeers := ""
	if open {
		notPeers = "An agent the user configured is not a peer: " + AgentSendTool + " sends to it. "
	}
	return append(out,
		agenttool.NewFunc(SendTool,
			"Send a message to a peer: one you created or were given ("+ListTool+" lists them). "+
				notPeers+
				"The call returns once the peer has the message; what it says comes back by itself, its answer as the call's late result. "+
				"Messages of one conversation are seen in order by the peer; it sees nothing else of yours, so a message to a new conversation holds its whole brief. "+
				"Review a peer's report before relying on it. Peers created for separate work run at once when you write their messages in one response. "+
				"When an agent sent you the message you are working on, the peer "+SenderPeer+" is that agent: what you send it reaches it while you go on.",
			sendSchema, c.sendCall,
			// Two messages to one conversation in one response are
			// delivered in the order the model wrote them: the executor
			// chains a batch's calls by this name (agenttool's
			// CallResource), and messages to other peers and
			// conversations run alongside. The turn in send still
			// guards a conversation across batches.
			agenttool.WithCallResource(conversationOf),
			// What a message claims to the policy is the peer's to say
			// (peers_configured.go).
			agenttool.WithFacts(c.factsCall),
			agenttool.WithTaskResumer(c.resumeCall),
			agenttool.WithAnnotations(agenttool.Annotations{OpenWorld: open})),
		agenttool.NewFunc(ListTool,
			"List the peers you can send a message to with "+SendTool+": the ones you created or were given, "+
				"each with what it is for, where it runs and its conversations.",
			listSchema, c.listCall),
	), nil
}

// create is peer_create: it builds the peer's configuration, serves it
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
			return agenttool.Result{}, fmt.Errorf("events: %q: you hold no event type, so a peer of yours is given none", n)
		case !slices.Contains(held, n):
			return agenttool.Result{}, fmt.Errorf("events: %q is not an event type you hold; you hold %s", n, strings.Join(held, ", "))
		}
		events = append(events, n)
	}
	kit := c.env.Kit()
	if kit == nil {
		return agenttool.Result{}, errors.New("the session is not built")
	}
	if err := c.ended(); err != nil {
		return agenttool.Result{}, err
	}
	// The name and the limit are checked before the tools are resolved, so
	// that a call they refuse starts nothing, and again after: a tool may
	// be of a server that has to be started, which takes a while, and the
	// loop's other peer calls wait on c.mu. refused is called with it held.
	refused := func() error {
		if err := c.restore(ctx, kit); err != nil {
			return err
		}
		if _, given := c.handed[a.Name]; given {
			return fmt.Errorf("the name %s is a peer you were given; send to it with %s, or choose another name", a.Name, SendTool)
		}
		if c.reserved[a.Name] {
			return fmt.Errorf("the name %s is a peer the user configured; send to it with %s, or choose another name", a.Name, AgentSendTool)
		}
		if c.closingNames[a.Name] {
			return fmt.Errorf("the peer %s is being closed; create a peer of that name once it is", a.Name)
		}
		d, recorded := c.defs[a.Name]
		if why := d.gone(); why != "" {
			return fmt.Errorf("the peer %s on the record is not available: %s. Close it with %s first", a.Name, why, CloseTool)
		}
		if recorded || c.peers[a.Name] != nil {
			return fmt.Errorf("a peer named %s exists; send to it with %s, or choose another name", a.Name, SendTool)
		}
		most, whose := maxCreated, "this session"
		if strings.HasPrefix(c.key, callerPrefix) {
			most, whose = maxCallerCreated, "this conversation"
		}
		if n := c.created(); n >= most {
			return fmt.Errorf("%s has created %d peers, the most it may; send to one of them with %s", whose, n, SendTool)
		}
		return nil
	}
	c.mu.Lock()
	var handed []Definition
	if err = refused(); err == nil {
		handed, err = c.originals(ctx, kit, a.Name, a.Peers)
	}
	c.mu.Unlock()
	if err != nil {
		return agenttool.Result{}, err
	}
	if a.Workspace != "" && a.Workdir != "" {
		return agenttool.Result{}, errors.New("workdir is a directory of your own workspace, where a peer given workspace does not work: leave one of them out")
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
	cfg, err := c.configOf(ctx, def)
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
	p, err := c.serveDefined(ctx, kit, def, cfg)
	if err != nil {
		return agenttool.Result{}, err
	}
	// The definition goes on the creating conversation's record before
	// the peer can be sent to, so a peer that answers is one a resume
	// finds. A session that records nothing has the peer for this
	// process alone.
	def.ResolvedModel = p.cfg.ModelName
	if rec, _ := c.where(ctx); rec != nil {
		if _, err := rec.Annotate(context.WithoutCancel(ctx), PeerNS, def); err != nil {
			return agenttool.Result{}, fmt.Errorf("recording the peer %s: %w", a.Name, err)
		}
	}
	if def.Workspace != "" {
		who := a.Name
		if c.key != "" {
			who = "a peer of a peer"
		}
		c.env.Workspaces().Occupy(def.Workspace, who, p.atWork)
	}
	c.peers[a.Name] = p
	c.touch(p)
	delete(c.lost, a.Name)
	delete(c.failed, a.Name)
	out := fmt.Sprintf("Created the peer %s on %s with the tools %s. It also has %s, %s and %s for its own background work. It has run nothing: send it a message with %s.",
		a.Name, p.cfg.ModelName, strings.Join(p.given, ", "), taskguide.ListTool, taskguide.OutputTool, taskguide.CancelTool, SendTool)
	if len(p.events) > 0 {
		out += fmt.Sprintf(" It will watch %s from the first message you send it, and what it answers to an event reaches you as a report.", strings.Join(p.events, ", "))
	}
	if len(def.Handed) > 0 {
		out += " It was given the peers " + handedNames(def.Handed) + "."
	}
	return text(out), nil
}

// restore reads, once a process, the definitions the path to the main
// session's leaf holds: the session as the store has it now, read at
// the first peer_create or peer_send, since the kit is not built when
// the extension's tools are. A definition on a branch the session left
// is not on the path, and is not kept. The last definition of a name is
// the one in force. It builds no peer: each is built when it is first
// sent to (ensure), so a session with many created peers costs what the
// ones it uses cost. The caller holds c.mu.
func (c *peerSet) restore(ctx context.Context, kit *agentkit.Kit) error {
	if c.restored {
		return nil
	}
	if c.peers == nil {
		c.peers = map[string]*peer{}
	}
	rec, sid := c.where(ctx)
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
		return fmt.Errorf("reading the session's created peers: %w", err)
	}
	var order []string
	defs := map[string]Definition{}
	// The conversations on the path are gathered beside the definitions
	// (remember): the contexts a peer assigned, and the subsessions of
	// the ones chosen here.
	var found []Conversation
	var spawned []string
	for _, e := range sess.Path(sess.Leaf()) {
		if l, ok := e.(*agentsession.LinkEntry); ok && l.Rel == agentsession.RelSubsession && l.SpawnID != "" {
			spawned = append(spawned, l.SpawnID)
			continue
		}
		ce, ok := e.(*agentsession.CustomEntry)
		if !ok {
			continue
		}
		if ce.NS == ConversationNS {
			var k Conversation
			if json.Unmarshal(ce.Data, &k) == nil {
				found = append(found, k)
			}
			continue
		}
		if ce.NS != PeerNS {
			continue
		}
		var d Definition
		if json.Unmarshal(ce.Data, &d) != nil || !peerName.MatchString(d.Name) {
			continue
		}
		if d.Closed {
			if c.closed == nil {
				c.closed = map[string]int{}
			}
			c.closed[d.Name]++
		}
		if _, seen := defs[d.Name]; !seen {
			order = append(order, d.Name)
		}
		defs[d.Name] = d
	}
	for i, name := range order {
		if _, ok := c.peers[name]; ok || c.reserved[name] {
			continue
		}
		d := defs[name]
		if d.Closed {
			continue
		}
		// A peer created before the catalogue may name a role, which a
		// call may no longer: it goes on with the model the role
		// resolved to then.
		if slices.Contains(roles, d.Model) && d.ResolvedModel != "" {
			d.Model = d.ResolvedModel
		}
		if c.defs == nil {
			c.defs, c.defOrder = map[string]Definition{}, map[string]int{}
		}
		c.defs[name], c.defOrder[name] = d, i
	}
	c.spawned = spawned
	c.remember(found, spawned)
	c.restored = true
	return nil
}

// ensure is the created peer name: the one built, or the one its
// definition on the record builds now, and why not when it cannot be
// (a tool it was given is gone, its model is no longer one of the
// session's): that is kept in lost, as a peer that cannot be connected
// is. A peer the loop was given (handed) is built here too. nil and "" for
// no peer of the name. The caller holds c.mu.
func (c *peerSet) ensure(ctx context.Context, kit *agentkit.Kit, name string) (*peer, string) {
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
		return nil, fmt.Sprintf("the peer %s is not run: %s", name, d.why)
	}
	if why := d.gone(); !d.given && why != "" {
		return nil, fmt.Sprintf("the peer %s is not run: %s. Its conversations are kept; to make another peer of the name, close this one with %s first", name, why, CloseTool)
	}
	// With sub-agents off, one recorded is not run: its definition is
	// kept, for peers to list.
	if off := c.off(); off != "" {
		return nil, fmt.Sprintf("the peer %s is not run: %s", name, off)
	}
	var p *peer
	var err error
	if d.given {
		p, err = c.instance(ctx, kit, d)
	} else {
		delete(c.defs, name)
		// Its tools are the names the record gave it, resolved again.
		p, err = c.establish(extension.Restoring(ctx), kit, d)
	}
	if err != nil && d.given {
		// Not kept: the loop can neither close it nor make it again, so the
		// next message tries again.
		c.env.Log("peer %s: not built: %v", name, err)
		return nil, fmt.Sprintf("the peer %s could not be built: %v", name, err)
	}
	if err != nil {
		if c.lost == nil {
			c.lost = map[string]string{}
		}
		if c.failed == nil {
			c.failed = map[string]bool{}
		}
		c.failed[name] = true
		c.lost[name] = fmt.Sprintf("the peer %s could not be built again from its definition on the record: %v; its conversations are kept: create it again with %s", name, err, CreateTool)
		c.env.Log("peer %s: not built again from its definition: %v", name, err)
		return nil, c.lost[name]
	}
	if p.cfg.ModelName != d.ResolvedModel {
		c.env.Log("peer %s: created on model %s, goes on with %s", name, d.ResolvedModel, p.cfg.ModelName)
	}
	c.peers[name] = p
	c.remember(nil, c.spawned)
	return p, ""
}

// establish builds and serves the peer d defines, and runs nothing:
// restore's work for a definition on the record, and peer_create's in its
// two halves. ctx is the context of the call that makes it, which says
// whose call it is (agents.Options.PeerConfig).
func (c *peerSet) establish(ctx context.Context, kit *agentkit.Kit, d Definition) (*peer, error) {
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
	cfg, err := c.configOf(ctx, d)
	if err != nil {
		return nil, err
	}
	if lost != nil {
		cfg.Instructions += "\n\nYou no longer have " + strings.Join(lost, ", ") + ", of a workspace made before."
	}
	return c.serveDefined(ctx, kit, d, cfg)
}

// instance builds and serves the loop's own peer of d, which it was given:
// as peer_create builds one, its workspace occupied. peers says of it what
// it is for and its conversations, and not what it was established with.
func (c *peerSet) instance(ctx context.Context, kit *agentkit.Kit, d Definition) (*peer, error) {
	cfg, err := c.configOf(ctx, d)
	if err != nil {
		return nil, err
	}
	p, err := c.serveDefined(ctx, kit, d, cfg)
	if err != nil {
		return nil, err
	}
	p.where, p.detail = "yours, given to you, in this session", ""
	if d.Workspace != "" {
		c.env.Workspaces().Occupy(d.Workspace, "a peer of a peer", p.atWork)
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

// configOf is the configuration of the peer d defines. What the loop may
// give the peer is the loop's, whichever call ctx is of (holding); a
// definition naming a tool the loop does not hold is refused. Resolving a
// tool may start a server, so peer_create calls this without c.mu.
//
// A peer the loop was given has its original's grant, not the loop's, at the
// loop's level, and holds a workspace's tools as the original did. A peer
// that is given peers has the two tools that reach them, and is told of them.
func (c *peerSet) configOf(ctx context.Context, d Definition) (agentturn.Config, error) {
	var held context.Context
	if d.given {
		holder := &extension.Holder{}
		holder.Add(d.Made...)
		held = extension.WithHolder(agents.Holding(ctx, d.Tools, c.noteOf().level), holder)
	} else {
		held = c.holding(ctx)
	}
	cfg, err := c.sub.PeerConfig(held, c.env, agents.PeerSpec{
		Name: d.Name, Description: d.Description, Instructions: d.Instructions, Model: d.Model, Tools: d.Tools, Workdir: d.Workdir, Workspace: d.Workspace,
	})
	if err != nil {
		return cfg, err
	}
	// Every peer is told of the peer sender.
	cfg.Instructions += senderNote
	if len(d.Handed) == 0 {
		return cfg, nil
	}
	for _, n := range []string{SendTool, ListTool} {
		if slices.Contains(toolNames(cfg.Tools), n) {
			continue
		}
		t, ok := c.env.Tool(n)
		if !ok {
			return cfg, fmt.Errorf("peers: the session has no %s for the new peer to reach them with", n)
		}
		cfg.Tools = append(slices.Clip(cfg.Tools), t)
	}
	cfg.Instructions += handedNote(d.Handed)
	return cfg, nil
}

// serveDefined serves cfg, the configuration of the peer d defines
// (configOf).
func (c *peerSet) serveDefined(ctx context.Context, kit *agentkit.Kit, d Definition, cfg agentturn.Config) (*peer, error) {
	// The tools the peer is given, before what serving adds of its own.
	given := toolNames(cfg.ResolveTools(ctx))
	holder := c.noteOf().holder.Under()
	for _, n := range given {
		if _, made := c.env.Workspaces().Tool(n); made {
			holder.Add(n)
		}
	}
	holder.Session = slices.ContainsFunc(c.env.Tools(), func(t agenttool.Tool) bool { return slices.Contains(given, t.Name()) })
	p, err := c.serve(ctx, kit, d, cfg, given, holder)
	if err != nil {
		return nil, err
	}
	p.def = d
	p.given, p.holder, p.level = given, holder, 1
	held := c.eventTypes()
	p.events = slices.DeleteFunc(slices.Clone(d.Events), func(n string) bool { return !slices.Contains(held, n) })
	if nestedKey(c.key) {
		p.level = c.noteOf().level + 1
	}
	var names []string
	for _, t := range p.cfg.ResolveTools(ctx) {
		names = append(names, t.Name())
	}
	p.description = d.Description
	p.detail = fmt.Sprintf("model %s; tools %s", p.cfg.ModelName, strings.Join(names, ", "))
	if d.Workdir != "" {
		p.detail += "; working directory " + d.Workdir
	}
	return p, nil
}

// serve is the engine below a peer's name: it serves cfg, the peer's
// configuration, behind front/a2a and joins tools/a2a to it in memory.
// given are the names of the peer's tools, and holder what it holds of made workspaces.
func (c *peerSet) serve(ctx context.Context, kit *agentkit.Kit, d Definition, cfg agentturn.Config, given []string, holder *extension.Holder) (*peer, error) {
	var err error
	// The kit's parts after the peer's own prompt: the memory block and
	// the AGENTS.md chain, rendered for each request and recorded as
	// parts.
	if cfg, err = kit.ChildConfig(cfg, agentkit.PartMemory, agentsmd.PartID); err != nil {
		return nil, err
	}
	// The served run has nothing of the caller's context, so what a
	// run finds there is put in its configuration: where a tool's records
	// go (the recorder writes each in the session of the run on the
	// context, the conversation's).
	//
	// A call the peer's policy asks about is not put to anyone from
	// here: it is escalated to the caller over A2A, as a remote peer
	// escalates one (front/a2a's WithEscalation), and tools/a2a's
	// WithAskCaller puts it to the elicitor of the peer_send call. That
	// is the path a served dax takes under --a2a-escalate, shared, and
	// the question names the peer and the call. The ToolElicitor is for
	// a permission a call of the peer's puts up itself (a peer_send of its
	// own, which relays the asks of the peers it created), which goes to
	// the call that sent it its message (peers_loops.go, asking).
	//
	// The peer has tasks of its own, as the session's agent has them: a
	// call of the peer's may leave work running, front/a2a holds the A2A
	// task for it (hold), and its end is framed for the peer's model as
	// the session's are. RedeliverLate stays nil: the recorder's
	// Redeliver writes into the ROOT session whatever context it is
	// given, and the one late result it would queue for a peer (a task
	// ended without a run) is never produced here, since front/a2a keeps
	// an aborted run's tasks and closes them with the A2A task.
	main := kit.Config()
	cfg.ToolRecorder, cfg.ToolElicitor, cfg.RedeliverLate = main.ToolRecorder, c.asking, nil
	cfg.Tasks, cfg.FrameLateResult = main.Tasks, main.FrameLateResult
	// A permission a held task of the peer's asks is asked as one a call
	// of its puts up is.
	cfg.AskTaskQuestions = main.Tasks
	// With tasks of its own come the tools that list, read and cancel
	// them, and what else runs of the tools it holds (peers_own.go).
	cfg = withMade(withOwnTasks(cfg, c.env, given), c.env, holder)
	// A peer the peer sends to may answer again while its own task is
	// held: that report arrives as an event on the call's inbox, and
	// wakes this peer as one wakes the main agent.
	cfg.Events, cfg.FrameEvent = main.Events, main.FrameEvent
	// A late output or an event of the peer's own is offered in its
	// frame, and the presentation the adapter reports is handed back by
	// the recorder of the conversation the request is for: the kit's
	// hook finds it on the run's context (kit.StartChild put it there),
	// as it does the session's own.
	cfg.PresentRequest = main.PresentRequest
	// The consent is from the verdicts of the peer's own calls
	// (Env.ChildPolicy), not the main agent's observer.
	cfg.Consent = peerConsent(c.env.ChildConsent())
	p := c.newPeer(d.Name)
	p.cfg = cfg
	// Served in this process: the session chooses each conversation's
	// context ID, which is its subsession's spawn ID (SpawnID); the
	// session says who decided an approval (WithSendBy), which a served
	// side that does not take it would refuse; and the peer and its
	// tasks end with the session (outlives stays false).
	p.where = "created, in this session"
	p.gen = d.Generation
	p.choose = func(label string) string { return SpawnIDGen(d.Name, d.Generation, label) }
	p.opts = []a2atool.Option{a2atool.WithSendBy()}
	p.exec = fronta2a.New(cfg, fronta2a.WithRecorderFor(p.record),
		// A message to a conversation whose task is working is delivered
		// into the task (send's steer), as dax serve's would be.
		fronta2a.WithDeliverWhileBusy(),
		// A task stays open while the peer watches (peers_watch.go).
		fronta2a.WithHoldForWatches(),
		// A conversation is read from its child session when nothing in
		// memory holds it, which is the case after a resume.
		fronta2a.WithConversationStore(&recordedConversations{MemoryStore: &fronta2a.MemoryStore{}, c: c}),
		// Escalation needs a principal for each request. The handler is
		// reachable from this process alone, through the client below,
		// so every request is the session's: no scheme, no token.
		fronta2a.WithAuthenticator(fronta2a.Authenticator{Principal: func(*http.Request) (string, error) { return sessionPrincipal, nil }}),
		// The session is the one caller, and its approvals come from
		// agentturn.Ask on this side: it may say who decided, so a
		// person's answer is recorded as a person's (step 5b, part E).
		fronta2a.WithChosenBy(func(_ context.Context, principal string) bool { return principal == sessionPrincipal }),
		fronta2a.WithEscalation())
	card := a2atool.InProcessCard(fronta2a.AgentCard(ctx, cfg, "", ""))
	card.Name = d.Name
	p.card, p.remote = card, Remote{Name: d.Name, URL: card.URL}
	p.client, err = a2aclient.NewFromCard(context.WithoutCancel(ctx), card,
		a2aclient.WithDefaultsDisabled(),
		a2atool.WithInProcessHTTP(a2atool.InProcessJSONRPC(p.exec.RequestHandler())),
		a2aclient.WithInterceptors(a2atool.ObserveEndpoint()))
	if err != nil {
		return nil, fmt.Errorf("serving %s: %w", d.Name, err)
	}
	return p, nil
}

// peerConsent is the consent a created peer's agent decides its calls'
// events by: the session's for a sub-agent's calls (consent,
// Env.ChildConsent), for the peer tools' calls alone, so
// a report of a peer it sends to may wake it and no other tool's event
// may. consent is asked of every call, since it forgets what it kept of
// one only when asked. nil for a session with none.
func peerConsent(consent func(context.Context, agentturn.ConsentCall) string) func(context.Context, agentturn.ConsentCall) string {
	if consent == nil {
		return nil
	}
	return func(ctx context.Context, call agentturn.ConsentCall) string {
		c := consent(ctx, call)
		if !slices.Contains(peerTools(), call.Tool) {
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
	c *peerSet

	mu   sync.Mutex
	read map[string]bool
}

// Load is the conversation in memory, else the one on the record.
func (s *recordedConversations) Load(ctx context.Context, contextID string) (agentturn.Transcript, error) {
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
	t, err = s.recorded(ctx, contextID)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.read == nil {
		s.read = map[string]bool{}
	}
	s.read[contextID] = true
	s.mu.Unlock()
	if len(t) == 0 {
		return nil, nil
	}
	if err := s.MemoryStore.Save(ctx, contextID, t); err != nil {
		return nil, err
	}
	return t, nil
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
	if t, err := s.Load(ctx, id); err != nil || len(t) == 0 {
		return "", false, err
	}
	owner, err = s.MemoryStore.Claim(ctx, key, sessionPrincipal)
	return owner, err == nil, err
}

// recorded is the transcript at the leaf of the child session of the
// conversation contextID, which is its spawn ID: nil when the session
// records nothing, the main session's path holds no link of that spawn
// ID (a conversation of a branch the session left), or the child has no
// session yet.
func (s *recordedConversations) recorded(ctx context.Context, contextID string) (agentturn.Transcript, error) {
	rec, sid := s.c.where(ctx)
	if rec == nil {
		return nil, nil
	}
	ctx = context.WithoutCancel(ctx)
	main, err := rec.Store().Open(ctx, sid)
	if errors.Is(err, agentsession.ErrNoSession) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	linked := false
	for _, e := range main.Path(main.Leaf()) {
		if l, ok := e.(*agentsession.LinkEntry); ok && l.Rel == agentsession.RelSubsession && l.SpawnID == contextID && l.Cancel == "" && l.URL == "" {
			linked = true
		}
	}
	if !linked {
		return nil, nil
	}
	child, err := rec.Store().Open(ctx, agentsession.SpawnedSessionID(sid, contextID))
	if errors.Is(err, agentsession.ErrNoSession) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	items, err := session.Transcript(child, rec.ReadOptions()...)
	if err != nil {
		return nil, fmt.Errorf("the conversation %s on the record: %w", contextID, err)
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
	return slices.DeleteFunc(items, func(item openresponses.Item) bool {
		c, ok := item.(*openresponses.FunctionCall)
		return ok && !answered[c.CallID]
	}), nil
}

// send is peer_send: the message goes to the peer's conversation as an
// A2A message in the conversation's context, through tools/a2a. It is
// the one way a message reaches a peer, however the peer came to be.
func (c *peerSet) send(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	// The call's claim read the peer's name from these arguments
	// (facts): a key it refused is refused again here.
	if _, err := peerArg(call.Args); err != nil {
		return agenttool.Result{}, err
	}
	a, err := agenttool.Decode[sendArgs](call.Args)
	if err != nil {
		return agenttool.Result{}, err
	}
	// Whoever sent this agent its message is no peer of the loop's: it is
	// sent to before one is looked up, and by every loop.
	if a.Peer == SenderPeer {
		return tellSender(ctx, a)
	}
	if c.senderOnly() {
		return agenttool.Result{}, fmt.Errorf("you may send to the peer %s alone: you were not given %s for any other", SenderPeer, SendTool)
	}
	label := a.Conversation
	if label == "" {
		label = DefaultConversation
	}
	if !peerName.MatchString(label) {
		return agenttool.Result{}, fmt.Errorf("conversation %q: want lowercase letters, digits and hyphens, a letter first, at most 32", a.Conversation)
	}
	kit := c.env.Kit()
	if kit == nil {
		return agenttool.Result{}, errors.New("the session is not built")
	}
	c.mu.Lock()
	if err := c.restore(ctx, kit); err != nil {
		c.mu.Unlock()
		return agenttool.Result{}, err
	}
	p, why := c.ensure(ctx, kit, a.Peer)
	names := make([]string, 0, len(c.peers)+len(c.defs))
	for n := range c.peers {
		names = append(names, n)
	}
	for n := range c.defs {
		names = append(names, n)
	}
	for n := range c.handed {
		if c.peers[n] == nil {
			names = append(names, n)
		}
	}
	being := p == nil && c.closingNames[a.Peer]
	if _, ok := c.configured(a.Peer); ok {
		why = fmt.Sprintf("%s is an agent the user configured, which %s does not reach: send to it with %s", a.Peer, SendTool, AgentSendTool)
	}
	if p != nil {
		c.touch(p)
	}
	c.mu.Unlock()
	if p == nil {
		sort.Strings(names)
		switch {
		case being:
			return agenttool.Result{}, fmt.Errorf("the peer %s is being closed (%s); it takes no message", a.Peer, CloseTool)
		case why != "":
			return agenttool.Result{}, errors.New(why)
		case len(names) == 0 && !c.creates:
			return agenttool.Result{}, fmt.Errorf("no peer named %q: there is none", a.Peer)
		case len(names) == 0:
			return agenttool.Result{}, fmt.Errorf("no peer named %q: there is none; create one with %s", a.Peer, CreateTool)
		}
		return agenttool.Result{}, fmt.Errorf("no peer named %q: the peers are %s", a.Peer, strings.Join(names, ", "))
	}
	if p.closing.Load() {
		return agenttool.Result{}, p.errClosing()
	}
	inner, err := json.Marshal(a2atool.Args{Input: a.Input})
	if err != nil {
		return agenttool.Result{}, err
	}
	call.Args = inner
	files, err := c.readFiles(ctx, a.Files)
	if err != nil {
		return agenttool.Result{}, err
	}
	// The context the message is sent on, with its files and no others.
	// What the peer's run and its questions go by (startedBy) is ctx,
	// without them.
	with := a2atool.ContextWithFiles(ctx, files...)
	// One message at a time to a conversation: a response's calls run
	// at once (agentturn's ExecParallel, the default), and front/a2a
	// refuses a message to a conversation with a task in flight
	// (ErrConversationBusy), so a second message waits here for the
	// first's call to return.
	//
	// The turn is held for as long as the conversation's task is
	// working, which is past the call's return (the call hands the main
	// agent the task). A message that finds such a task is delivered into
	// it and does not wait, but for one that was just ending (over): the
	// message is the next one's.
	var over *flight
	for {
		if err := c.ended(); err != nil {
			return agenttool.Result{}, err
		}
		if p.closing.Load() {
			return agenttool.Result{}, p.errClosing()
		}
		if f := p.flying(label); f != nil && f != over {
			res, err := p.steer(with, label, f, a.Input)
			if !f.refused(ctx, err) {
				return res, err
			}
			over = f
		}
		done, flown, err := p.turn(ctx, label)
		if err != nil {
			return agenttool.Result{}, err
		}
		if flown {
			continue
		}
		// Looked at with the turn held, which a close of the workspace sees.
		if why := p.workspaceGone(); why != "" {
			done()
			return agenttool.Result{}, fmt.Errorf("the peer %s takes no message: %s", p.name, why)
		}
		// The call's context is kept until the message is answered and no
		// task of the conversation is left, which is when the turn is given
		// back.
		rest, turnDone := p.startedBy(ctx, label), done
		done = func() {
			rest()
			turnDone()
		}
		// Every message counts, from before it is sent.
		if err := c.room(); err != nil {
			done()
			return agenttool.Result{}, err
		}
		res, err := p.conversation(label).Execute(context.WithValue(with, sentKey{}, time.Now()), call)
		if res.Task == nil {
			c.unsent()
		} else {
			handedText(&res, p.name, label)
		}
		if err != nil && p.closing.Load() {
			// peer_close cut the run this message was being answered in.
			done()
			return agenttool.Result{}, fmt.Errorf("the peer %s was closed (%s) while it was answering this message, which it did not finish; it keeps nothing of it", p.name, CloseTool)
		}
		if !p.learn(ctx, label, res, err) && err == nil {
			// The peer answered in no context, so there is nothing to
			// send the next message in.
			appendText(&res, fmt.Sprintf("[%s answered without naming a conversation, so it keeps nothing of this message: the next message to its conversation %s starts anew.]", p.name, label))
		}
		if why := p.unwatched(label); why != "" && err == nil {
			appendText(&res, why)
		}
		if err != nil || res.Task == nil {
			done()
			return res, c.withLeft(ctx, p.name, err)
		}
		info, _ := res.Details.(a2atool.TaskInfo)
		m := c.mirror(ctx, p, label, res.Task, true)
		p.fly(label, &flight{task: res.Task, info: info})
		// Whose task it is, for a resumed session (resume).
		c.noteTask(ctx, PeerTask{Task: res.Task.ID(), Peer: p.name, Conversation: label})
		if p.closing.Load() {
			// peer_close, begun while the message was being sent, did not see
			// its task.
			_ = res.Task.Cancel(ctx)
		}
		go func() {
			<-res.Task.Done()
			p.land(label)
			c.forget(m)
			p.landed(label, res.Task)
			done()
		}()
		return res, nil
	}
}

// steer delivers input into the task f of the conversation label, which
// is working: an A2A message naming the task, which the peer's run
// takes before its next model request, or its held task wakes for. The
// answer comes by itself: as a report on the call's inbox where the task
// goes on (a2atool.ArtifactEvent), else with the task's, as the late result
// of the call that started it.
func (p *peer) steer(ctx context.Context, label string, f *flight, input string) (agenttool.Result, error) {
	task, err := a2atool.Steer(ctx, p.client, f.info, a2a.TextPart{Text: input})
	if err != nil {
		return agenttool.Result{}, fmt.Errorf("delivering to the working conversation %s of %s: %w", label, p.name, err)
	}
	// The task's ID and state are the remote agent's text: cut and quoted.
	return text(fmt.Sprintf("[delivered to agent %q, which is still working on its task %q (%q) in the conversation %s. It reads the message before it goes on; its answer arrives by itself, as a report if its work goes on after it and else as the late result of the call that started the task.]",
		p.name, foreign.Cut(string(task.ID), foreign.IDBytes), foreign.Cut(string(task.Status.State), foreign.IDBytes), label)), nil
}

// flying is the conversation's task in flight, or nil.
func (p *peer) flying(label string) *flight {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.flights[label]
}

// fly notes the conversation's task in flight and wakes the sends
// waiting for its turn.
func (p *peer) fly(label string, f *flight) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.flights[label] = f
	if ch := p.flown[label]; ch != nil {
		close(ch)
		delete(p.flown, label)
	}
}

// land forgets the conversation's task in flight: it ended.
func (p *peer) land(label string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.flights, label)
}

// errClosing is what a message to a peer that is being closed gets.
func (p *peer) errClosing() error {
	return fmt.Errorf("the peer %s is being closed (%s); it takes no message", p.name, CloseTool)
}

// turn waits for the conversation label to have no message of this
// session's in flight and takes it; the func it returns gives it back.
// The messages of one response are taken in the order their calls get
// here, which the response's order does not decide. A wait that ctx
// ends returns ctx's cause.
//
// flown reports, with no turn taken, that the conversation got a task
// in flight while this waited: the message is then one to deliver into
// it.
func (p *peer) turn(ctx context.Context, label string) (done func(), flown bool, err error) {
	p.mu.Lock()
	ch := p.turns[label]
	if ch == nil {
		ch = make(chan struct{}, 1)
		p.turns[label] = ch
	}
	wake := p.flown[label]
	if wake == nil {
		wake = make(chan struct{})
		p.flown[label] = wake
	}
	p.mu.Unlock()
	select {
	case ch <- struct{}{}:
		p.mu.Lock()
		if p.closing.Load() {
			// peer_close began after this send looked: its busy check is made under
			// this lock, so either it saw the turn taken or this sees it closing.
			p.mu.Unlock()
			<-ch
			return nil, false, p.errClosing()
		}
		p.since[label] = time.Now()
		p.mu.Unlock()
		return func() {
			p.mu.Lock()
			delete(p.since, label)
			p.mu.Unlock()
			<-ch
		}, false, nil
	case <-wake:
		return nil, true, nil
	case <-ctx.Done():
		return nil, false, fmt.Errorf("waiting for the conversation %s of %s: %w", label, p.name, context.Cause(ctx))
	}
}

// conversation is the tool of the peer's conversation label: tools/a2a
// over the peer's client, every call in the conversation's context once
// that is known. The context is the one the peer's establishing chooses
// (choose), else the one the peer's answer named (learn); until then a
// message names none, and the peer assigns one.
func (p *peer) conversation(label string) agenttool.Tool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if t := p.tools[label]; t != nil {
		return t
	}
	if p.contexts[label] == "" && p.choose != nil {
		p.contexts[label] = p.choose(label)
	}
	t := p.build(SendTool, label)
	p.tools[label] = t
	return t
}

// createdPeerAskRounds is how many rounds of permissions one message to a
// created peer may take, in place of tools/a2a's DefaultInputRounds. A
// created peer is this session's own agent under this session's policy, and
// each of its asked calls is one round the person answers: a peer that edits
// several files, or waits on a check, passes eight, and the round refused ends
// its turn with the work half done and a result it waited for unread. The
// bound stays, so a peer cannot ask without end.
// A configured peer, an agent elsewhere, keeps the default.
const createdPeerAskRounds = 256

// build is a tools/a2a tool over the peer's client, named name, for the
// conversation label, in the context the session chose.
//
// A question the peer ends its turn on is the task's result, and the next
// message of the conversation is the reply, on that task (tools/a2a). A
// permission is not: a call the peer's policy escalates (front/a2a's
// escalated calls) is put to the person as the call it is, naming the peer,
// and answered on the same task with an approval and its note
// (WithAskCaller), through the task once the call has handed it back, as
// WithHandBack has it.
func (p *peer) build(name, label string) agenttool.Tool {
	opts := []a2atool.Option{
		a2atool.WithName(name),
		a2atool.WithAskCaller(),
		a2atool.WithHandBack(),
	}
	// A task found again that the record names no conversation of (resumeAny)
	// ends in the library's words.
	if label != "" {
		opts = append(opts, p.endOf(label))
	}
	// A peer that outlives the session is a server elsewhere, whose reports
	// are capped a call.
	t := exchanged{capsReports: p.outlives}
	if !p.outlives {
		opts = append(opts, a2atool.WithInputRounds(createdPeerAskRounds))
		if id := p.contexts[label]; id != "" {
			opts = append(opts, a2atool.WithContextID(id))
		}
	}
	t.Tool = a2atool.New(p.client, p.card, append(opts, p.opts...)...)
	return t
}

// closeTools closes the peer's conversations' tools, which cancels every
// task one of them left waiting on a question.
func (p *peer) closeTools() {
	p.mu.Lock()
	tools := slices.Collect(maps.Values(p.tools))
	p.mu.Unlock()
	for _, t := range tools {
		if c, ok := t.(io.Closer); ok {
			_ = c.Close()
		}
	}
}

// The executor's RecorderFor, peer.record, is in peers_end.go.

// text is a result of one text.
func text(s string) agenttool.Result {
	return agenttool.Result{Output: openresponses.FunctionCallOutputData{Text: s}}
}

// peerTools are the tools dax-a2a offers.
func peerTools() []string { return []string{CreateTool, SendTool, ListTool} }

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

// createResource names the state a peer_create call touches: the
// default conversation of the peer it creates, which is what a
// peer_send naming no conversation touches (conversationOf). A model
// may write the two in one response, in that order.
func createResource(args json.RawMessage) string {
	var a createArgs
	if json.Unmarshal(args, &a) != nil || !peerName.MatchString(a.Name) {
		return ""
	}
	return "peer:" + a.Name + ":" + DefaultConversation
}

// conversationOf names the conversation a peer_send call is part of, as
// the shared state the call touches, or nothing for arguments that
// name no peer, which the call then refuses.
func conversationOf(args json.RawMessage) string {
	var a sendArgs
	if json.Unmarshal(args, &a) != nil || a.Peer == "" {
		return ""
	}
	label := a.Conversation
	if label == "" {
		label = DefaultConversation
	}
	return "peer:" + a.Peer + ":" + label
}

// closeResource names the state a peer_close call touches: the peer's default
// conversation, so a close written after a message to it in one response runs after it.
func closeResource(args json.RawMessage) string {
	var a closeArgs
	if json.Unmarshal(args, &a) != nil || !peerName.MatchString(a.Name) {
		return ""
	}
	return "peer:" + a.Name + ":" + DefaultConversation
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
