package agents_test

// Round 12 probe (Q5b): with a front that stays attached and answers
// questions after the parent's run ended, does a background child's
// held call reach it? The shipped test runs with nobody answering.

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/policy"
)

func TestR12ABackgroundChildAsksAnAttachedFront(t *testing.T) {
	m := &bgModels{
		parentCalls: [][2]string{{"task", `{"input":"write hello.txt","background":true}`}},
		childCalls:  [][2]string{{"write", `{"path":"hello.txt","content":"hi\n"}`}},
		childAnswer: "written",
	}
	o, s := bgSession(t, m, &policy.Settings{Builtin: true, Fallback: "ask"})
	// A front that stays: it answers every question, whenever it comes.
	defer s.Answering()()
	var mu sync.Mutex
	var asked []agentturn.Question
	defer s.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		if q, ok := ev.(*agentturn.Question); ok {
			q := *q
			mu.Lock()
			asked = append(asked, q)
			mu.Unlock()
			go s.Reply(context.Background(), q.ID, agenttool.Answer{Action: agenttool.ActionAccept})
		}
		return nil
	})()
	if _, err := prompt(context.Background(), s, "go", nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the child's end to reach the session", func() bool {
		return (m.parentSaw("finished") || m.parentSaw("needs approval")) && idle(s)
	})
	mu.Lock()
	defer mu.Unlock()
	for _, q := range asked {
		call := ""
		if q.Call != nil {
			call = q.Call.Name
		}
		t.Logf("asked: run=%q call_id=%q asked_call=%q msg=%q", q.RunID, q.CallID, call, q.Elicitation.Message)
	}
	_, err := os.Stat(filepath.Join(o.Dir, "hello.txt"))
	t.Logf("questions=%d wrote=%v parentSawFinished=%v parentSawNeedsApproval=%v", len(asked), err == nil, m.parentSaw("finished"), m.parentSaw("needs approval"))
}
