package dax

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/internal/acp"
)

// backgroundThenEnd starts a background command, then ends its turn; it
// answers a late result with that result's last word.
type backgroundThenEnd struct {
	command string
	// ended, when set, is a file made once the answer that ends the first
	// turn is written, which a command can wait for.
	ended string
	mu    sync.Mutex
	saw   []string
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
	case <-time.After(30 * time.Second):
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
