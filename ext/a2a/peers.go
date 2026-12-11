package a2a

// PROTOTYPE (peer-proto, step two): created peers. A created peer is an
// agent the main agent establishes during the session (peer_create) and
// then converses with (peer_send). It is served in this process by
// agentturn's front/a2a, one Executor per peer, and reached by
// tools/a2a over the SDK's JSON-RPC client and handler joined in memory
// (a2atool.WithInProcessHTTP), so the two sides share what a remote
// peer's share: nothing on the caller's context reaches the peer's run,
// and what that run needs is wired here, on the served side.
//
// Step three: a peer's definition is on the main session's record (a
// custom entry in PeerNS), the peers are rebuilt from the definitions on
// the session's path at the first peer_create or peer_send of a process
// (restore), and a conversation nothing in memory holds is read from
// its child session (recordedConversations).
//
// Not built: background work of a peer's own, a message to a working
// peer, configured remotes behind peer_send.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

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
)

// The created peers' tools.
const (
	// CreateTool establishes a peer and runs nothing.
	CreateTool = "peer_create"
	// SendTool sends a message to a created peer and returns its answer.
	SendTool = "peer_send"
)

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
	return "peer_" + peer + "_" + conversation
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
	// Model is the model argument as given: "", subagent, main or an id.
	Model string `json:"model"`
	// ResolvedModel is the model Model named when the peer was created.
	ResolvedModel string `json:"resolved_model"`
	// Tools are the tool names as given; none is a task's default set.
	Tools []string `json:"tools,omitempty"`
}

type createArgs struct {
	Name         string   `json:"name" desc:"The peer's name, which peer_send names: lowercase letters, digits and hyphens, a letter first. Unique in this session"`
	Description  string   `json:"description" desc:"What the peer is for, in a line"`
	Instructions string   `json:"instructions,omitempty" desc:"The peer's instructions, written by you: who it is and how it works. Given, they stand in place of the sub-agent preamble and prompt a task has; the project's AGENTS.md still follows them. Leave out and the peer has what a task has"`
	Model        string   `json:"model,omitempty" desc:"As task's model: subagent (default) or main"`
	Tools        []string `json:"tools,omitempty" desc:"As task's tools: the tools the peer is given, by name. Leave out for a task's default set. It gets exactly the tools you name, and each call it makes is decided by the same policy as yours"`
}

type sendArgs struct {
	Peer         string `json:"peer" desc:"The created peer's name"`
	Input        string `json:"input" desc:"The message. The peer sees it after the earlier messages of the same conversation and their answers, and nothing of your own conversation"`
	Conversation string `json:"conversation,omitempty" desc:"A label for the conversation: lowercase letters, digits and hyphens. Leave out for the peer's default conversation. The same label continues that conversation; a new label starts another, which sees nothing of the others"`
}

// created are a session's created peers.
type created struct {
	env extension.Env
	sub agents.Options

	mu    sync.Mutex
	peers map[string]*createdPeer
	// restored says the definitions on the session's path were read
	// (restore); lost are the peers among them that could not be built
	// again, by name, with why.
	restored bool
	lost     map[string]string
	// bare serves a peer with no tasks and no task tools of its own
	// (peers_unnamed.go).
	bare bool

	// ending is how the peers end with the session (peers_end.go).
	ending
}

// createdPeer is one created peer: its configuration, the executor
// serving it and the client that reaches the executor.
type createdPeer struct {
	c      *created
	name   string
	cfg    agentturn.Config
	remote Remote
	exec   *fronta2a.Executor
	client *a2aclient.Client
	// card names the peer to tools/a2a, so a question about one of its
	// calls says whose call it is (agentturn.AskedCall.Callee).
	card *a2a.AgentCard

	mu sync.Mutex
	// tools are the peer's conversations, by label: one tools/a2a tool
	// each, bound to the conversation's context ID.
	tools map[string]agenttool.Tool
	// turns hold one message at a time to a conversation, by label
	// (turn).
	turns map[string]chan struct{}
	// flights are the conversations whose last message's task is held
	// by the peer and mirrored by a task of the main agent's, by label;
	// flown, by label, is closed when the conversation gets one, which
	// wakes a send waiting for the turn.
	flights map[string]*flight
	flown   map[string]chan struct{}

	// stop, set for an unnamed peer alone (peers_unnamed.go), ends the
	// peer's runs when the task call it serves is over.
	stop context.Context
}

