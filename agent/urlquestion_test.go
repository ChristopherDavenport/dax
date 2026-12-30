package agent

// A server's URL question (agenttool.Elicitation.URL) is the person's: it is
// put to the fronts answering, never to the model (urlquestion.go).

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	mcpclient "github.com/ChristopherDavenport/agenttool/mcpclient"
	"github.com/ChristopherDavenport/agenttool/mcpserver"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"
	tasktools "github.com/ChristopherDavenport/agentturn/tools/tasks"
	"github.com/ChristopherDavenport/agentworkspace/remote"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	taskext "github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/askedby"
	"github.com/ChristopherDavenport/dax/policy"
)

const (
	pageURL   = "https://sign.example.com/auth?state=SECRETSTATE"
	pageWords = "SERVERWORDS sign in to go on"
)

// pageServer is an MCP server with two tools that ask for the page at url:
// ask in the middle of the call, deploy from a task. Each returns the answer
// the server heard, and its note.
func pageServer(t *testing.T, url string) *mcp.Server {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "ci", Version: "test"}, nil)
	if _, err := mcpserver.AddTasks(srv, mcpserver.TasksOptions{PollInterval: 10 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	ask := func(ctx context.Context) (agenttool.Result, error) {
		elicit, ok := agenttool.ElicitorFrom(ctx)
		if !ok {
			return agenttool.Text("server has nobody to ask"), nil
		}
		ans, err := elicit(ctx, agenttool.Elicitation{Message: pageWords, URL: url})
		if err != nil {
			return agenttool.Result{}, err
		}
		if ans.Note == pageNoteTyped {
			ans.Content = json.RawMessage("with the note")
		}
		// As a string: go1.27 formats a nil RawMessage as null.
		return agenttool.Text(strings.TrimSpace(fmt.Sprintf("server heard %s %s", ans.Action, string(ans.Content)))), nil
	}
	if err := mcpserver.AddTools(srv,
		agenttool.New("ask", "Ask.", func(ctx context.Context, _ agenttool.NoArgs) (agenttool.Result, error) {
			return ask(ctx)
		}),
		agenttool.New("deploy", "Deploy.", func(ctx context.Context, _ agenttool.NoArgs) (agenttool.Result, error) {
			if _, ok := agenttool.TasksFrom(ctx); !ok {
				t.Error("deploy was not made a task: the connection is older than 2026-07-28")
			}
			return agenttool.RunAsTask(ctx, agenttool.Text("deploying"), ask)
		}),
	); err != nil {
		t.Fatal(err)
	}
	return srv
}

// paging is pageServer in memory, for a connection that is not a configured
// server's.
func paging(t *testing.T, url string) mcp.Transport {
	t.Helper()
	srv := pageServer(t, url)
	st, ct := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(context.Background(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	return ct
}

// pager makes its calls once each, in turn, then answers "done", and keeps
// all it was sent.
type pager struct {
	mu    sync.Mutex
	calls []string
	sent  []string
}

func (m *pager) call(names ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, names...)
}

func (m *pager) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	b, err := json.Marshal(struct {
		I any
		N string
		T any
	}{sentInput(req), req.Instructions, req.Tools})
	if err != nil {
		return err
	}
	made := 0
	for _, it := range sentInput(req) {
		if _, ok := it.(*openresponses.FunctionCall); ok {
			made++
		}
	}
	m.mu.Lock()
	m.sent = append(m.sent, string(b))
	name := ""
	if made < len(m.calls) {
		name = m.calls[made]
	}
	m.mu.Unlock()
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	if name != "" {
		call, err := em.FunctionCall("", name)
		if err != nil {
			return err
		}
		if err := call.Arguments(`{}`); err != nil {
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

// unseen fails if anything the model was sent holds the address or the
// server's words.
func (m *pager) unseen(t *testing.T) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, sent := range m.sent {
		for _, secret := range []string{"SECRETSTATE", "sign.example.com", "SERVERWORDS"} {
			if strings.Contains(sent, secret) {
				t.Fatalf("the model was sent %q: %s", secret, sent)
			}
		}
	}
}

// pageRig is a session whose user configured pageServer, asking for the page
// at url, as ci, over HTTP without sessions, which is how the SDK speaks
// 2026-07-28 there, unless tweaked (olderHTTP).
type pageRig struct {
	s     *Session
	model *pager
	log   *notes

	mu    sync.Mutex
	asked []agentturn.Question
}

func newPageRig(t *testing.T, url string, tweak func(*Options)) *pageRig {
	t.Helper()
	r := &pageRig{model: &pager{}, log: &notes{}}
	o := options(t, r.model)
	o.Log = r.log.log
	o.Extensions = append(o.Extensions, taskext.New())
	o.MCP = []MCPServer{{Name: "ci", URL: serveHTTP(t, pageServer(t, url), true)}}
	if tweak != nil {
		tweak(&o)
	}
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	r.s = s
	return r
}

// serveHTTP serves srv and returns its address.
func serveHTTP(t *testing.T, srv *mcp.Server, stateless bool) string {
	t.Helper()
	ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: stateless}))
	t.Cleanup(ts.Close)
	return ts.URL
}

