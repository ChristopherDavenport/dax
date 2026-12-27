package agent

import (
	"context"
	"errors"
	"fmt"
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

// wasTool is a removed sub-agent tool, task or fork, as far as a record
// shows it, for making a session that holds its calls. A call with
// background true writes the started record of a task that nothing ends,
// as one whose dax stopped while it ran; one with input "ask" is asked
// about, so it can be left pending.
func wasTool(name string) extension.Extension {
	type args struct {
		Input      string `json:"input"`
		Background bool   `json:"background,omitempty"`
	}
	tool := agenttool.New(name, "Start a sub-agent", func(ctx context.Context, in args) (string, error) {
		if !in.Background {
			return "report of " + in.Input, nil
		}
		if err := agenttool.BackgroundStart(ctx, agenttool.BackgroundKindTask, "task-1"); err != nil {
			return "", err
		}
		return "The " + name + " sub-agent is running in the background as task-1.", nil
	})
	return extension.Extension{
		Name:     "was-" + name,
		Owns:     []string{name},
		Policy:   policy.Rules{Allow: []string{name}, Ask: []string{name + "(ask)"}},
		Matchers: extension.FixedMatchers(map[string]agentpolicy.ToolMatcher{name: {Match: agentpolicy.GlobMatcher("input")}}),
		Kit: func(extension.Env) ([]agentkit.Option, error) {
			return []agentkit.Option{agentkit.WithTools(tool)}, nil
		},
	}
}

// removed are the sub-agent tools whose calls sessions still hold, each
// of which dax had when they were recorded.
var removed = []string{"task", "fork"}

// oldTaskSeen answers a request with no call: it keeps what it was sent.
type oldTaskSeen struct{ inputs []openresponses.Items }

func (m *oldTaskSeen) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	m.inputs = append(m.inputs, sentInput(req))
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

// A session that holds task or fork calls, a finished one, a background
// one whose task was lost and a pending one, opens and goes on in a
// session that has no such tool: the lost task's end is told to the
// model, the pending call, held for an approval there is now nothing to
// give, is asked of nobody and answered as any unknown tool's, and every
// call is still drawn.
func TestASessionWithCallsOfARemovedToolStillResumes(t *testing.T) {
	t.Parallel()
	for _, name := range removed {
		t.Run(name, func(t *testing.T) {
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
				{name, `{"input":"one"}`},
				{name, `{"input":"two","background":true}`},
				{name, `{"input":"ask"}`},
			}}
			o := opts(old, wasTool(name))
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
			peers := daxa2a.New(daxa2a.Options{Subagent: agents.Options{Model: "scripted"}})
			now := opts(model, peers)
			now.Dir, now.UserDir = o.Dir, o.UserDir
			r, err := Resume(ctx, now, id)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			pending := r.State().Pending
			if len(pending) != 1 || pending[0].Call.Name != name {
				t.Fatalf("resumed pending = %+v, want the %s call", pending, name)
			}
			call := pending[0].Call.CallID
			if asked := HeldPermissions(r); len(asked) != 0 {
				t.Errorf("the person would be asked about %+v, a call of a tool that is gone", asked)
			}
			// The run that goes on takes the queued end of the lost task.
			if _, err := Drive(ctx, r, Rules{Permit: func(c *openresponses.FunctionCall, reason string) PermitAnswer {
				t.Errorf("asked about %s: %s", c.Name, reason)
				return PermitAnswer{Allow: true}
			}}, openresponses.UserText("go on")); err != nil {
				t.Fatal(err)
			}
			if got, want := outputOf(model.inputs, call), fmt.Sprintf("Error: unknown tool %q", name); got != want {
				t.Errorf("the model was told of the pending call %q, want %q", got, want)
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
			for _, want := range []string{"report of one", "running in the background as task-1", `task "task-1": failed`, fmt.Sprintf("the task was lost: agentturn: the agent has no tool %q", name)} {
				if !strings.Contains(all, want) {
					t.Errorf("the model was not told %q:\n%s", want, all)
				}
			}
			if _, ok := peers.Renderers("")[name]; !ok {
				t.Errorf("a %s call has no renderer", name)
			}
			origins, err := extension.Origins([]extension.Extension{peers})
			if err != nil {
				t.Fatal(err)
			}
			if got := origins(name); got != toolview.Harness {
				t.Errorf("a %s call's origin = %v, want the harness's", name, got)
			}
		})
	}
}

// outputOf is the output the model was last sent for the call, "" for
// none.
func outputOf(inputs []openresponses.Items, call string) string {
	out := ""
	for _, items := range inputs {
		for _, it := range items {
			if o, ok := it.(*openresponses.FunctionCallOutput); ok && o.CallID == call {
				out = o.Output.Text
			}
		}
	}
	return out
}

