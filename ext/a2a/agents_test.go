package a2a_test

// The configured agents, reached through a2a-mcp: agents, agent_send,
// agent_read and agent_cancel. An agent here is agentturn's front/a2a over a
// model of the test's, served in httptest, which counts the requests it is
// sent.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/a2aproject/a2a-go/a2a"
	"github.com/a2aproject/a2a-go/a2asrv"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// gated is an agent's model: it answers once release is closed, with what it
// was last sent.
type gated struct{ release chan struct{} }

func (g gated) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	select {
	case <-g.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	return agentSays(req, sink, "done: "+lastSaid(req))
}

// lastSaid is the text of the last message of the person's role req holds.
func lastSaid(req openresponses.Request) string {
	said := ""
	for _, it := range presented(req) {
		if m, ok := it.(*openresponses.Message); ok && m.Role == openresponses.RoleUser {
			said = m.Text()
		}
	}
	return said
}

func agentSays(req openresponses.Request, sink openresponses.EventSink, text string) error {
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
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

func scriptCall(req openresponses.Request, sink openresponses.EventSink, name, args string) error {
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	call, err := em.FunctionCall("", name)
	if err != nil {
		return err
	}
	if err := call.Arguments(args); err != nil {
		return err
	}
	if err := call.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// callOutputs are the outputs req holds of calls, in order, as the calls
// first returned them.
func callOutputs(req openresponses.Request) []string {
	var out []string
	for _, it := range presented(req) {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			out = append(out, o.Output.Text)
		}
	}
	return out
}

var (
	taskID    = regexp.MustCompile(`task "([^"]+)"`)
	contextID = regexp.MustCompile(`context "([^"]+)"`)
)

// chaining makes the calls in order, one for each output it has, then
// answers. $TASK and $CONTEXT in a call's arguments are the task and the
// context the first output names.
type chaining struct {
	calls [][2]string
	// last is called with the outputs before the final answer.
	last func([]string)
}

func (m *chaining) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	outs := callOutputs(req)
	if len(outs) < len(m.calls) {
		args := m.calls[len(outs)][1]
		if len(outs) > 0 {
			if found := taskID.FindStringSubmatch(outs[0]); found != nil {
				args = strings.ReplaceAll(args, "$TASK", found[1])
			}
			if found := contextID.FindStringSubmatch(outs[0]); found != nil {
				args = strings.ReplaceAll(args, "$CONTEXT", found[1])
			}
		}
		return scriptCall(req, sink, m.calls[len(outs)][0], args)
	}
	if m.last != nil {
		m.last(outs)
	}
	return agentSays(req, sink, "done")
}

// handedBack is in the output of a send whose task goes on.
const handedBack = "The answer follows when the task ends or waits."

// turnEnding ends its turn where the last thing it was told is that a task is
// going on, and then calls handed.
type turnEnding struct {
	openresponses.Streamer
	handed func(ctx context.Context) error
}

func (p turnEnding) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	in := presented(req)
	if o, ok := in[len(in)-1].(*openresponses.FunctionCallOutput); ok && strings.Contains(o.Output.Text, handedBack) {
		if p.handed != nil {
			if err := p.handed(ctx); err != nil {
				return err
			}
		}
		return openresponses.NewEmitter(sink, openresponses.NewResponse(req)).Complete()
	}
	return p.Streamer.CreateStream(ctx, req, sink)
}

// served is an agent served by front/a2a, with the A2A methods it was sent.
type served struct {
	*remote
	mu      sync.Mutex
	methods []string
}

func (s *served) count(method string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, m := range s.methods {
		if m == method {
			n++
		}
	}
	return n
}

// sent is how many messages the agent has been sent.
func (s *served) sent() int { return s.count("message/stream") + s.count("message/send") }

func frontAgent(t *testing.T, model openresponses.Streamer) *served {
	t.Helper()
	s, _ := serveFront(t, agentturn.Config{Model: model})
	return s
}

