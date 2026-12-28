package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	judgements "github.com/ChristopherDavenport/agentmonitor/record"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/cas"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/shadow"
	"github.com/ChristopherDavenport/dax/policy"
)

// shadowed is a session's model that is its shadow judge too, which allows what it
// is asked about and keeps what it was sent.
type shadowed struct {
	openresponses.Streamer
	mu   *sync.Mutex
	sent *[]string
}

func (m shadowed) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if req.Model != "judge" {
		return m.Streamer.CreateStream(ctx, req, sink)
	}
	m.mu.Lock()
	*m.sent = append(*m.sent, req.Input[len(req.Input)-1].(*openresponses.Message).Text())
	m.mu.Unlock()
	resp := openresponses.NewResponse(req)
	resp.Status = openresponses.ResponseStatusCompleted
	resp.Output = openresponses.Items{openresponses.AssistantText("A")}
	return sink.Send(&openresponses.ResponseCompletedEvent{Response: resp})
}

// A made agent's folds keep what its caller wrote as the main agent's keep what
// the person did, and to the judges a caller's message stays none of the person's
// words: they are sent what the person typed, and no message the agent had, before
// its folds and after them, and after a restart.
func TestAMadeAgentsFoldLeavesTheJudgesThePersonsWordsAlone(t *testing.T) {
	t.Parallel()
	ctx := agentturn.ContextWithTrigger(context.Background(), AtTerminal)
	const typed, later = "PERSON tidy up", "PERSON now the docs"
	const brief, more = "BRIEF rename Frobnicate", "BRIEF leave the changelog alone"
	// Each prints about a thousand tokens and is one no rule settles.
	calls := func(n int) (out [][2]string) {
		for i := range n {
			out = append(out, bashCall(fmt.Sprintf("true %d; printf '%%04000d' %d", i, i)))
		}
		return out
	}
	model := &asked{main: perPrompt{typed: askPeer(brief)}, child: &steps{calls: calls(40)}}
	o := withAgents(options(t, model), "")
	var mu sync.Mutex
	var sent []string
	o.Compact = foldBudget
	o.Policy = &policy.Settings{Builtin: true, Fallback: "allow"}
	o.Extensions = append(o.Extensions, shadow.New(shadow.Options{Root: shadow.RootOf(o.Root), Quick: "judge", Reason: "judge", MaxTokens: 1 << 30,
		Delegation: []string{daxa2a.CreateTool, daxa2a.AgentSendTool}, Extensions: o.Extensions}))
	run := func(s *Session, m *asked, prompt string) {
		t.Helper()
		if _, err := drivePeers(ctx, s, Rules{}, openresponses.UserText(prompt)); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if m.folds < 2 {
			t.Errorf("%d folds, want two at least", m.folds)
		}
	}
	o.Streamer = shadowed{model, &mu, &sent}
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	run(s, model, typed)
	var spawn string
	for _, e := range s.Kit.Session().Entries() {
		if l, ok := e.(*agentsession.LinkEntry); ok && l.SpawnID != "" {
			spawn = l.SpawnID
		}
	}
	first := len(sent)

	send, _ := json.Marshal(map[string]string{"agent": "worker", "input": more, "context": spawn})
	again := &asked{main: perPrompt{later: {{daxa2a.AgentSendTool, string(send)}}}, child: &steps{calls: calls(40)}}
	o.Streamer = shadowed{again, &mu, &sent}
	r, err := Resume(ctx, o, s.ID())
	if err != nil {
		t.Fatal(err)
	}
	run(r, again, later)

	if first == 0 || len(sent) == first {
		t.Fatalf("the judge was asked %d times, %d of them after the restart", len(sent), len(sent)-first)
	}
	if !strings.Contains(sent[0], `{"user":"`+typed+`"}`) {
		t.Errorf("the judge's log does not begin with what the person typed:\n%s", sent[0])
	}
	if after := strings.Join(sent[first:], "\n"); !strings.Contains(after, `{"user":"`+typed+`"}`) || !strings.Contains(after, `{"user":"`+later+`"}`) {
		t.Errorf("after the restart the judge's log lacks what the person typed:\n%s", sent[first])
	}
	for i, text := range sent {
		if strings.Contains(text, "BRIEF") {
			t.Errorf("request %d of %d holds what the main agent wrote its agent:\n%s", i, len(sent), text)
		}
	}

	// Every one judged is the agent's, of its session, and none failed.
	judges, err := cas.Open(shadow.RootOf(o.Root), cas.WithReadOnly())
	if err != nil {
		t.Fatal(err)
	}
	defer judges.Close()
	as, err := judgements.Of(ctx, judges, agentsession.SpawnedSessionID(s.ID(), spawn))
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range as {
		if a.Error != "" && !strings.Contains(a.Error, "context canceled") || a.NotJudged != "" {
			t.Errorf("not judged: %+v", a)
		}
	}
	if len(as) < len(sent) {
		t.Errorf("%d judgements of the agent's calls, and %d requests", len(as), len(sent))
	}

	// The folds did keep the caller's words, so the test shows something of them.
	st, err := cas.Open(filepath.Clean(o.Root), cas.WithReadOnly())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	child, err := st.Read(ctx, agentsession.SpawnedSessionID(s.ID(), spawn))
	if err != nil {
		t.Fatal(err)
	}
	kept := map[string]bool{}
	for _, e := range child.Entries() {
		if c, ok := e.(*agentsession.CompactionEntry); ok {
			for _, it := range c.Pinned {
				kept[it.(*openresponses.Message).Text()] = true
			}
		}
	}
	if !kept[brief] || !kept[more] {
		t.Errorf("the folds kept %v, want what the caller wrote", kept)
	}
}
