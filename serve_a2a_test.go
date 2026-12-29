package dax

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	"github.com/ChristopherDavenport/agentturn/front/control"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/a2aproject/a2a-go/a2a"
	"github.com/a2aproject/a2a-go/a2aclient"
	"github.com/a2aproject/a2a-go/a2asrv"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/ext/skills"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// The tokens an A2A rig serves: serve's own, for the control and the
// store, and two A2A tokens, alice's and bob's.
const (
	serveTok   = "serve-token-not-on-the-card"
	aliceToken = "alice-token-not-on-the-card"
	bobToken   = "bob-token-not-on-the-card"
)

// a2aServed is a session served with front/a2a beside its control, on
// an httptest server, to two A2A principals.
type a2aServed struct {
	t     *testing.T
	rig   *tuiRig
	url   string
	dir   string // where the conversations are kept
	peers *a2aPeers
	close func()
}

func startA2A(t *testing.T, m *steps, rules policy.Rules, escalate bool) *a2aServed {
	t.Helper()
	return serveA2A(t, startRig(t, m, rules, nil, nil, false), escalate, t.TempDir())
}

// serveA2A serves rig's session with front/a2a, its conversations kept
// in dir, and holds its questions for whoever attaches, as dax serve
// does; close stops it, as a restart would.
func serveA2A(t *testing.T, rig *tuiRig, escalate bool, dir string) *a2aServed {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	url := "http://" + srv.Listener.Addr().String()
	stop, cancel := context.WithCancel(context.Background())
	peers, err := newA2APeers(rig.sess, a2aOptions{
		version: "test", dir: dir,
		tokens:   map[string]string{aliceToken: "alice", bobToken: "bob"},
		escalate: escalate, stop: stop,
	})
	if err != nil {
		t.Fatal(err)
	}
	h, closeStore := serveHandler(rig.sess, rig.dir, serveTok, peers, func(error) {}, sessionEnd{})
	srv.Config.Handler = h
	srv.Start()
	answering := rig.sess.Answering()
	var once sync.Once
	s := &a2aServed{t: t, rig: rig, url: url, dir: dir, peers: peers, close: func() {
		once.Do(func() {
			cancel()
			peers.close(5 * time.Second)
			closeStore()
			srv.Close()
			answering()
		})
	}}
	t.Cleanup(s.close)
	return s
}

// bearer sends a token on every call.
type bearer struct {
	a2aclient.PassthroughInterceptor
	token string
}

func (b bearer) Before(ctx context.Context, req *a2aclient.Request) (context.Context, error) {
	if b.token != "" {
		req.Meta.Append("Authorization", "Bearer "+b.token)
	}
	return ctx, nil
}

// client is an A2A client of the served endpoint, sending token.
func (s *a2aServed) client(token string) *a2aclient.Client {
	s.t.Helper()
	card := &a2a.AgentCard{URL: s.url + a2aPath, PreferredTransport: a2a.TransportProtocolJSONRPC, ProtocolVersion: string(a2a.Version)}
	c, err := a2aclient.NewFromCard(s.t.Context(), card,
		a2aclient.WithJSONRPCTransport(http.DefaultClient), a2aclient.WithInterceptors(bearer{token: token}))
	if err != nil {
		s.t.Fatal(err)
	}
	return c
}

// get is a GET of url with token (none for ""), the request changed by
// tweak, and its status, body and headers.
func get(t *testing.T, hc *http.Client, url, token string, tweak func(*http.Request)) (int, []byte, http.Header) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if tweak != nil {
		tweak(req)
	}
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, body, resp.Header
}

// cardOf decodes a card.
func cardOf(t *testing.T, body []byte) a2a.AgentCard {
	t.Helper()
	var card a2a.AgentCard
	if err := json.Unmarshal(body, &card); err != nil {
		t.Fatalf("the card: %v: %s", err, body)
	}
	return card
}

// say is a user's message in the conversation contextID.
func say(contextID, text string) *a2a.Message {
	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.TextPart{Text: text})
	msg.ContextID = contextID
	return msg
}

// send sends msg and waits for the task it answers.
func send(t *testing.T, c *a2aclient.Client, msg *a2a.Message) (*a2a.Task, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	res, err := c.SendMessage(ctx, &a2a.MessageSendParams{Message: msg})
	if err != nil {
		return nil, err
	}
	task, ok := res.(*a2a.Task)
	if !ok {
		t.Fatalf("the answer is a %T, want a task", res)
	}
	return task, nil
}

// artifactText is the text of a task's artifacts.
func artifactText(task *a2a.Task) string {
	var b strings.Builder
	for _, a := range task.Artifacts {
		for _, p := range a.Parts {
			if tp, ok := p.(a2a.TextPart); ok {
				b.WriteString(tp.Text)
			}
		}
	}
	return b.String()
}

// session is the session that records the conversation contextID, as
// the store holds it now.
func (s *a2aServed) session(contextID string) *agentsession.Session {
	s.t.Helper()
	id, err := s.peers.store.sessionOf(contextID)
	if err != nil || id == "" {
		s.t.Fatalf("no session records %s: %v", contextID, err)
	}
	sess, err := s.rig.sess.Recorder().Store().Open(s.t.Context(), id)
	if err != nil {
		s.t.Fatal(err)
	}
	return sess
}

// triggers are the triggers of the runs a session holds.
func triggers(sess *agentsession.Session) []string {
	var out []string
	for _, e := range sess.Entries() {
		if r, ok := e.(*agentsession.RunEntry); ok && r.Trigger != nil {
			out = append(out, r.Trigger.Kind+"/"+r.Trigger.Ref)
		}
	}
	return out
}

// decisions are the decisions a session holds, as verdict by: reason.
func decisions(sess *agentsession.Session) []string {
	var out []string
	for _, e := range sess.Entries() {
		if d, ok := e.(*agentsession.DecisionEntry); ok {
			out = append(out, d.Verdict+" by "+d.By+": "+d.Reason)
		}
	}
	return out
}