func serveFront(t *testing.T, cfg agentturn.Config, opts ...fronta2a.Option) (*served, *fronta2a.Executor) {
	t.Helper()
	cfg.Name, cfg.Description, cfg.ModelName = "painter", "Paints things.", "scripted"
	// A message to a working task is taken, as dax serve takes one.
	exec := fronta2a.New(cfg, append(opts, fronta2a.WithDeliverWhileBusy())...)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = exec.Close(ctx)
	})
	rpc := a2asrv.NewJSONRPCHandler(exec.RequestHandler())
	s := &served{}
	s.remote = serveWith(t, exec, serveOpts{route: func(w http.ResponseWriter, req *http.Request) bool {
		if req.URL.Path == a2asrv.WellKnownAgentCardPath {
			_ = json.NewEncoder(w).Encode(fronta2a.AgentCard(req.Context(), cfg, "http://"+req.Host, "1"))
			return true
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			return true
		}
		var call struct{ Method string }
		_ = json.Unmarshal(body, &call)
		s.mu.Lock()
		s.methods = append(s.methods, call.Method)
		s.mu.Unlock()
		req.Body = io.NopCloser(bytes.NewReader(body))
		rpc.ServeHTTP(w, req)
		return true
	}})
	return s, exec
}

type agentsSession struct {
	model      openresponses.Streamer
	remotes    []daxa2a.Remote
	rules      policy.Rules
	store      agentsession.Store
	dir, udir  string
	log        *logged
	concurrent int
}

func (a agentsSession) options(t *testing.T) agent.Options {
	t.Helper()
	if a.store == nil {
		a.store = agentsession.NewMemoryStore()
	}
	if a.dir == "" {
		a.dir, a.udir = t.TempDir(), t.TempDir()
	}
	if a.log == nil {
		a.log = &logged{}
	}
	return agent.Options{
		Model: "scripted", Streamer: a.model, Dir: a.dir, UserDir: a.udir, Store: a.store, Log: a.log.log,
		MaxSubagents: a.concurrent,
		Policy:       &policy.Settings{Builtin: true, Fallback: "ask", User: a.rules},
		Extensions: []extension.Extension{daxa2a.New(daxa2a.Options{Subagent: scriptedSub, Remotes: a.remotes,
			CardTimeout: patience})},
	}
}

func (a agentsSession) open(t *testing.T) *agent.Session {
	t.Helper()
	s, err := agent.New(t.Context(), a.options(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func allowed(names ...string) policy.Rules {
	var r policy.Rules
	for _, n := range names {
		r.Allow = append(r.Allow, "peer("+n+")")
	}
	return r
}

func run(t *testing.T, s *agent.Session, r agent.Rules) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	end, err := driven(t, ctx, s, r, openresponses.UserText("go"))
	if err != nil {
		t.Fatal(err)
	}
	return outputs(end)
}

// An agent that answers in the call: its answer is the call's output, and
// agents lists it with what its card says.
func TestASendToAnAgentIsAnsweredAtOnce(t *testing.T) {
	t.Parallel()
	up := serve(t, echoing{})
	s := agentsSession{
		model: &chaining{calls: [][2]string{
			{daxa2a.AgentsTool, `{}`},
			{daxa2a.AgentSendTool, `{"agent":"painter","input":"hello"}`},
		}},
		remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, rules: allowed("painter"),
	}.open(t)
	got := run(t, s, agent.Rules{})
	if len(got) != 2 || !strings.Contains(got[0], `agent "painter"`) || !strings.Contains(got[0], "  | Paints things.") {
		t.Fatalf("outputs %q", got)
	}
	if !strings.Contains(got[1], `agent "painter"; task `) || !strings.Contains(got[1], " completed; ") || !strings.Contains(got[1], "  | echo: hello") {
		t.Errorf("agent_send = %q", got[1])
	}
}

// The card of an agent whose URL has a path is under it, or, where there is
// none, at the URL itself.
func TestAnAgentAtAPathIsReached(t *testing.T) {
	t.Parallel()
	for _, card := range []string{"/team/painter" + a2asrv.WellKnownAgentCardPath, "/team/painter"} {
		t.Run(card, func(t *testing.T) {
			t.Parallel()
			rpc := a2asrv.NewJSONRPCHandler(a2asrv.NewHandler(echoing{}))
			up := serveWith(t, echoing{}, serveOpts{route: func(w http.ResponseWriter, req *http.Request) bool {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == card:
					_ = json.NewEncoder(w).Encode(a2a.AgentCard{Name: "x", Description: "Paints things.", URL: "http://" + req.Host + "/rpc",
						Capabilities: a2a.AgentCapabilities{Streaming: true}, PreferredTransport: a2a.TransportProtocolJSONRPC})
				case req.URL.Path == "/rpc":
					rpc.ServeHTTP(w, req)
				default:
					http.NotFound(w, req)
				}
				return true
			}})
			s := agentsSession{model: &chaining{calls: [][2]string{{daxa2a.AgentSendTool, `{"agent":"painter","input":"hello"}`}}},
				remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL + "/team/painter"}}, rules: allowed("painter")}.open(t)
			if got := run(t, s, agent.Rules{}); len(got) != 1 || !strings.Contains(got[0], "  | echo: hello") {
				t.Errorf("agent_send = %q", got)
			}
		})
	}
}

