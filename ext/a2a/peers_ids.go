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
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/ChristopherDavenport/agenttool"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	"github.com/a2aproject/a2a-go/a2asrv"
	a2av2 "github.com/a2aproject/a2a-go/v2/a2a"
	a2av2client "github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2acompat/a2av0"
	"github.com/modelcontextprotocol/go-sdk/mcp"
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

// agentCall is a call of the loop's at the agent name while it goes on. What it was
// called under does not cross MCP, so its number goes with the request (numbered) and
// what the loop's server then asks of dax (Make, keep, origin, end) finds it again
// (callOf): a call that was cut may still be at work there when the next one comes.
type agentCall struct {
	ctx  context.Context
	id   string
	name string
	// message says it is an agent_send, closing an agent_close, and answered that the
	// server has answered it, after which nothing here changes.
	message, closing, answered bool
	// context and task are what the message names, and the context is what new work
	// is given once it is.
	context, task string
	// rest gives up the call's hold on the conversation's origin (startedBy), nil
	// until a made agent is sent the message.
	rest func()
	// found says it is a task found again after a restart, and not a message.
	found bool
}

// callKey holds, on the context of a call to the loop's server, the call's number, and
// on that of the server's the call itself. callMeta is the number in the request.
type callKey struct{}

const callMeta = "dax/call"

// at notes w as a call of the loop's going on, until done is called, and is the context
// to make it on.
func (c *peerSet) at(ctx context.Context, w *agentCall) (_ context.Context, done func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.called++
	n := strconv.Itoa(c.called)
	c.calling[n] = w
	return context.WithValue(ctx, callKey{}, n), func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.calling, n)
	}
}

// callOf is the call of the loop's that ctx, the server's, is of, nil for none.
func callOf(ctx context.Context) *agentCall {
	w, _ := ctx.Value(callKey{}).(*agentCall)
	return w
}

// numbered has each request of the loop's client say the number of the call it is of.
func numbered(client *mcp.Client) error {
	client.AddSendingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if p, ok := req.GetParams().(*mcp.CallToolParams); ok {
				if n, ok := ctx.Value(callKey{}).(string); ok {
					meta := maps.Clone(p.Meta)
					if meta == nil {
						meta = mcp.Meta{}
					}
					meta[callMeta] = n
					p.Meta = meta
				}
			}
			return next(ctx, method, req)
		}
	})
	return nil
}

// callsOf has the loop's server run each request on a context that has its call.
func (c *peerSet) callsOf(server *mcp.Server) {
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if p, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok {
				n, _ := p.Meta[callMeta].(string)
				c.mu.Lock()
				w := c.calling[n]
				c.mu.Unlock()
				if w != nil {
					ctx = context.WithValue(ctx, callKey{}, w)
				}
			}
			return next(ctx, method, req)
		}
	})
}

// origin is a2amcp.Made's Metadata: what a message to p says of where it was written,
// the session of the loop and the agent_send call that sends it, not the one that
// began the work. The call is noted as the one the work is for as its message goes,
// since the run starts before the call returns; where work is going on in the
// context, it stays the call's that began it (startedBy). A decision of approve's,
// once the call is answered, is of none and says nothing.
func (p *peer) origin(ctx context.Context, msg *a2av2.Message) map[string]any {
	c, w := p.c, callOf(ctx)
	c.mu.Lock()
	ours := w != nil && w.message && !w.answered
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
	return SpawnIDGen(p.name, p.gen, "c"+hex.EncodeToString(b[:]))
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
