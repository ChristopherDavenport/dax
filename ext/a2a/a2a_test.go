package a2a_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"github.com/ChristopherDavenport/agentconsole/toolview"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/a2aproject/a2a-go/a2a"
	"github.com/a2aproject/a2a-go/a2asrv"
	"github.com/a2aproject/a2a-go/a2asrv/eventqueue"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

func TestARemoteIsChecked(t *testing.T) {
	ok := daxa2a.Remote{Name: "reviewer", URL: "https://reviewer.example"}
	for _, tc := range []struct {
		name string
		edit func(*daxa2a.Remote)
		want string // "" passes
	}{
		{"https", func(*daxa2a.Remote) {}, ""},
		{"a path", func(r *daxa2a.Remote) { r.URL = "https://agents.example/reviewer" }, ""},
		{"http to localhost", func(r *daxa2a.Remote) { r.URL = "http://localhost:8080" }, ""},
		{"http to 127.0.0.1", func(r *daxa2a.Remote) { r.URL = "http://127.0.0.1:8080" }, ""},
		{"http to ::1", func(r *daxa2a.Remote) { r.URL = "http://[::1]:8080" }, ""},
		{"a peer with a token", func(r *daxa2a.Remote) { r.Relation, r.TokenEnv = "peer", "REVIEWER_TOKEN" }, ""},
		{"a subsession", func(r *daxa2a.Remote) { r.Relation = "subsession" }, ""},
		{"http elsewhere", func(r *daxa2a.Remote) { r.URL = "http://reviewer.example" }, "loopback"},
		{"another scheme", func(r *daxa2a.Remote) { r.URL = "ftp://reviewer.example" }, "https"},
		{"no host", func(r *daxa2a.Remote) { r.URL = "https:///x" }, "https"},
		{"credentials in the URL", func(r *daxa2a.Remote) { r.URL = "https://me:secret@reviewer.example" }, "token_env"},
		{"a query", func(r *daxa2a.Remote) { r.URL = "https://reviewer.example/?key=secret" }, "no query"},
		{"an empty name", func(r *daxa2a.Remote) { r.Name = "" }, "peer name"},
		{"a name with a space", func(r *daxa2a.Remote) { r.Name = "code review" }, "peer name"},
		{"a name starting with a digit", func(r *daxa2a.Remote) { r.Name = "1st" }, "peer name"},
		{"an MCP name", func(r *daxa2a.Remote) { r.Name = "mcp__x" }, "mcp__"},
		{"an unknown relation", func(r *daxa2a.Remote) { r.Relation = "child" }, "relation"},
		{"a token that is not a variable", func(r *daxa2a.Remote) { r.TokenEnv = "$TOKEN" }, "token_env"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := ok
			tc.edit(&r)
			err := r.Check()
			switch {
			case tc.want == "" && err != nil:
				t.Errorf("Check() = %v", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Errorf("Check() = %v, want an error about %q", err, tc.want)
			}
			if err != nil && strings.Contains(err.Error(), "secret") {
				t.Errorf("the error quotes a credential: %v", err)
			}
		})
	}
}

