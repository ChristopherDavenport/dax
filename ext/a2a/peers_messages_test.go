package a2a_test

// Every message to a peer is a task: the call returns once the peer has it,
// and what the peer says arrives by itself.

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/tasks"
)

// settle waits for the session's tasks and the runs they start, and returns
// what each of its calls came to.
func settle(t *testing.T, sess *agent.Session) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := sess.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	if err := sess.Agent().WaitForIdle(ctx); err != nil {
		t.Fatal(err)
	}
	return outputs(&agentturn.RunEnd{Items: came(sess.Agent().State().Transcript, 0)})
}

// slowPeer is peer_create of a peer whose requests holding answers once
// released.
var slowPeer = [2]string{daxa2a.CreateTool, `{"name":"slow","description":"works slowly","instructions":"You are the ` + peerMarker + ` SLOW-PEER."}`}

func slowSend(conversation, input string) [2]string {
	return [2]string{daxa2a.SendTool, fmt.Sprintf(`{"peer":"slow","conversation":%q,"input":%q}`, conversation, input)}
}

// drivenPeers is a session over holding, its peer released when the test
// ends.
func drivenPeers(t *testing.T, calls ...[2]string) (*agent.Session, func(), *agentturn.RunEnd) {
	t.Helper()
	release := make(chan struct{})
	free := sync.OnceFunc(func() { close(release) })
	o := peerOptions(holding{release: release, peerScript: &peerScript{together: 1, calls: calls}}, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	o.Extensions = append(o.Extensions, tasks.New())
	o.Policy.User.Allow = append(o.Policy.User.Allow, "task_cancel")
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	t.Cleanup(free)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	end, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	return sess, free, end
}

// Ten messages sent at once with room for eight: eight are on their way and
// two are refused, whichever they are.
func TestMessagesSentAtOnceCannotAllFindRoom(t *testing.T) {
	calls := [][2]string{slowPeer}
	for i := range 10 {
		calls = append(calls, slowSend(fmt.Sprintf("c%d", i), "go"))
	}
	sess, free, end := drivenPeers(t, calls...)
	out := outputs(end)
	if len(out) != 11 {
		t.Fatalf("outputs %q", out)
	}
	sent, refused := 0, 0
	for _, o := range out[1:] {
		switch {
		case strings.Contains(o, " is running as task "):
			sent++
		case strings.Contains(o, "8 messages to peers are being worked on, the most there may be (max_subagents)"):
			refused++
		}
	}
	if sent != 8 || refused != 2 {
		t.Errorf("%d sent and %d refused, want 8 and 2: %q", sent, refused, out[1:])
	}
	free()
	settle(t, sess)
}

// A second message of one response to a conversation is delivered into the
// first's work.
func TestASecondMessageIsDeliveredIntoTheFirstsWork(t *testing.T) {
	sess, free, end := drivenPeers(t, slowPeer, slowSend("main", "one"), slowSend("main", "two"))
	out := outputs(end)
	if len(out) != 3 || !strings.Contains(out[1], " is running as task ") || !strings.Contains(out[2], "which is still working on its task") {
		t.Fatalf("outputs %q", out)
	}
	free()
	if got := settle(t, sess); !strings.Contains(got[1], "two") {
		t.Errorf("the first message's answer = %q, want the work to have read the second", got[1])
	}
}