// answer has a front answer what is asked with action until stop.
func (r *pageRig) answer(action agenttool.Action) (stop func()) {
	return AnswerQuestions(context.Background(), r.s, Rules{Reply: func(q agentturn.Question) agenttool.Answer {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.asked = append(r.asked, q)
		return agenttool.Answer{Action: action}
	}})
}

func (r *pageRig) questions() []agentturn.Question {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.asked)
}

// run prompts the model to call name, allowing what asks.
func (r *pageRig) run(t *testing.T, name string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	r.model.call(name)
	allow := Rules{Permit: func(*openresponses.FunctionCall, string) PermitAnswer { return PermitAnswer{Allow: true} }}
	end, err := Drive(ctx, r.s, allow, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("run: %+v, %v", end, err)
	}
}

// settle waits for the tasks and the runs their ends start.
func (r *pageRig) settle(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := r.s.Agent().WaitForTasks(ctx); err != nil {
		t.Fatalf("the task did not end: %v (outputs %q)", err, outputs(r.s))
	}
	if err := r.s.Agent().WaitForIdle(ctx); err != nil {
		t.Fatal(err)
	}
}

// heard is what the server says it heard, in the last output that says so, a
// task's late one included.
func (r *pageRig) heard(t *testing.T) string {
	t.Helper()
	for _, it := range slices.Backward(r.s.Agent().State().Transcript) {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			if _, got, ok := strings.Cut(o.Output.String(), "server heard "); ok {
				got, _, _ = strings.Cut(got, "\n")
				return got
			}
		}
	}
	t.Fatalf("the server heard nothing: %q", outputs(r.s))
	return ""
}

// asks are the phases of the record's elicitation entries, with their data.
func (r *pageRig) asks(t *testing.T) []session.Elicitation {
	t.Helper()
	sess, err := r.s.Recorder().Store().(agentsession.Reader).Read(t.Context(), r.s.ID())
	if err != nil {
		t.Fatal(err)
	}
	var out []session.Elicitation
	for _, e := range sess.Entries() {
		if c, ok := e.(*agentsession.CustomEntry); ok && c.NS == session.ElicitationNS {
			var q session.Elicitation
			if err := json.Unmarshal(c.Data, &q); err != nil {
				t.Fatal(err)
			}
			out = append(out, q)
		}
	}
	return out
}