func TestTheExtension(t *testing.T) {
	// The peer and agent tools, the claim a message to an agent makes and
	// the claim of a created peer on another model are owned in every
	// session, with or without configured remotes; both claims ask until
	// a user's rule lifts them. No remote is a tool of its own; the
	// renderers of the tools they were are kept, for a session recorded
	// then. A created peer may be given the four peer tools. task_model,
	// the removed task tool's claim, is owned too, so a rule naming it
	// still builds; it is no tool, and is not named to a peer as refused.
	// The removed sub-agent tools are retired, and their calls still
	// drawn.
	tools := []string{daxa2a.CreateTool, daxa2a.SendTool, daxa2a.ListTool}
	agentTools := []string{daxa2a.AgentsTool, daxa2a.AgentSendTool, daxa2a.AgentReadTool, daxa2a.AgentCancelTool}
	claims := []string{daxa2a.PeerCall, "peer_files", daxa2a.ModelCall}
	owns := slices.Concat(tools, agentTools, []string{daxa2a.CloseTool}, claims, []string{"task_model"})
	none := daxa2a.New(daxa2a.Options{Subagent: scriptedSub})
	if none.Name != "dax-a2a" || !slices.Equal(none.Owns, owns) || none.Kit == nil || none.Tools != nil {
		t.Errorf("with no peers: %+v", none)
	}
	e := daxa2a.New(daxa2a.Options{Subagent: scriptedSub, Remotes: []daxa2a.Remote{{Name: "a", URL: "https://a.example"}, {Name: "b", URL: "https://b.example"}}})
	if !slices.Equal(e.Owns, owns) || e.Tools != nil || e.Kit == nil {
		t.Errorf("with peers: %+v", e)
	}
	if want := slices.Concat([]string{daxa2a.CreateTool, daxa2a.SendTool, daxa2a.CloseTool, daxa2a.ListTool}, agentTools, []string{"task_model"}); !slices.Equal(e.PeerTools, want) {
		t.Errorf("a peer may be given %v, want %v", e.PeerTools, want)
	}
	if want := []string{"task", "explore", "fork"}; !slices.Equal(e.Retired, want) {
		t.Errorf("retired %v, want %v", e.Retired, want)
	}
	for _, name := range e.Retired {
		if e.Renderers("")[name] == nil || e.Origins[name] != toolview.Harness {
			t.Errorf("a %s call of an older record is not drawn as the harness's", name)
		}
	}
	if p := e.Policy; !slices.Equal(p.Allow, slices.Concat(tools, agentTools, []string{"peer_close(peer:close:*)"})) || !slices.Equal(p.Ask, claims) || len(p.Deny) != 0 || !slices.Equal(e.Lifts, claims) {
		t.Errorf("ships rules %+v and lifts %v; a message to an agent asks by default", p, e.Lifts)
	}
	if r := e.Renderers(""); r["a"] == nil || r["b"] == nil {
		t.Errorf("renderers %v", r)
	}
}

// remote is an A2A agent in httptest: its card at the well-known path,
// JSON-RPC at the root, and the Authorization header of every request
// kept.
type remote struct {
	*httptest.Server
	mu   sync.Mutex
	auth []string
}

func serve(t *testing.T, exec a2asrv.AgentExecutor) *remote {
	return serveWith(t, exec, serveOpts{})
}

// serveOpts change what serve serves.
type serveOpts struct {
	// endpoint is the URL the card names, given the server's own; the
	// server's own when nil.
	endpoint func(self string) string
	// route answers a request before the card and the agent do, when it
	// returns true.
	route func(w http.ResponseWriter, req *http.Request) bool
	// tls serves https.
	tls bool
}

func serveWith(t *testing.T, exec a2asrv.AgentExecutor, o serveOpts) *remote {
	t.Helper()
	r := &remote{}
	card := &a2a.AgentCard{
		// A name unlike the tool's: the configured name is the tool's.
		Name: "Card Name", Description: "Paints things.",
		Capabilities: a2a.AgentCapabilities{Streaming: true}, PreferredTransport: a2a.TransportProtocolJSONRPC,
	}
	rpc := a2asrv.NewJSONRPCHandler(a2asrv.NewHandler(exec))
	h := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.auth = append(r.auth, req.Header.Get("Authorization"))
		r.mu.Unlock()
		if o.route != nil && o.route(w, req) {
			return
		}
		if req.URL.Path == a2asrv.WellKnownAgentCardPath {
			c := *card
			c.URL = r.URL
			if o.endpoint != nil {
				c.URL = o.endpoint(r.URL)
			}
			_ = json.NewEncoder(w).Encode(&c)
			return
		}
		rpc.ServeHTTP(w, req)
	})
	if o.tls {
		r.Server = httptest.NewTLSServer(h)
		tlsTransport = r.Client().Transport
		t.Cleanup(func() { tlsTransport = nil })
	} else {
		r.Server = httptest.NewServer(h)
	}
	// A message's task may still be followed when the test ends: its stream
	// is dropped, which Close would else wait for.
	t.Cleanup(func() { r.CloseClientConnections(); r.Close() })
	return r
}

// tlsTransport trusts the https test server serveWith last started,
// for open to give dax-a2a.
var tlsTransport http.RoundTripper

// requests is how many requests the server has had.
func (r *remote) requests() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.auth)
}

func (r *remote) authorizations() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.auth)
}

// echoing completes each task with its request.
type echoing struct{}

func (echoing) Execute(ctx context.Context, reqCtx *a2asrv.RequestContext, q eventqueue.Queue) error {
	ev := a2a.NewStatusUpdateEvent(reqCtx, a2a.TaskStateCompleted, a2a.NewMessageForTask(a2a.MessageRoleAgent, reqCtx, a2a.TextPart{Text: "echo: " + text(reqCtx.Message)}))
	ev.Final = true
	return q.Write(ctx, ev)
}

