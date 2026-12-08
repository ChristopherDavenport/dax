package dax

import (
	"bufio"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/openresponses"
)

// backgroundThenEnd starts a background command, then ends its turn; it
// answers a late result with that result's last word.
type backgroundThenEnd struct {
	command string
	mu      sync.Mutex
	saw     []string
}

func (m *backgroundThenEnd) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	last, started := "", false
	for _, it := range req.Input {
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
	return em.Complete()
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