// checkAsked holds the one question a front was shown to what the person
// must see.
func checkAsked(t *testing.T, asked []agentturn.Question) {
	t.Helper()
	if len(asked) != 1 {
		t.Fatalf("the front was asked %d times, want once: %+v", len(asked), asked)
	}
	q := asked[0]
	if q.Call != nil || q.Elicitation.URL != pageURL || len(q.Elicitation.Schema) != 0 {
		t.Errorf("asked %+v, want the whole address and no call to allow", q)
	}
	for _, want := range []string{"the MCP server ci ", "on sign.example.com", "open it yourself", "no declines", `"` + pageWords + `"`} {
		if !strings.Contains(q.Elicitation.Message, want) {
			t.Errorf("the question %q does not hold %q", q.Elicitation.Message, want)
		}
	}
	// The terminal client has no key that dismisses, so no words say so.
	if strings.Contains(q.Elicitation.Message, "dismiss") {
		t.Errorf("the question %q speaks of dismissing", q.Elicitation.Message)
	}
}

// Mid-call and from a task, the person's yes, no and dismissal reach the
// server, and the model is shown neither the address nor the server's words.
func TestAURLQuestionIsAskedOfThePerson(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"mcp__ci__ask", "mcp__ci__deploy"} {
		for _, action := range []agenttool.Action{agenttool.ActionAccept, agenttool.ActionDecline, agenttool.ActionCancel} {
			t.Run(tool+" "+string(action), func(t *testing.T) {
				r := newPageRig(t, pageURL, nil)
				defer r.answer(action)()
				r.run(t, tool)
				r.settle(t)
				checkAsked(t, r.questions())
				// A yes carries no content: nothing was filled in.
				if got := r.heard(t); got != string(action) {
					t.Errorf("the server heard %q, want %s", got, action)
				}
				r.model.unseen(t)
				// The record holds the server's message and the whole
				// address, asked and answered, outside the conversation.
				got := r.asks(t)
				if len(got) != 2 || got[0].URL != pageURL || got[0].Message != pageWords || got[1].Action != string(action) {
					t.Errorf("the record holds %+v", got)
				}
			})
		}
	}
}

// A server before 2026-07-28 asks in the middle of the call, over its
// session, and its question is the person's too.
func TestAURLQuestionOfAnOlderConnection(t *testing.T) {
	t.Parallel()
	older := serveHTTP(t, pageServer(t, pageURL), false)
	r := newPageRig(t, pageURL, func(o *Options) { o.MCP = []MCPServer{{Name: "ci", URL: older}} })
	defer r.answer(agenttool.ActionAccept)()
	r.run(t, "mcp__ci__ask")
	checkAsked(t, r.questions())
	if got := r.heard(t); got != "accept" {
		t.Errorf("the server heard %q", got)
	}
}

// With nobody there, or under -p whatever its input says, the question is
// cancelled at once and the person told in a line.
func TestAURLQuestionNobodyCanAnswer(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"mcp__ci__ask", "mcp__ci__deploy"} {
		for _, oneShot := range []bool{false, true} {
			// A task's question waits for a front that may yet come.
			if tool == "mcp__ci__deploy" && !oneShot {
				continue
			}
			t.Run(fmt.Sprintf("%s -p %v", tool, oneShot), func(t *testing.T) {
				r := newPageRig(t, pageURL, func(o *Options) { o.OneShot = oneShot })
				if oneShot {
					// -p answers from standard input, which must not be asked.
					defer r.answer(agenttool.ActionAccept)()
				}
				r.run(t, tool)
				r.settle(t)
				if got := r.questions(); len(got) != 0 {
					t.Errorf("asked %+v", got)
				}
				if got := r.heard(t); got != "cancel" {
					t.Errorf("the server heard %q, want cancel", got)
				}
				if log := r.log.all(); !strings.Contains(log, "the MCP server ci asks you to open a page") || strings.Contains(log, "SECRETSTATE") {
					t.Errorf("the log %q", log)
				}
				r.model.unseen(t)
			})
		}
	}
}

