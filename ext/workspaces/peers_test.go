package workspaces_test

// A peer that watches for events, made to work in a made workspace.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool/mcpserver"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/ext/workspaces"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// orders is a model of the main agent and its peer. The main agent makes the
// call its last "do:" message names, once; anything else is answered "ok".
type orders struct{}

func (orders) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	order := ""
	if !strings.Contains(fmt.Sprint(req.Instructions), "PEER-MARKER") {
		for _, it := range req.Input {
			switch v := it.(type) {
			case *openresponses.Message:
				if o, ok := strings.CutPrefix(v.Text(), "do:"); ok && v.Role == openresponses.RoleUser {
					order = o
				}
			case *openresponses.FunctionCall:
				order = ""
			}
		}
	}
	if name, args, ok := strings.Cut(order, " "); ok {
		c, err := em.FunctionCall("", name)
		if err != nil {
			return err
		}
		if err := c.Arguments(args); err != nil {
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
	if err := msg.Text("ok"); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// deploys is an MCP server with one event type, "deploy".
func deploys(t *testing.T) string {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "ci", Version: "1"}, nil)
	ev, err := mcpserver.AddEvents(srv, mcpserver.EventsOptions{DefaultNextPoll: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ev.Register(mcpserver.EventDef{
		Name: "deploy", Description: "a deploy finished", EmitOnly: true,
		InputSchema:   json.RawMessage(`{"type":"object"}`),
		PayloadSchema: json.RawMessage(`{"type":"object"}`),
		Match:         func(mcpserver.EventContext, mcpserver.Event, json.RawMessage) bool { return true },
	}); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	t.Cleanup(ts.Close)
	return ts.URL
}

// TestClosingAWorkspaceAWatchingPeerIsIn: the watching peer counts as at
// work there, and what the refusal says to do, cancelling its task, is
// enough to close it.
func TestClosingAWorkspaceAWatchingPeerIsIn(t *testing.T) {
	base := t.TempDir()
	s, err := agent.New(t.Context(), agent.Options{
		Model: "scripted", Streamer: orders{}, Dir: base, WorkspaceName: "here",
		Root: filepath.Join(base, "sessions"), UserDir: filepath.Join(base, "user"),
		MCPTrustFile: filepath.Join(base, "user", "mcp-trust.json"), Log: t.Logf,
		Events: true,
		MCP:    []agent.MCPServer{{Name: "ci", URL: deploys(t), Events: &agent.MCPEvents{Types: []agent.MCPEventType{{Name: "deploy"}}}}},
		Policy: &policy.Settings{Builtin: true, Fallback: "ask"},
		Extensions: []extension.Extension{
			workspaces.New(&fakeMaker{}), tasks.New(),
			daxa2a.New(daxa2a.Options{Subagent: agents.Options{Model: "scripted"}}),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	said := func(text string) bool {
		b, err := json.Marshal(s.State().Transcript)
		return err == nil && strings.Contains(string(b), text)
	}
	order := func(o, want string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		allow := agent.Rules{Permit: func(*openresponses.FunctionCall, string) agent.PermitAnswer { return agent.PermitAnswer{Allow: true} }}
		if _, err := agent.Drive(ctx, s, allow, openresponses.UserText("do:"+o)); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(20 * time.Second); !said(want) || s.State().Running; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				b, _ := json.Marshal(s.State().Transcript)
				t.Fatalf("%s: never read %q in %s", o, want, b)
			}
		}
	}
	order(`workspace_create {"name":"w"}`, "Workspace w is made")
	order(`agent_create {"name":"p","description":"watches","instructions":"PEER-MARKER","workspace":"w","events":["ci/deploy"]}`, "Created the agent p")
	// The peer answers, which arrives as an event, and its task stays open:
	// it is watching.
	order(`agent_send {"agent":"p","input":"watch"}`, `"name":"a2a.artifact"`)
	open := s.Agent().Tasks()
	if len(open) != 1 {
		t.Fatalf("%d tasks open once the peer answered, want the watching one", len(open))
	}
	for _, task := range open {
		select {
		case <-task.Done():
			t.Fatal("the peer's task ended, want it watching")
		case <-time.After(200 * time.Millisecond):
		}
	}
	order(`workspace_close {"name":"w"}`, "w is not closed: working in it: p; wait for that work, or cancel its task")
	order(`tasks {}`, "] agent_send (call ")
	b, _ := json.Marshal(s.State().Transcript)
	m := regexp.MustCompile(`\[\\"([^\\]+)\\"\] agent_send \(call `).FindSubmatch(b)
	if m == nil {
		t.Fatalf("no task of the peer's in %s", b)
	}
	order(`task_cancel {"id":"`+string(m[1])+`"}`, "[cancelled")
	order(`workspace_close {"name":"w"}`, "Workspace w is closed")
}
