package dax

// An agent's call that changes while the person is asked about it, in each
// front: the question is asked again, and an answer given to the one before
// does not count for it.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentturn/session"
	"github.com/a2aproject/a2a-go/a2a"
	"github.com/a2aproject/a2a-go/a2asrv"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/acp"
	"github.com/ChristopherDavenport/dax/policy"
)

// changing is an agent whose one task waits for its caller to allow a call to
// paint, whose arguments, which are no string, the test changes.
type changing struct {
	a2asrv.RequestHandler // what dax does not ask of it
	url                   string

	mu      sync.Mutex
	coats   string
	said    int
	task    *a2a.Task
	decided []string      // each decision sent, with the call it was sent for
	held    chan struct{} // while set, a read of the task waits for its close
}

func newChanging(t *testing.T, coats string) *changing {
	t.Helper()
	c := &changing{coats: coats}
	rpc := a2asrv.NewJSONRPCHandler(c)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != a2asrv.WellKnownAgentCardPath {
			rpc.ServeHTTP(w, req)
			return
		}
		_ = json.NewEncoder(w).Encode(&a2a.AgentCard{Name: "Painter", Description: "Paints.", URL: c.url, PreferredTransport: a2a.TransportProtocolJSONRPC})
	}))
	c.url = srv.URL
	t.Cleanup(func() { c.release(); srv.CloseClientConnections(); srv.Close() })
	return c
}

// waits is the status of the task while it waits, with the call as it is now.
// The caller holds c.mu.
func (c *changing) waits() a2a.TaskStatus {
	c.said++
	return a2a.TaskStatus{State: a2a.TaskStateInputRequired, Message: &a2a.Message{
		ID: fmt.Sprint("m", c.said), Role: a2a.MessageRoleAgent, Parts: a2a.ContentParts{a2a.TextPart{Text: "may I?"}},
		Metadata: map[string]any{"agentturn.escalated_calls": []any{map[string]any{
			"call_id": "call-1", "name": "paint", "reason": "its rules ask",
			"arguments": map[string]any{"coats": c.coats},
		}}},
	}}
}

// change has the call run with coats from here on.
func (c *changing) change(coats string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.coats = coats
	c.task.Status = c.waits()
}

// hold has reads of the task wait until release.
func (c *changing) hold() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.held = make(chan struct{})
}

func (c *changing) release() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.held != nil {
		close(c.held)
		c.held = nil
	}
}

func (c *changing) decisions() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.decided)
}

// answered is the task as it is now. The caller holds c.mu.
func (c *changing) answered() *a2a.Task {
	t := *c.task
	return &t
}

func (c *changing) OnSendMessage(_ context.Context, p *a2a.MessageSendParams) (a2a.SendMessageResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if p.Message.TaskID == "" {
		c.task = &a2a.Task{ID: "task-1", ContextID: "context-1", Status: c.waits()}
		return c.answered(), nil
	}
	for _, part := range p.Message.Parts {
		if d, ok := part.(a2a.DataPart); ok {
			c.decided = append(c.decided, fmt.Sprintf("%v %v, coats %s", d.Data["call_id"], d.Data["approve"], c.coats))
			c.task.Status = a2a.TaskStatus{State: a2a.TaskStateCompleted}
			c.task.Artifacts = []*a2a.Artifact{{ID: "a", Parts: a2a.ContentParts{a2a.TextPart{Text: "done"}}}}
		}
	}
	return c.answered(), nil
}

func (c *changing) OnGetTask(ctx context.Context, _ *a2a.TaskQueryParams) (*a2a.Task, error) {
	c.mu.Lock()
	held := c.held
	c.mu.Unlock()
	if held != nil {
		select {
		case <-held:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.answered(), nil
}

func (c *changing) OnCancelTask(context.Context, *a2a.TaskIDParams) (*a2a.Task, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.task.Status = a2a.TaskStatus{State: a2a.TaskStateCanceled}
	return c.answered(), nil
}

// asksPainter has a session send the agent painter a message, unasked.
func (c *changing) asksPainter(o *agent.Options) {
	o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{
		Subagent: agents.Options{Model: "echo"}, Remotes: []daxa2a.Remote{{Name: "painter", URL: c.url}},
	})}
	o.Policy = &policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{"peer(painter)"}}}
}

var toPainter = [][2]string{{daxa2a.AgentSendTool, `{"agent":"painter","input":"paint"}`}}

// Values with no character in common at one place, so a screen that redraws
// what differs draws each whole.
const first, second, third = "1111111111", "2222222222", "3333333333"

// answersRecorded is how many answers to questions the record of s holds.
func answersRecorded(t *testing.T, s *agent.Session) (n int) {
	t.Helper()
	for _, e := range recordedCustom(t, s, session.ElicitationNS) {
		var q session.Elicitation
		if err := json.Unmarshal(e, &q); err != nil {
			t.Fatal(err)
		}
		if q.Phase == session.ElicitationAnswer && q.By == "human" {
			n++
		}
	}
	return n
}