// An A2A caller's conversation is a session of its own: its messages
// and the run they started are recorded there, under the caller's
// principal, the session is listed with the project's, a second message
// continues it, and nothing of it is written into the served session.
func TestAnA2AConversationIsASessionOfItsOwn(t *testing.T) {
	t.Parallel()
	s := startA2A(t, &steps{}, policy.Rules{}, false)
	alice := s.client(aliceToken)
	for _, text := range []string{"hello", "and again"} {
		task, err := send(t, alice, say("c1", text))
		if err != nil {
			t.Fatal(err)
		}
		if task.Status.State != a2a.TaskStateCompleted || !strings.Contains(artifactText(task), "all done") {
			t.Fatalf("%q: task %s %q, want completed with the reply", text, task.Status.State, artifactText(task))
		}
	}
	sess := s.session("c1")
	if sess.ID() == s.rig.sess.ID() {
		t.Fatal("the conversation was recorded in the served session")
	}
	if got := userTexts(sess); !slices.Equal(got, []string{"hello", "and again"}) {
		t.Errorf("the conversation's session holds %q", got)
	}
	if got := triggers(sess); !slices.Equal(got, []string{"a2a/alice", "a2a/alice"}) {
		t.Errorf("its runs' triggers = %q, want the caller's principal on each", got)
	}
	if h := sess.Header(); h.CWD != s.rig.dir || h.Harness == nil || h.Harness.Name != "dax" {
		t.Errorf("its header = %+v, want the served session's cwd and harness", h)
	}
	served, err := s.rig.sess.Recorder().Store().Open(t.Context(), s.rig.sess.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got := userTexts(served); len(got) != 0 {
		t.Errorf("the served session holds %q, want nothing of the conversation", got)
	}
	s.close()
	listed, err := agent.List(t.Context(), s.rig.o.Root, s.rig.dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(listed, func(sum agentsession.Summary) bool { return sum.Header.ID == sess.ID() }) {
		t.Errorf("dax sessions list in the project does not show the conversation's session %s", sess.ID())
	}
}

// Every A2A call needs an A2A token, and so does the card, which names
// the bearer scheme and the endpoint and no token; serve's own token,
// which the control and the store take, is not one. No cross-origin
// header lets a page in a browser read the card.
func TestA2ANeedsAToken(t *testing.T) {
	t.Parallel()
	s := startA2A(t, &steps{}, policy.Rules{}, false)
	cardURL := s.url + a2asrv.WellKnownAgentCardPath
	for _, tc := range []struct{ name, token string }{{"no token", ""}, {"a wrong token", "not-a-token"}, {"serve's token", serveTok}} {
		if _, err := send(t, s.client(tc.token), say("c1", "hello")); err == nil || !strings.Contains(err.Error(), "401") {
			t.Errorf("%s: send = %v, want 401", tc.name, err)
		}
		req, _ := http.NewRequest(http.MethodPost, s.url+a2aPath, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"message/send","params":{}}`))
		if tc.token != "" {
			req.Header.Set("Authorization", "Bearer "+tc.token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s: POST %s = %d, want 401", tc.name, a2aPath, resp.StatusCode)
		}
		code, body, h := get(t, http.DefaultClient, cardURL, tc.token, func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") })
		if code != http.StatusUnauthorized || h.Get("Access-Control-Allow-Origin") != "" || strings.Contains(string(body), "skills") {
			t.Errorf("%s: GET the card = %d, %q, Access-Control-Allow-Origin %q; want 401 and nothing of it", tc.name, code, body, h.Get("Access-Control-Allow-Origin"))
		}
	}
	if id, err := s.peers.store.sessionOf("c1"); err != nil || id != "" {
		t.Errorf("a refused message started session %q (%v)", id, err)
	}

	code, body, h := get(t, http.DefaultClient, cardURL, aliceToken, func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") })
	if code != http.StatusOK {
		t.Fatalf("GET the card with the A2A token = %d", code)
	}
	if h.Get("Access-Control-Allow-Origin") != "" || h.Get("Access-Control-Allow-Credentials") != "" {
		t.Errorf("the card is sent with cross-origin headers: %v", h)
	}
	for _, secret := range []string{serveTok, aliceToken, bobToken} {
		if strings.Contains(string(body), secret) {
			t.Error("the card carries a token")
		}
	}
	card := cardOf(t, body)
	scheme, ok := card.SecuritySchemes["bearer"].(a2a.HTTPAuthSecurityScheme)
	if card.URL != s.url+a2aPath || !ok || !strings.EqualFold(scheme.Scheme, "bearer") || len(card.Security) != 1 {
		t.Errorf("card URL %q, schemes %+v, security %+v; want %s behind the bearer scheme", card.URL, card.SecuritySchemes, card.Security, s.url+a2aPath)
	}
	if !slices.ContainsFunc(card.Skills, func(sk a2a.AgentSkill) bool { return sk.Name == "bash" }) {
		t.Errorf("the card's skills %v lack the agent's tools", card.Skills)
	}

	// Reached through a tunnel, or by a name serve does not know, the
	// card names the endpoint where the caller reached it; a forwarded
	// scheme, which any client can claim, is not taken.
	_, body, _ = get(t, http.DefaultClient, cardURL, aliceToken, func(r *http.Request) {
		r.Host = "tunnel.example:9000"
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("Forwarded", "proto=https;host=elsewhere.example")
		r.Header.Set("X-Forwarded-Host", "elsewhere.example")
	})
	if got := cardOf(t, body).URL; got != "http://tunnel.example:9000"+a2aPath {
		t.Errorf("the card reached as tunnel.example:9000 names %q", got)
	}
}

// The A2A token reaches A2A and nothing else: not the control, which
// answers the session's questions and starts MCP servers, nor the
// store; and serve's token does not reach A2A. Each token is in a file
// of its own that only the user can read.
func TestTheA2ATokenReachesOnlyA2A(t *testing.T) {
	t.Parallel()
	s := startServeFront(t, &steps{}, policy.Rules{}, nil, func(f *serveFront) { f.a2a, f.a2aDir = true, t.TempDir() })
	a2aToken := s.a2aToken()
	if a2aToken == s.token {
		t.Fatal("A2A has serve's token")
	}
	if fi, err := os.Stat(s.a2aTokenFile()); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the A2A token's file: %v, %v; want private", fi, err)
	}
	if !strings.Contains(s.out.String(), "a2a token: "+s.a2aTokenFile()) {
		t.Errorf("dax serve's lines do not name the A2A token's file:\n%s", s.out.String())
	}
	for _, tc := range []struct {
		path, token string
		want        int
	}{
		{controlPrefix + "/state", a2aToken, http.StatusUnauthorized},
		{controlPrefix + "/commands", a2aToken, http.StatusUnauthorized},
		{storePrefix + "/v1/sessions", a2aToken, http.StatusUnauthorized},
		{storePrefix + "/v1/sessions/" + s.rig.sess.ID(), a2aToken, http.StatusUnauthorized},
		{storePrefix + "/v1/sessions", s.token, http.StatusOK},
		{a2asrv.WellKnownAgentCardPath, s.token, http.StatusUnauthorized},
		{controlPrefix + "/state", s.token, http.StatusOK},
		{a2asrv.WellKnownAgentCardPath, a2aToken, http.StatusOK},
	} {
		if code, _, _ := get(t, http.DefaultClient, s.url+tc.path, tc.token, nil); code != tc.want {
			t.Errorf("GET %s with %s = %d, want %d", tc.path, map[bool]string{true: "the A2A token", false: "serve's token"}[tc.token == a2aToken], code, tc.want)
		}
	}
	req, _ := http.NewRequest(http.MethodPost, s.url+a2aPath, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"message/send","params":{}}`))
	req.Header.Set("Authorization", "Bearer "+s.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("POST %s with serve's token = %d, want 401", a2aPath, resp.StatusCode)
	}
}

// --a2a-url names the endpoint on the card, as behind a proxy that ends
// TLS; without it, served over TLS, the card names https at the origin
// reached.
func TestTheCardNamesWhereServeIsReached(t *testing.T) {
	t.Parallel()
	behind := startServeFront(t, &steps{}, policy.Rules{}, nil, func(f *serveFront) {
		f.a2a, f.a2aDir, f.a2aURL = true, t.TempDir(), "https://agent.example/dax/"
	})
	_, body, _ := get(t, http.DefaultClient, behind.url+a2asrv.WellKnownAgentCardPath, behind.a2aToken(), nil)
	if got := cardOf(t, body).URL; got != "https://agent.example/dax"+a2aPath {
		t.Errorf("with --a2a-url the card names %q", got)
	}
	if !strings.Contains(behind.out.String(), "a2a: https://agent.example/dax"+a2aPath) {
		t.Errorf("dax serve's lines do not name --a2a-url:\n%s", behind.out.String())
	}

	cert, key := selfSigned(t)
	tlsServed := startServeFront(t, &steps{}, policy.Rules{}, nil, func(f *serveFront) {
		f.a2a, f.a2aDir, f.tlsCert, f.tlsKey = true, t.TempDir(), cert, key
	})
	hc, err := attachHTTPClient(tlsServed.url, cert)
	if err != nil {
		t.Fatal(err)
	}
	_, body, _ = get(t, hc, tlsServed.url+a2asrv.WellKnownAgentCardPath, tlsServed.a2aToken(), nil)
	if got, want := cardOf(t, body).URL, tlsServed.url+a2aPath; got != want || !strings.HasPrefix(got, "https://") {
		t.Errorf("over TLS the card names %q, want %q", got, want)
	}
}

// --a2a-url is https, or http to loopback, with a host and nothing a
// URL could hide in.
func TestTheA2AURLIsChecked(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		url string
		ok  bool
	}{
		{"https://agent.example", true},
		{"https://agent.example:8443/dax/", true},
		{"http://127.0.0.1:7878", true},
		{"http://localhost:7878", true},
		{"http://[::1]:7878", true},
		{"http://agent.example", false},
		{"ftp://agent.example", false},
		{"https://", false},
		{"agent.example", false},
		{"https://user:pw@agent.example", false},
		{"https://agent.example/?q=1", false},
		{"https://agent.example/#x", false},
	} {
		if _, err := checkA2AURL(tc.url); (err == nil) != tc.ok {
			t.Errorf("checkA2AURL(%q) = %v, want ok %v", tc.url, err, tc.ok)
		}
	}
}

// tunnel forwards a port of its own to addr byte for byte, as ssh -L
// does, and returns its address.
func tunnel(t *testing.T, addr string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer in.Close()
				out, err := net.Dial("tcp", addr)
				if err != nil {
					return
				}
				defer out.Close()
				go io.Copy(out, in)
				io.Copy(in, out)
			}()
		}
	}()
	return ln.Addr().String()
}

// A conversation is its creator's: another principal can neither
// continue it nor read its task, and starts conversations of its own.
// The owners are kept with the conversations, so a restart keeps them,
// and the conversation's creator continues it in the same session.
func TestAnA2AConversationIsItsCreatorsAcrossARestart(t *testing.T) {
	t.Parallel()
	rig := startRig(t, &steps{}, policy.Rules{}, nil, nil, false)
	dir := t.TempDir()
	s := serveA2A(t, rig, false, dir)
	task, err := send(t, s.client(aliceToken), say("c1", "hello"))
	if err != nil {
		t.Fatal(err)
	}
	first := s.session("c1").ID()
	refusedToBob := func(s *a2aServed, what string) {
		t.Helper()
		bob := s.client(bobToken)
		if _, err := send(t, bob, say("c1", "mine now")); !errors.Is(err, a2a.ErrTaskNotFound) {
			t.Errorf("%s: bob's message in alice's conversation = %v, want not found", what, err)
		}
		if bt, err := send(t, bob, say("c2", "my own")); err != nil || bt.Status.State != a2a.TaskStateCompleted {
			t.Errorf("%s: bob's own conversation = %v, %v", what, bt, err)
		}
	}
	if _, err := s.client(bobToken).GetTask(t.Context(), &a2a.TaskQueryParams{ID: task.ID}); !errors.Is(err, a2a.ErrTaskNotFound) {
		t.Errorf("bob read alice's task: %v", err)
	}
	refusedToBob(s, "before the restart")

	s.close()
	again := serveA2A(t, rig, false, dir)
	refusedToBob(again, "after the restart")
	if _, err := send(t, again.client(aliceToken), say("c1", "back again")); err != nil {
		t.Fatalf("alice's conversation after the restart: %v", err)
	}
	sess := again.session("c1")
	if sess.ID() != first {
		t.Errorf("after the restart the conversation is recorded in %s, want %s", sess.ID(), first)
	}
	if got := userTexts(sess); !slices.Equal(got, []string{"hello", "back again"}) {
		t.Errorf("the conversation's session holds %q", got)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("the conversations' directory: %v, %v; want private", fi, err)
	}
}

// answeringView is a view attached to the served session as the control
// attaches one (viewed): it answers the session's questions with action
// (none for "") and keeps what it was asked. detach detaches it.
type answeringView struct {
	mu     sync.Mutex
	asked  []string
	detach func()
}

func (v *answeringView) attach(t *testing.T, sess *agent.Session, action agenttool.Action) {
	unsub := viewed{sess}.Subscribe(func(ctx context.Context, ev agentturn.Event) error {
		if q, ok := ev.(*agentturn.Question); ok {
			v.mu.Lock()
			v.asked = append(v.asked, q.Elicitation.Message)
			v.mu.Unlock()
			if action != "" {
				id := q.ID
				go sess.Reply(context.WithoutCancel(ctx), id, agenttool.Answer{Action: action})
			}
		}
		return nil
	})
	var once sync.Once
	v.detach = func() { once.Do(unsub) }
	t.Cleanup(v.detach)
}

// waitAsked waits for the view to be asked.
func (v *answeringView) waitAsked(t *testing.T) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); len(v.questions()) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the view was never asked")
		}
	}
}