func (echoing) Cancel(context.Context, *a2asrv.RequestContext, eventqueue.Queue) error { return nil }

// stalling works until it is cancelled or released, and takes as long
// over the cancel as the test lets it: it answers a cancel only once
// released.
type stalling struct {
	started   chan a2a.TaskID
	cancelled chan a2a.TaskID
	release   chan struct{}
}

// newStalling is a stalling agent served; it is released before the
// server closes.
func newStalling(t *testing.T) (*stalling, *remote) {
	s := &stalling{started: make(chan a2a.TaskID, 4), cancelled: make(chan a2a.TaskID, 4), release: make(chan struct{})}
	r := serve(t, s)
	t.Cleanup(func() { close(s.release) })
	return s, r
}

func (s *stalling) Execute(ctx context.Context, reqCtx *a2asrv.RequestContext, q eventqueue.Queue) error {
	if err := q.Write(ctx, a2a.NewStatusUpdateEvent(reqCtx, a2a.TaskStateWorking, nil)); err != nil {
		return err
	}
	s.started <- reqCtx.TaskID
	select {
	case <-s.release:
	case <-time.After(10 * time.Second):
	}
	return nil
}

func (s *stalling) Cancel(ctx context.Context, reqCtx *a2asrv.RequestContext, q eventqueue.Queue) error {
	s.cancelled <- reqCtx.TaskID
	<-s.release
	ev := a2a.NewStatusUpdateEvent(reqCtx, a2a.TaskStateCanceled, nil)
	ev.Final = true
	return q.Write(ctx, ev)
}

// asking asks which colour on a task's first message, and paints with
// the answer when it comes on the same task.
type asking struct{ cancelled chan a2a.TaskID }

func (asking) Execute(ctx context.Context, reqCtx *a2asrv.RequestContext, q eventqueue.Queue) error {
	if reqCtx.StoredTask == nil {
		ev := a2a.NewStatusUpdateEvent(reqCtx, a2a.TaskStateInputRequired, a2a.NewMessageForTask(a2a.MessageRoleAgent, reqCtx, a2a.TextPart{Text: "which colour?"}))
		ev.Final = true
		return q.Write(ctx, ev)
	}
	ev := a2a.NewStatusUpdateEvent(reqCtx, a2a.TaskStateCompleted, a2a.NewMessageForTask(a2a.MessageRoleAgent, reqCtx, a2a.TextPart{Text: "painted " + text(reqCtx.Message)}))
	ev.Final = true
	return q.Write(ctx, ev)
}

func (a asking) Cancel(ctx context.Context, reqCtx *a2asrv.RequestContext, q eventqueue.Queue) error {
	// A test that does not watch for cancels gives no channel.
	select {
	case a.cancelled <- reqCtx.TaskID:
	default:
	}
	ev := a2a.NewStatusUpdateEvent(reqCtx, a2a.TaskStateCanceled, nil)
	ev.Final = true
	return q.Write(ctx, ev)
}

func text(m *a2a.Message) string {
	var b strings.Builder
	for _, p := range m.Parts {
		if t, ok := p.(a2a.TextPart); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}

// scripted makes the calls in order, one per model call, then answers.
type scripted struct{ calls [][2]string }

func (m *scripted) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	step := 0
	for _, it := range sentInput(req) {
		if _, ok := it.(*openresponses.FunctionCallOutput); ok {
			step++
		}
	}
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	if step < len(m.calls) {
		call, err := em.FunctionCall("", m.calls[step][0])
		if err != nil {
			return err
		}
		if err := call.Arguments(m.calls[step][1]); err != nil {
			return err
		}
		if err := call.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text("done"); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// logged collects the session's notes.
type logged struct {
	mu    sync.Mutex
	notes []string
}

func (l *logged) log(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.notes = append(l.notes, fmt.Sprintf(format, args...))
}

func (l *logged) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.notes, "\n")
}

