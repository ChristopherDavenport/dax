package agents_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// forkMark opens a fork's directive, which is how these tests' models
// know a fork's request: its instructions are the main agent's.
const forkMark = "You are now a fork of this conversation"

// forkModels is a scripted main agent and a scripted fork of it, the
// fork known by the directive among its messages. It keeps the
// requests of each.
type forkModels struct {
	parent, fork         scripted
	mu                   sync.Mutex
	parentReqs, forkReqs []openresponses.Request
}

func isFork(req openresponses.Request) bool {
	for _, it := range req.Input {
		if m, ok := it.(*openresponses.Message); ok && m.Role == openresponses.RoleUser && strings.Contains(m.Text(), forkMark) {
			return true
		}
	}
	return false
}

func (m *forkModels) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if isFork(req) {
		m.mu.Lock()
		m.forkReqs = append(m.forkReqs, req)
		m.mu.Unlock()
		return m.fork.CreateStream(ctx, req, sink)
	}
	m.mu.Lock()
	m.parentReqs = append(m.parentReqs, req)
	m.mu.Unlock()
	return m.parent.CreateStream(ctx, req, sink)
}

func runFork(t *testing.T, model *forkModels, change func(*agent.Options)) (agent.Options, *agent.Session) {
	t.Helper()
	o := options(t, model, &agents.Options{Model: "flash"})
	o.Model = "pro"
	o.Instructions = "Use tabs."
	o.Policy = &policy.Settings{Builtin: true, Fallback: "allow"}
	if change != nil {
		change(&o)
	}
	s, err := agent.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if _, err := prompt(context.Background(), s, "go on with the plan we settled", nil); err != nil {
		t.Fatal(err)
	}
	return o, s
}

// forks are the sessions under root that began from another's
// conversation as a call's child.
func forks(t *testing.T, o agent.Options) int {
	t.Helper()
	sums, err := agent.List(context.Background(), o.Root, o.Dir)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, sum := range sums {
		if sum.Header.SpawnedBy != "" && sum.Header.Base != "" {
			n++
		}
	}
	return n
}