// A task call that was dispatched and then held, waiting on input when
// the session stopped, may have run: nobody is asked about it, and the
// model is told so.
func TestADispatchedTaskCallWaitingOnInputIsNotAskedAbout(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := agentsession.NewMemoryStore()
	recorded, err := store.Create(ctx, agentsession.Header{Records: agentsession.AllRecords})
	if err != nil {
		t.Fatal(err)
	}
	id := recorded.ID()
	add := func(e agentsession.Entry) string {
		t.Helper()
		entry, err := store.Append(ctx, id, e)
		if err != nil {
			t.Fatal(err)
		}
		return entry
	}
	add(&agentsession.ItemEntry{Item: openresponses.UserText("go")})
	target := add(&agentsession.ItemEntry{Item: &openresponses.FunctionCall{CallID: "call_1", Name: "task", Arguments: `{"input":"look"}`}})
	add(agentsession.NewDispatch("call_1", target).WithIdempotencyKey("k1"))
	add(agentsession.NewDecision("call_1", target, agentsession.VerdictHold, agentsession.ByPolicy).WithReason("the task needs input"))

	model := &oldTaskSeen{}
	r, err := Resume(ctx, Options{
		Model: "scripted", Streamer: model, Dir: t.TempDir(), UserDir: t.TempDir(), Store: store,
		Policy:     &policy.Settings{Builtin: true, Fallback: "ask"},
		Extensions: []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: agents.Options{Model: "scripted"}})},
	}, id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	pending := r.State().Pending
	if len(pending) != 1 || pending[0].Reason != agentturn.PendingDeferred || !pending[0].Dispatched {
		t.Fatalf("resumed pending = %+v, want the task call, held after its dispatch", pending)
	}
	if _, err := Drive(ctx, r, Rules{Permit: func(c *openresponses.FunctionCall, reason string) PermitAnswer {
		t.Errorf("asked about %s: %s", c.Name, reason)
		return PermitAnswer{Allow: true}
	}}, openresponses.UserText("go on")); err != nil {
		t.Fatal(err)
	}
	if got := outputOf(model.inputs, "call_1"); got != heldOutput {
		t.Errorf("the model was told %q, want %q", got, heldOutput)
	}
}

// leftHeld runs a session of o whose model makes one call, of name, which
// is left held for the person, and closes it. It returns the session's ID
// and the call's.
func leftHeld(t *testing.T, o Options, name, args string) (id, call string) {
	t.Helper()
	o.Streamer = &scripted{calls: [][2]string{{name, args}}}
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	end, err := s.Prompt(context.Background(), openresponses.UserText("go"))
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason != agentturn.ReasonInputRequired || len(end.Pending) != 1 {
		t.Fatalf("the run ended %s with %d pending, want the %s call left pending", end.Reason, len(end.Pending), name)
	}
	id = s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	return id, end.Pending[0].Call.CallID
}

// Prompt, which the REPL, -p and ACP use, does not wait on a person for a
// held call of a removed tool: the model is told the tool is unknown.
func TestAPromptAnswersAHeldCallOfARemovedTool(t *testing.T) {
	t.Parallel()
	for _, name := range removed {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			o := Options{
				Model: "scripted", Dir: t.TempDir(), UserDir: t.TempDir(), Store: agentsession.NewMemoryStore(),
				Policy:     &policy.Settings{Builtin: true, Fallback: "ask"},
				Extensions: []extension.Extension{coding.New(0), wasTool(name)},
			}
			id, call := leftHeld(t, o, name, `{"input":"ask"}`)

			model := &oldTaskSeen{}
			o.Streamer = model
			o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: agents.Options{Model: "scripted"}})}
			r, err := Resume(ctx, o, id)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			if _, err := r.Prompt(ctx, openresponses.UserText("go on")); err != nil {
				t.Fatalf("Prompt: %v", err)
			}
			if got, want := outputOf(model.inputs, call), fmt.Sprintf("Error: unknown tool %q", name); got != want {
				t.Errorf("the model was told of the pending call %q, want %q", got, want)
			}
		})
	}
}

// A tool a start only leaves out is not a removed one: a held
// agent_create, resumed with agents off, is still the person's to decide.
func TestAHeldPeerCreateWithAgentsOffIsStillAskedAbout(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sub := agents.Options{Model: "scripted"}
	o := Options{
		Model: "scripted", Dir: t.TempDir(), UserDir: t.TempDir(), Store: agentsession.NewMemoryStore(),
		Policy:     &policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Ask: []string{daxa2a.CreateTool}}},
		Extensions: []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: sub})},
	}
	id, _ := leftHeld(t, o, daxa2a.CreateTool, `{"name":"x","description":"d"}`)

	o.Streamer = &oldTaskSeen{}
	o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: sub, NoCreate: true})}
	r, err := Resume(ctx, o, id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if asked := HeldPermissions(r); len(asked) != 1 || asked[0].Call.Name != daxa2a.CreateTool {
		t.Errorf("the person is asked about %+v, want the agent_create call", asked)
	}
	if _, err := r.Prompt(ctx, openresponses.UserText("go on")); !errors.Is(err, ErrHeld) {
		t.Errorf("Prompt: %v, want ErrHeld", err)
	}
}

