package a2a

// A made agent as its loop's server has it: the client, onto its executor in this
// process, the ids of its conversations, and which call of the loop's a message is
// of. A context ID is the spawn ID of the conversation's session on the loop's record, so
// dax chooses it for new work (begin). That a model names one alone that its
// loop began with this very agent, and a task alone that the agent named to the loop,
// is a2a-mcp's to check first, and the executor's own check is the second (peer.serves).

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

// serve makes the client of p, and its card, which says what it is for and detail,
// what it was established with. The client calls the executor's own
// handler, as an agent elsewhere is called: an HTTP request in memory, so the
// served run has nothing of the caller's context.
func (p *peer) serve(ctx context.Context, detail string) (err error) {
	p.card = &a2av2.AgentCard{
		Name: p.name, Description: strings.TrimSpace(p.def.Description + "\n" + detail), Version: "1",
		// The URL is a name: nothing dials it.
		SupportedInterfaces: []*a2av2.AgentInterface{{URL: "http://inprocess.invalid/", ProtocolBinding: a2av2.TransportProtocolJSONRPC, ProtocolVersion: a2av0.Version}},
		Capabilities:        a2av2.AgentCapabilities{Streaming: true, Extensions: []a2av2.AgentExtension{{URI: fronta2a.ExtensionURI}}},
	}
	over := &http.Client{Transport: fronta2a.HandlerRoundTripper(a2asrv.NewJSONRPCHandler(p.exec.RequestHandler()))}
	p.client, err = a2av2client.NewFromCard(context.WithoutCancel(ctx), p.card, a2av2client.WithDefaultsDisabled(),
		a2av0.WithJSONRPCTransport(a2av0.JSONRPCTransportConfig{Client: over}))
	return err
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

// agentCall is a call of the loop's at an agent while it goes on. What it was called
// under does not cross MCP, so what the loop's server then asks of dax (Make, begin,
// origin, end) is known to be for it by the agent's name: a loop's calls to one agent
// run one after another (resourceOf).
type agentCall struct {
	ctx context.Context
	id  string
	// message says it is an agent_send, and answered that the server has answered
	// it, after which nothing here changes.
	message, answered bool
	// context and task are what the message names, and the context is what new work
	// is given once it is.
	context, task string
	// rest gives up the call's hold on the conversation's origin (startedBy), nil
	// until a made agent is sent the message.
	rest func()
	// found says it is a task found again after a restart, and not a message.
	found bool
}

// at notes w as the loop's call going on at the agent name, until done is called.
func (c *peerSet) at(name string, w *agentCall) (done func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.under[name] = w
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.under[name] == w {
			delete(c.under, name)
		}
	}
}

// origin is a2amcp.Made's Metadata: what a message to p says of where it was written,
// the session of the loop and the agent_send call that sends it, not the one that
// began the work. The call is noted as the one the work is for as its message goes,
// since the run starts before the call returns; where work is going on in the
// context, it stays the call's that began it (startedBy). A decision of approve's is
// of no call and says nothing.
func (p *peer) origin(_ context.Context, msg *a2av2.Message) map[string]any {
	c := p.c
	c.mu.Lock()
	w := c.under[p.name]
	ours := w != nil && w.message && !w.answered && (w.context != "" && w.context == msg.ContextID || w.task != "" && w.task == string(msg.TaskID))
	if ours && w.rest == nil {
		w.context, w.rest = msg.ContextID, p.startedBy(w.ctx, msg.ContextID)
	}
	c.mu.Unlock()
	if !ours {
		return nil
	}
	_, sid := c.where()
	if w.id == "" || sid == "" {
		return nil
	}
	return map[string]any{fronta2a.MetaOrigin: map[string]any{"session": sid, "call": w.id}}
}

// begin is a2amcp.Made's NewContext: the context of new work with p. The random
// part is 64 bits: an id says nothing of another, and a name made again never
// meets one of before.
func (p *peer) begin() string {
	var b [8]byte
	_, _ = rand.Read(b[:]) // it never fails
	id := SpawnIDGen(p.name, p.gen, "c"+hex.EncodeToString(b[:]))
	p.c.mu.Lock()
	defer p.c.mu.Unlock()
	if w := p.c.under[p.name]; w != nil && !w.answered {
		w.context = id
	}
	return id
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
