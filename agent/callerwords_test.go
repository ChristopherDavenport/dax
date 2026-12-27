package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/cas"
	"github.com/ChristopherDavenport/openresponses"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// printing is n calls whose outputs are each about a thousand tokens.
func printing(n int) (calls [][2]string) {
	for i := range n {
		calls = append(calls, bashCall(fmt.Sprintf("printf '%%04000d' %d", i)))
	}
	return calls
}

// foldBudget leaves room beside dax's own settings, which weigh about 4,000.
const foldBudget = 14000

// What a made agent's caller sent it is kept word for word through every fold of
// its conversation, as the person's messages are through the main agent's, and
// nothing else is: not the AGENTS.md dax gives it on its way. It is so after a
// restart too, for what was sent before it and after. The record verifies, its
// compactions with it.
func TestACallersMessagesSurviveAMadeAgentsFolds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const brief, more = "Rename Frobnicate to Twiddle, in pkg/a.go and nowhere else.", "Now the docs, and leave the changelog alone."
	model := &asked{main: perPrompt{"go": askPeer(brief)},
		child: &steps{calls: append([][2]string{{"read", `{"path":"sub/a.txt"}`}}, printing(40)...)}}
	o := withAgents(options(t, model), "")
	o.Compact = foldBudget
	write(t, filepath.Join(o.Dir, "sub", "a.txt"), "x\n")
	write(t, filepath.Join(o.Dir, "sub", "AGENTS.md"), "SUB-RULE-badger\n")
	run := func(s *Session, prompt string) {
		t.Helper()
		if _, err := drivePeers(ctx, s, Rules{}, openresponses.UserText(prompt)); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	// held are how often the agent's last request holds each text.
	held := func(m *asked, texts ...string) {
		t.Helper()
		if m.folds < 2 {
			t.Errorf("%d folds, want two at least", m.folds)
		}
		for _, text := range texts {
			n := 0
			for _, it := range sentInput(m.sent[len(m.sent)-1]) {
				if msg, ok := it.(*openresponses.Message); ok && msg.Text() == text {
					n++
				}
			}
			if n != 1 {
				t.Errorf("after %d folds the request holds %q %d times, want once", m.folds, text, n)
			}
		}
	}
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	var spawn string
	run(s, "go")
	held(model, brief)
	for _, e := range s.Kit.Session().Entries() {
		if l, ok := e.(*agentsession.LinkEntry); ok && l.SpawnID != "" {
			spawn = l.SpawnID
		}
	}

	send, _ := json.Marshal(map[string]string{"agent": "worker", "input": more, "context": spawn})
	again := &asked{main: perPrompt{"on": {{daxa2a.AgentSendTool, string(send)}}}, child: &steps{calls: printing(40)}}
	o.Streamer = again
	r, err := Resume(ctx, o, s.ID())
	if err != nil {
		t.Fatal(err)
	}
	run(r, "on")
	held(again, brief, more)

	child := agentsession.SpawnedSessionID(s.ID(), spawn)
	if n, failed, err := verifyAll(ctx, o.Root, child); err != nil || len(failed) != 0 || n == 0 {
		t.Errorf("verify: %d, %v, %v", n, failed, err)
	}
	st, err := cas.Open(o.Root, cas.WithReadOnly())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	sess, err := st.Open(ctx, child)
	if err != nil {
		t.Fatal(err)
	}
	var given bool
	for _, e := range sess.Entries() {
		switch e := e.(type) {
		case *agentsession.ItemEntry:
			m, ok := e.Item.(*openresponses.Message)
			given = given || ok && strings.Contains(m.Text(), "SUB-RULE-badger")
		case *agentsession.CompactionEntry:
			for _, it := range e.Pinned {
				if m, ok := it.(*openresponses.Message); !ok || !slices.Contains([]string{brief, more}, m.Text()) {
					t.Errorf("a fold kept %+v, which its caller did not write", it)
				}
			}
		}
	}
	if !given {
		t.Error("the agent was not given the AGENTS.md of the directory it read in, so the test shows nothing of it")
	}
}