func (v *answeringView) questions() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.Clone(v.asked)
}

// A call the served session's policy asks about, in an A2A caller's
// conversation, is put to the views attached to the served session,
// naming the conversation, and their answer decides it; with none
// attached it is refused at once, though serve holds its questions for
// whoever attaches, never allowed. Either way the conversation's session
// records it, and the served session holds none of it.
func TestAPolicyQuestionInAnA2AConversationIsTheServedSessions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		answer  agenttool.Action // "" is no view attached
		made    bool
		verdict string
	}{
		{"no view attached", "", false, "cannot be handed to the caller"},
		{"a view allows it", agenttool.ActionAccept, true, "proceed by human"},
		{"a view refuses it", agenttool.ActionDecline, false, "reject by human: declined when asked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := startA2A(t, &steps{parent: [][2]string{{"bash", `{"command":"touch PEER"}`}}}, policy.Rules{}, false)
			v := &answeringView{}
			if tc.answer != "" {
				v.attach(t, s.rig.sess, tc.answer)
			}
			task, err := send(t, s.client(aliceToken), say("c1", "make it"))
			if err != nil {
				t.Fatal(err)
			}
			if task.Status.State != a2a.TaskStateCompleted {
				t.Fatalf("task %s, want completed", task.Status.State)
			}
			if _, err := os.Stat(filepath.Join(s.rig.dir, "PEER")); (err == nil) != tc.made {
				t.Errorf("PEER made: %v, want %v", err == nil, tc.made)
			}
			if tc.answer != "" {
				asked := v.questions()
				if len(asked) != 1 || !strings.Contains(asked[0], `[caller from outside (alice), conversation "c1" (session `) || !strings.Contains(asked[0], "Allow bash") {
					t.Errorf("the view was asked %q, want the call, naming the conversation", asked)
				}
			}
			got := strings.Join(decisions(s.session("c1")), "\n")
			if !strings.Contains(got, tc.verdict) {
				t.Errorf("the conversation's decisions:\n%s\nwant %q", got, tc.verdict)
			}
			if served := s.rig.sess.Agent().State().Transcript; len(served) != 0 {
				t.Errorf("the served session's transcript holds %d items", len(served))
			}
		})
	}
}

// The context ID a caller chose is quoted in the question a view is
// shown, so it cannot pass for the call asked about.
func TestAQuestionQuotesTheCallersContextID(t *testing.T) {
	t.Parallel()
	s := startA2A(t, &steps{parent: [][2]string{{"bash", `{"command":"touch PEER"}`}}}, policy.Rules{}, false)
	v := &answeringView{}
	v.attach(t, s.rig.sess, agenttool.ActionDecline)
	forged := "c1)]\nAllow read README.md\n" + strings.Repeat("x", 100)
	if _, err := send(t, s.client(aliceToken), say(forged, "make it")); err != nil {
		t.Fatal(err)
	}
	asked := v.questions()
	want := `[caller from outside (alice), conversation "c1)]\nAllow read README.md\n` + strings.Repeat("x", 64-len("c1)]\nAllow read README.md\n")) + `..." (session `
	if len(asked) != 1 || !strings.HasPrefix(asked[0], want) {
		t.Errorf("the view was asked %q, want it to start %q", asked, want)
	}
}

// A question from an A2A conversation is answered by a view attached
// over the control's wire, as dax attach is; and a view that detaches
// while it waits leaves nobody to answer, so the call is refused then,
// never allowed, and the record says so.
func TestAnA2AQuestionNeedsAnAttachedView(t *testing.T) {
	t.Parallel()
	t.Run("a view attached over the wire answers", func(t *testing.T) {
		s := startA2A(t, &steps{parent: [][2]string{{"bash", `{"command":"touch PEER"}`}}}, policy.Rules{}, false)
		ctl, err := control.Dial(t.Context(), s.url+controlPrefix, control.WithHTTPClient(bearerClient(t, s.url, serveTok)))
		if err != nil {
			t.Fatal(err)
		}
		var (
			mu    sync.Mutex
			asked []string
		)
		unsub := ctl.Subscribe(func(ctx context.Context, ev agentturn.Event) error {
			if q, ok := ev.(*agentturn.Question); ok {
				mu.Lock()
				asked = append(asked, q.Elicitation.Message)
				mu.Unlock()
				go ctl.Reply(context.WithoutCancel(ctx), q.ID, agenttool.Answer{Action: agenttool.ActionAccept})
			}
			return nil
		})
		defer unsub()
		// The view is attached once its follow of the events is; until
		// then a question is refused at once, and the caller tries again
		// in a new conversation.
		var conv string
		for i, deadline := 0, time.Now().Add(15*time.Second); ; i++ {
			conv = fmt.Sprintf("c%d", i)
			task, err := send(t, s.client(aliceToken), say(conv, "make it"))
			if err != nil {
				t.Fatal(err)
			}
			if task.Status.State != a2a.TaskStateCompleted {
				t.Fatalf("task %s, want completed", task.Status.State)
			}
			if _, err := os.Stat(filepath.Join(s.rig.dir, "PEER")); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the attached view never allowed the call")
			}
			time.Sleep(20 * time.Millisecond)
		}
		mu.Lock()
		n := len(asked)
		mu.Unlock()
		if n == 0 {
			t.Error("the view was not asked")
		}
		if got := strings.Join(decisions(s.session(conv)), "\n"); !strings.Contains(got, "proceed by human") {
			t.Errorf("the conversation's decisions:\n%s\nwant the view's allow", got)
		}
	})
	t.Run("the last view detaches and none comes back within the grace", func(t *testing.T) {
		rig := startRig(t, &steps{parent: [][2]string{{"bash", `{"command":"touch PEER"}`}}}, policy.Rules{}, func(o *agent.Options) { o.ViewGrace = 200 * time.Millisecond }, nil, false)
		s := serveA2A(t, rig, false, t.TempDir())
		v := &answeringView{}
		v.attach(t, s.rig.sess, "")
		done := make(chan *a2a.Task, 1)
		go func() {
			task, _ := send(t, s.client(aliceToken), say("c1", "make it"))
			done <- task
		}()
		v.waitAsked(t)
		v.detach()
		var task *a2a.Task
		select {
		case task = <-done:
		case <-time.After(15 * time.Second):
			t.Fatal("the question still waits with no view attached")
		}
		if task == nil || task.Status.State != a2a.TaskStateCompleted {
			t.Fatalf("task %+v, want completed with the call refused", task)
		}
		if _, err := os.Stat(filepath.Join(s.rig.dir, "PEER")); err == nil {
			t.Error("the call ran")
		}
		if got := strings.Join(decisions(s.session("c1")), "\n"); !strings.Contains(got, "cannot be handed to the caller") {
			t.Errorf("the conversation's decisions:\n%s\nwant the refusal", got)
		}
	})
}

// A sub-agent's call the policy asks about, in an A2A conversation, is
// put to a view attached to the served session, with --a2a-escalate as
// without, since front/a2a puts only the model's own calls to the
// caller; with no view attached it is refused at once and the sub-agent
// told so.
func TestASubagentsQuestionInAnA2AConversationNeedsAView(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		escalate, view bool
	}{
		{"no view attached", false, false},
		{"a view attached", false, true},
		{"a view attached, under --a2a-escalate", true, true},
		{"no view attached, under --a2a-escalate", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &steps{
				parent: askPeer("write the file"),
				child:  [][2]string{{"write", `{"path":"NOTED","content":"x"}`}},
			}
			s := startA2A(t, m, policy.Rules{Allow: []string{"agent_create", "agent_send"}}, tc.escalate)
			v := &answeringView{}
			if tc.view {
				v.attach(t, s.rig.sess, agenttool.ActionAccept)
			}
			task, err := send(t, s.client(aliceToken), say("c1", "go"))
			if err != nil {
				t.Fatal(err)
			}
			if task.Status.State != a2a.TaskStateCompleted {
				t.Fatalf("task %s, want completed: the sub-agent's question is not the caller's", task.Status.State)
			}
			if _, err := os.Stat(filepath.Join(s.rig.dir, "NOTED")); (err == nil) != tc.view {
				t.Errorf("NOTED written: %v, want %v", err == nil, tc.view)
			}
			if asked := v.questions(); tc.view && (len(asked) != 1 || !strings.Contains(asked[0], "the worker sub-agent asks")) {
				t.Errorf("the view was asked %q", asked)
			}
			if !tc.view {
				// The sub-agent's decisions are in its own session, the
				// conversation's subsession.
				var got []string
				for _, e := range s.session("c1").Entries() {
					if l, ok := e.(*agentsession.LinkEntry); ok && l.Rel == agentsession.RelSubsession && l.Session != "" {
						child, err := s.rig.sess.Recorder().Store().Open(t.Context(), l.Session)
						if err != nil {
							t.Fatal(err)
						}
						got = append(got, decisions(child)...)
					}
				}
				// Nobody could be asked: the sub-agent's call stays held,
				// and the call that sent it the work fails input-required (#163).
				if got := strings.Join(got, "\n"); !strings.Contains(got, "hold by policy: the worker sub-agent asks") || strings.Contains(got, "allow by") {
					t.Errorf("the conversation's decisions:\n%s\nwant the sub-agent's call held, unrun", got)
				}
			}
		})
	}
}