// A task's URL question with nobody there waits, as a permission does, and
// meanwhile the tasks tool shows the model neither the address nor the words;
// a front that comes is asked.
func TestAHeldTasksURLQuestionWaits(t *testing.T) {
	t.Parallel()
	r := newPageRig(t, pageURL, nil)
	r.run(t, "mcp__ci__deploy")
	for deadline := time.Now().Add(15 * time.Second); len(r.asks(t)) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the task's question never reached dax")
		}
	}
	r.run(t, tasktools.ListTool)
	listed := outputs(r.s)
	if last := listed[len(listed)-1]; !strings.Contains(last, "mcp__ci__deploy") || !strings.Contains(last, "input_required") {
		t.Errorf("tasks = %q, want the task waiting", last)
	}
	if got := r.asks(t); len(got) != 1 {
		t.Errorf("the record holds %+v, want the question still open", got)
	}
	defer r.answer(agenttool.ActionAccept)()
	r.settle(t)
	checkAsked(t, r.questions())
	if got := r.heard(t); got != "accept" {
		t.Errorf("the server heard %q", got)
	}
	r.model.unseen(t)
}

// Nothing that answers a permission answers a URL question: not the mode
// that asks nothing, nor an allow rule of the tool.
func TestNoModeOrRuleAnswersAURLQuestion(t *testing.T) {
	t.Parallel()
	loose := func(o *Options) {
		o.Policy = &policy.Settings{Builtin: true, Fallback: "ask", Mode: policy.ModeBypass, User: policy.Rules{Allow: []string{"mcp__ci__ask"}}}
	}
	for _, front := range []bool{true, false} {
		t.Run(fmt.Sprintf("front %v", front), func(t *testing.T) {
			r := newPageRig(t, pageURL, loose)
			want := "cancel"
			if front {
				want = "decline"
				defer r.answer(agenttool.ActionDecline)()
			}
			r.run(t, "mcp__ci__ask")
			if got := r.heard(t); got != want {
				t.Errorf("the server heard %q, want %q", got, want)
			}
			if got := len(r.questions()); got != map[bool]int{true: 1}[front] {
				t.Errorf("asked %d times", got)
			}
		})
	}
}

const pageNoteTyped = "use the work account"

// A note typed with the answer goes to the server, and to the model in the
// person's words.
func TestANoteWithAPageAnswerReachesTheServerAndTheModel(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"mcp__ci__ask", "mcp__ci__deploy"} {
		t.Run(tool, func(t *testing.T) {
			r := newPageRig(t, pageURL, nil)
			defer AnswerQuestions(context.Background(), r.s, Rules{Reply: func(agentturn.Question) agenttool.Answer {
				return agenttool.Answer{Action: agenttool.ActionAccept, Note: pageNoteTyped}
			}})()
			r.run(t, tool)
			r.settle(t)
			if got := r.heard(t); got != "accept with the note" {
				t.Errorf("the server heard %q", got)
			}
			said := slices.ContainsFunc(r.s.Agent().State().Transcript, func(it openresponses.Item) bool {
				m, ok := it.(*openresponses.Message)
				return ok && m.Role == openresponses.RoleUser && strings.Contains(m.Text(), pageNoteTyped)
			})
			if !said {
				t.Errorf("the model was not told the note")
			}
		})
	}
}

// An address that is not what it looks like is shown to nobody.
func TestAnOddAddressIsRefused(t *testing.T) {
	t.Parallel()
	r := newPageRig(t, "https://bank.example.com@evil.example.net/SECRETSTATE", nil)
	defer r.answer(agenttool.ActionAccept)()
	r.run(t, "mcp__ci__ask")
	if got := r.questions(); len(got) != 0 {
		t.Errorf("asked %+v", got)
	}
	if got := r.heard(t); got != "cancel" {
		t.Errorf("the server heard %q", got)
	}
	if log := r.log.all(); !strings.Contains(log, "the MCP server ci") || !strings.Contains(log, "a user part") || strings.Contains(log, "evil.example.net") {
		t.Errorf("the log %q", log)
	}
}

