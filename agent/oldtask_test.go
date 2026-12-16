package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/ext/coding"
	daxtasks "github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// wasTask is the task tool as far as a record shows it, for making a
// session that holds its calls: the tool was removed in v0.0.80. A call
// with background true writes the started record of a task that nothing
// ends, as one whose dax stopped while it ran; one with input "ask" is
// asked about, so it can be left pending.
func wasTask() extension.Extension {
	type args struct {
		Input      string `json:"input"`
		Background bool   `json:"background,omitempty"`
	}
	tool := agenttool.New("task", "Start a sub-agent", func(ctx context.Context, in args) (string, error) {
		if !in.Background {
			return "report of " + in.Input, nil
		}
		if err := agenttool.BackgroundStart(ctx, agenttool.BackgroundKindTask, "task-1"); err != nil {
			return "", err
		}
		return "The task sub-agent is running in the background as task-1.", nil
	})
	return extension.Extension{
		Name:     "was-task",
		Owns:     []string{"task"},
		Policy:   policy.Rules{Allow: []string{"task"}, Ask: []string{"task(ask)"}},
		Matchers: extension.FixedMatchers(map[string]agentpolicy.ToolMatcher{"task": {Match: agentpolicy.GlobMatcher("input")}}),
		Kit: func(extension.Env) ([]agentkit.Option, error) {
			return []agentkit.Option{agentkit.WithTools(tool)}, nil
		},
	}
}

// oldTaskSeen answers a request with no call: it keeps what it was sent.
type oldTaskSeen struct{ inputs []openresponses.Items }

func (m *oldTaskSeen) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	m.inputs = append(m.inputs, req.Input)
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text("seen"); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// A session that holds task calls, a finished one, a background one
// whose task was lost and a pending one, opens and goes on in a session
// that has no task tool: the lost task's end is told to the model, the
// pending call is still pending, and every call is still drawn.
func TestASessionWithTaskCallsStillResumes(t *testing.T) {
	ctx := context.Background()
	store := agentsession.NewMemoryStore()
	opts := func(model openresponses.Streamer, ext ...extension.Extension) Options {
		return Options{
			Model: "scripted", Streamer: model, Dir: t.TempDir(), UserDir: t.TempDir(), Store: store,
			Policy:     &policy.Settings{Builtin: true, Fallback: "ask"},
			Extensions: append([]extension.Extension{coding.New(0), daxtasks.New()}, ext...),
		}
	}
	old := &scripted{calls: [][2]string{
		{"task", `{"input":"one"}`},
		{"task", `{"input":"two","background":true}`},
		{"task", `{"input":"ask"}`},
	}}
	o := opts(old, wasTask())
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	end, err := s.Prompt(ctx, openresponses.UserText("go"))
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason != agentturn.ReasonInputRequired || len(end.Pending) != 1 {
		t.Fatalf("the run ended %s with %d pending, want the asked call left pending", end.Reason, len(end.Pending))
	}
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	model := &oldTaskSeen{}
	sub := agents.Options{Model: "scripted"}
	now := opts(model, agents.New(sub), daxa2a.New(daxa2a.Options{Subagent: sub}))
	now.Dir, now.UserDir = o.Dir, o.UserDir
	r, err := Resume(ctx, now, id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	pending := r.State().Pending
	if len(pending) != 1 || pending[0].Call.Name != "task" {
		t.Fatalf("resumed pending = %+v, want the task call", pending)
	}
	// The pending call is refused, and the run that goes on takes the
	// queued end of the lost task.
	if _, err := Drive(ctx, r, Rules{}, openresponses.UserText("go on")); err != nil {
		t.Fatal(err)
	}
	var said []string
	for _, items := range model.inputs {
		for _, it := range items {
			switch it := it.(type) {
			case *openresponses.FunctionCallOutput:
				said = append(said, it.Output.Text)
			case *openresponses.Message:
				said = append(said, it.Text())
			}
		}
	}
	all := strings.Join(said, "\n")
	for _, want := range []string{"report of one", "running in the background as task-1", "task task-1: failed", `the task was lost: agentturn: the agent has no tool "task"`} {
		if !strings.Contains(all, want) {
			t.Errorf("the model was not told %q:\n%s", want, all)
		}
	}
	draw := agents.New(sub)
	if _, ok := draw.Renderers("")["task"]; !ok {
		t.Error("a task call has no renderer")
	}
	origins, err := extension.Origins([]extension.Extension{draw})
	if err != nil {
		t.Fatal(err)
	}
	if got := origins("task"); got != toolview.Harness {
		t.Errorf("a task call's origin = %v, want the harness's", got)
	}
}
