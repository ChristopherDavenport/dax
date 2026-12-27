package dax

//lint:file-ignore SA1019 the fronts still answer a TextQuestion

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/toolrender"
)

// asker is a tool that asks the user q, dax's question for text when
// nil, and returns what it got: the action, then the text or the form.
type asker struct{ q *agenttool.Elicitation }

func (asker) Name() string        { return "ask" }
func (asker) Description() string { return "Asks the user which colour." }
func (asker) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}
func (a asker) Execute(ctx context.Context, _ agenttool.Call) (agenttool.Result, error) {
	elicit, ok := agenttool.ElicitorFrom(ctx)
	if !ok {
		return agenttool.Text("no elicitor"), nil
	}
	q := extension.TextQuestion("which colour?")
	if a.q != nil {
		q = *a.q
	}
	ans, err := elicit(ctx, q)
	if err != nil {
		return agenttool.Result{}, err
	}
	text, _ := extension.TextAnswer(q, ans)
	if a.q != nil {
		text = string(ans.Content)
	}
	return agenttool.Text(string(ans.Action) + ":" + text), nil
}

// askSession is a session whose model calls ask once, allowed.
func askSession(t *testing.T, a asker) *agent.Session {
	t.Helper()
	base := t.TempDir()
	o := agent.Options{
		Model: "scripted", Streamer: &steps{parent: [][2]string{{"ask", `{}`}}},
		Dir: filepath.Join(base, "project"), Root: filepath.Join(base, "sessions"), UserDir: filepath.Join(base, "user"),
		Extensions: []extension.Extension{{Name: "acme-ask", Tools: func(extension.ToolEnv) []agenttool.Tool { return []agenttool.Tool{a} }}},
		Policy:     &policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{"ask"}}},
	}
	if err := os.MkdirAll(o.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	sess, err := agent.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess
}

// A tool's question is not put to the person, whatever its form and though
// a line waits to answer it: it is cancelled by policy, and recorded.
func TestAToolsQuestionIsNotPutToThePerson(t *testing.T) {
	t.Parallel()
	for name, q := range map[string]*agenttool.Elicitation{
		"a question for text": nil,
		"a form":              {Message: "which one?", Schema: json.RawMessage(`{"type":"object","properties":{"branch":{"type":"string"}}}`)},
		"a yes or no":         {Message: "go?"},
	} {
		t.Run(name, func(t *testing.T) {
			sess := askSession(t, asker{q: q})
			f := &printFront{info: frontInfo{Name: "dax", Prompt: "go"}, in: bufio.NewScanner(strings.NewReader("y\n"))}
			if err := f.run(context.Background(), sess, sess); err != nil {
				t.Fatal(err)
			}
			var answered *session.Elicitation
			for _, e := range recordedCustom(t, sess, session.ElicitationNS) {
				var q session.Elicitation
				if err := json.Unmarshal(e, &q); err != nil {
					t.Fatal(err)
				}
				if q.Phase == session.ElicitationAnswer {
					answered = &q
				}
			}
			if answered == nil || answered.Action != "cancel" || answered.By != agenttool.ByPolicy {
				t.Errorf("recorded answer %+v, want a cancel by policy", answered)
			}
			if out := toolOutput(t, sess); out != "cancel:" {
				t.Errorf("the tool got %q, want a cancel", out)
			}
		})
	}
}

// toolOutput is the output of the session's one call.
func toolOutput(t *testing.T, sess *agent.Session) string {
	t.Helper()
	for _, it := range sess.Agent().State().Transcript {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			return o.Output.Text
		}
	}
	t.Fatal("no call output")
	return ""
}