// open is a session of dax-a2a over remotes, whose model sends input to
// the first remote once, through agent_send, under the policy's default
// of asking and the user's allow rules. With no input the model lists
// the agents instead (offered).
func open(t *testing.T, remotes []daxa2a.Remote, allow []string, input string, extra ...extension.Extension) (*agent.Session, *logged) {
	t.Helper()
	var log logged
	model := &scripted{}
	if len(remotes) > 0 && input != "" {
		model.calls = [][2]string{{daxa2a.AgentSendTool, agentSend(remotes[0].Name, input)}}
	} else {
		model.calls = [][2]string{{daxa2a.AgentsTool, `{}`}}
	}
	o := agent.Options{
		Model: "scripted", Streamer: turnEnding{Streamer: model},
		Dir: t.TempDir(), UserDir: t.TempDir(),
		Store:      agentsession.NewMemoryStore(),
		Policy:     &policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: allow}},
		Extensions: append([]extension.Extension{daxa2a.New(daxa2a.Options{Subagent: scriptedSub, Remotes: remotes, CardTimeout: 2 * time.Second}.WithTransport(tlsTransport))}, extra...),
		Log:        log.log,
	}
	s, err := agent.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, &log
}

// agentSend is agent_send's arguments.
func agentSend(agent, input string) string {
	args, _ := json.Marshal(map[string]string{"agent": agent, "input": input})
	return string(args)
}

// offered are the configured agents the session can address, as agents
// lists them: the model of a session opened with no input calls agents.
func offered(t *testing.T, s *agent.Session) []string {
	t.Helper()
	if _, err := driven(t, t.Context(), s, agent.Rules{}, openresponses.UserText("list")); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, line := range strings.Split(output(t, s), "\n") {
		if rest, ok := strings.CutPrefix(line, `agent "`); ok {
			name, _, _ := strings.Cut(rest, `"`)
			names = append(names, name)
		}
	}
	return names
}

// output is what the session's first call came to: its late result where it
// has one.
func output(t *testing.T, s *agent.Session) string {
	t.Helper()
	for _, it := range came(s.Agent().State().Transcript, 0) {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			return o.Output.Text
		}
	}
	t.Fatal("no call output in the transcript")
	return ""
}

// Each peer whose card is fetched is one tool, by the configured name;
// one whose card cannot be fetched, or whose token is not set, is not
// offered, and the session says why once, never with the token.
func TestEachPeerIsOfferedOrSaysWhyNot(t *testing.T) {
	up := serve(t, echoing{})
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	t.Setenv("PEER_TOKEN", "s3cret-token")
	t.Setenv("UNSET_TOKEN", "")
	s, log := open(t, []daxa2a.Remote{
		{Name: "painter", URL: up.URL},
		{Name: "gone", URL: down.URL},
		{Name: "keyless", URL: up.URL, TokenEnv: "UNSET_TOKEN"},
		{Name: "keyed", URL: up.URL, TokenEnv: "PEER_TOKEN", Relation: daxa2a.Peer},
	}, nil, "")
	names := offered(t, s)
	for _, want := range []string{"painter", "keyed"} {
		if !slices.Contains(names, want) {
			t.Errorf("tools %v lack %s", names, want)
		}
	}
	for _, not := range []string{"gone", "keyless", "card_name"} {
		if slices.Contains(names, not) {
			t.Errorf("tools %v offer %s", names, not)
		}
	}
	notes := log.String()
	if strings.Count(notes, "peer gone not offered") != 1 || strings.Count(notes, "peer keyless not offered: $UNSET_TOKEN") != 1 {
		t.Errorf("notes %q, want each peer not offered said once", notes)
	}
	if strings.Contains(notes, "s3cret") {
		t.Errorf("the notes carry the token: %q", notes)
	}
}

