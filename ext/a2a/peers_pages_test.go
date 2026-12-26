package a2a_test

// A server's URL question in a created peer's call goes up to the person as a
// permission does, naming the peer and the server.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agenttool/mcpserver"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/agent"
)

const (
	pageURL   = "https://sign.example.com/auth?state=SECRETSTATE"
	pageWords = "SERVERWORDS sign in to go on"
)

// pageServer is the MCP server ci, whose tools ask for a page to be opened,
// ask in the middle of the call and deploy from a task, and send what they
// heard.
func pageServer(t *testing.T) (url string, heard chan agenttool.Action) {
	t.Helper()
	heard = make(chan agenttool.Action, 16)
	srv := mcp.NewServer(&mcp.Implementation{Name: "ci", Version: "1"}, nil)
	if _, err := mcpserver.AddTasks(srv, mcpserver.TasksOptions{PollInterval: 10 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	ask := func(ctx context.Context) (agenttool.Result, error) {
		elicit, ok := agenttool.ElicitorFrom(ctx)
		if !ok {
			return agenttool.Text("nobody to ask"), nil
		}
		ans, err := elicit(ctx, agenttool.Elicitation{Message: pageWords, URL: pageURL})
		if err != nil {
			return agenttool.Result{}, err
		}
		heard <- ans.Action
		return agenttool.Text("asked"), nil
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
	// Stateless: the SDK speaks 2026-07-28, which tasks need, over HTTP
	// only so.
	ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: true}))
	t.Cleanup(ts.Close)
	return ts.URL, heard
}

// onceScript makes each role's calls once, in turn, and keeps all it was
// sent. The role is the "ROLE-x" of the instructions, else main.
type onceScript struct {
	calls map[string][][2]string
	mu    sync.Mutex
	sent  []string
}

func (s *onceScript) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	role := "main"
	if m := roleMark.FindStringSubmatch(fmt.Sprint(req.Instructions)); m != nil {
		role = m[1]
	}
	made := 0
	for _, it := range req.Input {
		if _, ok := it.(*openresponses.FunctionCall); ok {
			made++
		}
	}
	b, err := json.Marshal([]any{sentInput(req), req.Instructions, req.Tools})
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.sent = append(s.sent, string(b))
	s.mu.Unlock()
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	if calls := s.calls[role]; made < len(calls) {
		c, err := em.FunctionCall("", calls[made][0])
		if err != nil {
			return err
		}
		if err := c.Arguments(calls[made][1]); err != nil {
			return err
		}
		if err := c.Close(); err != nil {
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

func (s *onceScript) unseen(t *testing.T) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sent := range s.sent {
		for _, secret := range []string{"SECRETSTATE", "sign.example.com", "SERVERWORDS"} {
			if strings.Contains(sent, secret) {
				t.Fatalf("a model was sent %q: %s", secret, sent)
			}
		}
	}
}

func TestAPeersURLQuestionReachesThePerson(t *testing.T) {
	for _, tc := range []struct {
		name    string
		tool    string
		nested  bool
		oneShot bool
		from    string // "" is nobody asked
	}{
		{"mid-call", "mcp__ci__ask", false, false, "in the peer ay, the MCP server ci asks"},
		{"from a task", "mcp__ci__deploy", false, false, "in the peer ay, the MCP server ci asks"},
		{"a peer's peer, mid-call", "mcp__ci__ask", true, false, "in the peer bee, the MCP server ci asks"},
		{"a peer's peer, from a task", "mcp__ci__deploy", true, false, "in the peer bee, the MCP server ci asks"},
		{"-p", "mcp__ci__ask", false, true, ""},
		{"-p, from a task", "mcp__ci__deploy", false, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url, heard := pageServer(t)
			made := func(name, role string, tools ...string) [2]string {
				a, _ := json.Marshal(map[string]any{"name": name, "description": "d", "instructions": "You are ROLE-" + role + ".", "tools": tools})
				return createCall(string(a))
			}
			model := &onceScript{calls: map[string][][2]string{
				"main": {made("ay", "A", tc.tool), sendCall("ay", "go")},
				"A":    {{tc.tool, `{}`}},
			}}
			if tc.nested {
				model.calls = map[string][][2]string{
					"main": {made("ay", "A", "peer_create", "peer_send", tc.tool), sendCall("ay", "go")},
					"A":    {made("bee", "B", tc.tool), sendCall("bee", "go")},
					"B":    {{tc.tool, `{}`}},
				}
			}
			o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
			depth := 2
			o.MaxSubagentDepth, o.OneShot = &depth, tc.oneShot
			o.MCP = []agent.MCPServer{{Name: "ci", URL: url}}
			o.Policy.User.Allow = append(o.Policy.User.Allow, tc.tool)
			sess, err := agent.New(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { sess.Close() })
			var (
				mu    sync.Mutex
				asked []agentturn.Question
			)
			rules := agent.Rules{Reply: func(q agentturn.Question) agenttool.Answer {
				mu.Lock()
				defer mu.Unlock()
				asked = append(asked, q)
				return agenttool.Answer{Action: agenttool.ActionAccept}
			}}
			ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
			defer cancel()
			if end, err := driven(t, ctx, sess, rules, openresponses.UserText("go")); err != nil || end.Reason != agentturn.ReasonDone {
				t.Fatalf("the run: %+v, %v", end, err)
			}
			want := agenttool.ActionAccept
			if tc.from == "" {
				want = agenttool.ActionCancel
			}
			select {
			case got := <-heard:
				if got != want {
					t.Errorf("the server heard %s, want %s", got, want)
				}
			case <-ctx.Done():
				t.Fatalf("the server heard nothing; asked %+v", asked)
			}
			mu.Lock()
			defer mu.Unlock()
			switch {
			case tc.from == "":
				if len(asked) != 0 {
					t.Errorf("asked %+v", asked)
				}
			case len(asked) != 1:
				t.Errorf("asked %d times: %+v", len(asked), asked)
			default:
				q := asked[0]
				if q.Call != nil || q.Elicitation.URL != pageURL || !strings.Contains(q.Elicitation.Message, tc.from) {
					t.Errorf("asked %+v, want %q", q, tc.from)
				}
			}
			model.unseen(t)
		})
	}
}