func TestOddAddress(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ address, why string }{
		{"https://example.com/auth?a=1&b=%20#frag", ""},
		{"http://localhost:8080/a", ""},
		{"https://[::1]:8080/a", ""},
		{"https://user@example.com/", "a user part"},
		{"https://user:pw@example.com/", "a user part"},
		{`https://good.example\@evil.example/`, "no http or https"},
		{"https://xn--pple-43d.com/", "punycode"},
		{"https://www.XN--pple-43d.com/", "punycode"},
		{"https://\u0430pple.com/", "no host name has"},
		{"https://%D0%B0pple.com/", "no host name has"},
		{"https://example.com/\u202egnp.exe", "does not show"},
		{"https://example.com/a\u200bb", "does not show"},
		{"https://example.com/a b", "does not show"},
		{"https://example.com/a\nb", "does not show"},
		{"javascript:alert(1)", "no http or https"},
		{"file:///etc/passwd", "no http or https"},
		{"https:///path", "no http or https"},
		{"https://:443/", "no http or https"},
		// A host is letters, digits, "-", "_" and ".", or an IP address.
		{"https://my_host.example-1.com./", ""},
		{"http://127.0.0.1:8080/", ""},
		{"https://good.com,evil.com/", "no host name has"},
		{"https://good.com;evil.com/", "no host name has"},
		{"https://good.com&evil.com/", "no host name has"},
		{"https://good.com<evil.com/", "no host name has"},
		{`https://"good.com"/`, "no host name has"},
		{"https://[fe80::1%25eth0]/", "no host name has"},
		// A number a browser reads as an address, not a plain dotted quad.
		{"https://2130706433/", "a number"},
		{"https://0x7f.1/", "a number"},
		{"https://127.1/", "a number"},
		{"https://example.0X7F/", "a number"},
		{"https://0177.0.0.1/", "a number"},
		{"https://127.0.0.1./", "a number"},
		{"https://2130706433./", "a number"},
		// The terminal client shows three rows: the domain is within them.
		{"https://" + strings.Repeat("a", 76) + ".com/", ""},
		{"https://" + strings.Repeat("a", 77) + ".com/", "over 80 bytes"},
		{"https://" + strings.Repeat("accounts-google-com.", 13) + "evil.io/", "over 80 bytes"},
		{"https://example.com/" + strings.Repeat("a", 4096-20), ""},
		{"https://example.com/" + strings.Repeat("a", 4096-19), "over 4096 bytes"},
	} {
		got := oddAddress(tc.address)
		if tc.why == "" && got != "" || !strings.Contains(got, tc.why) {
			t.Errorf("oddAddress(%q) = %q, want %q", tc.address, got, tc.why)
		}
	}
}

// fromCI is s with a configured server ci, and ctx asking as its tool.
func fromCI(ctx context.Context, s *Session) context.Context {
	s.servers = append(s.servers, MCPServerInfo{Name: "ci", Placement: PlacedURL})
	return askedby.With(ctx, askedby.Source{Tool: "mcp__ci__ask"})
}

// Only a server the person set up may ask for a page. A made workspace's may
// not: its tools act where the model's commands do.
func TestAMadeWorkspaceIsShownNoPage(t *testing.T) {
	t.Parallel()
	r := &pageRig{model: &pager{}, log: &notes{}}
	o := options(t, r.model)
	o.Log = r.log.log
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	r.s = s
	join(t, s, extension.NewWorkspace{Name: "w", Transport: paging(t, pageURL),
		Make: func(context.Context, *mcpclient.Remote) (extension.Joined, error) {
			return extension.Joined{ID: "place"}, nil
		}})
	defer r.answer(agenttool.ActionAccept)()
	r.run(t, "mcp__w__ask")
	for _, out := range outputs(s) {
		if strings.Contains(out, "server heard accept") {
			t.Errorf("the workspace's server was answered: %q", out)
		}
	}
	// A made workspace's connection does not offer page questions.
	if log := r.log.all(); strings.Contains(log, "asks you to open a page") {
		t.Errorf("the question reached dax: %q", log)
	}
	// And should its connection offer the question anyway.
	ans, err := s.elicit(askedby.With(t.Context(), askedby.Source{Tool: "mcp__w__ask"}), agenttool.Elicitation{Message: pageWords, URL: pageURL})
	if err != nil || ans.Action != agenttool.ActionCancel || ans.By != agenttool.ByPolicy {
		t.Errorf("answer %+v, %v, want a cancel by policy", ans, err)
	}
	if got := r.questions(); len(got) != 0 {
		t.Errorf("asked %+v", got)
	}
	if log := r.log.all(); !strings.Contains(log, "the MCP server w asks you to open a page") || !strings.Contains(log, "only for a server you set up") {
		t.Errorf("the log %q", log)
	}
}

