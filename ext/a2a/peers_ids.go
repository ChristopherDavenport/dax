package a2a

// A made agent as an agent of its loop's set: its client, onto its executor in
// this process, and the ids of its conversations and tasks. A context ID is the
// spawn ID of the conversation's session on the loop's record, so dax chooses
// it for new work, and a model may name one alone that its loop began with this
// very agent, and a task alone that the agent named to the loop.
//
// This is the first of two checks. The second is the executor's own
// (peer.serves).

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agenttool"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	"github.com/a2aproject/a2a-go/a2asrv"
	a2av2 "github.com/a2aproject/a2a-go/v2/a2a"
	a2av2client "github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2acompat/a2av0"
)

// The arguments of an agent tool that name what a loop began.
const (
	contextField = "context"
	taskField    = "task"
	refersField  = "refers_to"
)

// join is p as an agent of its loop's set, by a card that says what it is for and
// detail, what it was established with, and a client that calls the executor's own
// handler, as an agent elsewhere is called: an HTTP request in memory, so the
// served run has nothing of the caller's context.
func (p *peer) join(ctx context.Context, detail string) (*entry, error) {
	card := &a2av2.AgentCard{
		Name: p.name, Description: strings.TrimSpace(p.def.Description + "\n" + detail), Version: "1",
		// The URL is a name: nothing dials it.
		SupportedInterfaces: []*a2av2.AgentInterface{{URL: "http://inprocess.invalid/", ProtocolBinding: a2av2.TransportProtocolJSONRPC, ProtocolVersion: a2av0.Version}},
		Capabilities:        a2av2.AgentCapabilities{Streaming: true, Extensions: []a2av2.AgentExtension{{URI: fronta2a.ExtensionURI}}},
	}
	over := &http.Client{Transport: fronta2a.HandlerRoundTripper(a2asrv.NewJSONRPCHandler(p.exec.RequestHandler()))}
	client, err := a2av2client.NewFromCard(context.WithoutCancel(ctx), card, a2av2client.WithDefaultsDisabled(),
		a2av0.WithJSONRPCTransport(a2av0.JSONRPCTransportConfig{Client: over}), a2av2client.WithCallInterceptors(namedTasks{p: p}))
	if err != nil {
		return nil, err
	}
	return &entry{name: p.name, client: client, card: card, mine: p}, nil
}

// namedTasks notes the tasks the executor names in answer to a message.
type namedTasks struct {
	a2av2client.PassthroughInterceptor
	p *peer
}

// After implements a2aclient.CallInterceptor. It runs before the client has the
// answer.
func (n namedTasks) After(_ context.Context, resp *a2av2client.Response) error {
	if !strings.HasPrefix(resp.Method, "Send") {
		return nil
	}
	if ev, ok := resp.Payload.(a2av2.Event); ok && resp.Err == nil {
		if info := ev.TaskInfo(); info.TaskID != "" {
			n.p.mu.Lock()
			defer n.p.mu.Unlock()
			n.p.tasks[string(info.TaskID)] = info.ContextID
		}
	}
	return nil
}

// contexts are, of the spawn IDs on a record, those of the peer d defines, of its
// name and its generation, each once, in their order.
func (d Definition) contexts(spawned []string) (out []string) {
	for _, id := range spawned {
		if name, gen, _, ok := ParseSpawnID(id); ok && name == d.Name && gen == d.Generation && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// agentIDs are the ids a call names.
type agentIDs struct {
	Context  string   `json:"context"`
	Task     string   `json:"task"`
	RefersTo []string `json:"refers_to"`
}

// began says whether the loop began the conversation contextID with p, in this
// process or on its record (serveDefined). The caller holds p.mu.
func (p *peer) began(contextID string) bool {
	return p.serves(contextID) && slices.Contains(p.contexts, contextID)
}

// allows refuses a call that names a context or a task of a made agent's that is
// not the loop's own with it: another agent's, another loop's, that of a closed
// one of the name, any other session of the record. It does so before anything
// is asked for the id, and in words that do not say whether there is one.
func (e *entry) allows(args json.RawMessage) error {
	if e.mine == nil {
		return nil
	}
	var ids agentIDs
	if err := json.Unmarshal(args, &ids); err != nil {
		return errors.New("context and task: want a string, and refers_to a list of them")
	}
	p := e.mine
	p.mu.Lock()
	defer p.mu.Unlock()
	ok := ids.Context == "" || p.began(ids.Context)
	for _, id := range append(ids.RefersTo, ids.Task) {
		_, named := p.tasks[id]
		ok = ok && (named || id == "")
	}
	if !ok {
		return fmt.Errorf("no such context or task of yours with the agent %s: use an id that a result of yours with it gave, or leave them out to start fresh", e.name)
	}
	return nil
}

// work is one message to an agent: what it names, the owner its runs carry, and
// over, which is called once the work is over, with its task when there was one, and
// is what is to be said beside its end (landed).
// found says it is a task found again after a restart, and not a message.
type work struct {
	agent, context, task, owner string
	found                       bool
	over                        func(agenttool.Task) string
}

// work notes the work of a message to e whose arguments are *args. For a made
// agent, one that names no context and no task is new work: its context is
// chosen here and put into the arguments. The call is noted as the one the work
// is for before the message goes, since the run starts before the call returns;
// where work is going on in the context, it stays the call's that began it
// (startedBy).
func (e *entry) work(ctx context.Context, args *json.RawMessage) (work, error) {
	var ids agentIDs
	_ = json.Unmarshal(*args, &ids) // the server refuses what it cannot read
	w := work{task: ids.Task, context: ids.Context, over: func(agenttool.Task) string { return "" }}
	if e == nil {
		return w, nil
	}
	w.agent = e.name
	p := e.mine
	if p == nil {
		return w, nil
	}
	p.mu.Lock()
	if p.closing.Load() {
		p.mu.Unlock()
		return w, errClosing(p.name)
	}
	p.working++
	if ids.Task != "" {
		w.context = p.tasks[ids.Task]
	}
	p.mu.Unlock()
	done := func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.working--
	}
	// Looked at while the peer counts as working, which a close of the
	// workspace sees, and not under p.mu, which it asks for (atWork).
	if why := p.workspaceGone(); why != "" {
		done()
		return w, fmt.Errorf("the agent %s takes no message: %s", p.name, why)
	}
	fresh := w.context == ""
	if fresh {
		var err error
		if w.context, *args, err = p.begin(*args); err != nil {
			done()
			return w, err
		}
	}
	w.owner = p.c.ownerOf(w.context)
	rest := p.startedBy(ctx, w.context)
	w.over = func(t agenttool.Task) string {
		said := p.landed(w.context, t)
		rest()
		if fresh {
			p.unbegun(w.context)
		}
		done()
		return said
	}
	return w, nil
}

// sending notes that the call sends into contextID, until done is called: the
// call's own context does not cross MCP, so the message is known to be its by
// where it goes (origin). A loop's calls to one agent run one after another
// (resourceOf).
func (e *entry) sending(contextID, call string) (done func()) {
	if e == nil || e.mine == nil {
		return func() {}
	}
	p := e.mine
	p.mu.Lock()
	defer p.mu.Unlock()
	p.from[contextID] = call
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		delete(p.from, contextID)
	}
}

