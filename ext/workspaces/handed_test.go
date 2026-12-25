package workspaces_test

// A peer made to work in a made workspace, handed on to another peer.

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/ext/workspaces"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// handOrders is orders with two peers. The holder, HOLDER-MARKER, sends each
// message on to the peer rev and answers with what came back; rev,
// INSIDE-MARKER, runs its workspace's bash and answers "ran it".
type handOrders struct {
	mu sync.Mutex
	// tools are those each peer was last offered, by marker.
	tools map[string][]string
	// gate, when set, holds rev's requests until it is closed, and entered is
	// closed at the first.
	gate, entered chan struct{}
	once          sync.Once
}

func (s *handOrders) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	instr := fmt.Sprint(req.Instructions)
	marker := ""
	for _, m := range []string{"HOLDER-MARKER", "INSIDE-MARKER"} {
		if strings.Contains(instr, m) {
			marker = m
		}
	}
	if marker == "" {
		return orders{}.CreateStream(ctx, req, sink)
	}
	var names []string
	for _, t := range req.Tools {
		if f, ok := t.(*openresponses.FunctionTool); ok {
			names = append(names, f.Name)
		}
	}
	s.mu.Lock()
	if s.tools == nil {
		s.tools = map[string][]string{}
	}
	s.tools[marker] = names
	s.mu.Unlock()
	if marker == "INSIDE-MARKER" && s.gate != nil {
		s.once.Do(func() { close(s.entered) })
		select {
		case <-s.gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	answered, last := false, ""
	for _, it := range req.Input {
		switch v := it.(type) {
		case *openresponses.Message:
			if v.Role == openresponses.RoleUser {
				answered = false
			}
		case *openresponses.FunctionCallOutput:
			answered, last = true, v.Output.Text
		}
	}
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	if !answered {
		name, args := "mcp__w__bash", `{}`
		if marker == "HOLDER-MARKER" {
			name, args = daxa2a.SendTool, `{"peer":"rev","input":"look"}`
		}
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
	if marker == "INSIDE-MARKER" {
		last = "ran it"
	}
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text("got: " + last); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

func (s *handOrders) offered(marker string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.tools[marker])
}

// handSession is a session over model whose main agent makes one call an
// order, with what each answered, and logged the lines of its log.
type handSession struct {
	t     *testing.T
	s     *agent.Session
	opts  func() agent.Options
	logMu sync.Mutex
	logs  []string
}

// newHandSession is a session with a workspace w, a peer rev in it and a peer
// holder that was given rev.
func newHandSession(t *testing.T, model *handOrders) *handSession {
	t.Helper()
	base := t.TempDir()
	h := &handSession{t: t}
	h.opts = func() agent.Options {
		return agent.Options{
			Model: "scripted", Streamer: model, Dir: base, WorkspaceName: "here",
			Root: filepath.Join(base, "sessions"), UserDir: filepath.Join(base, "user"),
			MCPTrustFile: filepath.Join(base, "user", "mcp-trust.json"),
			Log: func(format string, args ...any) {
				h.logMu.Lock()
				defer h.logMu.Unlock()
				h.logs = append(h.logs, fmt.Sprintf(format, args...))
			},
			Policy: &policy.Settings{Builtin: true, Fallback: "ask"},
			Extensions: []extension.Extension{
				workspaces.New(&fakeMaker{}), tasks.New(),
				daxa2a.New(daxa2a.Options{Subagent: agents.Options{Model: "scripted"}}),
			},
		}
	}
	var err error
	if h.s, err = agent.New(t.Context(), h.opts()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.s.Close() })
	h.want(`workspace_create {"name":"w"}`, "Workspace w is made")
	h.want(`peer_create {"name":"rev","description":"reviews","instructions":"INSIDE-MARKER","workspace":"w"}`, "Created the peer rev")
	h.want(`peer_create {"name":"holder","description":"holds","instructions":"HOLDER-MARKER","peers":["rev"]}`, "Created the peer holder")
	return h
}

// order has the main agent make one call, and returns what it answered.
func (h *handSession) order(o string) string {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(h.t.Context(), 30*time.Second)
	defer cancel()
	allow := agent.Rules{Permit: func(*openresponses.FunctionCall, string) agent.PermitAnswer { return agent.PermitAnswer{Allow: true} }}
	end, err := agent.Drive(ctx, h.s, allow, openresponses.UserText("do:"+o))
	if err != nil {
		h.t.Fatal(err)
	}
	var out []string
	for _, it := range end.Items {
		if v, ok := it.(*openresponses.FunctionCallOutput); ok {
			out = append(out, v.Output.Text)
		}
	}
	return strings.Join(out, "\n")
}

func (h *handSession) want(o, part string) {
	h.t.Helper()
	if got := h.order(o); !strings.Contains(got, part) {
		h.t.Fatalf("%s answered %q, want %q", o, got, part)
	}
}

// The instance works in its original's workspace with its tools, which the
// holder lacks; a closed workspace ends what it takes, and a resumed session
// does not run it.
func TestAPeerOfAWorkspaceIsHandedOn(t *testing.T) {
	model := &handOrders{}
	h := newHandSession(t, model)
	h.want(`peer_send {"peer":"holder","input":"go"}`, "got: got: ran it")
	if inside := model.offered("INSIDE-MARKER"); !slices.Contains(inside, "mcp__w__bash") || slices.Contains(inside, "read") {
		t.Errorf("the instance holds %v, want its workspace's tools alone", inside)
	}
	if held := model.offered("HOLDER-MARKER"); slices.Contains(held, "mcp__w__bash") {
		t.Errorf("the holder holds %v", held)
	}
	h.want(`workspace_close {"name":"w"}`, "Workspace w is closed")
	h.want(`peer_send {"peer":"holder","input":"again"}`, "the peer rev takes no message: its workspace w has ended")
	h.want(`peer_create {"name":"late","description":"holds","peers":["rev"]}`, "peers: rev: its workspace w has ended")
	id := h.s.ID()
	if err := h.s.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	if h.s, err = agent.Resume(t.Context(), h.opts(), id); err != nil {
		t.Fatal(err)
	}
	h.want(`peer_send {"peer":"holder","input":"once more"}`, "the peer rev is not run: it no longer has its workspace w")
}

// A workspace an instance is at work in is not closed under it.
func TestClosingAWorkspaceAnInstanceWorksIn(t *testing.T) {
	model := &handOrders{gate: make(chan struct{}), entered: make(chan struct{})}
	h := newHandSession(t, model)
	defer close(model.gate)
	h.order(`peer_send {"peer":"holder","input":"go","background":true}`)
	select {
	case <-model.entered:
	case <-time.After(20 * time.Second):
		t.Fatal("the instance never ran")
	}
	h.want(`workspace_close {"name":"w"}`, "w is not closed: working in it: a peer of a peer")
}

// A peer given to another that cannot be built is tried again at the next
// message: the holder can neither close it nor make it again.
func TestAGivenPeerThatCouldNotBeBuiltIsTriedAgain(t *testing.T) {
	h := newHandSession(t, &handOrders{})
	h.want(`workspace_close {"name":"w"}`, "Workspace w is closed")
	for _, input := range []string{"one", "two"} {
		h.want(`peer_send {"peer":"holder","input":"`+input+`"}`, "the peer rev could not be built: no workspace")
	}
	h.logMu.Lock()
	defer h.logMu.Unlock()
	tried := 0
	for _, l := range h.logs {
		if strings.Contains(l, "peer rev: not built") {
			tried++
		}
	}
	if tried != 2 {
		t.Errorf("rev was built %d times over two messages, want 2: %q", tried, h.logs)
	}
}
