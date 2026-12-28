package dax

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/acp"
	"github.com/ChristopherDavenport/dax/policy"
)

// backgroundThenEnd starts a background command, then ends its turn; it
// answers a late result with that result's last word.
type backgroundThenEnd struct {
	command string
	// ended, when set, is a file made once the answer that ends the first
	// turn is written, which a command can wait for.
	ended string
	// dir is where the command runs, for heldCommand's let.
	dir string
	mu  sync.Mutex
	saw []string
}

// heldCommand is one whose command goes on until let is called, in the session
// whose options in has made it the model of.
func heldCommand(t *testing.T) (m *backgroundThenEnd, in func(*agent.Options), let func()) {
	t.Helper()
	m = &backgroundThenEnd{command: "while [ ! -e let ]; do sleep 0.05; done; echo DONE-P"}
	in = func(o *agent.Options) { o.Streamer, m.dir = m, o.Dir }
	return m, in, func() {
		if err := os.WriteFile(filepath.Join(m.dir, "let"), nil, 0o600); err != nil {
			t.Error(err)
		}
	}
}

func (m *backgroundThenEnd) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	last, started := "", false
	for _, it := range sentInput(req) {
		switch v := it.(type) {
		case *openresponses.Message:
			if v.Role == openresponses.RoleUser {
				last = v.Text()
			}
		case *openresponses.FunctionCall:
			started = true
		}
	}
	m.mu.Lock()
	m.saw = append(m.saw, last)
	m.mu.Unlock()
	if !started {
		call, err := em.FunctionCall("", "background")
		if err != nil {
			return err
		}
		args, _ := json.Marshal(map[string]string{"action": "start", "command": m.command})
		if err := call.Arguments(string(args)); err != nil {
			return err
		}
		if err := call.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	reply := "ending my turn"
	if strings.Contains(last, "late result") {
		reply = "it said " + strings.TrimSpace(last[strings.LastIndex(last, "DONE"):])
	}
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text(reply); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	if err := em.Complete(); err != nil || m.ended == "" {
		return err
	}
	return os.WriteFile(m.ended, nil, 0o600)
}

// awaitTurnEnded waits until it has begun its command and ended its turn: its
// second request.
func (m *backgroundThenEnd) awaitTurnEnded(t *testing.T) {
	t.Helper()
	for deadline := time.Now().Add(patience); ; time.Sleep(10 * time.Millisecond) {
		m.mu.Lock()
		n := len(m.saw)
		m.mu.Unlock()
		if n >= 2 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the agent never ended its first turn")
		}
	}
}

func (m *backgroundThenEnd) sawLate() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.saw {
		if strings.Contains(s, "late result") && strings.Contains(s, "DONE-P") {
			return true
		}
	}
	return false
}

// -p stays open while the tasks its run started are in motion: a model
// that ends its turn after starting a background command still gets the
// command's end, in a run of its own, before -p exits (agenttool RFC
// 0002, The harness's part, step 7).
func TestPrintWaitsForTheTasksItsRunStarted(t *testing.T) {
	t.Parallel()
	m := &backgroundThenEnd{command: "sleep 1.5; echo DONE-P"}
	sess, _ := sessionOver(t, m)
	// The background tool asks under the test's policy; the person at
	// -p allows it.
	f := &printFront{info: frontInfo{Name: "dax", Prompt: "go"}, in: bufio.NewScanner(strings.NewReader("y\n"))}
	done := make(chan error, 1)
	start := time.Now()
	go func() { done <- f.run(t.Context(), sess, sess) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run: %v", err)
		}
	case <-time.After(patience):
		t.Fatal("-p did not return")
	}
	if !m.sawLate() {
		t.Fatalf("-p returned after %v without the task's late result reaching the model: saw %q", time.Since(start), m.saw)
	}
	if time.Since(start) < time.Second {
		t.Errorf("-p returned in %v, before the command could end", time.Since(start))
	}
}