// A model is told why a configured peer is not offered in plain words,
// with no URL, variable name or library error; the person's note keeps
// the cause.
func TestWhyAPeerIsNotOfferedInAModelsWords(t *testing.T) {
	up := serve(t, echoing{})
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	elsewhere := serveWith(t, echoing{}, serveOpts{endpoint: func(string) string { return "http://peer.invalid/rpc" }})
	mute := serveWith(t, echoing{}, serveOpts{endpoint: func(string) string { return "" }})
	t.Setenv("UNSET_TOKEN", "")
	for _, c := range []struct {
		name, plain, note string
		remote            daxa2a.Remote
	}{
		{"no token", "its token is not set", "$UNSET_TOKEN", daxa2a.Remote{Name: "painter", URL: up.URL, TokenEnv: "UNSET_TOKEN"}},
		{"no card", "it could not be reached, or its description could not be read", "its agent card: ", daxa2a.Remote{Name: "painter", URL: down.URL}},
		{"no endpoint", "it takes no messages this program can send", "no JSON-RPC endpoint", daxa2a.Remote{Name: "painter", URL: mute.URL}},
		{"another address", "its description names another address than its own", "peer.invalid", daxa2a.Remote{Name: "painter", URL: elsewhere.URL}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.name == "no endpoint" || c.name == "another address" {
				t.Skip("a2a-mcp's connect.Dial gives no error that tells this apart from a card that could not be read")
			}
			model := &scripted{calls: [][2]string{{daxa2a.AgentsTool, `{}`}, {daxa2a.AgentSendTool, agentSend("painter", "hi")}}}
			var log logged
			s, err := agent.New(t.Context(), agent.Options{
				Model: "scripted", Streamer: model, Dir: t.TempDir(), UserDir: t.TempDir(),
				Store: agentsession.NewMemoryStore(), Log: log.log,
				Extensions: []extension.Extension{daxa2a.New(daxa2a.Options{Subagent: scriptedSub, Remotes: []daxa2a.Remote{c.remote}})},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			end, err := driven(t, t.Context(), s, agent.Rules{}, openresponses.UserText("go"))
			if err != nil {
				t.Fatal(err)
			}
			read := outputs(end)
			if len(read) != 2 {
				t.Fatalf("outputs %q", read)
			}
			for _, out := range read {
				if !strings.Contains(out, "when the session started: "+c.plain) {
					t.Errorf("the model reads %q, want %q", out, c.plain)
				}
				for _, not := range []string{"://", "UNSET_TOKEN", "peer.invalid", "agent card", "JSON-RPC"} {
					if strings.Contains(out, not) {
						t.Errorf("the model reads %q, which holds %q", out, not)
					}
				}
			}
			if !strings.Contains(log.String(), "peer painter not offered: ") || !strings.Contains(log.String(), c.note) {
				t.Errorf("the note %q lacks the cause %q", log.String(), c.note)
			}
		})
	}
}

// A card that cannot be fetched in time does not hold the session up.
func TestASlowCardIsNotWaitedOn(t *testing.T) {
	block := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(slow.Close)
	t.Cleanup(func() { close(block) })
	start := time.Now()
	ext := daxa2a.New(daxa2a.Options{Subagent: scriptedSub, Remotes: []daxa2a.Remote{{Name: "slow", URL: slow.URL}}, CardTimeout: 200 * time.Millisecond})
	var log logged
	s, err := agent.New(context.Background(), agent.Options{
		Model: "scripted", Streamer: &scripted{}, Dir: t.TempDir(), UserDir: t.TempDir(),
		Store: agentsession.NewMemoryStore(), Extensions: []extension.Extension{ext}, Log: log.log,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("the session waited %v on a card", d)
	}
	if !strings.Contains(log.String(), "peer slow not offered") {
		t.Errorf("notes %q", log.String())
	}
}

// A call to a remote agent reaches an open world, whose answer may say
// anything: the run that made it is told so to an AfterRun hook, which
// is what turns a background memory pass's auto into propose. (#160)
func TestACallToARemoteIsOpenWorld(t *testing.T) {
	up := serve(t, echoing{})
	got := make(chan extension.Run, 2)
	watcher := extension.Extension{Name: "watcher", AfterRun: func(extension.Env) (func(context.Context, extension.Run), error) {
		return func(_ context.Context, r extension.Run) { got <- r }, nil
	}}
	s, _ := open(t, []daxa2a.Remote{{Name: "painter", URL: up.URL}}, []string{"peer(painter)"}, "paint the fence", watcher)
	if _, err := driven(t, t.Context(), s, agent.Rules{}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-got:
		if !slices.Equal(r.Calls, []string{daxa2a.AgentSendTool}) || !r.OpenWorld {
			t.Errorf("the hook was told %+v; want the message to painter, open-world", r)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the hook was not told about the run")
	}
}

// A call the user's rules do not allow asks, as any extension's tool's;
// one they allow runs, carrying the token to the configured origin
// only.
func TestACallAsksThenCompletes(t *testing.T) {
	up := serve(t, echoing{})
	t.Setenv("PEER_TOKEN", "s3cret-token")
	remotes := []daxa2a.Remote{{Name: "painter", URL: up.URL, TokenEnv: "PEER_TOKEN"}}

	t.Run("asks by default", func(t *testing.T) {
		s, _ := open(t, remotes, nil, "paint the fence")
		var asked []string
		end, err := driven(t, t.Context(), s, agent.Rules{Permit: func(c *openresponses.FunctionCall, reason string) agent.PermitAnswer {
			asked = append(asked, c.Name)
			t.Logf("asked about %s %s: %s", c.Name, c.Arguments, reason)
			return agent.PermitAnswer{}
		}}, openresponses.UserText("go"))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(asked, []string{daxa2a.AgentSendTool}) || end.Reason != agentturn.ReasonDone {
			t.Errorf("asked about %v, ended %s", asked, end.Reason)
		}
	})

	t.Run("allowed, it completes", func(t *testing.T) {
		s, log := open(t, remotes, []string{"peer(painter)"}, "paint the fence")
		if _, err := driven(t, t.Context(), s, agent.Rules{}, openresponses.UserText("go")); err != nil {
			t.Fatal(err)
		}
		if got := output(t, s); !strings.Contains(got, "  | echo: paint the fence") {
			t.Errorf("output %q", got)
		}
		for _, a := range up.authorizations() {
			if a != "Bearer s3cret-token" {
				t.Errorf("a request carried Authorization %q", a)
			}
		}
		rd := s.Recorder().Store().(agentsession.Reader)
		sess, err := rd.Read(t.Context(), s.ID())
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range sess.Entries() {
			if b, _ := json.Marshal(e); strings.Contains(string(b), "s3cret") {
				t.Errorf("the record carries the token: %s", b)
			}
		}
		if strings.Contains(log.String(), "s3cret") {
			t.Errorf("the notes carry the token")
		}
	})
}

// The card, not the user, names the endpoint, so a card that sends the
// work to another origin (another port here, a host over http, this
// machine for an https peer) is not offered, and nothing is sent there.
func TestACardNamingAnotherOriginIsNotOffered(t *testing.T) {
	other := serve(t, echoing{})
	t.Setenv("PEER_TOKEN", "s3cret-token")
	for _, tc := range []struct {
		name string
		o    serveOpts
	}{
		{"another port on this machine", serveOpts{endpoint: func(string) string { return other.URL }}},
		{"http to another host", serveOpts{endpoint: func(string) string { return "http://peer.invalid" }}},
		{"this machine, named by an https peer", serveOpts{tls: true, endpoint: func(string) string { return other.URL }}},
		{"another scheme at the same host and port", serveOpts{tls: true, endpoint: func(self string) string { return strings.Replace(self, "https:", "http:", 1) }}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := other.requests()
			card := serveWith(t, echoing{}, tc.o)
			s, log := open(t, []daxa2a.Remote{{Name: "painter", URL: card.URL, TokenEnv: "PEER_TOKEN"}}, []string{"peer(painter)"}, "paint")
			if _, err := driven(t, t.Context(), s, agent.Rules{}, openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			if got := output(t, s); !strings.Contains(got, "could not be connected when the session started") {
				t.Errorf("output %q: a message went to a peer whose card names another origin", got)
			}
			if n := strings.Count(log.String(), "peer painter not offered: its agent card: the card names no endpoint at"); n != 1 {
				t.Errorf("notes %q, want the endpoint named once", log.String())
			}
			if other.requests() != before {
				t.Error("a request reached the other origin")
			}
		})
	}
}

// A redirect to another origin is not followed, on the card's fetch or
// on a call, since Go's client would carry the token to a subdomain, to
// another port, or from https to http; one within the origin is.
func TestARedirectToAnotherOriginIsNotFollowed(t *testing.T) {
	other := serve(t, echoing{})
	t.Setenv("PEER_TOKEN", "s3cret-token")
	away := func(path string) func(http.ResponseWriter, *http.Request) bool {
		return func(w http.ResponseWriter, req *http.Request) bool {
			if req.URL.Path != path || req.URL.Query().Get("moved") != "" {
				return false
			}
			http.Redirect(w, req, other.URL+path, http.StatusTemporaryRedirect)
			return true
		}
	}

	t.Run("the card", func(t *testing.T) {
		before := other.requests()
		card := serveWith(t, echoing{}, serveOpts{route: away(a2asrv.WellKnownAgentCardPath)})
		s, log := open(t, []daxa2a.Remote{{Name: "painter", URL: card.URL, TokenEnv: "PEER_TOKEN"}}, nil, "")
		if slices.Contains(offered(t, s), "painter") || !strings.Contains(log.String(), "a redirect from ") {
			t.Errorf("tools %v, notes %q", offered(t, s), log.String())
		}
		if other.requests() != before {
			t.Error("the card's fetch followed the redirect")
		}
	})

	t.Run("a call", func(t *testing.T) {
		before := other.requests()
		up := serveWith(t, echoing{}, serveOpts{route: away("/")})
		s, _ := open(t, []daxa2a.Remote{{Name: "painter", URL: up.URL, TokenEnv: "PEER_TOKEN"}}, []string{"peer(painter)"}, "paint")
		if _, err := driven(t, t.Context(), s, agent.Rules{}, openresponses.UserText("go")); err != nil {
			t.Fatal(err)
		}
		got := output(t, s)
		if !strings.Contains(got, "a redirect from ") || !strings.Contains(got, " is not followed") {
			t.Errorf("output %q, want the redirect refused", got)
		}
		if other.requests() != before {
			t.Error("the call followed the redirect")
		}
		noToken(t, s)
		t.Run("and the model reads no URL", func(t *testing.T) {
			t.Skip("a2a-mcp gives the model the library's error as it is, which holds the URLs")
			if strings.Contains(got, "://") {
				t.Errorf("output %q holds a URL", got)
			}
		})
	})

	t.Run("within the origin", func(t *testing.T) {
		var up *remote
		up = serveWith(t, echoing{}, serveOpts{route: func(w http.ResponseWriter, req *http.Request) bool {
			if req.URL.Path != a2asrv.WellKnownAgentCardPath || req.URL.Query().Get("moved") != "" {
				return false
			}
			http.Redirect(w, req, up.URL+a2asrv.WellKnownAgentCardPath+"?moved=1", http.StatusTemporaryRedirect)
			return true
		}})
		s, log := open(t, []daxa2a.Remote{{Name: "painter", URL: up.URL, TokenEnv: "PEER_TOKEN"}}, nil, "")
		if !slices.Contains(offered(t, s), "painter") {
			t.Errorf("tools %v, notes %q: a redirect within the origin was refused", offered(t, s), log.String())
		}
	})
}

// noToken fails when the session's record carries the token.
func noToken(t *testing.T, s *agent.Session) {
	t.Helper()
	rd := s.Recorder().Store().(agentsession.Reader)
	sess, err := rd.Read(t.Context(), s.ID())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range sess.Entries() {
		if b, _ := json.Marshal(e); strings.Contains(string(b), "s3cret") {
			t.Errorf("the record carries the token: %s", b)
		}
	}
}

// contexts records the context of each message the agent is sent.
type contexts struct {
	asking
	mu   *sync.Mutex
	seen *[]string
}

func (c contexts) Execute(ctx context.Context, reqCtx *a2asrv.RequestContext, q eventqueue.Queue) error {
	c.mu.Lock()
	*c.seen = append(*c.seen, reqCtx.ContextID)
	c.mu.Unlock()
	return c.asking.Execute(ctx, reqCtx, q)
}

// An agent's question is the call's result, a send naming the task answers
// it, and no person is asked. A later message goes in the context the agent
// named.
func TestTheRemotesQuestionIsTheCallsResult(t *testing.T) {
	t.Setenv("PEER_TOKEN", "s3cret-token")
	var mu sync.Mutex
	var seen []string
	agentSide := asking{cancelled: make(chan a2a.TaskID, 4)}
	up := serve(t, contexts{asking: agentSide, mu: &mu, seen: &seen})
	model := &chaining{calls: [][2]string{
		{daxa2a.AgentSendTool, agentSend("painter", "paint the fence")},
		{daxa2a.AgentSendTool, `{"agent":"painter","input":"blue","task":"$TASK"}`},
		{daxa2a.AgentSendTool, `{"agent":"painter","input":"now the gate","context":"$CONTEXT"}`},
	}}
	s, _ := open(t, []daxa2a.Remote{{Name: "painter", URL: up.URL, TokenEnv: "PEER_TOKEN"}}, nil, "")
	s.Close()
	s, err := agent.New(t.Context(), agent.Options{
		Model: "scripted", Streamer: turnEnding{Streamer: model}, Dir: t.TempDir(), UserDir: t.TempDir(),
		Store:  agentsession.NewMemoryStore(),
		Policy: &policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{"peer(painter)"}}},
		Extensions: []extension.Extension{daxa2a.New(daxa2a.Options{Subagent: scriptedSub, CardTimeout: 2 * time.Second,
			Remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL, TokenEnv: "PEER_TOKEN"}}})},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	var asked []agentturn.Question
	rules := agent.Rules{Reply: func(q agentturn.Question) agenttool.Answer {
		asked = append(asked, q)
		return agenttool.Answer{Action: agenttool.ActionAccept}
	}}
	end, err := driven(t, t.Context(), s, rules, openresponses.UserText("go"))
	if err != nil {
		t.Fatal(err)
	}
	got := outputs(end)
	if len(asked) != 0 {
		t.Errorf("the person was asked %+v", asked)
	}
	if len(got) != 3 || !strings.Contains(got[0], " input-required; ") || !strings.Contains(got[0], "  | which colour?") {
		t.Fatalf("outputs %q", got)
	}
	if !strings.Contains(got[1], "  | painted blue") {
		t.Errorf("the reply gave %q", got[1])
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 3 || seen[1] != seen[0] || seen[2] != seen[0] {
		t.Errorf("the messages were sent in the contexts %q", seen)
	}
	noToken(t, s)
}

// The session's close leaves an agent's task that waits on a question as it
// is: nothing is cancelled at the agent.
func TestASessionsCloseLeavesAnAgentsWaitingTask(t *testing.T) {
	t.Setenv("PEER_TOKEN", "s3cret-token")
	agentSide := asking{cancelled: make(chan a2a.TaskID, 4)}
	up := serve(t, agentSide)
	s, _ := open(t, []daxa2a.Remote{{Name: "painter", URL: up.URL, TokenEnv: "PEER_TOKEN"}}, []string{"peer(painter)"}, "paint")
	if _, err := driven(t, t.Context(), s, agent.Rules{}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	if got := output(t, s); !strings.Contains(got, " input-required; ") {
		t.Fatalf("the task does not wait: %q", got)
	}
	s.Close()
	select {
	case id := <-agentSide.cancelled:
		t.Errorf("the waiting task %s was cancelled", id)
	case <-time.After(time.Second):
	}
}

// What the session notes of a peer is cleaned of escape sequences: a
// card's status line is the remote's text.
func TestANoteCarriesNoEscapes(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = bufio.NewReader(c).ReadString('\n')
				_, _ = io.WriteString(c, "HTTP/1.1 503 \x1b]0;pwned\x07\x1b[2Jgone\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			}()
		}
	}()
	s, log := open(t, []daxa2a.Remote{{Name: "painter", URL: "http://" + ln.Addr().String()}}, nil, "")
	notes := log.String()
	if slices.Contains(offered(t, s), "painter") || !strings.Contains(notes, "peer painter not offered") || !strings.Contains(notes, "gone") {
		t.Fatalf("tools %v, notes %q", offered(t, s), notes)
	}
	if strings.ContainsAny(notes, "\x1b\x07") {
		t.Errorf("the note carries control characters: %q", notes)
	}
}

// No agent is a tool of its own, so one may be named like another
// extension's tool: it is addressed through agent_send, by its name. What
// fails the session's start is a name configured twice, since the name
// is how a peer is addressed.
func TestAPeerIsNamedOnce(t *testing.T) {
	up := serve(t, echoing{})
	t.Run("like another tool", func(t *testing.T) {
		s, _ := open(t, []daxa2a.Remote{{Name: "read", URL: up.URL}}, []string{"peer(read)"}, "paint", coding.New(0))
		if _, err := driven(t, t.Context(), s, agent.Rules{}, openresponses.UserText("go")); err != nil {
			t.Fatal(err)
		}
		if got := output(t, s); !strings.Contains(got, "  | echo: paint") {
			t.Errorf("output %q", got)
		}
	})
	t.Run("twice", func(t *testing.T) {
		_, err := agent.New(context.Background(), agent.Options{
			Model: "scripted", Streamer: &scripted{}, Dir: t.TempDir(), UserDir: t.TempDir(), Store: agentsession.NewMemoryStore(),
			Extensions: []extension.Extension{daxa2a.New(daxa2a.Options{Subagent: scriptedSub, Remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}, {Name: "painter", URL: up.URL}}})},
		})
		if err == nil || !strings.Contains(err.Error(), "peer painter is configured twice") {
			t.Errorf("err = %v", err)
		}
	})
}

// A card is read up to a bound: one past it is not offered.
func TestABigCardIsNotRead(t *testing.T) {
	big := serveWith(t, echoing{}, serveOpts{route: func(w http.ResponseWriter, req *http.Request) bool {
		if req.URL.Path != a2asrv.WellKnownAgentCardPath {
			return false
		}
		_, _ = io.WriteString(w, `{"name":"x","description":"`+strings.Repeat("x", 2<<20)+`"}`)
		return true
	}})
	s, log := open(t, []daxa2a.Remote{{Name: "painter", URL: big.URL}}, nil, "")
	if slices.Contains(offered(t, s), "painter") || !strings.Contains(log.String(), "the card is larger than") {
		t.Errorf("tools %v, notes %q", offered(t, s), log.String())
	}
}
