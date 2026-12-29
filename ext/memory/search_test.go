package memory_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
)

// conversation_search finds what an earlier session of this project
// said, unasked: the project's top-level sessions, newest first, not
// another project's and not the calling session's own; its output is
// labelled untrusted (#157).
func TestConversationSearchReadsThisProjectsSessions(t *testing.T) {
	ctx := context.Background()
	o, _ := session(t, nil)
	o.Root = filepath.Join(filepath.Dir(o.UserDir), "sessions")
	other := filepath.Join(filepath.Dir(o.Dir), "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	// Three sessions before: two here, one in another project, each
	// saying a word of its own beside "backoff".
	for _, tc := range []struct{ dir, text string }{
		{o.Dir, "the backoff is 250ms here"},
		{other, "the backoff is 9s over there"},
		{o.Dir, "the backoff doubles each try"},
	} {
		p := o
		p.Dir = tc.dir
		p.Streamer = &scripted{}
		s, err := agent.New(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := prompt(ctx, s, tc.text, nil); err != nil {
			t.Fatal(err)
		}
		s.Close()
	}
	model := &kept{scripted: scripted{calls: [][2]string{{agentkit.ConversationSearchTool, `{"query":"backoff"}`}}}}
	o.Streamer = model
	s, err := agent.New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var asked []string
	if _, err := prompt(ctx, s, "what backoff did we settle on?", func(c *openresponses.FunctionCall, _ string) bool {
		asked = append(asked, c.Name)
		return false
	}); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 0 {
		t.Errorf("asked about %v; a search of this project runs unasked", asked)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	var out string
	for _, it := range model.reqs[len(model.reqs)-1].Input {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			out = o.Output.Text
		}
	}
	for _, want := range []string{"250ms here", "doubles each try"} {
		if !strings.Contains(out, want) {
			t.Errorf("the search did not find %q:\n%s", want, out)
		}
	}
	for _, not := range []string{"9s over there", "settle on"} {
		if strings.Contains(out, not) {
			t.Errorf("the search found %q, from another project or this session:\n%s", not, out)
		}
	}
	tl, ok := s.Kit.LookupTool(agentkit.ConversationSearchTool)
	if !ok {
		t.Fatal("no conversation_search")
	}
	if f, ok := agenttool.FlowOf(tl); !ok || len(f.Reads) != 1 || f.Reads[0] != agenttool.LabelUntrusted {
		t.Errorf("conversation_search's flow %+v, want reads untrusted", f)
	}
}

// turns answers each request with the next of its texts, and one that begins
// with "{" as a call of conversation_search.
type turns struct {
	kept
	texts []string
}

func (m *turns) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	m.mu.Lock()
	m.reqs = append(m.reqs, req)
	text := m.texts[min(len(m.reqs), len(m.texts))-1]
	m.mu.Unlock()
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	if strings.HasPrefix(text, "{") {
		call, err := em.FunctionCall("", agentkit.ConversationSearchTool)
		if err != nil {
			return err
		}
		if err := errors.Join(call.Arguments(text), call.Close()); err != nil {
			return err
		}
		return em.Complete()
	}
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := errors.Join(msg.Text(text), msg.Close()); err != nil {
		return err
	}
	return em.Complete()
}

// What compaction took out of the conversation is found again from inside it.
func TestConversationSearchReachesWhatCompactionFolded(t *testing.T) {
	ctx := context.Background()
	m := &turns{texts: []string{"We settled on okapi for the retries.", "2", "3", "4", "5", "A summary.", `{"query":"okapi"}`, "done"}}
	o, _ := session(t, m)
	o.Root = filepath.Join(filepath.Dir(o.UserDir), "sessions")
	// Under budget, with an older part over the eighth of it a fold needs.
	o.Compact = 20_000
	s, err := agent.New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for range 5 {
		if _, err := prompt(ctx, s, strings.Repeat("word ", 800), nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Compact(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := prompt(ctx, s, "what was it again?", nil); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, req := range m.reqs {
		var said, found string
		for _, it := range req.Input {
			switch v := it.(type) {
			case *openresponses.Message:
				said += v.Text()
			case *openresponses.FunctionCallOutput:
				found += v.Output.Text
			}
		}
		if i == 6 && strings.Contains(said, "okapi") {
			t.Fatalf("the word is still in context: %s", said)
		}
		if i == 7 && (!strings.Contains(found, "settled on okapi") || !strings.Contains(found, "earlier in this conversation")) {
			t.Errorf("the search found %q", found)
		}
	}
	if len(m.reqs) != 8 {
		t.Errorf("%d requests, want 8", len(m.reqs))
	}
}