// A fork is the main agent continued: it has the main agent's
// instructions, tools and model, not a sub-agent's, sees the
// conversation so far and then its directive with the work, changes the
// project under the same policy, and its report is the call's output.
func TestAForkIsTheMainAgentContinued(t *testing.T) {
	model := &forkModels{
		parent: scripted{calls: [][2]string{{"fork", `{"input":"write hello.txt saying hi"}`}}},
		fork:   scripted{calls: [][2]string{{"write", `{"path":"hello.txt","content":"hi\n"}`}}},
	}
	o, s := runFork(t, model, nil)
	if data, err := os.ReadFile(filepath.Join(o.Dir, "hello.txt")); err != nil || string(data) != "hi\n" {
		t.Fatalf("hello.txt = %q, %v; want the fork's write", data, err)
	}
	if out := outputs(s); len(out) != 1 || out[0] != "done" {
		t.Fatalf("the fork call's outputs = %q, want the fork's report", out)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if len(model.forkReqs) != 2 || len(model.parentReqs) != 2 {
		t.Fatalf("%d fork and %d main requests, want 2 and 2", len(model.forkReqs), len(model.parentReqs))
	}
	parent, fork := model.parentReqs[0], model.forkReqs[0]
	if fork.Instructions != parent.Instructions {
		t.Errorf("the fork's instructions are not the main agent's:\n fork: %q\n main: %q", fork.Instructions, parent.Instructions)
	}
	if strings.Contains(fork.Instructions, "You are a sub-agent") {
		t.Error("the fork is told it is a sub-agent")
	}
	if got, want := requestTools(fork), requestTools(parent); got != want {
		t.Errorf("the fork's tools = %s, want the main agent's %s", got, want)
	}
	if fork.Model != "pro" {
		t.Errorf("the fork ran on %q, want the main model", fork.Model)
	}
	if len(fork.Input) != 2 {
		t.Fatalf("the fork's first input has %d items, want the person's message and its own", len(fork.Input))
	}
	first, _ := fork.Input[0].(*openresponses.Message)
	last, _ := fork.Input[1].(*openresponses.Message)
	if first == nil || first.Text() != "go on with the plan we settled" {
		t.Errorf("the fork's input does not open with the conversation: %v", fork.Input[0])
	}
	if last == nil || !strings.HasPrefix(last.Text(), forkMark) || !strings.HasSuffix(last.Text(), "write hello.txt saying hi") {
		t.Errorf("the fork's own message is not its directive and then the work: %v", fork.Input[1])
	}
	if n := forks(t, o); n != 1 {
		t.Errorf("%d sessions began from the conversation as a call's child, want 1", n)
	}
}

// A fork runs on the model the main agent runs on now, which /model
// may have changed since the session was built.
func TestAForkRunsTheMainModelInForce(t *testing.T) {
	model := &forkModels{parent: scripted{calls: [][2]string{{"fork", `{"input":"look"}`}}}}
	o := options(t, model, &agents.Options{Model: "flash"})
	o.Model = "pro"
	o.Policy = &policy.Settings{Builtin: true, Fallback: "allow"}
	s, err := agent.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.SetModel("ultra"); err != nil {
		t.Fatal(err)
	}
	if _, err := prompt(context.Background(), s, "go", nil); err != nil {
		t.Fatal(err)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if len(model.forkReqs) == 0 || model.forkReqs[0].Model != "ultra" {
		t.Fatalf("the fork's requests = %d, its model %q; want the model /model set", len(model.forkReqs), func() string {
			if len(model.forkReqs) == 0 {
				return ""
			}
			return model.forkReqs[0].Model
		}())
	}
}

// A fork is sent every tool its parent is and may not call those that
// are the main conversation's: a tool an extension owns and does not
// give a fork is refused when the fork calls it, whatever the user's
// rules allow, and the directive names it.
func TestAForkIsRefusedTheMainConversationsTools(t *testing.T) {
	model := &forkModels{
		parent: scripted{calls: [][2]string{{"fork", `{"input":"greet"}`}}},
		fork:   scripted{calls: [][2]string{{"skill", `{"name":"greet"}`}}},
	}
	runFork(t, model, func(o *agent.Options) {
		o.Policy.User = policy.Rules{Allow: []string{"skill"}}
	})
	model.mu.Lock()
	defer model.mu.Unlock()
	if len(model.forkReqs) != 2 {
		t.Fatalf("%d fork requests, want 2", len(model.forkReqs))
	}
	if !strings.Contains(requestTools(model.forkReqs[0]), "skill") {
		t.Fatalf("the fork is not sent skill, which its parent is: %s", requestTools(model.forkReqs[0]))
	}
	directive, _ := model.forkReqs[0].Input[len(model.forkReqs[0].Input)-1].(*openresponses.Message)
	if directive == nil || !strings.Contains(directive.Text(), "refused here: memory_forget, memory_patch, memory_save, memory_search, skill.") {
		t.Errorf("the directive does not name the refused tools: %v", directive)
	}
	if out := itemsOutputs(model.forkReqs[1].Input); !strings.Contains(out, "skill is the main conversation's tool and is refused in a fork") {
		t.Errorf("the fork's skill call was not refused: %s", out)
	}
}

// One limit counts forks and sub-agents alike: a child the main agent
// starts may start its own to max_subagent_depth levels below it, and a
// call past that is refused with the setting's name.
func TestForksNestToTheSessionsDepth(t *testing.T) {
	for _, tc := range []struct {
		name  string
		depth *int
		want  int
	}{
		{"none nested", new(0), 1},
		{"one level", new(1), 2},
		{"the default, three", nil, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Every fork forks again, until one is refused.
			model := &forkModels{
				parent: scripted{calls: [][2]string{{"fork", `{"input":"again"}`}}},
				fork:   scripted{calls: [][2]string{{"fork", `{"input":"again"}`}}},
			}
			o, _ := runFork(t, model, func(o *agent.Options) { o.MaxSubagentDepth = tc.depth })
			if n := forks(t, o); n != tc.want {
				t.Errorf("%d forks ran, want %d", n, tc.want)
			}
			model.mu.Lock()
			defer model.mu.Unlock()
			var refused bool
			for _, req := range model.forkReqs {
				if strings.Contains(itemsOutputs(req.Input), "max_subagent_depth") {
					refused = true
				}
			}
			if !refused {
				t.Error("no fork was told of the depth limit")
			}
		})
	}
}

// An extension gives a fork only tools it owns.
func TestForkToolsAreTheExtensionsOwn(t *testing.T) {
	o := options(t, &forkModels{}, &agents.Options{})
	o.Extensions = append(o.Extensions, extension.Extension{Name: "test-stray", Owns: []string{"mine"}, ForkTools: []string{"read"}})
	s, err := agent.New(context.Background(), o)
	if err == nil {
		s.Close()
		t.Fatal("a fork was given a tool its extension does not own")
	}
	if !strings.Contains(err.Error(), `gives a fork "read"`) {
		t.Errorf("the error does not say which: %v", err)
	}
}

// onceThenDone makes its calls in a conversation that holds no call
// output yet, and answers "done" after: a late result arrives as a
// message, which scripted would take for a new prompt.
type onceThenDone struct{ scripted }

func (m *onceThenDone) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	for _, it := range req.Input {
		if _, ok := it.(*openresponses.FunctionCallOutput); ok {
			return (&scripted{}).CreateStream(ctx, req, sink)
		}
	}
	return m.scripted.CreateStream(ctx, req, sink)
}