func TestTheREPLAsksAgainWhenAnAgentsCallChanges(t *testing.T) {
	t.Parallel()
	up := newChanging(t, first)
	sess, _ := printSession(t, t.Context(), &steps{parent: toPainter}, up.asksPainter)
	pr, pw := io.Pipe()
	out := &syncBuf{}
	f := &replFront{info: frontInfo{Name: "dax"}, in: bufio.NewScanner(pr), out: out}
	done := make(chan error, 1)
	go func() { done <- f.Run(t.Context(), sess) }()
	say := func(line string) { _, _ = pw.Write([]byte(line + "\n")) }
	waitIn(t, out, "> ")
	say("go")
	waitIn(t, out, `{"coats":"`+first+`"}`)

	// Answered before dax has seen that the call changed.
	up.hold()
	up.change(second)
	say("y")
	comesTrue(t, "the answer on the record", func() bool { return answersRecorded(t, sess) == 1 })
	up.release()
	waitIn(t, out, `{"coats":"`+second+`"}`)
	if got := up.decisions(); len(got) != 0 {
		t.Fatalf("a yes to the call as it was was sent: %q", got)
	}

	// Changed while the question waits.
	mark := len(out.String())
	up.change(third)
	waitIn(t, out, `{"coats":"`+third+`"}`)
	if since := out.String()[mark:]; !strings.Contains(since, "no longer asked") {
		t.Errorf("the REPL did not say the question before was over:\n%s", since)
	}
	say("n")
	comesTrue(t, "a decision", func() bool { return len(up.decisions()) > 0 })
	if got, want := up.decisions(), []string{"call-1 false, coats " + third}; !slices.Equal(got, want) {
		t.Errorf("the agent was sent %q, want %q", got, want)
	}
	pw.Close()
	<-done
	t.Log(out.String())
}

func TestTheTUIAsksAgainWhenAnAgentsCallChanges(t *testing.T) {
	t.Parallel()
	up := newChanging(t, first)
	r := startTUI(t, &steps{parent: toPainter}, policy.Rules{}, up.asksPainter)
	r.type_("go\r")
	r.waitAsked(first)

	up.hold()
	up.change(second)
	r.type_("y")
	comesTrue(t, "the answer on the record", func() bool { return answersRecorded(t, r.sess) == 1 })
	up.release()
	r.waitAsked(second)
	if got := up.decisions(); len(got) != 0 {
		t.Fatalf("a yes to the call as it was was sent: %q", got)
	}

	// Changed while a reason for refusing it is being typed.
	r.type_("n")
	r.waitOutput("Reason for refusing")
	r.type_("not that")
	up.change(third)
	r.waitAsked(third)
	r.type_("\r")
	settle()
	if got := up.decisions(); len(got) != 0 {
		t.Errorf("Enter on what was typed for the call as it was sent %q", got)
	}
	r.type_("n\r")
	comesTrue(t, "a decision", func() bool { return len(up.decisions()) > 0 })
	if got, want := up.decisions(), []string{"call-1 false, coats " + third}; !slices.Equal(got, want) {
		t.Errorf("the agent was sent %q, want %q", got, want)
	}
	r.quit()
}

func TestAnEditorIsAskedAgainWhenAnAgentsCallChanges(t *testing.T) {
	t.Parallel()
	up := newChanging(t, first)
	sess, dir := printSession(t, t.Context(), &steps{parent: toPainter}, up.asksPainter)
	e := startACP(t, sess, dir)
	e.setPermit(func(acp.RequestPermissionRequest) acp.RequestPermissionResponse {
		return acp.RequestPermissionResponse{}
	})
	e.call(acp.MethodInitialize, acp.InitializeRequest{ProtocolVersion: 1})
	var created acp.NewSessionResponse
	json.Unmarshal(e.call(acp.MethodSessionNew, acp.NewSessionRequest{CWD: dir}).Result, &created)
	prompted := make(chan struct{})
	go func() {
		defer close(prompted)
		e.call(acp.MethodSessionPrompt, acp.PromptRequest{SessionID: created.SessionID, Prompt: []acp.ContentBlock{acp.Text("go")}})
	}()
	asked := func(n int, coats string) {
		t.Helper()
		comesTrue(t, fmt.Sprintf("request %d", n), func() bool { return len(e.askedCalls()) >= n })
		req := e.askedCalls()[n-1]
		if !strings.Contains(req.ToolCall.Title, coats) {
			t.Errorf("request %d is titled %q, want the arguments %s", n, req.ToolCall.Title, coats)
		}
	}
	asked(1, first)

	up.hold()
	up.change(second)
	e.answer(0, acp.AllowOnce)
	comesTrue(t, "the answer on the record", func() bool { return answersRecorded(t, sess) == 1 })
	up.release()
	asked(2, second)
	if got := up.decisions(); len(got) != 0 {
		t.Fatalf("a yes to the call as it was was sent: %q", got)
	}

	e.updates()
	up.change(third)
	asked(3, third)
	for _, u := range e.updates() {
		b, _ := json.Marshal(u)
		t.Logf("update %s", b)
	}
	for _, req := range e.askedCalls() {
		t.Logf("request for the tool call %s: %s", req.ToolCall.ToolCallID, req.ToolCall.Title)
	}
	// The request the editor still shows for the call as it was.
	e.answer(1, acp.AllowOnce)
	settle()
	if got := up.decisions(); len(got) != 0 {
		t.Errorf("a yes to the request before was sent: %q", got)
	}
	e.answer(2, acp.RejectOnce)
	comesTrue(t, "a decision", func() bool { return len(up.decisions()) > 0 })
	if got, want := up.decisions(), []string{"call-1 false, coats " + third}; !slices.Equal(got, want) {
		t.Errorf("the agent was sent %q, want %q", got, want)
	}
	<-prompted
	e.stop()
}
