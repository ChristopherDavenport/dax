package agents_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentsmd"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/workspace-mcp/check"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/ext/boxcheck"
	"github.com/ChristopherDavenport/dax/extension"
)

// ownLine is the line every peer's own prompt keeps, whoever
// wrote the rest of it.
const ownLine = "Use only the tools you were given"

// briefed is a scripted parent and a child known by ownLine in its
// instructions, whose requests it keeps.
type briefed struct {
	parent    scripted
	mu        sync.Mutex
	childReqs []openresponses.Request
}

func (m *briefed) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if !strings.Contains(req.Instructions, ownLine) {
		return m.parent.CreateStream(ctx, req, sink)
	}
	m.mu.Lock()
	m.childReqs = append(m.childReqs, req)
	m.mu.Unlock()
	return (&scripted{}).CreateStream(ctx, req, sink)
}

// A peer created with instructions has them as its own prompt, in place
// of the sub-agent preamble and dax's prompt, still followed by the line
// that holds it to its tools and by the project's AGENTS.md.
func TestAPeersGivenInstructionsAreItsOwnPrompt(t *testing.T) {
	t.Parallel()
	const given = "You are a strict reviewer of Go code. Report each defect with its file and line."
	model := &briefed{parent: scripted{calls: peerCalls("reviewer", "review main.go", map[string]any{"instructions": given})}}
	s, err := agent.New(context.Background(), withPeers(t, model, &agents.Options{}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := prompt(context.Background(), s, "go", nil); err != nil {
		t.Fatal(err)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if len(model.childReqs) == 0 {
		t.Fatal("the peer was never asked")
	}
	got := model.childReqs[0].Instructions
	if !strings.HasPrefix(got, given) {
		t.Errorf("the peer's instructions do not start with the given text:\n%s", got)
	}
	for _, want := range []string{ownLine, "Run go test before saying done."} {
		if !strings.Contains(got, want) {
			t.Errorf("the peer's instructions lack %q:\n%s", want, got)
		}
	}
	for _, p := range s.Kit.Parts() {
		if p.ID == agentsmd.PartID && !strings.Contains(got, p.Text) {
			t.Errorf("the peer's instructions lack the kit's AGENTS.md part %q", p.Text)
		}
	}
	for _, not := range []string{"You are a sub-agent of", "You are dax, a coding agent", "let other agents do"} {
		if strings.Contains(got, not) {
			t.Errorf("the peer's instructions carry %q:\n%s", not, got)
		}
	}
}

// The guide to the peers is the main agent's: a peer's default prompt,
// dax's prompt under the sub-agent preamble, has it not. Nothing the main
// agent is told, its prompt or a tool of its, speaks of the removed fork.
func TestTheMainAgentsGuidesStayOutOfAPeersPrompt(t *testing.T) {
	t.Parallel()
	const guide = "let other agents do"
	model := &briefed{parent: scripted{calls: peerCalls("worker", "look around", nil)}}
	s, err := agent.New(context.Background(), withPeers(t, model, &agents.Options{}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := prompt(context.Background(), s, "go", nil); err != nil {
		t.Fatal(err)
	}
	main := s.Agent().Config().Instructions
	if !strings.Contains(main, guide) {
		t.Errorf("the main agent's instructions lack %q", guide)
	}
	told := main
	for _, tl := range s.Tools() {
		b, err := json.Marshal(tl)
		if err != nil {
			t.Fatal(err)
		}
		told += "\n" + string(b)
	}
	if strings.Contains(strings.ToLower(told), "fork") {
		t.Errorf("the main agent is told of a fork:\n%s", told)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if len(model.childReqs) == 0 {
		t.Fatal("the peer was never asked")
	}
	got := model.childReqs[0].Instructions
	if !strings.Contains(got, "You are dax, a coding agent") {
		t.Errorf("the peer's default prompt lacks dax's prompt:\n%s", got)
	}
	if strings.Contains(got, guide) {
		t.Errorf("the peer's prompt carries %q", guide)
	}
}

// A created peer's default prompt is built from the main session's, so it holds the
// check paragraph exactly when the main session bound the check set (here, built in
// process); with no check extension it holds none.
func TestAPeersPromptFollowsTheMainSessionsBoundChecks(t *testing.T) {
	t.Parallel()
	var checks map[string]check.Check
	if err := json.Unmarshal([]byte(`{"t":{"plan":{"run":[{"argv":["true"]}]}}}`), &checks); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		ext  []extension.Extension
		want bool
	}{
		{"checks bound", []extension.Extension{boxcheck.New(boxcheck.Options{Local: &boxcheck.Local{Checks: checks}})}, true},
		{"no check set", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := &briefed{parent: scripted{calls: peerCalls("worker", "look around", nil)}}
			o := withPeers(t, model, &agents.Options{})
			o.Extensions = append(o.Extensions, tc.ext...)
			s, err := agent.New(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if _, err := prompt(context.Background(), s, "go", nil); err != nil {
				t.Fatal(err)
			}
			model.mu.Lock()
			defer model.mu.Unlock()
			if len(model.childReqs) == 0 {
				t.Fatal("the peer was never asked")
			}
			if got := strings.Contains(model.childReqs[0].Instructions, boxcheck.Instructions); got != tc.want {
				t.Errorf("the peer's prompt has the check paragraph: %v, want %v", got, tc.want)
			}
			if got := strings.Contains(s.Agent().Config().Instructions, boxcheck.Instructions); got != tc.want {
				t.Errorf("the main prompt has the check paragraph: %v, want %v", got, tc.want)
			}
		})
	}
}