// A call of a removed tool the model makes now, as one that reads its old
// calls in a resumed session may, asks nobody and is answered as any
// unknown tool's, the main agent's and a peer's. A tool the session has by
// the name today is decided as any other.
func TestALiveCallOfARemovedToolAsksNobody(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	session := func(t *testing.T, model openresponses.Streamer, ext ...extension.Extension) (*Session, *[]string) {
		t.Helper()
		o := withAgents(options(t, model), "")
		o.Policy = &policy.Settings{Builtin: true, Fallback: "ask"}
		o.Extensions = append(o.Extensions, ext...)
		s, err := New(ctx, o)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		asked := new([]string)
		if _, err := promptOn(ctx, s, "go", func(c *openresponses.FunctionCall, _ string) bool {
			*asked = append(*asked, c.Name)
			return true
		}); err != nil {
			t.Fatal(err)
		}
		return s, asked
	}

	for _, name := range []string{"task", "explore", "fork"} {
		t.Run(name, func(t *testing.T) {
			s, asked := session(t, &scripted{calls: [][2]string{{name, `{"input":"look"}`}}})
			if len(*asked) != 0 {
				t.Errorf("asked about %q", *asked)
			}
			want := fmt.Sprintf("Error: unknown tool %q", name)
			if got := outputs(s); len(got) != 1 || got[0] != want {
				t.Errorf("the model was told %q, want %q", got, want)
			}
		})
	}

	t.Run("a peer's call", func(t *testing.T) {
		model := &twoModels{
			parent: scripted{calls: askPeer("look around")},
			child:  scripted{calls: [][2]string{{"task", `{"input":"look"}`}}},
		}
		_, asked := session(t, model)
		if len(*asked) != 0 {
			t.Errorf("asked about %q", *asked)
		}
		model.mu.Lock()
		defer model.mu.Unlock()
		var saw []string
		for _, v := range model.seen {
			saw = append(saw, v)
		}
		if len(saw) != 1 || saw[0] != `Error: unknown tool "task"` {
			t.Errorf("the peer was told %q", saw)
		}
	})

	t.Run("a task tool of the program's own", func(t *testing.T) {
		_, asked := session(t, &scripted{calls: [][2]string{{"task", `{"input":"ask"}`}}}, wasTool("task"))
		if len(*asked) != 1 || (*asked)[0] != "task" {
			t.Errorf("asked about %q, want the task call", *asked)
		}
	})
}

// A rule "yes, always" saved that names a removed tool, fork, task or
// task's model claim, is told of at the start, with what to expect, once,
// whether or not the session's options hold it too.
func TestASavedRuleOfARemovedToolIsLogged(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	userDir := t.TempDir()
	var logged []string
	sub := agents.Options{Model: "scripted"}
	opts := Options{
		Model: "scripted", Streamer: &oldTaskSeen{}, Dir: t.TempDir(), UserDir: userDir, Store: agentsession.NewMemoryStore(),
		Policy:     &policy.Settings{Builtin: true, Fallback: "ask"},
		Extensions: []extension.Extension{daxa2a.New(daxa2a.Options{Subagent: sub})},
		Log: func(format string, args ...any) {
			if line := fmt.Sprintf(format, args...); strings.Contains(line, "matches nothing") {
				logged = append(logged, line)
			}
		},
	}
	first, err := New(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	desc := first.ws.Descriptor()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if len(logged) != 0 {
		t.Fatalf("logged %q with nothing saved", logged)
	}
	file := DefaultGrantsFile(userDir)
	for _, rule := range []string{"task_model(opus-9)", "task", "fork"} {
		if err := saveGrant(file, desc, rule, nil); err != nil {
			t.Fatal(err)
		}
	}
	second, err := New(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	said := "(saved, " + file + ") names the task tool, removed in v0.0.80, so it matches nothing: it was saved by \"yes, always\": "
	want := []string{
		`[allow rule "task_model(opus-9)" ` + said + "you are asked again before an agent runs that model]",
		`[allow rule "task" ` + said + "nothing replaces it, since the agent tools are allowed]",
		`[allow rule "fork" (saved, ` + file + `) names the fork tool, which has been removed, so it matches nothing: it was saved by "yes, always": nothing replaces it, since the agent tools are allowed]`,
	}
	if strings.Join(logged, "\n") != strings.Join(want, "\n") {
		t.Errorf("logged %q, want %q", logged, want)
	}

	// A reopen's options hold the file's rules already.
	logged = nil
	carried := *opts.Policy
	carried.Saved = []string{"task_model(opus-9)", "task", "fork"}
	opts.Policy = &carried
	third, err := New(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := third.Close(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(logged, "\n") != strings.Join(want, "\n") {
		t.Errorf("with the options holding the rules, logged %q, want %q", logged, want)
	}
}
