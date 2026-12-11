package agents_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentsmd"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
)

// ownLine is the line every sub-agent's own prompt keeps, whoever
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

// A task call that gives instructions has them as the child's own
// prompt, in place of the sub-agent preamble and dax's prompt, still
// followed by the line that holds it to its tools and by the project's
// AGENTS.md; on either engine.
func TestATasksGivenInstructionsAreItsOwnPrompt(t *testing.T) {
	const given = "You are a strict reviewer of Go code. Report each defect with its file and line."
	for _, engine := range []string{"", "peer"} {
		t.Run("engine="+engine, func(t *testing.T) {
			t.Setenv(agents.EngineEnv, engine)
			model := &briefed{parent: scripted{calls: [][2]string{
				{"task", `{"input":"review main.go","instructions":"` + given + `"}`},
			}}}
			s, err := agent.New(context.Background(), options(t, model, &agents.Options{}))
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
				t.Fatal("the task child was never asked")
			}
			got := model.childReqs[0].Instructions
			if !strings.HasPrefix(got, given) {
				t.Errorf("the child's instructions do not start with the given text:\n%s", got)
			}
			for _, want := range []string{ownLine, "Run go test before saying done."} {
				if !strings.Contains(got, want) {
					t.Errorf("the child's instructions lack %q:\n%s", want, got)
				}
			}
			for _, p := range s.Kit.Parts() {
				if p.ID == agentsmd.PartID && !strings.Contains(got, p.Text) {
					t.Errorf("the child's instructions lack the kit's AGENTS.md part %q", p.Text)
				}
			}
			for _, not := range []string{"You are a sub-agent of", "You are dax, a coding agent", "let sub-agents do"} {
				if strings.Contains(got, not) {
					t.Errorf("the child's instructions carry %q:\n%s", not, got)
				}
			}
		})
	}
}

// The guides to the sub-agents and to the peers are the main agent's:
// a task's default prompt, dax's prompt under the sub-agent preamble,
// has neither.
func TestTheMainAgentsGuidesStayOutOfATasksPrompt(t *testing.T) {
	const peerGuide = "Peers are agents you hold a conversation with"
	model := &briefed{parent: scripted{calls: [][2]string{{"task", `{"input":"look around"}`}}}}
	o := options(t, model, &agents.Options{})
	o.Extensions = append(o.Extensions, daxa2a.New(daxa2a.Options{}))
	s, err := agent.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := prompt(context.Background(), s, "go", nil); err != nil {
		t.Fatal(err)
	}
	main := s.Agent().Config().Instructions
	for _, want := range []string{peerGuide, "let sub-agents do"} {
		if !strings.Contains(main, want) {
			t.Errorf("the main agent's instructions lack %q", want)
		}
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if len(model.childReqs) == 0 {
		t.Fatal("the task child was never asked")
	}
	got := model.childReqs[0].Instructions
	if !strings.Contains(got, "You are dax, a coding agent") {
		t.Errorf("the task's default prompt lacks dax's prompt:\n%s", got)
	}
	for _, not := range []string{peerGuide, "let sub-agents do"} {
		if strings.Contains(got, not) {
			t.Errorf("the task's prompt carries %q", not)
		}
	}
}
