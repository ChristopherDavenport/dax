//go:build oldroute

package a2a

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	a2a "github.com/a2aproject/a2a-go/a2a"
	"github.com/a2aproject/a2a-go/a2aclient"
	"github.com/a2aproject/a2a-go/a2asrv"
	"github.com/a2aproject/a2a-go/a2asrv/eventqueue"
)

// questioning ends each task asking, and says which were cancelled.
type questioning struct{ cancelled chan a2a.TaskID }

func (questioning) Execute(ctx context.Context, req *a2asrv.RequestContext, q eventqueue.Queue) error {
	ev := a2a.NewStatusUpdateEvent(req, a2a.TaskStateInputRequired, a2a.NewMessageForTask(a2a.MessageRoleAgent, req, a2a.TextPart{Text: "which colour?"}))
	ev.Final = true
	return q.Write(ctx, ev)
}

func (a questioning) Cancel(ctx context.Context, req *a2asrv.RequestContext, q eventqueue.Queue) error {
	a.cancelled <- req.TaskID
	ev := a2a.NewStatusUpdateEvent(req, a2a.TaskStateCanceled, nil)
	ev.Final = true
	return q.Write(ctx, ev)
}

// peer_close cancels the task a peer's question left waiting. A created
// peer served in the process ends no task on a question of its own, so the
// peer here is one whose server does.
func TestPeerCloseCancelsATaskLeftWaiting(t *testing.T) {
	agentSide := questioning{cancelled: make(chan a2a.TaskID, 4)}
	srv := httptest.NewServer(a2asrv.NewJSONRPCHandler(a2asrv.NewHandler(agentSide)))
	t.Cleanup(srv.Close)
	client, err := a2aclient.NewFromEndpoints(t.Context(), []a2a.AgentInterface{{URL: srv.URL, Transport: a2a.TransportProtocolJSONRPC}})
	if err != nil {
		t.Fatal(err)
	}
	h := &hub{env: kitEnv{}, sets: map[string]*peerSet{}}
	h.stop, h.end = context.WithCancel(context.Background())
	c := &peerSet{hub: h, key: "main", peers: map[string]*peer{}, restored: true}
	c.loopCtx, c.loopEnd = context.WithCancel(h.stop)
	p := c.newPeer("bee")
	p.client, p.card = client, &a2a.AgentCard{Name: "bee"}
	p.choose = func(label string) string { return SpawnIDGen("bee", 0, label) }
	c.peers["bee"] = p

	res, err := p.conversation("main").Execute(t.Context(), agenttool.Call{ID: "1", Args: json.RawMessage(`{"input":"paint"}`)})
	if err != nil {
		t.Fatalf("the send: %+v, %v", res, err)
	}
	select {
	case id := <-agentSide.cancelled:
		t.Fatalf("task %s cancelled while it waits", id)
	default:
	}
	if _, err := c.closePeer(t.Context(), agenttool.Call{ID: "2", Args: json.RawMessage(`{"name":"bee"}`)}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-agentSide.cancelled:
	case <-time.After(5 * time.Second):
		t.Error("the waiting task was not cancelled")
	}
}