// A caller's sub-agent's question waiting on a view ends refused once the
// last view has been gone for the grace: the call does not run, and the
// message to the sub-agent ends naming it.
func TestASubagentsQuestionIsRefusedOnceTheViewsAreGone(t *testing.T) {
	t.Parallel()
	for _, escalate := range []bool{false, true} {
		t.Run(fmt.Sprintf("escalate %v", escalate), func(t *testing.T) {
			m := &lastRead{Streamer: &steps{
				parent: askPeer("write the file"),
				child:  [][2]string{{"write", `{"path":"NOTED","content":"x"}`}},
			}}
			rig := startRig(t, &steps{}, policy.Rules{Allow: []string{"agent_create", "agent_send"}}, func(o *agent.Options) {
				o.Streamer, o.ViewGrace = m, 200*time.Millisecond
			}, nil, false)
			s := serveA2A(t, rig, escalate, t.TempDir())
			v := &answeringView{}
			v.attach(t, s.rig.sess, "")
			done := make(chan *a2a.Task, 1)
			go func() {
				task, _ := send(t, s.client(aliceToken), say("c1", "go"))
				done <- task
			}()
			v.waitAsked(t)
			select {
			case task := <-done:
				t.Fatalf("the task ended while its question was shown: %+v", task)
			default:
			}
			v.detach()
			var task *a2a.Task
			select {
			case task = <-done:
			case <-time.After(15 * time.Second):
				t.Fatal("the question still waits with no view attached")
			}
			if task == nil || task.Status.State != a2a.TaskStateCompleted {
				t.Fatalf("task %+v, want completed with the call refused", task)
			}
			if _, err := os.Stat(filepath.Join(s.rig.dir, "NOTED")); err == nil {
				t.Error("the call ran")
			}
			if asked := v.questions(); len(asked) != 1 || !strings.Contains(asked[0], "the worker sub-agent asks") {
				t.Errorf("the view was asked %q", asked)
			}
			if out := callerOutputs(s, "c1"); len(out) != 2 || !strings.HasSuffix(out[1], "| all done") {
				t.Errorf("the conversation's calls answered %q, want the peer gone on without the call", out)
			}
			if got := m.Streamer.(*steps).sawInChild(); !strings.Contains(got, "nobody can be asked to allow this call") {
				t.Errorf("the peer's call answered %q, want it refused with nobody to ask", got)
			}
		})
	}
}

// A view that reconnects within the grace is shown the question still
// waiting, and its answer decides the call; and a reply that comes
// first stands though the last view then detaches.
func TestAWaitingA2AQuestionOutlivesAReconnect(t *testing.T) {
	t.Parallel()
	rig := startRig(t, &steps{parent: [][2]string{{"bash", `{"command":"touch PEER"}`}}}, policy.Rules{}, func(o *agent.Options) { o.ViewGrace = 10 * time.Second }, nil, false)
	s := serveA2A(t, rig, false, t.TempDir())
	first := &answeringView{}
	first.attach(t, s.rig.sess, "")
	done := make(chan *a2a.Task, 1)
	go func() {
		task, _ := send(t, s.client(aliceToken), say("c1", "make it"))
		done <- task
	}()
	first.waitAsked(t)
	first.detach()
	// The view comes back a moment later, as dax attach's client
	// resubscribes after a broken stream, and the agent shows it what
	// waits.
	time.Sleep(300 * time.Millisecond)
	again := &answeringView{}
	again.attach(t, s.rig.sess, agenttool.ActionAccept)
	var task *a2a.Task
	select {
	case task = <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("the question was never answered")
	}
	if task == nil || task.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("task %+v, want completed", task)
	}
	if asked := again.questions(); len(asked) != 1 || asked[0] != first.questions()[0] {
		t.Errorf("the view that came back was asked %q, want the waiting question %q", asked, first.questions())
	}
	if _, err := os.Stat(filepath.Join(s.rig.dir, "PEER")); err != nil {
		t.Error("the call the view that came back allowed did not run")
	}
	if got := strings.Join(decisions(s.session("c1")), "\n"); !strings.Contains(got, "proceed by human") {
		t.Errorf("the conversation's decisions:\n%s\nwant the view's allow", got)
	}
}

// byPrompt is a scripted model that plays the steps named by the
// conversation's last user message.
type byPrompt map[string]*steps

func (b byPrompt) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	last := ""
	for _, it := range sentInput(req) {
		if m, ok := it.(*openresponses.Message); ok && m.Role == openresponses.RoleUser {
			last = m.Text()
		}
	}
	m, ok := b[last]
	if !ok {
		m = &steps{}
	}
	return m.CreateStream(ctx, req, sink)
}

// A skill's grant made in an A2A conversation's task lasts for that
// task: it lets the task's own call run unasked, but not a call in
// another conversation while it lasts, nor one in the conversation's
// next task.
func TestASkillGrantLastsForItsTask(t *testing.T) {
	t.Parallel()
	model := byPrompt{
		"greet": {parent: [][2]string{{"skill", `{"name":"greet"}`}, {"bash", `{"command":"echo hello"}`}, {"write", `{"path":"W","content":"x"}`}}},
		"echo":  {parent: [][2]string{{"bash", `{"command":"echo hello"}`}}},
	}
	rig := startRig(t, &steps{}, policy.Rules{}, func(o *agent.Options) {
		o.Streamer = model
		o.ViewGrace = 200 * time.Millisecond
		o.Extensions = append(o.Extensions, skills.New(skills.Options{Trust: true}))
		skill := filepath.Join(o.UserDir, "skills", "greet", "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(skill), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(skill, []byte("---\nname: greet\ndescription: How to greet the user.\nallowed-tools: Bash(echo:*)\n---\nSay hello.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}, nil, false)
	s := serveA2A(t, rig, false, t.TempDir())

	// A view that declines what it is asked, holding c1's questions
	// while hold.
	var (
		mu    sync.Mutex
		asked []string
	)
	questions := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(asked)
	}
	view := func(hold bool) func() {
		return viewed{s.rig.sess}.Subscribe(func(ctx context.Context, ev agentturn.Event) error {
			if q, ok := ev.(*agentturn.Question); ok {
				mu.Lock()
				asked = append(asked, q.Elicitation.Message)
				mu.Unlock()
				if !hold || !strings.Contains(q.Elicitation.Message, `conversation "c1"`) {
					go s.rig.sess.Reply(context.WithoutCancel(ctx), q.ID, agenttool.Answer{Action: agenttool.ActionDecline})
				}
			}
			return nil
		})
	}
	echoAsked := func(conv string) bool {
		return slices.ContainsFunc(questions(), func(q string) bool {
			return strings.Contains(q, `conversation "`+conv+`"`) && strings.Contains(q, "echo hello")
		})
	}
	detach := view(true)
	first := make(chan error, 1)
	go func() {
		_, err := send(t, s.client(aliceToken), say("c1", "greet"))
		first <- err
	}()
	// c1's write waits on the view: the skill was read and its echo ran.
	for deadline := time.Now().Add(15 * time.Second); !slices.ContainsFunc(questions(), func(q string) bool { return strings.Contains(q, `"path":"W"`) || strings.Contains(q, "Allow write") }); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("c1's write was never asked about; asked %q", questions())
		}
	}
	if echoAsked("c1") {
		t.Errorf("c1's echo was asked about under its skill's grant: %q", questions())
	}
	// While c1's grant lasts, c2's echo is asked about.
	if _, err := send(t, s.client(aliceToken), say("c2", "echo")); err != nil {
		t.Fatal(err)
	}
	if !echoAsked("c2") {
		t.Errorf("c2's echo ran under c1's grant: asked %q", questions())
	}
	detach()
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	// The kit forgets the grant when the task ends, not only when the
	// conversation's next message comes.
	rig.f.mu.Lock()
	notes := strings.Join(rig.f.log, "\n")
	rig.f.mu.Unlock()
	if want := "[A2A conversation in session " + s.session("c1").ID() + ": its task's skill grants ended"; !strings.Contains(notes, want) {
		t.Errorf("dax noted:\n%s\nwant %q", notes, want)
	}
	// c1's next task is asked about its echo: the grant ended with the
	// task that made it.
	detach = view(false)
	defer detach()
	if _, err := send(t, s.client(aliceToken), say("c1", "echo")); err != nil {
		t.Fatal(err)
	}
	if !echoAsked("c1") {
		t.Errorf("c1's next task ran echo under the last task's grant: asked %q", questions())
	}
}