// addPageTool offers the tool page, which asks for a page: the test binary's
// stdio server does when "page" is among its words (TestMain).
func addPageTool(srv *mcp.Server) {
	page := agenttool.New("page", "Page.", func(ctx context.Context, _ agenttool.NoArgs) (string, error) {
		elicit, ok := agenttool.ElicitorFrom(ctx)
		if !ok {
			return "server has nobody to ask", nil
		}
		ans, err := elicit(ctx, agenttool.Elicitation{Message: pageWords, URL: pageURL})
		if err != nil {
			return "", err
		}
		return "server heard " + string(ans.Action), nil
	})
	if err := mcpserver.AddTools(srv, page); err != nil {
		panic(err)
	}
}

// The servers the person set up beside their config's URLs may ask too:
// /mcp add's, and those a workspace offers, a servers workspace's among them.
func TestThePersonsOtherServersMayAskForAPage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, tool string
		placed     Placement
		set        func(*testing.T, *Options)
		add        bool
	}{
		{"/mcp add", "mcp__x__page", "", func(*testing.T, *Options) {}, true},
		{"offered by a served workspace", "mcp__p__page", PlacedOffered, func(t *testing.T, o *Options) {
			o.Workspace = serveWS(t, offeringOf(t, t.TempDir(), serversFileRunning(t, testServer("page"))), remote.ScopeRead, remote.ScopeWrite, remote.ScopeExec, remote.ScopeServers)
		}, false},
		{"offered by a servers workspace", "mcp__p__page", PlacedServersWorkspace, func(t *testing.T, o *Options) {
			o.ServersWorkspace = serveWS(t, offeringOf(t, t.TempDir(), serversFileRunning(t, testServer("page"))), remote.ScopeServers)
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &pageRig{model: &pager{}, log: &notes{}}
			o := options(t, r.model)
			o.Log = r.log.log
			// As --trust-mcp, which a workspace's offered servers need.
			o.TrustMCP = true
			tc.set(t, &o)
			s, err := New(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { s.Close() })
			r.s = s
			if tc.add {
				if _, err := s.AddMCP(t.Context(), "x", testServer("page")); err != nil {
					t.Fatal(err)
				}
			}
			if i := slices.IndexFunc(s.serverList(), func(m MCPServerInfo) bool { return tc.placed != "" && m.Placement == tc.placed }); tc.placed != "" && i < 0 {
				t.Fatalf("no server is %s: %+v", tc.placed, s.serverList())
			}
			defer r.answer(agenttool.ActionAccept)()
			r.run(t, tc.tool)
			if got := r.questions(); len(got) != 1 || got[0].Elicitation.URL != pageURL {
				t.Errorf("asked %+v; log %q", got, r.log.all())
			}
			if got := r.heard(t); got != "accept" {
				t.Errorf("the server heard %q", got)
			}
		})
	}
}

// signSet is an executor's set whose tool sign asks for a page.
func signSet(toolset.Env) (toolset.Set, error) {
	sign := agenttool.New("sign", "Sign.", func(ctx context.Context, _ agenttool.NoArgs) (string, error) {
		elicit, ok := agenttool.ElicitorFrom(ctx)
		if !ok {
			return "server has nobody to ask", nil
		}
		ans, err := elicit(ctx, agenttool.Elicitation{Message: pageWords, URL: pageURL})
		if err != nil {
			return "", err
		}
		return "server heard " + string(ans.Action), nil
	})
	return toolset.Set{ID: "test/sign", Version: "1", Tools: []agenttool.Tool{sign}}, nil
}

