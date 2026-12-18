package a2a_test

// A peer_create and the peer_send that follows it, written in one
// response.

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// batchScript is a main agent that writes all its calls in its first
// response and then answers "done", over peers that answer with the
// last message they were sent. A peer's request names it in its
// instructions ("PEER-MARKER name"); with meet set, a peer answers only
// once every one of the first meet peers has a request in, which only
// happens when they run at once.
type batchScript struct {
	calls [][2]string
	meet  int

	mu      sync.Mutex
	arrived map[string]bool
	all     chan struct{}
}

var peerNamed = regexp.MustCompile(peerMarker + ` ([a-z0-9-]+)`)

func (s *batchScript) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	outputs := 0
	var lastUser string
	for _, it := range sentInput(req) {
		switch it := it.(type) {
		case *openresponses.FunctionCallOutput:
			outputs++
		case *openresponses.Message:
			if it.Role == openresponses.RoleUser {
				lastUser = it.Text()
			}
		}
	}
	instr := fmt.Sprint(req.Instructions)
	if m := peerNamed.FindStringSubmatch(instr); m != nil {
		if s.meet > 0 {
			s.mu.Lock()
			if s.arrived == nil {
				s.arrived, s.all = map[string]bool{}, make(chan struct{})
			}
			if !s.arrived[m[1]] {
				s.arrived[m[1]] = true
				if len(s.arrived) == s.meet {
					close(s.all)
				}
			}
			all := s.all
			s.mu.Unlock()
			select {
			case <-all:
			case <-time.After(10 * time.Second):
				return fmt.Errorf("the peers did not run at once")
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return say(em, m[1]+" heard: "+lastUser)
	}
	if outputs > 0 {
		return say(em, "done")
	}
	for _, c := range s.calls {
		fc, err := em.FunctionCall("", c[0])
		if err != nil {
			return err
		}
		if err := fc.Arguments(c[1]); err != nil {
			return err
		}
		if err := fc.Close(); err != nil {
			return err
		}
	}
	return em.Complete()
}

func say(em *openresponses.Emitter, text string) error {
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text(text); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

func createJSON(name string) string {
	return `{"name":"` + name + `","description":"works","instructions":"You are the ` + peerMarker + ` ` + name + `."}`
}

func sendJSON(name, input string) string {
	return `{"peer":"` + name + `","input":"` + input + `"}`
}

// A peer_create and a peer_send to the peer's default conversation in
// one response run in that order: the send finds the peer.
func TestACreateAndItsSendInOneResponse(t *testing.T) {
	model := &batchScript{calls: [][2]string{
		{daxa2a.CreateTool, createJSON("scout")},
		{daxa2a.SendTool, sendJSON("scout", "look")},
	}}
	sess := newSession(t, model, agentsession.NewMemoryStore())
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	end, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	out := outputs(end)
	if len(out) != 2 || !strings.Contains(out[0], "Created the peer scout") || out[1] != "scout heard: look" {
		t.Errorf("outputs %q, want the creation and the peer's answer", out)
	}
}

// Two create and send pairs of one response run alongside each other:
// the peers answer only when both have a request in.
func TestTwoCreateAndSendPairsRunAtOnce(t *testing.T) {
	model := &batchScript{meet: 2, calls: [][2]string{
		{daxa2a.CreateTool, createJSON("one")},
		{daxa2a.SendTool, sendJSON("one", "first")},
		{daxa2a.CreateTool, createJSON("two")},
		{daxa2a.SendTool, sendJSON("two", "second")},
	}}
	sess := newSession(t, model, agentsession.NewMemoryStore())
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	end, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	out := outputs(end)
	if len(out) != 4 {
		t.Fatalf("outputs %q", out)
	}
	want := []string{"Created the peer one", "one heard: first", "Created the peer two", "two heard: second"}
	for i, w := range want {
		if !strings.Contains(out[i], w) {
			t.Errorf("output %d = %q, want %q in it", i, out[i], w)
		}
	}
}

// A send written before its create is not helped: the peer does not
// exist when it runs.
func TestASendBeforeItsCreateFails(t *testing.T) {
	model := &batchScript{calls: [][2]string{
		{daxa2a.SendTool, sendJSON("scout", "look")},
		{daxa2a.CreateTool, createJSON("scout")},
	}}
	sess := newSession(t, model, agentsession.NewMemoryStore())
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	end, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	out := outputs(end)
	if len(out) != 2 || !strings.Contains(out[0], `no peer named "scout": there is none; create one with peer_create`) || !strings.Contains(out[1], "Created the peer scout") {
		t.Errorf("outputs %q, want the send refused and the creation done", out)
	}
}

// A create the policy asks about (a model no entry names), followed by
// its send: approved, the send finds the peer; refused, it says there
// is no such peer.
func TestACreateTheUserIsAskedAboutAndItsSend(t *testing.T) {
	for _, allow := range []bool{true, false} {
		name := "refused"
		if allow {
			name = "approved"
		}
		t.Run(name, func(t *testing.T) {
			model := &batchScript{calls: [][2]string{
				{daxa2a.CreateTool, `{"name":"scout","description":"works","model":"some-other-model","instructions":"You are the ` + peerMarker + ` scout."}`},
				{daxa2a.SendTool, sendJSON("scout", "look")},
			}}
			sess := newSession(t, model, agentsession.NewMemoryStore())
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			var mu sync.Mutex
			var asked []string
			end, err := agent.Drive(ctx, sess, agent.Rules{Permit: func(_ *openresponses.FunctionCall, reason string) agent.PermitAnswer {
				mu.Lock()
				asked = append(asked, reason)
				mu.Unlock()
				return agent.PermitAnswer{Allow: allow}
			}}, openresponses.UserText("go"))
			if err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(asked) != 1 || !strings.Contains(asked[0], "run a peer on model some-other-model") {
				t.Errorf("asked %q, want one question about the model", asked)
			}
			// A refusal may end the run, so the outputs are the whole
			// transcript's.
			var out []string
			for _, it := range sess.Agent().State().Transcript {
				if o, ok := it.(*openresponses.FunctionCallOutput); ok {
					out = append(out, o.Output.Text)
				}
			}
			t.Logf("end: %+v; outputs %q", end.Reason, out)
			if len(out) != 2 {
				t.Fatalf("outputs %q", out)
			}
			if allow {
				if !strings.Contains(out[0], "Created the peer scout") || out[1] != "scout heard: look" {
					t.Errorf("outputs %q, want the creation and the answer", out)
				}
				return
			}
			if !strings.Contains(out[0], "the user denied this call") || !strings.Contains(out[1], `no peer named "scout"`) {
				t.Errorf("outputs %q, want the creation denied and the send saying there is no such peer", out)
			}
		})
	}
}

// A session may create 256 peers, and the 257th is refused, naming the
// limit.
func TestASessionMayCreate256Peers(t *testing.T) {
	var calls [][2]string
	for i := range 257 {
		calls = append(calls, [2]string{daxa2a.CreateTool, createJSON(fmt.Sprintf("p%d", i))})
	}
	sess := newSession(t, &batchScript{calls: calls}, agentsession.NewMemoryStore())
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	end, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	made, refused := 0, 0
	for _, o := range outputs(end) {
		switch {
		case strings.Contains(o, "Created the peer"):
			made++
		case strings.Contains(o, "this session has created 256 peers, the most it may; send to one of them with peer_send"):
			refused++
		default:
			t.Errorf("output %.200q", o)
		}
	}
	if made != 256 || refused != 1 {
		t.Errorf("%d peers created and %d refused, want 256 and 1", made, refused)
	}
}