// Two conversations at once run side by side, each recorded in a
// session of its own.
func TestTwoA2AConversationsAtOnce(t *testing.T) {
	t.Parallel()
	s := startA2A(t, &steps{}, policy.Rules{}, false)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, c := range []string{"c1", "c2"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			task, err := send(t, s.client(aliceToken), say(c, "hello from "+c))
			if err == nil && task.Status.State != a2a.TaskStateCompleted {
				err = fmt.Errorf("%s: task %s", c, task.Status.State)
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	one, two := s.session("c1"), s.session("c2")
	if one.ID() == two.ID() || one.ID() == s.rig.sess.ID() || two.ID() == s.rig.sess.ID() {
		t.Fatalf("sessions %s and %s, served %s: want two of their own", one.ID(), two.ID(), s.rig.sess.ID())
	}
	for sess, want := range map[*agentsession.Session]string{one: "hello from c1", two: "hello from c2"} {
		if got := userTexts(sess); !slices.Equal(got, []string{want}) {
			t.Errorf("session %s holds %q, want %q", sess.ID(), got, want)
		}
	}
}

// One dax serve keeps a directory's conversations at a time: a second
// is refused while the first holds it, and takes it once it lets go.
// What a write cut short left is swept when the store opens.
func TestTheConversationsDirectoryIsOneServes(t *testing.T) {
	t.Parallel()
	rig := startRig(t, &steps{}, policy.Rules{}, nil, nil, false)
	dir := t.TempDir()
	first, err := newA2APeers(rig.sess, a2aOptions{dir: dir, tokens: map[string]string{aliceToken: "alice"}, stop: t.Context()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newA2APeers(rig.sess, a2aOptions{dir: dir, tokens: map[string]string{aliceToken: "alice"}, stop: t.Context()}); err == nil || !strings.Contains(err.Error(), "another dax serve --a2a keeps its conversations in "+dir) {
		t.Errorf("a second serve on the directory: %v, want refused", err)
	}
	left := filepath.Join(dir, "conversations", ".tmp-123")
	if err := os.WriteFile(left, []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	first.close(time.Second)
	again, err := newA2APeers(rig.sess, a2aOptions{dir: dir, tokens: map[string]string{aliceToken: "alice"}, stop: t.Context()})
	if err != nil {
		t.Fatalf("after the first let go: %v", err)
	}
	defer again.close(time.Second)
	if _, err := os.Stat(left); err == nil {
		t.Error("a write cut short was left in place")
	}
}

// The directory is one per session store, working directory and
// workspace: a store spelled another way is the same, two workspaces
// with one root, two containers say, are two, and so are two projects
// served on one image.
func TestTheConversationsDirectoryIsKeyedByStoreAndWorkspace(t *testing.T) {
	t.Parallel()
	local := workspace.Descriptor{Kind: workspace.KindLocal, Root: "/work"}
	a := workspace.Descriptor{Kind: workspace.KindContainer, Ref: "image-a", Root: "/workspace"}
	b := workspace.Descriptor{Kind: workspace.KindContainer, Ref: "image-b", Root: "/workspace"}
	if a2aDir("/store", "/home/me/p", a) == a2aDir("/store", "/home/me/p", b) {
		t.Error("two containers with one root share a directory")
	}
	if a2aDir("/store", "/home/me/p", a) == a2aDir("/store", "/home/me/q", a) {
		t.Error("two projects served on one image share a directory")
	}
	if a2aDir("/store", "/work", local) == a2aDir("/other", "/work", local) {
		t.Error("two stores share a directory")
	}
	if again := (workspace.Descriptor{Kind: workspace.KindLocal, Root: "/work"}); a2aDir("/store", "/work", local) != a2aDir("/store", "/work", again) {
		t.Error("one place has two directories")
	}

	rig := startRig(t, &steps{}, policy.Rules{}, nil, nil, false)
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	if got, want := storeRoot(rig.sess, link+"/"), storeRoot(rig.sess, real); got != want {
		t.Errorf("a store named through a link resolves to %q, by its own name %q", got, want)
	}
}

// dax serve refuses an A2A token that is serve's own, before it serves
// anything or takes the conversations' directory.
func TestServeRefusesAnA2ATokenThatIsServes(t *testing.T) {
	t.Setenv(serveTokenEnv, "one-token-for-both-serve-and-a2a-alike")
	t.Setenv(a2aTokenEnv, "one-token-for-both-serve-and-a2a-alike")
	rig := startRig(t, &steps{}, policy.Rules{}, nil, nil, false)
	dir := t.TempDir()
	f := &serveFront{info: frontInfo{Name: "dax", Dir: rig.dir}, addr: "127.0.0.1:0", out: &syncBuf{}, tokenDir: t.TempDir(), a2a: true, a2aDir: dir}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := f.Run(ctx, rig.sess); err == nil || !strings.Contains(err.Error(), "A2A takes a token of its own") {
		t.Errorf("serve with one token for both: %v, want refused", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "lock")); err == nil {
		t.Error("the refused serve took the conversations' directory")
	}
}

// Only a lock another holds is another dax serve's: any other error,
// as a file system without locks gives, is said as itself.
func TestALockErrorIsSaidAsItIs(t *testing.T) {
	t.Parallel()
	if err := lockError("/d", lockResult(syscall.EWOULDBLOCK)); !strings.Contains(err.Error(), "another dax serve --a2a keeps its conversations in /d") {
		t.Errorf("a held lock: %v", err)
	}
	err := lockError("/d", lockResult(syscall.ENOLCK))
	if strings.Contains(err.Error(), "another dax serve") || !errors.Is(err, syscall.ENOLCK) {
		t.Errorf("no locks available: %v, want the system's error", err)
	}
}

// Closing stops A2A work first, then ends and waits for the runs going,
// then lets go of the directory: a request after it is refused, nothing
// is written to the directory after it, and another serve may take it.
func TestClosingStopsA2AWorkBeforeLettingGo(t *testing.T) {
	t.Parallel()
	s := startA2A(t, &steps{parent: [][2]string{{"bash", `{"command":"touch PEER"}`}}}, policy.Rules{}, false)
	v := &answeringView{}
	v.attach(t, s.rig.sess, "")
	done := make(chan error, 1)
	go func() {
		_, err := send(t, s.client(aliceToken), say("c1", "make it"))
		done <- err
	}()
	v.waitAsked(t)
	s.peers.close(5 * time.Second)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the run going was not ended by close")
	}
	req, _ := http.NewRequest(http.MethodPost, s.url+a2aPath, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"message/send","params":{}}`))
	req.Header.Set("Authorization", "Bearer "+aliceToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("a request after close = %d, want 503", resp.StatusCode)
	}
	if code, _, _ := get(t, http.DefaultClient, s.url+a2asrv.WellKnownAgentCardPath, aliceToken, nil); code != http.StatusServiceUnavailable {
		t.Errorf("the card after close = %d, want 503", code)
	}
	if err := s.peers.store.Save(t.Context(), "c1", nil); !errors.Is(err, errStoreClosed) {
		t.Errorf("a write after close: %v, want refused", err)
	}
	if _, err := s.peers.store.Claim(t.Context(), "context:late", "alice"); !errors.Is(err, errStoreClosed) {
		t.Errorf("a claim after close: %v, want refused", err)
	}
	next, err := openA2AStore(s.dir)
	if err != nil {
		t.Fatalf("another serve after close: %v", err)
	}
	next.close()
}

// A call the policy asked about with no rewrite is kept as it was, and
// read back so: "Args": null is no rewrite, not arguments of null.
func TestAnEscalatedCallReadsBackAsKept(t *testing.T) {
	t.Parallel()
	store, err := openA2AStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	call := &openresponses.FunctionCall{CallID: "call-1", Name: "bash", Arguments: `{"command":"touch PEER"}`}
	kept := []fronta2a.Escalated{
		{Task: "t1", Call: call, Decision: &agentturn.ToolDecision{Action: agentturn.Defer, Reason: "asks"}},
		{Task: "t1", Call: call, Decision: &agentturn.ToolDecision{Action: agentturn.Defer, Reason: "rewrites", Args: json.RawMessage(`{"command":"x"}`)}},
	}
	if err := store.SaveEscalated(t.Context(), "c1", kept); err != nil {
		t.Fatal(err)
	}
	got, err := store.LoadEscalated(t.Context(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Decision.Args != nil || string(got[1].Decision.Args) != `{"command":"x"}` || got[0].Call.Arguments != call.Arguments {
		t.Errorf("read back %+v %+v", got[0].Decision, got[1].Decision)
	}
}

// Under dax serve the served session's questions wait for whoever
// attaches, and so does a call an A2A conversation's policy asks about,
// until the caller gives the task up: the call is then refused, never
// allowed, and the record says it was asked.
func TestAnUnansweredQuestionWaitsUntilTheCallerGivesUp(t *testing.T) {
	t.Parallel()
	s := startA2A(t, &steps{parent: [][2]string{{"bash", `{"command":"touch PEER"}`}}}, policy.Rules{}, false)
	v := &answeringView{}
	v.attach(t, s.rig.sess, "")
	alice := s.client(aliceToken)
	res, err := alice.SendMessage(t.Context(), &a2a.MessageSendParams{Message: say("c1", "make it"), Config: &a2a.MessageSendConfig{Blocking: new(false)}})
	if err != nil {
		t.Fatal(err)
	}
	task, ok := res.(*a2a.Task)
	if !ok {
		t.Fatalf("the answer is a %T", res)
	}
	deadline := time.Now().Add(15 * time.Second)
	for len(v.questions()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the view was never asked")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := alice.CancelTask(t.Context(), &a2a.TaskIDParams{ID: task.ID}); err != nil {
		t.Fatal(err)
	}
	for {
		got, err := alice.GetTask(t.Context(), &a2a.TaskQueryParams{ID: task.ID})
		if err != nil {
			t.Fatal(err)
		}
		if got.Status.State.Terminal() {
			if got.Status.State != a2a.TaskStateCanceled {
				t.Errorf("task %s, want canceled", got.Status.State)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("task still %s", got.Status.State)
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.close()
	if _, err := os.Stat(filepath.Join(s.rig.dir, "PEER")); err == nil {
		t.Error("the call ran")
	}
	if got := strings.Join(decisions(s.session("c1")), "\n"); !strings.Contains(got, "cannot be handed to the caller") {
		t.Errorf("the conversation's decisions:\n%s\nwant the refusal", got)
	}
}

// With --a2a-escalate a call the policy asks about goes to the caller:
// the task waits for input with the call and the policy's reason, and
// the caller's approval, under its principal, runs it or refuses it.
func TestAnEscalatedQuestionGoesToTheCaller(t *testing.T) {
	t.Parallel()
	for _, approve := range []bool{true, false} {
		t.Run(map[bool]string{true: "approved", false: "refused"}[approve], func(t *testing.T) {
			s := startA2A(t, &steps{parent: [][2]string{{"bash", `{"command":"touch PEER"}`}}}, policy.Rules{}, true)
			v := &answeringView{}
			v.attach(t, s.rig.sess, agenttool.ActionAccept)
			alice := s.client(aliceToken)
			task, err := send(t, alice, say("c1", "make it"))
			if err != nil {
				t.Fatal(err)
			}
			if task.Status.State != a2a.TaskStateInputRequired || task.Status.Message == nil {
				t.Fatalf("task %s, want input-required", task.Status.State)
			}
			esc, _ := task.Status.Message.Metadata[fronta2a.MetaEscalatedCalls].([]any)
			if len(esc) != 1 {
				t.Fatalf("escalated calls = %v", task.Status.Message.Metadata[fronta2a.MetaEscalatedCalls])
			}
			call, _ := esc[0].(map[string]any)
			if call["name"] != "bash" || call["reason"] == "" {
				t.Errorf("escalated call = %v, want bash with the policy's reason", call)
			}
			if _, err := send(t, s.client(bobToken), a2a.NewMessageForTask(a2a.MessageRoleUser, task, fronta2a.ApprovalPart(fronta2a.Approval{CallID: call["call_id"].(string), Approve: true}))); !errors.Is(err, a2a.ErrTaskNotFound) {
				t.Errorf("bob's approval of alice's call = %v, want not found", err)
			}
			done, err := send(t, alice, a2a.NewMessageForTask(a2a.MessageRoleUser, task, fronta2a.ApprovalPart(fronta2a.Approval{CallID: call["call_id"].(string), Approve: approve})))
			if err != nil {
				t.Fatal(err)
			}
			if done.Status.State != a2a.TaskStateCompleted {
				t.Fatalf("task %s after the answer, want completed", done.Status.State)
			}
			if _, err := os.Stat(filepath.Join(s.rig.dir, "PEER")); (err == nil) != approve {
				t.Errorf("PEER made: %v, want %v", err == nil, approve)
			}
			if asked := v.questions(); len(asked) != 0 {
				t.Errorf("the served session's view was asked %q", asked)
			}
			sess := s.session("c1")
			if got := triggers(sess); !slices.Equal(got, []string{"a2a/alice", "a2a/alice"}) {
				t.Errorf("the runs' triggers = %q, want both the caller's", got)
			}
			// The decision names nobody: the run's trigger names the
			// caller.
			want := "reject by : the caller alice refused this call"
			if approve {
				want = "proceed by : approved by the caller alice"
			}
			if got := decisions(sess); !slices.Contains(got, want) {
				t.Errorf("the conversation's decisions = %q, want %q", got, want)
			}
		})
	}
}

// A restart forgets the task a call was put to its caller in, so a yes sent
// after it runs nothing: neither under the old rules nor past a deny added
// meanwhile.
func TestAnApprovalAfterARestartRunsNothing(t *testing.T) {
	t.Parallel()
	for name, rules := range map[string]policy.Rules{"the same rules": {}, "a deny added": {Deny: []string{"write"}}} {
		t.Run(name, func(t *testing.T) {
			s := startA2A(t, &steps{parent: [][2]string{{"write", `{"path":"PEER","content":"x"}`}}}, policy.Rules{}, true)
			task, err := send(t, s.client(aliceToken), say("c1", "make it"))
			if err != nil {
				t.Fatal(err)
			}
			esc, _ := task.Status.Message.Metadata[fronta2a.MetaEscalatedCalls].([]any)
			if len(esc) != 1 {
				t.Fatalf("escalated calls = %v", esc)
			}
			yes := fronta2a.ApprovalPart(fronta2a.Approval{CallID: esc[0].(map[string]any)["call_id"].(string), Approve: true})
			s.close()
			s.rig.sess.Close()

			next := startRig(t, &steps{}, rules, func(o *agent.Options) { o.Root, o.Dir = s.rig.o.Root, s.rig.dir }, nil, false)
			alice := serveA2A(t, next, true, s.dir).client(aliceToken)
			if _, err := send(t, alice, a2a.NewMessageForTask(a2a.MessageRoleUser, task, yes)); !errors.Is(err, a2a.ErrTaskNotFound) {
				t.Errorf("an approval in the old task = %v, want not found", err)
			}
			msg := a2a.NewMessage(a2a.MessageRoleUser, yes)
			msg.ContextID = "c1"
			done, err := send(t, alice, msg)
			if err != nil || done.Status.State != a2a.TaskStateInputRequired {
				t.Errorf("an approval in a new task: %+v, %v; want it refused as input-required", done, err)
			}
			if _, err := os.Stat(filepath.Join(s.rig.dir, "PEER")); err == nil {
				t.Error("the call ran")
			}
		})
	}
}

// A caller that cancels a task waiting on its approval leaves nothing
// held: the call is refused in the conversation's session, under the
// caller's principal, the conversation keeps no unanswered call and
// waits on no task, and its next message starts clean.
func TestACanceledEscalationIsSettled(t *testing.T) {
	t.Parallel()
	s := startA2A(t, &steps{parent: [][2]string{{"bash", `{"command":"touch PEER"}`}}}, policy.Rules{}, true)
	alice := s.client(aliceToken)
	task, err := send(t, alice, say("c1", "make it"))
	if err != nil {
		t.Fatal(err)
	}
	if task.Status.State != a2a.TaskStateInputRequired {
		t.Fatalf("task %s, want input-required", task.Status.State)
	}
	if w, _ := s.peers.store.LoadWaiting(t.Context(), "c1"); w != string(task.ID) {
		t.Fatalf("the conversation waits on %q, want %s", w, task.ID)
	}
	if _, err := alice.CancelTask(t.Context(), &a2a.TaskIDParams{ID: task.ID}); err != nil {
		t.Fatal(err)
	}
	// The settlement runs apart from the cancel's request.
	const refused = "the caller alice canceled the task, so this call was not run"
	deadline := time.Now().Add(15 * time.Second)
	for !slices.ContainsFunc(decisions(s.session("c1")), func(d string) bool { return strings.Contains(d, refused) }) {
		if time.Now().After(deadline) {
			t.Fatalf("the conversation's decisions = %q, want the cancel's refusal", decisions(s.session("c1")))
		}
		time.Sleep(10 * time.Millisecond)
	}
	for {
		w, _ := s.peers.store.LoadWaiting(t.Context(), "c1")
		esc, _ := s.peers.store.LoadEscalated(t.Context(), "c1")
		if w == "" && len(esc) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after the cancel the conversation waits on %q with %d escalated calls", w, len(esc))
		}
		time.Sleep(10 * time.Millisecond)
	}
	transcript, err := s.peers.store.Load(t.Context(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	answered := map[string]bool{}
	for _, it := range transcript {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			answered[o.CallID] = true
		}
	}
	for _, it := range transcript {
		if c, ok := it.(*openresponses.FunctionCall); ok && !answered[c.CallID] {
			t.Errorf("the conversation holds the unanswered call %s", c.CallID)
		}
	}
	if _, err := os.Stat(filepath.Join(s.rig.dir, "PEER")); err == nil {
		t.Error("the call ran")
	}
	if got := triggers(s.session("c1")); len(got) < 2 || got[len(got)-1] != "a2a/alice" {
		t.Errorf("the runs' triggers = %q, want the settlement under the caller's", got)
	}
	next, err := send(t, alice, say("c1", "try again"))
	if err != nil {
		t.Fatalf("the conversation's next message: %v", err)
	}
	if st := next.Status.State; st != a2a.TaskStateCompleted && st != a2a.TaskStateInputRequired {
		t.Errorf("the next task %s, want it run", st)
	}
}

// Without --a2a dax serve mounts no A2A; with it, the endpoint is
// and the card are behind the A2A token.
func TestServeMountsA2AOnlyWhenAsked(t *testing.T) {
	t.Parallel()
	get := func(t *testing.T, url, token string) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, url, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	plain := startServe(t, &steps{}, policy.Rules{})
	if code := get(t, plain.url+a2asrv.WellKnownAgentCardPath, ""); code != http.StatusNotFound {
		t.Errorf("without --a2a, the card = %d, want 404", code)
	}
	if code := get(t, plain.url+a2aPath, plain.token); code != http.StatusNotFound {
		t.Errorf("without --a2a, %s = %d, want 404", a2aPath, code)
	}
	if strings.Contains(plain.out.String(), "a2a:") {
		t.Errorf("without --a2a dax serve said %q", plain.out.String())
	}

	dir := t.TempDir()
	s := startServeFront(t, &steps{}, policy.Rules{}, nil, func(f *serveFront) { f.a2a, f.a2aDir = true, dir })
	if code := get(t, s.url+a2asrv.WellKnownAgentCardPath, ""); code != http.StatusUnauthorized {
		t.Errorf("with --a2a, the card without the token = %d, want 401", code)
	}
	if code := get(t, s.url+a2asrv.WellKnownAgentCardPath, s.a2aToken()); code != http.StatusOK {
		t.Errorf("with --a2a, the card with the A2A token = %d, want 200", code)
	}
	if code := get(t, s.url+a2aPath, ""); code != http.StatusUnauthorized {
		t.Errorf("with --a2a, %s without the token = %d, want 401", a2aPath, code)
	}
	if want := "a2a: " + s.url + a2aPath; !strings.Contains(s.out.String(), want) {
		t.Errorf("dax serve's lines lack %q:\n%s", want, s.out.String())
	}
}

// A dax whose config names another dax serve --a2a as a peer calls it,
// through a tunnel to it, as from another machine: agent_send reaches the
// served agent, its reply is the call's answer, and the served side records
// the conversation in a session of its own.
func TestADaxCallsAServedDax(t *testing.T) {
	s := startServeFront(t, &steps{}, policy.Rules{}, nil, func(f *serveFront) { f.a2a, f.a2aDir = true, t.TempDir() })
	t.Setenv("BUILDER_TOKEN", s.a2aToken())
	through := "http://" + tunnel(t, strings.TrimPrefix(s.url, "http://"))
	callerModel := &steps{parent: [][2]string{{daxa2a.AgentSendTool, `{"agent":"builder","input":"build it"}`}}}
	caller, err := agent.New(t.Context(), agent.Options{
		Model: "scripted", Streamer: callerModel, Dir: t.TempDir(), UserDir: t.TempDir(),
		Store:  agentsession.NewMemoryStore(),
		Policy: &policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{"peer(builder)"}}},
		Extensions: []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Remotes: []daxa2a.Remote{
			{Name: "builder", URL: through, TokenEnv: "BUILDER_TOKEN"},
		}})},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { caller.Close() })
	if !slices.ContainsFunc(caller.Tools(), func(o agentkit.ToolOrigin) bool { return o.Name == daxa2a.AgentSendTool }) {
		t.Fatalf("the served dax is not offered: %v", caller.Tools())
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*patience)
	defer cancel()
	end, err := driveAnswered(t, ctx, caller, agent.Rules{}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the caller's run: %v, %v", end, err)
	}
	if out := sendOutput(t, caller); !strings.Contains(out, "all done") {
		t.Errorf("the call's answer = %q, want the served agent's reply", out)
	}
	listed, err := agent.List(t.Context(), s.rig.o.Root, s.rig.dir)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, sum := range listed {
		if sum.Header.ID == s.rig.sess.ID() {
			continue
		}
		sess, err := s.rig.sess.Recorder().Store().Open(t.Context(), sum.Header.ID)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Equal(userTexts(sess), []string{"build it"}) && slices.Equal(triggers(sess), []string{"a2a/" + a2aPrincipal}) {
			found = true
		}
	}
	if !found {
		t.Errorf("the served side holds no session of the call's conversation among %d", len(listed))
	}
}

// A dax that calls a served dax --a2a-escalate answers the call the
// served side's policy escalates (#83): the question goes to the
// caller's person, its answer goes back on the same task, an approval
// runs the call and a refusal's note reaches the served side, and the
// caller's record holds the person's answer.
func TestADaxAnswersAServedDaxsEscalatedCall(t *testing.T) {
	for _, approve := range []bool{true, false} {
		t.Run(map[bool]string{true: "approved", false: "refused"}[approve], func(t *testing.T) {
			s := startServeFront(t, &steps{parent: [][2]string{{"bash", `{"command":"touch PEER"}`}}}, policy.Rules{}, nil, func(f *serveFront) {
				f.a2a, f.a2aEscalate, f.a2aDir = true, true, t.TempDir()
			})
			t.Setenv("BUILDER_TOKEN", s.a2aToken())
			caller, err := agent.New(t.Context(), agent.Options{
				Model: "scripted", Streamer: &steps{parent: [][2]string{{daxa2a.AgentSendTool, `{"agent":"builder","input":"make it"}`}}}, Dir: t.TempDir(), UserDir: t.TempDir(),
				Store:  agentsession.NewMemoryStore(),
				Policy: &policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{"peer(builder)"}}},
				Extensions: []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Remotes: []daxa2a.Remote{
					{Name: "builder", URL: s.url, TokenEnv: "BUILDER_TOKEN"},
				}})},
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { caller.Close() })
			var asked []string
			reply := func(q agentturn.Question) agenttool.Answer {
				name := ""
				if q.Call != nil {
					name = q.Call.Name
				}
				asked = append(asked, name+": "+q.Elicitation.Message)
				if approve {
					return agenttool.Answer{Action: agenttool.ActionAccept}
				}
				return agenttool.Answer{Action: agenttool.ActionDecline, Note: "not in my tree"}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 2*patience)
			defer cancel()
			if _, err := driveAnswered(t, ctx, caller, agent.Rules{Reply: reply}, openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			if len(asked) != 1 || !strings.HasPrefix(asked[0], "bash: ") {
				t.Errorf("the caller's person was asked %q, want the served side's bash call", asked)
			}
			if _, err := os.Stat(filepath.Join(s.rig.dir, "PEER")); (err == nil) != approve {
				t.Errorf("PEER made: %v, want %v", err == nil, approve)
			}
			// The served conversation's decision says what the caller
			// answered, the refusal's note included.
			listed, err := agent.List(t.Context(), s.rig.o.Root, s.rig.dir)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, sum := range listed {
				if sum.Header.ID == s.rig.sess.ID() {
					continue
				}
				sess, err := s.rig.sess.Recorder().Store().Open(t.Context(), sum.Header.ID)
				if err != nil {
					t.Fatal(err)
				}
				got = append(got, decisions(sess)...)
			}
			want := "approved by the caller"
			if !approve {
				want = "not in my tree"
			}
			if !slices.ContainsFunc(got, func(d string) bool { return strings.Contains(d, want) }) {
				t.Errorf("the served side's decisions %q, want one with %q", got, want)
			}
			callerSess, err := caller.Recorder().Store().Open(t.Context(), caller.ID())
			if err != nil {
				t.Fatal(err)
			}
			data, _ := json.Marshal(callerSess.Entries())
			if !approve && !strings.Contains(string(data), "not in my tree") {
				t.Error("the caller's record does not hold the person's refusal")
			}
		})
	}
}

// An escalated call whose question the person puts away is refused, as by a no:
// the served agent goes on without it, the caller's model reads its answer, and
// the person is asked once.
func TestAnEscalatedCallWhoseQuestionIsPutAwayIsRefused(t *testing.T) {
	s := startServeFront(t, &steps{parent: [][2]string{{"bash", `{"command":"touch PEER"}`}}}, policy.Rules{}, nil, func(f *serveFront) {
		f.a2a, f.a2aEscalate, f.a2aDir = true, true, t.TempDir()
	})
	t.Setenv("BUILDER_TOKEN", s.a2aToken())
	m := &lastRead{Streamer: &steps{parent: [][2]string{{daxa2a.AgentSendTool, `{"agent":"builder","input":"make it"}`}}}}
	caller, err := agent.New(t.Context(), agent.Options{
		Model: "scripted", Streamer: m, Dir: t.TempDir(), UserDir: t.TempDir(),
		Store:  agentsession.NewMemoryStore(),
		Policy: &policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{"peer(builder)"}}},
		Extensions: []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Remotes: []daxa2a.Remote{
			{Name: "builder", URL: s.url, TokenEnv: "BUILDER_TOKEN"},
		}})},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { caller.Close() })
	var asked []string
	reply := func(q agentturn.Question) agenttool.Answer {
		asked = append(asked, q.Elicitation.Message)
		return agenttool.Answer{Action: agenttool.ActionCancel}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*patience)
	defer cancel()
	if _, err := driveAnswered(t, ctx, caller, agent.Rules{Reply: reply}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 {
		t.Errorf("the caller's person was asked %d times, want once:\n%s", len(asked), strings.Join(asked, "\n"))
	}
	for whose, got := range map[string]string{"the caller's call answered": sendOutput(t, caller), "the caller's model read": m.text()} {
		if !strings.Contains(got, " completed; ") || strings.Contains(got, "It waits for an approval") {
			t.Errorf("%s %q, want the work gone on without the call", whose, got)
		}
	}
	if _, err := os.Stat(filepath.Join(s.rig.dir, "PEER")); err == nil {
		t.Error("the call nobody allowed ran")
	}
	listed, err := agent.List(t.Context(), s.rig.o.Root, s.rig.dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, sum := range listed {
		if sum.Header.ID == s.rig.sess.ID() {
			continue
		}
		sess, err := s.rig.sess.Recorder().Store().Open(t.Context(), sum.Header.ID)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, decisions(sess)...)
	}
	t.Logf("the served side's decisions: %q", got)
	if !slices.ContainsFunc(got, func(d string) bool { return strings.Contains(d, "refused this call") }) {
		t.Errorf("the served side's decisions %q, want the call refused", got)
	}
}

// An A2A task stays working while the work its run set going is in
// motion (agentturn's front/a2a, agenttool RFC 0002, The harness's part,
// step 7): a model that ends its turn after starting a background
// command gets the command's end in a run of the same task, whose
// answer is the task's, and that run is on the conversation's record
// and nothing of it on the served session's. Before, the task completed
// at the first run's end and the late result started a run on an agent
// nobody held.
func TestAnA2ATaskWaitsForTheTasksItsRunStarted(t *testing.T) {
	t.Parallel()
	// The command ends a while after the turn that started it has, however
	// long that turn took.
	m := &backgroundThenEnd{command: "while [ ! -e ended ]; do sleep 0.05; done; sleep 1.5; echo DONE-P"}
	// The background tool's command is bash's to allow, and a caller's
	// call that would ask is refused with no view attached.
	rig := startRig(t, &steps{}, policy.Rules{Allow: []string{"bash"}}, func(o *agent.Options) {
		o.Streamer, m.ended = m, filepath.Join(o.Dir, "ended")
	}, nil, false)
	s := serveA2A(t, rig, false, t.TempDir())
	start := time.Now()
	task, err := send(t, s.client(aliceToken), say("c1", "go"))
	if err != nil {
		t.Fatal(err)
	}
	if task.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("task %s, want completed", task.Status.State)
	}
	if !m.sawLate() {
		t.Fatalf("the task ended after %v without the command's late result reaching the model: saw %q; decisions %q", time.Since(start), m.saw, decisions(s.session("c1")))
	}
	if got := artifactText(task); !strings.Contains(got, "ending my turn") || !strings.Contains(got, "it said DONE-P") {
		t.Errorf("the task's artifacts hold %q, want both runs' answers", got)
	}
	answer := ""
	if task.Status.Message != nil {
		for _, p := range task.Status.Message.Parts {
			if tp, ok := p.(a2a.TextPart); ok {
				answer += tp.Text
			}
		}
	}
	if !strings.Contains(answer, "it said DONE-P") {
		t.Errorf("the task's answer = %q, want the answer of the run the late result started", answer)
	}
	sess := s.session("c1")
	if got := triggers(sess); len(got) != 2 || got[0] != "a2a/alice" || !strings.HasPrefix(got[1], agentturn.TriggerCallee+"/") {
		t.Errorf("the conversation's runs' triggers = %q, want the caller's and then the call's whose task ended", got)
	}
	served, err := s.rig.sess.Recorder().Store().Open(t.Context(), s.rig.sess.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got := triggers(served); len(got) != 0 {
		t.Errorf("the served session holds runs %q, want none of the conversation's", got)
	}
	// The conversation goes on from both runs.
	next, err := send(t, s.client(aliceToken), say("c1", "and then"))
	if err != nil || next.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("the next message: task %+v, err %v", next, err)
	}
}

// A caller's message naming a task the served dax holds working, for
// the background work its run set going, is delivered into that task:
// the agent reads it before its next answer, and the task goes on to
// its end. Before, the message was refused as the conversation's task
// in flight.
func TestAMessageNamingAWorkingA2ATaskIsDeliveredIntoIt(t *testing.T) {
	t.Parallel()
	m, in, let := heldCommand(t)
	rig := startRig(t, &steps{}, policy.Rules{Allow: []string{"bash"}}, in, nil, false)
	s := serveA2A(t, rig, false, t.TempDir())
	c := s.client(aliceToken)
	ctx, cancel := context.WithTimeout(t.Context(), 2*patience)
	defer cancel()
	res, err := c.SendMessage(ctx, &a2a.MessageSendParams{Message: say("c1", "go"), Config: &a2a.MessageSendConfig{Blocking: new(bool)}})
	if err != nil {
		t.Fatal(err)
	}
	task, ok := res.(*a2a.Task)
	if !ok {
		t.Fatalf("the answer is a %T, want a task", res)
	}
	// The task is held once the agent has started its command and ended
	// its turn.
	m.awaitTurnEnded(t)
	steer := a2a.NewMessageForTask(a2a.MessageRoleUser, task, a2a.TextPart{Text: "also PINEAPPLE"})
	steer.Metadata = map[string]any{fronta2a.MetaSteer: true}
	if _, err := c.SendMessage(ctx, &a2a.MessageSendParams{Message: steer, Config: &a2a.MessageSendConfig{Blocking: new(bool)}}); err != nil {
		t.Fatalf("a message naming the working task: %v", err)
	}
	// It is read while the command goes on: with the command's end beside it, no
	// request would show that it had not waited for that.
	for deadline := time.Now().Add(patience); ; time.Sleep(10 * time.Millisecond) {
		m.mu.Lock()
		read := slices.Contains(m.saw, "also PINEAPPLE")
		m.mu.Unlock()
		if read {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the agent never read the message delivered into the task")
		}
	}
	let()
	for {
		got, err := c.GetTask(ctx, &a2a.TaskQueryParams{ID: task.ID})
		if err != nil {
			t.Fatal(err)
		}
		if got.Status.State.Terminal() {
			if got.Status.State != a2a.TaskStateCompleted {
				t.Fatalf("the task ended %s, want completed", got.Status.State)
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("the task did not end")
		case <-time.After(50 * time.Millisecond):
		}
	}
	m.mu.Lock()
	saw := slices.Clone(m.saw)
	m.mu.Unlock()
	if !m.sawLate() {
		t.Errorf("the task ended without the command's late result: %q", saw)
	}
}

// callsBuilder sends "go" to the agent "builder" on the prompt "go" and answers
// anything else, a call's output or a late result, with "caller saw: "
// and what it read.
type callsBuilder struct{}

func (callsBuilder) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	text := ""
	switch in := sentInput(req); it := in[len(in)-1].(type) {
	case *openresponses.Message:
		if text = it.Text(); text == "go" {
			call, err := em.FunctionCall("", daxa2a.AgentSendTool)
			if err != nil {
				return err
			}
			if err := call.Arguments(`{"agent":"builder","input":"go"}`); err != nil {
				return err
			}
			if err := call.Close(); err != nil {
				return err
			}
			return em.Complete()
		}
	case *openresponses.FunctionCallOutput:
		text = it.Output.Text
	}
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text("caller saw: " + text); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// The two sides of a call mirror each other. A served dax whose model
// starts a background command and ends its turn keeps its A2A task
// working; the calling dax's call returns at once with a task of its own,
// so the caller's model ends its turn too, the served agent's answer so far
// reaches it as an event, and its last answer as the call's late result, each
// in a run of its own.
func TestACallToAServedDaxMirrorsItsHeldTask(t *testing.T) {
	_, in, let := heldCommand(t)
	s := startServeFront(t, &steps{}, policy.Rules{Allow: []string{"bash"}}, in,
		func(f *serveFront) { f.a2a, f.a2aDir = true, t.TempDir() })
	t.Setenv("BUILDER_TOKEN", s.a2aToken())
	caller, err := agent.New(t.Context(), agent.Options{
		Model: "scripted", Streamer: callsBuilder{}, Dir: t.TempDir(), UserDir: t.TempDir(),
		Store:  agentsession.NewMemoryStore(),
		Policy: &policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{"peer(builder)"}}},
		Extensions: []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Remotes: []daxa2a.Remote{
			{Name: "builder", URL: s.url, TokenEnv: "BUILDER_TOKEN"},
		}})},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { caller.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 2*patience)
	defer cancel()
	end, err := agent.Drive(ctx, caller, agent.Rules{}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the caller's run: %v, %v", end, err)
	}
	var out string
	for _, it := range end.Items {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			out = o.Output.Text
		}
	}
	if !strings.Contains(out, agentAnswers) {
		t.Fatalf("the call's output = %q, want the message handed to a task", out)
	}
	if n := len(caller.Agent().Tasks()); n != 1 {
		t.Fatalf("the caller holds %d tasks, want the call's", n)
	}
	// The caller's run is over, and the command goes on until it has been told of
	// the answer so far.
	for deadline := time.Now().Add(patience); ; time.Sleep(10 * time.Millisecond) {
		if events, _, _ := fromAgent(caller); strings.Contains(events, "ending my turn") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the served agent's answer so far never reached the caller")
		}
	}
	let()
	if err := caller.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	if err := caller.Agent().WaitForIdle(ctx); err != nil {
		t.Fatal(err)
	}
	events, late, answered := fromAgent(caller)
	if !strings.Contains(events, "ending my turn") {
		t.Errorf("the events = %q, want the served agent's answer so far", events)
	}
	if !strings.Contains(late, " completed; ") || !strings.Contains(events+late, "it said DONE-P") || !answered {
		t.Errorf("the late result = %q and the events %q, answered: %v; want the served agent's last answer read", late, events, answered)
	}
}

// fromAgent is what came of a session's one agent_send after it returned: the
// events' data, the late result, and whether the model answered once it had
// them. An artifact made as the task ends is an event, which the result only
// names, and one request may hold the result ahead of it.
func fromAgent(sess *agent.Session) (events, late string, answered bool) {
	for _, it := range sess.Agent().State().Transcript {
		if ev, ok := agenttool.EventOf(it); ok {
			events, answered = events+string(ev.Data), false
			continue
		}
		switch v := it.(type) {
		case *openresponses.FunctionCallOutput:
			if _, is := openresponses.ItemLate(v); is {
				late, answered = v.Output.Text, false
			}
		case *openresponses.Message:
			if v.Role == openresponses.RoleAssistant && strings.HasPrefix(v.Text(), "caller saw: ") {
				answered = true
			}
		}
	}
	return events, late, answered
}

// A session resumed while a peer's task it holds is still working finds
// the task again by its ID (the peer's tool resumes its tasks), and the
// served agent's last answer still arrives as the call's late result. A
// task that ended while the session was closed is found too, and gives
// its answer.
// Serial: it sets BUILDER_TOKEN.
func TestAResumedSessionFindsAPeersHeldTaskAgain(t *testing.T) {
	for _, c := range []struct {
		name  string
		ended bool // the peer's task ends while the caller is closed
	}{{"still working", false}, {"ended while away", true}} {
		t.Run(c.name, func(t *testing.T) { resumeAPeersHeldTask(t, c.ended) })
	}
}

func resumeAPeersHeldTask(t *testing.T, ended bool) {
	served, in, let := heldCommand(t)
	s := startServeFront(t, &steps{}, policy.Rules{Allow: []string{"bash"}}, in,
		func(f *serveFront) { f.a2a, f.a2aDir = true, t.TempDir() })
	t.Setenv("BUILDER_TOKEN", s.a2aToken())
	o := agent.Options{
		Model: "scripted", Streamer: callsBuilder{}, Dir: t.TempDir(), UserDir: t.TempDir(),
		Store:  agentsession.NewMemoryStore(),
		Policy: &policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{"peer(builder)"}}},
		Extensions: []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Remotes: []daxa2a.Remote{
			{Name: "builder", URL: s.url, TokenEnv: "BUILDER_TOKEN"},
		}})},
	}
	caller, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*patience)
	defer cancel()
	if end, err := agent.Drive(ctx, caller, agent.Rules{}, openresponses.UserText("go")); err != nil || end.Reason != agentturn.ReasonDone {
		caller.Close()
		t.Fatalf("the caller's run: %v, %v", end, err)
	}
	if n := len(caller.Agent().Tasks()); n != 1 {
		caller.Close()
		t.Fatalf("the caller holds %d tasks, want the call's", n)
	}
	id, task := caller.ID(), ""
	for _, held := range caller.Agent().Tasks() {
		// The MCP task's id holds the agent's name, the A2A task's id and a
		// part of its own.
		task = strings.Split(held.ID(), "/")[1]
	}
	served.awaitTurnEnded(t)
	// The peer's task is not the session's to end: the close leaves it
	// working and its record open.
	if err := caller.Close(); err != nil {
		t.Fatal(err)
	}
	if ended {
		let()
		c := (&a2aServed{t: t, url: s.url}).client(s.a2aToken())
		for {
			got, err := c.GetTask(ctx, &a2a.TaskQueryParams{ID: a2a.TaskID(task)})
			if err != nil {
				t.Fatal(err)
			}
			if got.Status.State == a2a.TaskStateCompleted {
				break
			}
			select {
			case <-ctx.Done():
				t.Fatalf("the peer's task did not end: %s", got.Status.State)
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	resumed, err := agent.Resume(t.Context(), o, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resumed.Close() })
	// A task that has ended may have given its answer already.
	if n := len(resumed.Agent().Tasks()); n != 1 && !ended {
		t.Fatalf("the resumed session holds %d tasks, want the peer's found again", n)
	}
	let()
	if err := resumed.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	events, late, answered := fromAgent(resumed)
	for !(answered && late != "") && ctx.Err() == nil {
		time.Sleep(20 * time.Millisecond)
		events, late, answered = fromAgent(resumed)
	}
	if !strings.Contains(late, " completed; ") || !strings.Contains(events+late, "it said DONE-P") || !answered {
		t.Errorf("the late result = %q and the events %q, answered: %v; want the served agent's last answer read", late, events, answered)
	}
}