// flight is a conversation's task in flight after its call returned:
// the A2A task, which a later message is delivered into, and the main
// agent's task that mirrors it.
type flight struct {
	info a2atool.TaskInfo
	task agenttool.Task
}

// tools are peer_create and peer_send over the session env is.
func (c *created) tools() ([]agenttool.Tool, error) {
	createSchema, err := agenttool.SchemaFor[createArgs]()
	if err != nil {
		return nil, err
	}
	sendSchema, err := agenttool.SchemaFor[sendArgs]()
	if err != nil {
		return nil, err
	}
	return []agenttool.Tool{
		agenttool.NewFunc(CreateTool,
			"Establish a peer: an agent of its own that you converse with through "+SendTool+", which keeps each conversation between your messages. "+
				"It runs nothing until you send it a message. A peer lasts for this session.",
			createSchema, c.create),
		agenttool.NewFunc(SendTool,
			"Send a message to a peer you created with "+CreateTool+" and return its answer. "+
				"Messages of one conversation are seen in order by the peer; it sees nothing else of yours.",
			sendSchema, c.send,
			// Two messages to one conversation in one response are
			// delivered in the order the model wrote them: the executor
			// chains a batch's calls by this name (agenttool's
			// CallResource, PROTOTYPE), and messages to other peers and
			// conversations run alongside. The turn in send still
			// guards a conversation across batches.
			agenttool.WithCallResource(conversationOf)),
	}, nil
}