// A send whose work goes on returns once the agent has named the task, and
// the answer is the call's late result, marked as the agent's words.
func TestASendThatGoesOnEndsAsALateResult(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	up := frontAgent(t, gated{release})
	var once sync.Once
	model := &chaining{calls: [][2]string{{daxa2a.AgentSendTool, `{"agent":"painter","input":"paint"}`}}}
	s := agentsSession{
		model: turnEnding{Streamer: model, handed: func(context.Context) error {
			once.Do(func() { close(release) })
			return nil
		}},
		remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, rules: allowed("painter"),
	}.open(t)
	got := run(t, s, agent.Rules{})
	if len(got) != 1 || !strings.Contains(got[0], `agent "painter"; task `) || !strings.Contains(got[0], " completed; ") || !strings.Contains(got[0], "  | done: paint") {
		t.Fatalf("the late result = %q", got)
	}
	// The call first returned the handed task.
	var first string
	for _, it := range s.Agent().State().Transcript {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			if _, late := openresponses.ItemLate(o); !late {
				first = o.Output.Text
			}
		}
	}
	if !strings.Contains(first, handedBack) {
		t.Errorf("the call returned %q", first)
	}
}

// A message and a cancel claim peer(<name>), which the user's rules allow,
// deny or are asked about; a read claims nothing, and a name no agent has or
// written in another case reaches nobody.
func TestThePolicyOfAnAgentsCall(t *testing.T) {
	t.Parallel()
	const send, cancel, read = daxa2a.AgentSendTool, daxa2a.AgentCancelTool, daxa2a.AgentReadTool
	const sendArgs, taskArgs = `{"agent":"painter","input":"x"}`, `{"agent":"painter","task":"nope"}`
	deny := policy.Rules{Deny: []string{"peer(painter)"}}
	for _, tc := range []struct {
		name, tool, args string
		rules            policy.Rules
		asked            string // what the person is asked, "" when not asked
		reaches          bool
		says             string
	}{
		{"send allowed", send, sendArgs, allowed("painter"), "", true, "echo: x"},
		{"send asks", send, sendArgs, policy.Rules{}, "send a message to the agent painter (http://127.0.0.1:", false, ""},
		{"send denied", send, sendArgs, deny, "", false, ""},
		{"cancel allowed", cancel, taskArgs, allowed("painter"), "", true, "knows no such task"},
		{"cancel asks", cancel, taskArgs, policy.Rules{}, "cancel a task of the agent painter (http://127.0.0.1:", false, ""},
		{"cancel denied", cancel, taskArgs, deny, "", false, ""},
		{"a read claims nothing", read, taskArgs, deny, "", true, "knows no such task"},
		{"the key in another case", send, `{"Agent":"painter","input":"x"}`, allowed("painter"), "", false, `argument "Agent" is "agent" in another case`},
		{"the key in another case, a read", read, `{"AGENT":"painter","task":"nope"}`, allowed("painter"), "", false, `argument "AGENT" is "agent" in another case`},
		{"a name no agent has", send, `{"agent":"nobody","input":"x"}`, policy.Rules{}, "", false, `there is no agent "nobody"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			requests := 0
			// The agent has a path of its own: another process may still ask at the
			// port, which was its agent's before, and those are not counted.
			const path = "/of-this-test"
			up := serveWith(t, echoing{}, serveOpts{
				endpoint: func(self string) string { return self + path },
				route: func(_ http.ResponseWriter, req *http.Request) bool {
					if req.URL.Path == path {
						mu.Lock()
						requests++
						mu.Unlock()
					}
					return false
				},
			})
			s := agentsSession{
				model:   &chaining{calls: [][2]string{{tc.tool, tc.args}}},
				remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, rules: tc.rules,
			}.open(t)
			var asked []string
			if _, err := driven(t, t.Context(), s, agent.Rules{Permit: func(_ *openresponses.FunctionCall, reason string) agent.PermitAnswer {
				asked = append(asked, reason)
				return agent.PermitAnswer{}
			}}, openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			switch {
			case tc.asked == "" && len(asked) != 0:
				t.Errorf("asked %q", asked)
			case tc.asked != "" && (len(asked) != 1 || !strings.Contains(asked[0], tc.asked)):
				t.Errorf("asked %q, want %q", asked, tc.asked)
			}
			mu.Lock()
			defer mu.Unlock()
			if (requests > 0) != tc.reaches {
				t.Errorf("the agent had %d requests, want some: %v", requests, tc.reaches)
			}
			if tc.says != "" && !strings.Contains(output(t, s), tc.says) {
				t.Errorf("the call said %q, want %q", output(t, s), tc.says)
			}
		})
	}
}

// An agent whose card cannot be fetched is named with the plain reason, to
// the model, by agents and by a call of it.
func TestAnAgentThatCouldNotBeConnectedIsNamedWithWhy(t *testing.T) {
	t.Parallel()
	up, gone := serve(t, echoing{}), unanswered(t)
	log := &logged{}
	s := agentsSession{
		model: &chaining{calls: [][2]string{
			{daxa2a.AgentsTool, `{}`},
			{daxa2a.AgentSendTool, `{"agent":"gone","input":"x"}`},
			{daxa2a.AgentReadTool, `{"agent":"gone","task":"t"}`},
			{daxa2a.CloseTool, `{"name":"painter"}`},
		}},
		remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}, {Name: "gone", URL: gone}},
		rules:   allowed("painter", "gone"), log: log,
	}.open(t)
	var asked []string
	got := run(t, s, agent.Rules{Permit: func(c *openresponses.FunctionCall, _ string) agent.PermitAnswer {
		asked = append(asked, c.Name)
		return agent.PermitAnswer{Allow: true}
	}})
	if len(got) != 4 {
		t.Fatalf("outputs %q", got)
	}
	const why = `the agent gone is configured, and could not be connected when the session started: it could not be reached, or its description could not be read`
	for i, want := range []string{
		why, why, why,
		"the agent painter was configured: only one you made can be closed",
	} {
		if !strings.Contains(got[i], want) {
			t.Errorf("output %d = %q, want %q in it", i, got[i], want)
		}
		if strings.Contains(got[i], gone) {
			t.Errorf("output %d holds the URL: %q", i, got[i])
		}
	}
	if !strings.Contains(got[0], `agent "painter"`) {
		t.Errorf("agents lacks the connected agent: %q", got[0])
	}
	if !strings.Contains(log.String(), "agent gone not offered: its agent card: ") {
		t.Errorf("notes %q", log.String())
	}
}

// The messages being worked on are at most max_subagents, and a message to a
// task already going takes no place.
func TestAnAgentsTasksAreCounted(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	up := frontAgent(t, gated{release})
	var once sync.Once
	s := agentsSession{
		model: &chaining{
			calls: [][2]string{
				{daxa2a.AgentSendTool, `{"agent":"painter","input":"one"}`},
				{daxa2a.AgentSendTool, `{"agent":"painter","input":"two"}`},
				{daxa2a.AgentSendTool, `{"agent":"painter","input":"more","task":"$TASK"}`},
			},
			last: func([]string) { once.Do(func() { close(release) }) },
		},
		remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, rules: allowed("painter"), concurrent: 1,
	}.open(t)
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	end, err := agent.Drive(ctx, s, agent.Rules{}, openresponses.UserText("go"))
	if err != nil {
		t.Fatal(err)
	}
	got := outputs(end)
	if len(got) < 3 {
		t.Fatalf("outputs %q", got)
	}
	if !strings.Contains(got[1], "1 messages to agents are being worked on") {
		t.Errorf("a second message = %q", got[1])
	}
	if !strings.Contains(got[2], "Sent. The answer comes with the task already running.") {
		t.Errorf("a message to the working task = %q", got[2])
	}
	if err := s.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
}

// joining is a session whose main conversation sends the agent "mine" and
// then has a created peer send a message to that same task. What the peer's
// agent_send said is given to said.
func joining(t *testing.T, up *served, said chan<- string) *agent.Session {
	t.Helper()
	main := &chaining{calls: [][2]string{
		{daxa2a.AgentSendTool, `{"agent":"painter","input":"mine"}`},
		{daxa2a.CreateTool, `{"name":"scout","description":"looks","instructions":"You are the ` + peerMarker + ` scout.","agents":["painter"]}`},
		{daxa2a.AgentSendTool, `{"agent":"scout","input":"join $TASK"}`},
	}}
	var once sync.Once
	model := modelFunc(func(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
		if !strings.Contains(req.Instructions, peerMarker) {
			return main.CreateStream(ctx, req, sink)
		}
		outs := callOutputs(req)
		if len(outs) == 0 {
			id := strings.TrimPrefix(lastSaid(req), "join ")
			args, _ := json.Marshal(map[string]string{"agent": "painter", "input": "scout's", "task": id})
			return scriptCall(req, sink, daxa2a.AgentSendTool, string(args))
		}
		once.Do(func() { said <- outs[0] })
		return agentSays(req, sink, "scout done")
	})
	return agentsSession{model: model, remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, rules: allowed("painter")}.open(t)
}

// A loop has its own tasks: a message a created peer sends to a task the
// main conversation began is followed for the peer, which is not told the
// answer comes with a task already running, as it would be were the loops'
// tasks one.
func TestEachLoopFollowsItsOwnTasks(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	up := frontAgent(t, gated{release})
	said := make(chan string, 1)
	s := joining(t, up, said)
	// The agent answers once it has the peer's message: until the task has
	// another event the peer's call does not return
	// (TestASendToAWorkingTaskTheLoopDoesNotFollowReturns).
	done := make(chan struct{})
	defer close(done)
	go func() {
		defer close(release)
		for up.sent() < 2 {
			select {
			case <-done:
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()
	run(t, s, agent.Rules{})
	select {
	case out := <-said:
		if !strings.Contains(out, `agent "painter"; task `) || strings.Contains(out, "already running") {
			t.Errorf("the peer's send = %q, want a follow of its own", out)
		}
	default:
		t.Error("the peer's send never returned")
	}
}

// A message to a working task the loop does not follow returns while the
// task works, as one to a task it does follow does.
func TestASendToAWorkingTaskTheLoopDoesNotFollowReturns(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	up := frontAgent(t, gated{release})
	said := make(chan string, 1)
	s := joining(t, up, said)
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	ran := make(chan struct{})
	go func() {
		defer close(ran)
		_, _ = driven(t, ctx, s, agent.Rules{}, openresponses.UserText("go"))
	}()
	select {
	case out := <-said:
		if strings.Contains(out, "was not taken") {
			t.Errorf("the peer's send = %q", out)
		}
	case <-time.After(patience):
		t.Errorf("the peer's send has not returned while the agent works (it was sent %d messages)", up.sent())
	}
	close(release)
	<-ran
}

type modelFunc func(context.Context, openresponses.Request, openresponses.EventSink) error

func (f modelFunc) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	return f(ctx, req, sink)
}

// An A2A caller's conversation has none of the configured agents: agents
// lists none, a send finds none, nobody is asked and nothing is sent.
func TestACallersLoopHasNoConfiguredAgents(t *testing.T) {
	t.Parallel()
	open := make(chan struct{})
	close(open)
	up := frontAgent(t, gated{open})
	caller := &chaining{calls: [][2]string{
		{daxa2a.AgentsTool, `{}`},
		{daxa2a.AgentSendTool, `{"agent":"painter","input":"x"}`},
	}}
	var mu sync.Mutex
	var read []string
	caller.last = func(outs []string) {
		mu.Lock()
		defer mu.Unlock()
		read = slices.Clone(outs)
	}
	s := agentsSession{model: caller, remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}}.open(t)
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	exec := fronta2a.New(s.PeerConfig(), fronta2a.WithRecorderFor(func(ctx context.Context, _ string, a *agentturn.Agent) (context.Context, func(), error) {
		p, err := s.OpenPeer(ctx, "")
		if err != nil {
			return nil, nil, err
		}
		return p.Attach(ctx, a, "A2A caller")
	}))
	t.Cleanup(func() { _ = exec.Close(context.Background()) })
	blocking := true
	if _, err := exec.RequestHandler().OnSendMessage(ctx, &a2a.MessageSendParams{
		Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.TextPart{Text: "go"}),
		Config:  &a2a.MessageSendConfig{Blocking: &blocking},
	}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(read) != 2 || !strings.Contains(read[0], "There are no agents.") || strings.Contains(read[0], "painter") || !strings.Contains(read[1], `there is no agent "painter"`) {
		t.Errorf("the caller's model read %q", read)
	}
	if n := up.sent(); n != 0 {
		t.Errorf("the agent was sent %d messages", n)
	}
}

// A task still going when the session closes goes on at the agent: nothing
// is cancelled there, the resumed session finds it again, a second close
// cancels nothing either, and its answer arrives.
//
// Serial: a wrong cancel has 300 ms to come, which under load it might not do.
func TestAnAgentsTaskOutlivesTheSessionAndIsFoundAgain(t *testing.T) {
	release := make(chan struct{})
	up := frontAgent(t, gated{release})
	a := agentsSession{
		model: turnEnding{Streamer: &chaining{calls: [][2]string{
			{daxa2a.AgentSendTool, `{"agent":"painter","input":"paint"}`},
			{daxa2a.AgentSendTool, `{"agent":"painter","input":"and the gate","task":"$TASK"}`},
		}}},
		remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, rules: allowed("painter"),
		store: agentsession.NewMemoryStore(), dir: t.TempDir(), udir: t.TempDir(),
	}
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	s := a.open(t)
	if _, err := agent.Drive(ctx, s, agent.Rules{}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	noCancel := func(when string) {
		t.Helper()
		// A cancel sent at the close would have arrived by now.
		time.Sleep(300 * time.Millisecond)
		if n := up.count("tasks/cancel"); n != 0 {
			t.Fatalf("%s: the agent had %d cancels", when, n)
		}
	}
	noCancel("after the first close")
	resume := func() *agent.Session {
		t.Helper()
		reads := up.count("tasks/get")
		r, err := agent.Resume(t.Context(), a.options(t), id)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { r.Close() })
		eventually(t, "the task to be read again", func() bool { return up.count("tasks/get") > reads })
		return r
	}
	again := resume()
	if err := again.Close(); err != nil {
		t.Fatal(err)
	}
	noCancel("after a close with the task found again")
	last := resume()
	// What finds it knows not when it began, so its end says no duration.
	for _, task := range last.Agent().Tasks() {
		if st, err := task.State(ctx); err != nil || !st.Created.IsZero() {
			t.Errorf("the task found again began %v, %v, want no time", st.Created, err)
		}
	}
	// The task found again is followed, so a message to it returns while the
	// agent still works.
	end, err := agent.Drive(ctx, last, agent.Rules{}, openresponses.UserText("well?"))
	if err != nil {
		t.Fatal(err)
	}
	if got := returnedIn(end); len(got) != 1 || !strings.Contains(got[0], "Sent. The answer comes with the task already running.") {
		t.Fatalf("a message to the task found again = %q", got)
	}
	close(release)
	if err := last.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := driven(t, ctx, last, agent.Rules{}, openresponses.UserText("and now?")); err != nil {
		t.Fatal(err)
	}
	var late []string
	for _, it := range last.Agent().State().Transcript {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			if _, is := openresponses.ItemLate(o); is {
				late = append(late, o.Output.Text)
			}
		}
	}
	// The agent's answer is to what it was last told.
	if len(late) != 1 || !strings.Contains(late[0], "  | done: and the gate") {
		t.Errorf("late results %q", late)
	}
	if n := up.sent(); n != 2 {
		t.Errorf("the agent was sent %d messages, want the two", n)
	}
}

// A task of an agent that cannot be reached as the session resumes is not
// lost: the record keeps it open, and the resume that reaches the agent finds
// it and takes its answer.
func TestATaskOfAnAgentOutOfReachIsNotLost(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	up := frontAgent(t, gated{release})
	a := agentsSession{
		model: turnEnding{Streamer: &chaining{calls: [][2]string{
			{daxa2a.AgentSendTool, `{"agent":"painter","input":"paint"}`},
		}}},
		remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, rules: allowed("painter"),
		store: agentsession.NewMemoryStore(), dir: t.TempDir(), udir: t.TempDir(),
	}
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	s := a.open(t)
	if _, err := agent.Drive(ctx, s, agent.Rules{}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	away := a
	away.remotes = []daxa2a.Remote{{Name: "painter", URL: unanswered(t)}}
	r, err := agent.Resume(ctx, away.options(t), id)
	if err != nil {
		t.Fatal(err)
	}
	// Nothing is waited for: this session has no way to the agent.
	if err := r.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}

	close(release)
	back, err := agent.Resume(ctx, a.options(t), id)
	if err != nil {
		t.Fatal(err)
	}
	defer back.Close()
	if err := back.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := driven(t, ctx, back, agent.Rules{}, openresponses.UserText("and now?")); err != nil {
		t.Fatal(err)
	}
	var late []string
	for _, it := range back.Agent().State().Transcript {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			if _, is := openresponses.ItemLate(o); is {
				late = append(late, o.Output.Text)
			}
		}
	}
	if len(late) != 1 || !strings.Contains(late[0], "  | done: paint") {
		t.Errorf("late results %q, want the agent's answer alone", late)
	}
}

// An interrupt cancels at the agent the task the interrupted run handed
// back, and leaves an earlier run's task going.
//
// Serial: a wrong cancel has 300 ms to come, which under load it might not do.
func TestAnInterruptCancelsTheRunsTaskAtTheAgent(t *testing.T) {
	up := frontAgent(t, gated{make(chan struct{})})
	handed := make(chan struct{})
	var once sync.Once
	var runs atomic.Int32
	s := agentsSession{
		model: turnEnding{Streamer: &chaining{calls: [][2]string{
			{daxa2a.AgentSendTool, `{"agent":"painter","input":"early"}`},
			{daxa2a.AgentSendTool, `{"agent":"painter","input":"late"}`},
		}},
			// The first run ends its turn; the second goes on until it is
			// interrupted.
			handed: func(ctx context.Context) error {
				if runs.Add(1) == 1 {
					return nil
				}
				once.Do(func() { close(handed) })
				<-ctx.Done()
				return ctx.Err()
			}},
		remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, rules: allowed("painter"),
	}.open(t)
	ctx, interrupt := context.WithCancel(t.Context())
	defer interrupt()
	if _, err := agent.Drive(ctx, s, agent.Rules{}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = agent.Drive(ctx, s, agent.Rules{}, openresponses.UserText("stay"))
	}()
	select {
	case <-handed:
	case <-time.After(patience):
		t.Fatal("the second run was handed no task")
	}
	if n := up.count("tasks/cancel"); n != 0 {
		t.Fatalf("cancelled %d times before the interrupt", n)
	}
	s.Abort()
	<-done
	eventually(t, "the cancel", func() bool { return up.count("tasks/cancel") > 0 })
	time.Sleep(300 * time.Millisecond)
	if n := up.count("tasks/cancel"); n != 1 {
		t.Errorf("%d cancels, want the interrupted run's alone", n)
	}
	going := 0
	for _, task := range s.Agent().Tasks() {
		select {
		case <-task.Done():
		default:
			going++
		}
	}
	if going != 1 {
		t.Errorf("%d tasks still working, want the earlier run's", going)
	}
}

// task_cancel cancels the agent's task and frees its place.
func TestAnAgentsTaskIsCancelledByTaskCancel(t *testing.T) {
	t.Parallel()
	up := frontAgent(t, gated{make(chan struct{})})
	model := &chaining{calls: [][2]string{{daxa2a.AgentSendTool, `{"agent":"painter","input":"one"}`}}}
	s := agentsSession{
		model:   turnEnding{Streamer: model},
		remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, rules: allowed("painter"), concurrent: 1,
	}.open(t)
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	if _, err := agent.Drive(ctx, s, agent.Rules{}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	held := s.Agent().Tasks()
	if len(held) != 1 {
		t.Fatalf("%d tasks held", len(held))
	}
	for _, task := range held {
		if err := task.Cancel(ctx); err != nil {
			t.Fatal(err)
		}
		<-task.Done()
	}
	eventually(t, "the cancel", func() bool { return up.count("tasks/cancel") == 1 })
	// Its late result starts a run of its own, maybe only now.
	rest(t, s)
	// The place is free: another message is taken.
	model.calls = append(model.calls, [2]string{daxa2a.AgentSendTool, `{"agent":"painter","input":"two"}`})
	end, err := agent.Drive(ctx, s, agent.Rules{}, openresponses.UserText("again"))
	if err != nil {
		t.Fatal(err)
	}
	// The cancelled task's late result may be among them.
	if got := outputs(end); !slices.ContainsFunc(got, func(o string) bool { return strings.Contains(o, handedBack) }) {
		t.Errorf("outputs %q, want the message sent", got)
	}
}

// dax's own agent tools claim what a2a-mcp's do: agent_create and agent_close
// run alone in their place in a batch, so a message in the batch that made an
// agent finds it, and a look at the agents, cut off, may be run again.
func TestTheAgentToolsClaimWhatTheServersDo(t *testing.T) {
	t.Parallel()
	s := agentsSession{model: &chaining{}}.open(t)
	for name, want := range map[string]struct{ barrier, again bool }{
		daxa2a.CreateTool:    {barrier: true},
		daxa2a.CloseTool:     {barrier: true},
		daxa2a.AgentsTool:    {again: true},
		daxa2a.AgentReadTool: {again: true},
		daxa2a.AgentSendTool: {},
	} {
		tl, ok := s.Kit.LookupTool(name)
		if !ok {
			t.Fatalf("no tool %s", name)
		}
		if got := agenttool.IsBarrier(tl); got != want.barrier {
			t.Errorf("%s is a barrier: %v, want %v", name, got, want.barrier)
		}
		if got := agenttool.ReplayOf(t.Context(), tl, json.RawMessage(`{"agent":"scout"}`)) == agenttool.ReplaySafe; got != want.again {
			t.Errorf("%s may run again: %v, want %v", name, got, want.again)
		}
	}
}
