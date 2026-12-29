package workspaces_test

// A peer made to work in a made workspace, handed on to another peer.

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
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
	input, err := sentInput(req)
	if err != nil {
		return err
	}
	answered, last := false, ""
	for _, it := range input {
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
	// The message is being worked on: the answer wakes the peer.
	if answered && strings.Contains(last, sentTo) {
		return em.Complete()
	}
	if !answered {
		name, args := "mcp__w__bash", `{}`
		if marker == "HOLDER-MARKER" {
			name, args = daxa2a.AgentSendTool, `{"agent":"rev","input":"look"}`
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
	maker *fakeMaker
	s     *agent.Session
	opts  func() agent.Options
	logMu sync.Mutex
	logs  []string
}

// newHandSession is a session with a workspace w, a peer rev in it and a peer
// holder that was given rev.
func newHandSession(t *testing.T, model *handOrders, edit ...func(*handSession)) *handSession {
	t.Helper()
	base := t.TempDir()
	h := &handSession{t: t, maker: &fakeMaker{}}
	for _, f := range edit {
		f(h)
	}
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
				workspaces.New(h.maker), tasks.New(),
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
	h.want(`agent_create {"name":"rev","description":"reviews","instructions":"INSIDE-MARKER","workspace":"w"}`, "Made the agent rev")
	h.want(`agent_create {"name":"holder","description":"holds","instructions":"HOLDER-MARKER","agents":["rev"]}`, "Made the agent holder")
	return h
}

// slowly has the maker do what verbs name only some time after the run that asked
// for it ended, told that the call goes on, as a machine at work may.
func slowly(verbs ...string) func(*handSession) {
	return func(h *handSession) {
		h.maker.during = map[string]func(){}
		for _, v := range verbs {
			h.maker.during[v] = func() {
				told := func() bool {
					st := h.s.State()
					if st.Running {
						return false
					}
					for _, it := range st.Transcript {
						o, ok := it.(*openresponses.FunctionCallOutput)
						if ok && strings.Contains(o.Output.Text, slowWords[v]) {
							return true
						}
					}
					return false
				}
				for end := time.Now().Add(time.Minute); !told() && time.Now().Before(end); {
					time.Sleep(5 * time.Millisecond)
				}
				time.Sleep(200 * time.Millisecond)
			}
		}
	}
}

// slowWords begin what the call says that has the maker do each verb.
var slowWords = map[string]string{"make": making, "return": closing}

// order has the main agent make one call, and returns what it answered: a
// message's answer, once it has come, and what a call that took long came to.
func (h *handSession) order(o string) string {
	h.t.Helper()
	return h.ordered(o, true)
}

// send has the main agent make one call, and returns what the call itself
// returned, or came to when it took long, without waiting for a message's answer.
func (h *handSession) send(o string) string {
	h.t.Helper()
	return h.ordered(o, false)
}

func (h *handSession) ordered(o string, wait bool) string {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(h.t.Context(), time.Minute)
	defer cancel()
	allow := agent.Rules{Permit: func(*openresponses.FunctionCall, string) agent.PermitAnswer { return agent.PermitAnswer{Allow: true} }}
	end, err := agent.Drive(ctx, h.s, allow, openresponses.UserText("do:"+o))
	if err != nil {
		h.t.Fatal(err)
	}
	going := []string{making, closing}
	if wait {
		going = append(going, sentTo)
	}
	answered(h.t, ctx, h.s, allow, going...)
	return strings.Join(outputs(h.s.State().Transcript, end.Items), "\n")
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
	t.Parallel()
	t.Run("at once", func(t *testing.T) { handedOn(t) })
	t.Run("the workspace slow to make and to close", func(t *testing.T) { handedOn(t, slowly("make", "return")) })
}

func handedOn(t *testing.T, edit ...func(*handSession)) {
	model := &handOrders{}
	h := newHandSession(t, model, edit...)
	first := h.order(`agent_send {"agent":"holder","input":"go"}`)
	if !strings.Contains(first, "got: ran it") {
		t.Fatalf("the holder answered %q", first)
	}
	// The holder's instance of rev is its conversation's: more in it reaches that one.
	at := regexp.MustCompile(`peer_holder_c[0-9a-f]+`).FindString(first)
	more := func(input string) string {
		return fmt.Sprintf(`agent_send {"agent":"holder","input":%q,"context":%q}`, input, at)
	}
	if inside := model.offered("INSIDE-MARKER"); !slices.Contains(inside, "mcp__w__bash") || slices.Contains(inside, "read") {
		t.Errorf("the instance holds %v, want its workspace's tools alone", inside)
	}
	if held := model.offered("HOLDER-MARKER"); slices.Contains(held, "mcp__w__bash") {
		t.Errorf("the holder holds %v", held)
	}
	h.want(`workspace_close {"name":"w"}`, "Workspace w is closed")
	h.want(more("again"), "the agent rev takes no message: its workspace w has ended")
	h.want(`agent_create {"name":"late","description":"holds","agents":["rev"]}`, "agents: rev: its workspace w has ended")
	id := h.s.ID()
	if err := h.s.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	if h.s, err = agent.Resume(t.Context(), h.opts(), id); err != nil {
		t.Fatal(err)
	}
	h.want(more("once more"), "the agent rev could not be made again: it no longer has its workspace w")
}

// A workspace an instance is at work in is not closed under it.
func TestClosingAWorkspaceAnInstanceWorksIn(t *testing.T) {
	t.Parallel()
	model := &handOrders{gate: make(chan struct{}), entered: make(chan struct{})}
	h := newHandSession(t, model)
	defer close(model.gate)
	if got := h.send(`agent_send {"agent":"holder","input":"go"}`); !strings.Contains(got, sentTo) {
		t.Fatalf("the send answered %q", got)
	}
	select {
	case <-model.entered:
	case <-time.After(time.Minute):
		t.Fatal("the instance never ran")
	}
	// The message is unanswered while the gate holds, so nothing waits for it.
	if got := h.send(`workspace_close {"name":"w"}`); !strings.Contains(got, "w is not closed: working in it: an agent made by another agent") {
		t.Fatalf("closing the workspace answered %q", got)
	}
}

// A peer given to another that cannot be built is tried again at the next
// message: the holder can neither close it nor make it again.
func TestAGivenPeerThatCouldNotBeBuiltIsTriedAgain(t *testing.T) {
	t.Parallel()
	h := newHandSession(t, &handOrders{})
	h.want(`workspace_close {"name":"w"}`, "Workspace w is closed")
	for _, input := range []string{"one", "two"} {
		h.want(`agent_send {"agent":"holder","input":"`+input+`"}`, "the agent rev could not be made again: no workspace")
	}
	h.logMu.Lock()
	defer h.logMu.Unlock()
	tried := 0
	for _, l := range h.logs {
		if strings.Contains(l, "agent rev: not built") {
			tried++
		}
	}
	if tried != 2 {
		t.Errorf("rev was built %d times over two messages, want 2: %q", tried, h.logs)
	}
}