// create is peer_create: it builds the peer's configuration, serves it
// and runs nothing.
func (c *created) create(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	a, err := agenttool.Decode[createArgs](call.Args)
	if err != nil {
		return agenttool.Result{}, err
	}
	if !peerName.MatchString(a.Name) {
		return agenttool.Result{}, fmt.Errorf("name %q: want lowercase letters, digits and hyphens, a letter first, at most 32", a.Name)
	}
	if _, caller := c.env.Caller(ctx); caller {
		return agenttool.Result{}, errors.New("a peer is created by the session's own conversation, not an A2A caller's")
	}
	kit := c.env.Kit()
	if kit == nil {
		return agenttool.Result{}, errors.New("the session is not built")
	}
	if err := c.ended(); err != nil {
		return agenttool.Result{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.restore(ctx, kit); err != nil {
		return agenttool.Result{}, err
	}
	if _, ok := c.peers[a.Name]; ok {
		return agenttool.Result{}, fmt.Errorf("a peer named %s exists; send to it with %s, or choose another name", a.Name, SendTool)
	}
	def := Definition{Name: a.Name, Description: a.Description, Instructions: a.Instructions, Model: a.Model, Tools: a.Tools}
	p, err := c.establish(ctx, kit, def)
	if err != nil {
		return agenttool.Result{}, err
	}
	// The definition goes on the main session's record before the peer
	// can be sent to, so a peer that answers is one a resume finds. A
	// session that records nothing has the peer for this process alone.
	def.ResolvedModel = p.cfg.ModelName
	if rec := kit.Recorder(); rec != nil {
		if _, err := rec.Annotate(context.WithoutCancel(ctx), PeerNS, def); err != nil {
			return agenttool.Result{}, fmt.Errorf("recording the peer %s: %w", a.Name, err)
		}
	}
	c.peers[a.Name] = p
	delete(c.lost, a.Name)
	var names []string
	for _, t := range p.cfg.ResolveTools(ctx) {
		names = append(names, t.Name())
	}
	return text(fmt.Sprintf("Created the peer %s on %s with the tools %s. It has run nothing: send it a message with %s.",
		a.Name, p.cfg.ModelName, strings.Join(names, ", "), SendTool)), nil
}

// restore builds again, once a process, the peers whose definitions the
// path to the main session's leaf holds: the session as the store has
// it now, read at the first peer_create or peer_send, since the kit is
// not built when the extension's tools are. A definition on a branch
// the session left is not on the path, and its peer is not built. The
// last definition of a name is the one in force. A peer that cannot be
// built again (a tool it was given is gone, its model is no longer one
// of the session's) is kept in lost, and a send to it says why. The
// caller holds c.mu.
func (c *created) restore(ctx context.Context, kit *agentkit.Kit) error {
	if c.restored {
		return nil
	}
	if c.peers == nil {
		c.peers = map[string]*createdPeer{}
	}
	rec := kit.Recorder()
	if rec == nil {
		c.restored = true
		return nil
	}
	sess, err := rec.Store().Open(context.WithoutCancel(ctx), kit.SessionID())
	if errors.Is(err, agentsession.ErrNoSession) {
		c.restored = true
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading the session's created peers: %w", err)
	}
	var order []string
	defs := map[string]Definition{}
	for _, e := range sess.Path(sess.Leaf()) {
		ce, ok := e.(*agentsession.CustomEntry)
		if !ok || ce.NS != PeerNS {
			continue
		}
		var d Definition
		if json.Unmarshal(ce.Data, &d) != nil || !peerName.MatchString(d.Name) {
			continue
		}
		if _, seen := defs[d.Name]; !seen {
			order = append(order, d.Name)
		}
		defs[d.Name] = d
	}
	for _, name := range order {
		if _, ok := c.peers[name]; ok {
			continue
		}
		d := defs[name]
		p, err := c.establish(ctx, kit, d)
		if err != nil {
			if c.lost == nil {
				c.lost = map[string]string{}
			}
			c.lost[name] = err.Error()
			c.env.Log("peer %s: not built again from its definition: %v", name, err)
			continue
		}
		if p.cfg.ModelName != d.ResolvedModel {
			c.env.Log("peer %s: created on model %s, goes on with %s", name, d.ResolvedModel, p.cfg.ModelName)
		}
		c.peers[name] = p
	}
	c.restored = true
	return nil
}

// establish builds and serves the peer d defines, and runs nothing:
// peer_create's work, and restore's for a definition on the record. ctx
// is the context of the call that makes it, which says whose call it is
// (agents.Options.PeerConfig).
func (c *created) establish(ctx context.Context, kit *agentkit.Kit, d Definition) (*createdPeer, error) {
	cfg, err := c.sub.PeerConfig(ctx, c.env, agents.PeerSpec{
		Name: d.Name, Description: d.Description, Instructions: d.Instructions, Model: d.Model, Tools: d.Tools,
	})
	if err != nil {
		return nil, err
	}
	return c.serve(ctx, kit, d.Name, cfg)
}

// serve is the engine below a peer's name: it serves cfg, a task's
// configuration resolved for one agent, behind front/a2a and joins
// tools/a2a to it in memory. A created peer's (establish) and an
// unnamed one's, a task call's (peers_unnamed.go, step five), are
// served by this one function.
func (c *created) serve(ctx context.Context, kit *agentkit.Kit, name string, cfg agentturn.Config) (*createdPeer, error) {
	var err error
	d := Definition{Name: name}
	// The kit's parts after the peer's own prompt, as a task's follow
	// its prompt: the memory block and the AGENTS.md chain, rendered
	// for each request and recorded as parts.
	if cfg, err = kit.ChildConfig(cfg, agentkit.PartMemory, agentsmd.PartID); err != nil {
		return nil, err
	}
	// The served run has nothing of the caller's context, so what a
	// sub-agent's run finds there is put in its configuration: where a
	// tool's records go (the recorder writes each in the session of the
	// run on the context, the conversation's). No late results: the
	// session's Redeliver queues into the main session's record, and
	// the peer has no tasks yet.
	//
	// A call the peer's policy asks about is not put to anyone from
	// here: it is escalated to the caller over A2A, as a remote peer
	// escalates one (front/a2a's WithEscalation), and tools/a2a's
	// WithAskCaller puts it to the elicitor of the peer_send call. That
	// is the path a served dax takes under --a2a-escalate, shared, and
	// the question names the peer and the call. So no ToolElicitor.
	main := kit.Config()
	cfg.ToolRecorder, cfg.ToolElicitor, cfg.RedeliverLate = main.ToolRecorder, nil, nil
	// Step four: the peer has tasks of its own, as the session's agent
	// has them (a served dax's conversations run under the session's
	// configuration, which carries both): a call of the peer's may leave
	// work running, front/a2a holds the A2A task for it (hold), and its
	// end is framed for the peer's model as the session's are. task's
	// configuration is a child's and has neither. RedeliverLate stays
	// nil: the recorder's Redeliver writes into the ROOT session
	// whatever context it is given, and the one late result it would
	// queue for a peer (a task ended without a run) is never produced
	// here, since front/a2a keeps an aborted run's tasks and closes them
	// with the A2A task.
	//
	// Step five: bare (DAX_TASK_ENGINE_TASKS=off, an unnamed peer's
	// alone) leaves both out, which is what a task's child has today: no
	// tasks of its own and no task tools.
	if !c.bare {
		cfg.Tasks, cfg.FrameLateResult = main.Tasks, main.FrameLateResult
		// Gap two: with tasks of its own come the tools that list, read
		// and cancel them, over the peer's own tasks alone (peers_own.go).
		cfg = withOwnTasks(cfg)
	}
	p := &createdPeer{c: c, name: d.Name, cfg: cfg, tools: map[string]agenttool.Tool{}, turns: map[string]chan struct{}{},
		flights: map[string]*flight{}, flown: map[string]chan struct{}{}}
	p.exec = fronta2a.New(cfg, fronta2a.WithRecorderFor(p.record),
		// A message to a conversation whose task is working is delivered
		// into the task (send's steer), as dax serve's would be.
		fronta2a.WithDeliverWhileBusy(),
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

// recordedConversations is a created peer's conversation store:
// front/a2a's MemoryStore, which answers for a conversation it holds,
// and for one it does not, once, the transcript at the leaf of the
// conversation's child session, when the main session's path links it.
// So a conversation goes on after a resume from what the record holds
// of it. The calls a task put to its caller and the task a conversation
// waits on are the MemoryStore's and are in memory alone.
type recordedConversations struct {
	*fronta2a.MemoryStore
	c *created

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
	kit := s.c.env.Kit()
	if kit == nil || kit.Recorder() == nil {
		return nil, nil
	}
	rec := kit.Recorder()
	ctx = context.WithoutCancel(ctx)
	main, err := rec.Store().Open(ctx, kit.SessionID())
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
	child, err := rec.Store().Open(ctx, agentsession.SpawnedSessionID(kit.SessionID(), contextID))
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
	return items, nil
}

// send is peer_send: the message goes to the peer's conversation as an
// A2A message in the conversation's context, through tools/a2a.
func (c *created) send(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	a, err := agenttool.Decode[sendArgs](call.Args)
	if err != nil {
		return agenttool.Result{}, err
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
	p, why := c.peers[a.Peer], c.lost[a.Peer]
	names := make([]string, 0, len(c.peers))
	for n := range c.peers {
		names = append(names, n)
	}
	c.mu.Unlock()
	if p == nil {
		sort.Strings(names)
		if why != "" {
			return agenttool.Result{}, fmt.Errorf("the peer %s could not be built again from its definition on the record: %s; create it again with %s", a.Peer, why, CreateTool)
		}
		if len(names) == 0 {
			return agenttool.Result{}, fmt.Errorf("no peer named %q: none is created; create one with %s", a.Peer, CreateTool)
		}
		return agenttool.Result{}, fmt.Errorf("no peer named %q: the created peers are %s", a.Peer, strings.Join(names, ", "))
	}
	inner, err := json.Marshal(a2atool.Args{Input: a.Input})
	if err != nil {
		return agenttool.Result{}, err
	}
	call.Args = inner
	// One message at a time to a conversation: a response's calls run
	// at once (agentturn's ExecParallel, the default), and front/a2a
	// refuses a message to a conversation with a task in flight
	// (ErrConversationBusy), so a second message waits here for the
	// first's call to return.
	//
	// Step four: the turn is held for as long as the conversation's
	// task is working, which may be past the call's return (the peer
	// holds its task for work in the background and the call hands the
	// main agent a task). A message that finds such a task is delivered
	// into it and does not wait.
	for {
		if err := c.ended(); err != nil {
			return agenttool.Result{}, err
		}
		if f := p.flying(label); f != nil {
			return p.steer(ctx, label, f, a.Input)
		}
		done, flown, err := p.turn(ctx, label)
		if err != nil {
			return agenttool.Result{}, err
		}
		if flown {
			continue
		}
		res, err := p.conversation(label).Execute(ctx, call)
		if err != nil || res.Task == nil {
			done()
			return res, err
		}
		info, _ := res.Details.(a2atool.TaskInfo)
		p.fly(label, &flight{info: info, task: res.Task})
		gone := c.mirror(ctx, p.name, label, res.Task)
		go func() {
			<-res.Task.Done()
			p.land(label)
			gone()
			done()
		}()
		return res, nil
	}
}

// steer delivers input into the task f of the conversation label, which
// is working: an A2A message naming the task, which the peer's run
// takes before its next model request, or its held task wakes for. The
// answer comes with the task's, as the late result of the call that
// started it.
func (p *createdPeer) steer(ctx context.Context, label string, f *flight, input string) (agenttool.Result, error) {
	if f.info.TaskID == "" {
		return agenttool.Result{}, fmt.Errorf("the conversation %s of %s is working, and its call did not say on which task: wait for its late result", label, p.name)
	}
	task, err := a2atool.Steer(ctx, p.client, f.info, a2a.TextPart{Text: input})
	if err != nil {
		return agenttool.Result{}, fmt.Errorf("delivering to the working conversation %s of %s: %w", label, p.name, err)
	}
	return text(fmt.Sprintf("[delivered to agent %q, which is still working on its task %s (%s) in the conversation %s. It reads the message before it goes on; its answer follows as the late result of the call that started the task.]",
		p.name, task.ID, task.Status.State, label)), nil
}

// flying is the conversation's task in flight, or nil.
func (p *createdPeer) flying(label string) *flight {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.flights[label]
}

// fly notes the conversation's task in flight and wakes the sends
// waiting for its turn.
func (p *createdPeer) fly(label string, f *flight) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.flights[label] = f
	if ch := p.flown[label]; ch != nil {
		close(ch)
		delete(p.flown, label)
	}
}

// land forgets the conversation's task in flight: it ended.
func (p *createdPeer) land(label string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.flights, label)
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
func (p *createdPeer) turn(ctx context.Context, label string) (done func(), flown bool, err error) {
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
		return func() { <-ch }, false, nil
	case <-wake:
		return nil, true, nil
	case <-ctx.Done():
		return nil, false, fmt.Errorf("waiting for the conversation %s of %s: %w", label, p.name, context.Cause(ctx))
	}
}

// conversation is the tool of the peer's conversation label: tools/a2a
// over the peer's client, every call in the conversation's context,
// wrapped as a configured remote's is (exchanged).
func (p *createdPeer) conversation(label string) agenttool.Tool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if t := p.tools[label]; t != nil {
		return t
	}
	t := exchanged{a2atool.New(p.client, p.card,
		a2atool.WithName(SendTool),
		a2atool.WithContextID(SpawnID(p.name, label)),
		a2atool.WithAskCaller(),
		a2atool.WithSendBy(),
		a2atool.WithInputRequired(answerer(p.remote)))}
	p.tools[label] = t
	return t
}

// The executor's RecorderFor, createdPeer.record, is in peers_end.go.

// text is a result of one text.
func text(s string) agenttool.Result {
	return agenttool.Result{Output: openresponses.FunctionCallOutputData{Text: s}}
}

// createdTools are the names dax-a2a owns for created peers.
func createdTools() []string { return []string{CreateTool, SendTool} }

// withCreated is names with the created peers' tools.
func withCreated(names []string) []string {
	return append(slices.Clone(names), createdTools()...)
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