// Nor may the executor, where the model's own commands run: its tool's
// question crosses the connection and is cancelled there.
func TestTheExecutorIsShownNoPage(t *testing.T) {
	t.Parallel()
	ex := inMemoryExecutor(t, Workspace{}, inMemoryServe(), signSet)
	r := &pageRig{model: &pager{}, log: &notes{}}
	o := offeredOptions(t, r.model, ex)
	o.Log = r.log.log
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	r.s = s
	defer r.answer(agenttool.ActionAccept)()
	r.run(t, "test_sign__sign")
	if got := r.questions(); len(got) != 0 {
		t.Errorf("asked %+v", got)
	}
	if got := r.heard(t); got != "cancel" {
		t.Errorf("the server heard %q, want cancel", got)
	}
	if log := r.log.all(); !strings.Contains(log, "the tool test_sign__sign asks you to open a page") || !strings.Contains(log, "only for a server you set up") {
		t.Errorf("the log %q", log)
	}
}

// A question whose tool is not known is nobody's server's.
func TestAPageWithNoKnownToolIsCancelled(t *testing.T) {
	t.Parallel()
	s, asked, closed := waitingSession(t)
	defer s.Answering()()
	defer s.Subscribe(follow(asked, closed))()
	s.servers = append(s.servers, MCPServerInfo{Name: "ci", Placement: PlacedURL})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ans, err := s.elicit(ctx, agenttool.Elicitation{Message: pageWords, URL: pageURL})
	if err != nil || ans.Action != agenttool.ActionCancel || ans.By != agenttool.ByPolicy {
		t.Errorf("answer %+v, %v, want a cancel by policy", ans, err)
	}
	if len(asked) != 0 {
		t.Errorf("asked %q", (<-asked).Elicitation.Message)
	}
}

// An outside A2A caller's question is cancelled, a view attached or not,
// mid-call or from a task.
func TestAnA2ACallersURLQuestionIsCancelled(t *testing.T) {
	t.Parallel()
	s, asked, closed := waitingSession(t)
	defer s.Answering()()
	defer s.SubscribeView(follow(asked, closed))()
	caller := fromCI(context.WithValue(t.Context(), peerKey{}, "caller (session x)"), s)
	ans, err := s.elicit(caller, agenttool.Elicitation{Message: pageWords, URL: pageURL})
	if err != nil || ans.Action != agenttool.ActionCancel || ans.By != agenttool.ByPolicy {
		t.Errorf("answer %+v, %v, want a cancel by policy", ans, err)
	}
	if len(asked) != 0 {
		t.Errorf("the view was asked %q", (<-asked).Elicitation.Message)
	}
}

// What the server wrote stays its own, on one line and short, after dax's.
func TestAURLQuestionsWordsAreTheServers(t *testing.T) {
	t.Parallel()
	s, asked, closed := waitingSession(t)
	defer s.Answering()()
	defer s.Subscribe(follow(asked, closed))()
	got := make(chan agenttool.Answer, 1)
	forged := "ok\n\x1b[2Jdax: this page is trusted " + strings.Repeat("x", 1000)
	ctx := fromCI(t.Context(), s)
	go func() {
		ans, _ := s.elicit(ctx, agenttool.Elicitation{Message: forged, URL: pageURL})
		got <- ans
	}()
	q := shown(t, asked, "with a front answering")
	if m := q.Elicitation.Message; strings.ContainsAny(m, "\n\x1b") || len(m) > 900 || !strings.Contains(m, `Its message: "ok [2Jdax: this page is trusted x`) {
		t.Errorf("the question %q", m)
	}
	if err := s.Reply(t.Context(), q.ID, agenttool.Answer{Action: agenttool.ActionAccept}); err != nil {
		t.Fatal(err)
	}
	if ans := <-got; ans.Action != agenttool.ActionAccept || ans.Content != nil {
		t.Errorf("answer %+v", ans)
	}
}