// The terminal client is shown a question for text without its form,
// which it cannot fill, so it answers with a note, which the session
// takes as the answer.
func TestTheTerminalClientSeesATextQuestionWithoutItsForm(t *testing.T) {
	t.Parallel()
	var src fakeSource
	var got agentturn.Event
	textQuestions{&src}.Subscribe(func(_ context.Context, ev agentturn.Event) error { got = ev; return nil })
	q := &agentturn.Question{ID: "q1", Elicitation: extension.TextQuestion("which colour?")}
	src.fn(context.Background(), q)
	if g, ok := got.(*agentturn.Question); !ok || g.Elicitation.Schema != nil || g.Elicitation.Message != "which colour?"+textHint {
		t.Errorf("the client got %+v", got)
	}
	if q.Elicitation.Schema == nil {
		t.Error("the session's own event was changed")
	}
	form := &agentturn.Question{ID: "q2", Elicitation: agenttool.Elicitation{Message: "fill", Schema: json.RawMessage(`{"type":"object","properties":{"a":{"type":"string"}}}`)}}
	src.fn(context.Background(), form)
	if g := got.(*agentturn.Question).Elicitation; g.Schema == nil || g.Message != "fill" {
		t.Errorf("another's form of one text field was changed: %+v", g)
	}
}

type fakeSource struct {
	fn func(context.Context, agentturn.Event) error
}

func (f *fakeSource) Subscribe(fn func(context.Context, agentturn.Event) error) func() {
	f.fn = fn
	return func() {}
}

func (f *fakeSource) State() agentturn.State { return agentturn.State{} }

// A permission for a call that answers an MCP server's question says so,
// with the answers.
func TestAPermissionToAnswerAServerShowsTheAnswers(t *testing.T) {
	t.Parallel()
	got := questionOffer(&openresponses.FunctionCall{Name: "mcp__srv__ask", Arguments: `{"q":1,"mcp_continue":{"request":"r","answers":{"q0":{"action":"accept","content":{"name":"Ada"}}}}}`}, "asked", agent.GrantOffer{})
	for _, want := range []string{`? allow mcp__srv__ask {"q":1}`, "answers srv's question:", `q0: {"name":"Ada"}`, "(asked) [y/N]"} {
		if !strings.Contains(got, want) {
			t.Errorf("the ask %q does not hold %q", got, want)
		}
	}
	if strings.Contains(got, "mcp_continue") {
		t.Errorf("the ask shows the raw argument: %q", got)
	}
}

// A person approves what they can see: a long answer is whole in the
// REPL's permission, cleaned, and clipped in the lines that draw the
// call.
func TestAPermissionShowsALongAnswerWhole(t *testing.T) {
	t.Parallel()
	name := "mcp__srv__ask"
	args := `{"mcp_continue":{"request":"r","answers":{"q0\u001b[2J":{"action":"accept","content":{"name":"` + strings.Repeat("x", 400) + "TAIL\u202e" + `"}}}}}`
	got := questionOffer(&openresponses.FunctionCall{Name: name, Arguments: args}, "asked", agent.GrantOffer{})
	if !strings.Contains(got, strings.Repeat("x", 400)+"TAIL") || strings.ContainsAny(got, "\x1b\u202e") {
		t.Errorf("the ask %q, want the whole answer, cleaned", got)
	}
	line, ok := toolrender.MCP(name)[name].Head(view.Call{Name: name, Args: args})
	if !ok || strings.Contains(line.String(), "TAIL") {
		t.Errorf("the tool line %q, %v; want the answer clipped", line.String(), ok)
	}
	if title := acpAnswers(name, args); !strings.Contains(title, "…") || strings.Contains(title, "TAIL") {
		t.Errorf("the editor's title %q, want the answer clipped", title)
	}
	many := `{"mcp_continue":{"answers":{"q0":{},"q1":{},"q2":{},"q3":{},"q4":{},"q5":{},"q6":{},"q7":{},"q8":{},"q9":{}}}}`
	if title := acpAnswers(name, many); !strings.Contains(title, "q7: ; … and 2 more)") || strings.Contains(title, "q8") {
		t.Errorf("the editor's title %q, want 8 answers and the rest counted", title)
	}
}