// bgForkModels is forkModels whose main agent forks once.
type bgForkModels struct {
	parent onceThenDone
	fork   scripted
	mu     sync.Mutex
	told   []string
	forks  int
}

func (m *bgForkModels) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if isFork(req) {
		m.mu.Lock()
		m.forks++
		m.mu.Unlock()
		return m.fork.CreateStream(ctx, req, sink)
	}
	m.mu.Lock()
	m.told = append(m.told, itemsText(req.Input))
	m.mu.Unlock()
	return m.parent.CreateStream(ctx, req, sink)
}

// itemsText is the text of every message in items.
func itemsText(items openresponses.Items) string {
	var b strings.Builder
	for _, it := range items {
		if m, ok := it.(*openresponses.Message); ok {
			b.WriteString(m.Text())
			b.WriteString("\n")
		}
	}
	return b.String()
}

// The main agent's fork takes background: true as a sub-agent does: the
// call returns at once, the fork begins from the conversation as it
// stood before the call, and its report arrives later as a message.
func TestABackgroundForkDeliversItsReport(t *testing.T) {
	model := &bgForkModels{
		parent: onceThenDone{scripted{calls: [][2]string{{"fork", `{"input":"write hello.txt saying hi","background":true}`}}}},
		fork:   scripted{calls: [][2]string{{"write", `{"path":"hello.txt","content":"hi\n"}`}}},
	}
	o := options(t, model, &agents.Options{Model: "flash"})
	o.Extensions = append(o.Extensions, tasks.New())
	o.Policy = &policy.Settings{Builtin: true, Fallback: "allow"}
	s, err := agent.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if _, err := prompt(context.Background(), s, "go", nil); err != nil {
		t.Fatal(err)
	}
	if outs := outputs(s); len(outs) != 1 || !strings.Contains(outs[0], "is running as task ") {
		t.Fatalf("the background fork's call returned %q, want a task's start", outs)
	}
	waitFor(t, "the fork's report to reach the main agent", func() bool {
		model.mu.Lock()
		defer model.mu.Unlock()
		return idle(s) && len(model.told) >= 3
	})
	if data, err := os.ReadFile(filepath.Join(o.Dir, "hello.txt")); err != nil || string(data) != "hi\n" {
		t.Fatalf("hello.txt = %q, %v; want the fork's write", data, err)
	}
	if n := forks(t, o); n != 1 {
		t.Errorf("%d forks, want 1", n)
	}
}
