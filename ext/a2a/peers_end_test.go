package a2a_test

// PROTOTYPE (peer-proto, gap one): a created peer ends with the session.

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// peerRequests is how many requests the peer's model has had.
func (s *heldScript) peerRequests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.peerSaw)
}

// lastMainRequest is the input of the main agent's last request, a line
// an item.
func (s *heldScript) lastMainRequest() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.mainReqs) == 0 {
		return ""
	}
	return s.mainReqs[len(s.mainReqs)-1]
}

// backgroundRecords logs what s holds of background work: the started
// and ended records, and anything queued.
func backgroundRecords(t *testing.T, name string, s *agentsession.Session) {
	t.Helper()
	for _, e := range s.Entries() {
		b, _ := agentsession.MarshalEntry(e)
		if str := string(b); strings.Contains(str, "agenttool.background") || strings.Contains(str, `"type":"queued"`) {
			if len(str) > 700 {
				str = str[:700]
			}
			t.Logf("%s: %s", name, str)
		}
	}
}

// A session closed while a created peer's task is held for a background
// command: the close returns in seconds, the command is stopped, the
// peer's model gets no request after the close, and the main agent's
// mirrored task is ended on the record.
func TestACreatedPeerEndsWithItsSession(t *testing.T) {
	const command = "sleep 30.4172"
	model := &heldScript{command: command}
	model.calls = [][2]string{creating(), {daxa2a.SendTool, `{"peer":"builder","input":"go"}`}}
	store := agentsession.NewMemoryStore()
	dir, userDir := t.TempDir(), t.TempDir()
	sess, err := agent.New(t.Context(), heldOptions(model, store, dir, userDir))
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	t.Cleanup(func() {
		if !closed {
			sess.Close()
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	if end, err := agent.Drive(ctx, sess, accepting(t), openresponses.UserText("go")); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	if n := len(sess.Agent().Tasks()); n != 1 {
		t.Fatalf("the main agent holds %d tasks, want the call's", n)
	}
	if !running(command) {
		t.Fatalf("the peer's command is not running before the close")
	}
	id := sess.ID()
	before := model.peerRequests()
	start := time.Now()
	err = sess.Close()
	closed = true
	took := time.Since(start)
	atClose := model.peerRequests()
	t.Logf("the close took %v (error %v); the peer's command still runs as it returned: %v", took, err, running(command))
	if took > 5*time.Second {
		t.Errorf("the close took %v, want under 5s", took)
	}
	gone := false
	for wait := time.Now().Add(2 * time.Second); time.Now().Before(wait); time.Sleep(50 * time.Millisecond) {
		if !running(command) {
			gone = true
			break
		}
	}
	if !gone {
		t.Errorf("the peer's command still runs 2s after the close")
	}
	time.Sleep(1500 * time.Millisecond)
	later := model.peerRequests()
	t.Logf("the peer's model requests: %d before the close, %d as it returned, %d a moment (1.5s) later", before, atClose, later)
	if later != atClose {
		t.Errorf("the peer's model had %d requests after the close returned", later-atClose)
	}
	main, err := store.Open(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	backgroundRecords(t, "main after the close", main)
	child, err := store.Open(ctx, agentsession.SpawnedSessionID(id, daxa2a.SpawnID("builder", "main")))
	if err != nil {
		t.Fatal(err)
	}
	dump(t, "child after the close", child)

	resumed, err := agent.Resume(t.Context(), heldOptions(model, store, dir, userDir), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resumed.Close() })
	t.Logf("the resumed main agent holds %d tasks", len(resumed.Agent().Tasks()))
	end, err := agent.Drive(ctx, resumed, accepting(t), openresponses.UserText("status"))
	if err != nil {
		t.Fatalf("the resumed run: %+v, %v", end, err)
	}
	t.Logf("the resumed main agent's request, whole:\n%s", model.lastMainRequest())
	t.Logf("the resumed main agent's answer: %q", lastAnswer(resumed))
	main, err = store.Open(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	backgroundRecords(t, "main after the resume", main)
	if n := verified(t, "main", main, store); n != 0 {
		t.Errorf("the main session: %d verifier findings", n)
	}
	if n := verified(t, "child", child, store); n != 0 {
		t.Errorf("the child session: %d verifier findings", n)
	}
}