// ACP's session/prompt stays open the same way: the editor's turn ends
// when the task the run started has ended and the run its result
// started is over, so that run's message reaches the editor inside the
// turn and not after the prompt was answered.
func TestAnACPPromptWaitsForTheTasksItsRunStarted(t *testing.T) {
	t.Parallel()
	m := &backgroundThenEnd{command: "sleep 1.5; echo DONE-P"}
	sess, _ := sessionOver(t, m)
	e := startACP(t, sess, sess.Dir())
	e.setPermit(func(acp.RequestPermissionRequest) acp.RequestPermissionResponse {
		return acp.RequestPermissionResponse{Outcome: acp.PermissionOutcome{Outcome: "selected", OptionID: acp.AllowOnce}}
	})
	e.call(acp.MethodInitialize, acp.InitializeRequest{ProtocolVersion: 1})
	var created acp.NewSessionResponse
	json.Unmarshal(e.call(acp.MethodSessionNew, acp.NewSessionRequest{CWD: sess.Dir()}).Result, &created)
	start := time.Now()
	var res acp.PromptResponse
	json.Unmarshal(e.call(acp.MethodSessionPrompt, acp.PromptRequest{SessionID: created.SessionID, Prompt: []acp.ContentBlock{acp.Text("go")}}).Result, &res)
	if res.StopReason != acp.StopEndTurn {
		t.Errorf("stop reason %q", res.StopReason)
	}
	if !m.sawLate() {
		t.Fatalf("the prompt was answered after %v without the task's late result reaching the model: saw %q", time.Since(start), m.saw)
	}
	if us := e.updates(); !has(us, acp.UpdateAgentMessage, "it said DONE-P") {
		t.Errorf("the run the late result started did not reach the editor inside the turn: %+v", us)
	}
}

// A late result is replayed to an editor as the call's own update: the
// interim output leaves the call in progress, the late output is a
// tool_call_update on the same id that ends it, and neither the frame the
// model read nor an event item is replayed as a user message.
func TestAnACPReplayUpdatesTheCallWithItsLateResult(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	o := agent.Options{
		Model: "scripted", Streamer: &backgroundThenEnd{command: "sleep 1; echo DONE-P"},
		Dir: filepath.Join(base, "project"), Root: filepath.Join(base, "sessions"), UserDir: filepath.Join(base, "user"),
		Extensions: []extension.Extension{coding.New(0), peerTools()},
		Policy:     &policy.Settings{Builtin: true, Fallback: "ask"},
	}
	if err := os.MkdirAll(o.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	e := startACP(t, sess, o.Dir)
	e.setPermit(func(acp.RequestPermissionRequest) acp.RequestPermissionResponse {
		return acp.RequestPermissionResponse{Outcome: acp.PermissionOutcome{Outcome: "selected", OptionID: acp.AllowOnce}}
	})
	e.call(acp.MethodInitialize, acp.InitializeRequest{ProtocolVersion: 1})
	var created acp.NewSessionResponse
	json.Unmarshal(e.call(acp.MethodSessionNew, acp.NewSessionRequest{CWD: o.Dir}).Result, &created)
	e.call(acp.MethodSessionPrompt, acp.PromptRequest{SessionID: created.SessionID, Prompt: []acp.ContentBlock{acp.Text("go")}})
	// An event item on the record, as a tool's event is.
	ev := agenttool.EventItem(agenttool.EventOccurrence{ID: "ev-77", Name: "deploy", Data: json.RawMessage(`{"env":"prod"}`)})
	// A run that takes it records it as an item of the path.
	if _, err := sess.Prompt(t.Context(), ev); err != nil {
		t.Fatalf("a run over the event: %v", err)
	}
	// The event is on the record, and the replay skips it.
	conv, err := sess.Conversation(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	onRecord := false
	for _, r := range conv {
		b, _ := json.Marshal(r.Item)
		if strings.Contains(string(b), "ev-77") {
			onRecord = true
		}
	}
	if !onRecord {
		t.Error("the event item is not on the record")
	}
	e.stop()
	sess.Close()

	o.Streamer = &steps{}
	sess2, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer sess2.Close()
	e2 := startACP(t, sess2, o.Dir)
	e2.call(acp.MethodInitialize, acp.InitializeRequest{ProtocolVersion: 1})
	if m := e2.call(acp.MethodSessionLoad, acp.LoadSessionRequest{SessionID: created.SessionID, CWD: o.Dir}); m.Error != nil {
		t.Fatalf("session/load: %+v", m.Error)
	}
	us := e2.updates()
	var id string
	var statuses []string
	for _, u := range us {
		switch u.SessionUpdate {
		case acp.UpdateToolCall:
			id = u.ToolCallID
		case acp.UpdateToolCallUpdate:
			if u.ToolCallID != id {
				t.Errorf("update for call %q, want the one call %q", u.ToolCallID, id)
			}
			statuses = append(statuses, u.Status)
		case acp.UpdateUserMessage:
			b, _ := json.Marshal(u)
			if strings.Contains(string(b), "late result") || strings.Contains(string(b), "delivered-data") || strings.Contains(string(b), "ev-77") {
				t.Errorf("the late result's frame was replayed as a user message: %s", b)
			}
		}
	}
	if id == "" || len(statuses) != 2 || statuses[0] != acp.StatusInProgress || statuses[1] != acp.StatusCompleted {
		t.Errorf("call %q updates = %v, want in_progress then completed: %+v", id, statuses, us)
	}
	e2.stop()
}