// origin is what a message to p says of where it was written: the session of the
// loop and the agent_send call that sends it, not the one that began the work. A
// decision of approve's is of no call and says nothing. It is a2a-mcp's
// WithMessageMetadata, given for an agent made here alone.
func (p *peer) origin(_ context.Context, msg *a2av2.Message) map[string]any {
	p.mu.Lock()
	call := p.from[msg.ContextID]
	p.mu.Unlock()
	_, sid := p.c.where()
	if call == "" || sid == "" {
		return nil
	}
	return map[string]any{fronta2a.MetaOrigin: map[string]any{"session": sid, "call": call}}
}

// begin chooses the context of new work with p, and is args with it. The random
// part is 64 bits: an id says nothing of another, and a name made again never
// meets one of before.
func (p *peer) begin(args json.RawMessage) (contextID string, with json.RawMessage, err error) {
	var b [8]byte
	_, _ = rand.Read(b[:]) // it never fails
	contextID = SpawnIDGen(p.name, p.gen, "c"+hex.EncodeToString(b[:]))
	m := map[string]json.RawMessage{}
	if err := json.Unmarshal(args, &m); err != nil {
		return "", nil, err
	}
	m[contextField], _ = json.Marshal(contextID)
	if with, err = json.Marshal(m); err != nil {
		return "", nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.contexts = append(p.contexts, contextID)
	return contextID, with, nil
}

// unbegun forgets a context chosen for a message that came to nothing: none of
// the peer's tasks was in it.
func (p *peer) unbegun(contextID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, at := range p.tasks {
		if at == contextID {
			return
		}
	}
	p.contexts = slices.DeleteFunc(p.contexts, func(id string) bool { return id == contextID })
}

// SenderPeer is the name agent_send sends to whoever sent this agent the
// message it is working on. No agent takes it.
const SenderPeer = "sender"

// senderNote is what a created peer is told of SenderPeer.
const senderNote = "\n\nSay something to whoever sent you your message, while you go on working, with " + AgentSendTool + " to the agent `" + SenderPeer + "`: " +
	"a finding that cannot wait, or that you go another way than asked. Such a message can be lost, so say what matters in your final answer too, which reaches it by itself. Do not announce that you are waiting."

// senderOnly reports whether the loop reaches SenderPeer alone: a created
// peer not given agent_send.
func (c *peerSet) senderOnly() bool {
	return nestedKey(c.key) && !slices.Contains(c.noteOf().has.Tools, AgentSendTool)
}

// tellSender is agent_send to SenderPeer: input alone goes to whoever sent this
// agent its own message, over the task the call's run works on, while it goes on
// working (front/a2a's Tell). It is no task, and nothing of it is recorded as one.
func tellSender(ctx context.Context, args json.RawMessage) (agenttool.Result, error) {
	var m map[string]json.RawMessage
	var a struct{ Input string }
	if err := errors.Join(json.Unmarshal(args, &m), json.Unmarshal(args, &a)); err != nil {
		return agenttool.Result{}, err
	}
	for k := range m {
		if k != agentField && k != "input" {
			return agenttool.Result{}, fmt.Errorf("%s takes the message alone: leave out %s", SenderPeer, k)
		}
	}
	if a.Input == "" {
		return agenttool.Result{}, errors.New("input is empty")
	}
	switch err := fronta2a.Tell(ctx, a.Input); {
	case errors.Is(err, fronta2a.ErrNoListener):
		return agenttool.Result{}, errors.New("nobody is listening: no agent sent you a message, or your work on it has ended")
	case err != nil:
		return agenttool.Result{}, err
	}
	return text("Sent to whoever sent you your message. Go on with your work; your final answer still reaches it by itself."), nil
}

// resourceOf names the agent a call is about, which its argument field names:
// calls of one response that share it run in the order they are written, a
// create, the messages and a close.
func resourceOf(field string) func(json.RawMessage) string {
	return func(args json.RawMessage) string {
		name, err := namedArg(args, field)
		if err != nil || name == "" {
			return ""
		}
		return "agent:" + name
	}
}
