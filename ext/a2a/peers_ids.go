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
	"strings"

	"github.com/ChristopherDavenport/agenttool"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	a2atool "github.com/ChristopherDavenport/agentturn/tools/a2a"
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

// join is p as an agent of its loop's set, by a card of a few words and a client
// that calls the executor's own handler, as an agent elsewhere is called.
func (p *peer) join(ctx context.Context, d Definition) (*entry, error) {
	card := &a2av2.AgentCard{
		Name: d.Name, Description: strings.TrimSpace(d.Description + "\n" + p.detail), Version: "1",
		// The URL is a name: nothing dials it.
		SupportedInterfaces: []*a2av2.AgentInterface{{URL: "http://inprocess.invalid/", ProtocolBinding: a2av2.TransportProtocolJSONRPC, ProtocolVersion: a2av0.Version}},
		Capabilities:        a2av2.AgentCapabilities{Streaming: true, Extensions: []a2av2.AgentExtension{{URI: fronta2a.ExtensionURI}}},
	}
	over := &http.Client{Transport: a2atool.HandlerRoundTripper(a2atool.InProcessJSONRPC(p.exec.RequestHandler()))}
	client, err := a2av2client.NewFromCard(context.WithoutCancel(ctx), card, a2av2client.WithDefaultsDisabled(),
		a2av0.WithJSONRPCTransport(a2av0.JSONRPCTransportConfig{Client: over}), a2av2client.WithCallInterceptors(namedTasks{p: p}))
	if err != nil {
		return nil, err
	}
	return &entry{name: d.Name, client: client, card: card, mine: p}, nil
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

// agentIDs are the ids a call names.
type agentIDs struct {
	Context  string   `json:"context"`
	Task     string   `json:"task"`
	RefersTo []string `json:"refers_to"`
}

// began says whether the loop began the conversation contextID with p, in this
// process or on its record (remember). The caller holds p.mu.
func (p *peer) began(contextID string) bool {
	_, _, label, ok := ParseSpawnID(contextID)
	return ok && p.serves(contextID) && p.contexts[label] == contextID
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
// over, which is called once the work is over, with its task when there was one.
type work struct {
	agent, context, task, owner string
	over                        func(agenttool.Task)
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
	w := work{task: ids.Task, context: ids.Context, over: func(agenttool.Task) {}}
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
		return w, p.errClosing()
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
		return w, fmt.Errorf("the peer %s takes no message: %s", p.name, why)
	}
	if w.context == "" {
		var err error
		if w.context, *args, err = p.begin(*args); err != nil {
			done()
			return w, err
		}
	}
	w.owner = p.c.ownerOf(w.context)
	rest := p.startedBy(ctx, w.context)
	w.over = func(t agenttool.Task) {
		p.landed(w.context, t)
		rest()
		p.unbegun(w.context)
		done()
	}
	return w, nil
}

// begin chooses the context of new work with p, and is args with it. The random
// part is 64 bits: an id says nothing of another, and a name made again never
// meets one of before.
func (p *peer) begin(args json.RawMessage) (contextID string, with json.RawMessage, err error) {
	var b [8]byte
	_, _ = rand.Read(b[:]) // it never fails
	label := "c" + hex.EncodeToString(b[:])
	contextID = SpawnIDGen(p.name, p.gen, label)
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
	p.contexts[label] = contextID
	return contextID, with, nil
}

// unbegun forgets a context chosen for a message that came to nothing: none of
// the peer's tasks was in it, and the record has no session of it.
func (p *peer) unbegun(contextID string) {
	_, _, label, _ := ParseSpawnID(contextID)
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, at := range p.tasks {
		if at == contextID {
			return
		}
	}
	if !p.recorded[label] {
		delete(p.contexts, label)
	}
}

// unwatched is what the peer cannot watch in the context's work, "" for none
// and for a configured agent.
func (e *entry) unwatched(contextID string) string {
	if e == nil || e.mine == nil {
		return ""
	}
	_, _, label, _ := ParseSpawnID(contextID)
	return e.mine.unwatched(label)
}

// agentTellsSender is agent_send to SenderPeer: input alone goes back over the
// task that the call's own run works on (tellSender).
func agentTellsSender(ctx context.Context, args json.RawMessage) (agenttool.Result, error) {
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
	return tellSender(ctx, sendArgs{Input: a.Input})
}

// agentResource names the agent a call is about, as peer_create, peer_close and
// peer_send to the default conversation do: calls of one response that share it
// run in the order they are written.
func agentResource(args json.RawMessage) string {
	name, err := agentArg(args)
	if err != nil || name == "" {
		return ""
	}
	return "peer:" + name + ":" + DefaultConversation
}
