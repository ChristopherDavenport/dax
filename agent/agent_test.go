package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agentmemory/filestore"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/cas"
	"github.com/ChristopherDavenport/agentsmd"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/compact"
	"github.com/ChristopherDavenport/agentturn/session"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/ChristopherDavenport/openresponses/echo"

	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/ext/memory"
	"github.com/ChristopherDavenport/dax/ext/skills"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// forced is the echo model made to call one tool by name, then answer
// once the call has an output.
type forced struct {
	echo.Adapter
	name string
}

func (f *forced) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	req.ToolChoice = openresponses.ToolChoice{Function: &openresponses.FunctionToolChoice{Name: f.name}}
	return f.Adapter.CreateStream(ctx, req, sink)
}

// scripted makes one call per step of a run, the step being the number
// of tool outputs since the last user message, then answers "done".
type scripted struct{ calls [][2]string }

func (m *scripted) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	// A user message right after the outputs is a note a person gave
	// with an answer, said after the batch (agentturn v0.0.24), not a
	// new prompt.
	step, afterOutput := 0, false
	for _, it := range sentInput(req) {
		switch v := it.(type) {
		case *openresponses.Message:
			switch {
			case v.Role == openresponses.RoleAssistant:
				afterOutput = false
			case v.Role == openresponses.RoleUser && noPrompt(v.Text()):
			case v.Role == openresponses.RoleUser && !afterOutput:
				step = 0
			}
		case *openresponses.FunctionCallOutput:
			step++
			afterOutput = true
		default:
			afterOutput = false
		}
	}
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	if step < len(m.calls) {
		call, err := em.FunctionCall("", m.calls[step][0])
		if err != nil {
			return err
		}
		if err := call.Arguments(m.calls[step][1]); err != nil {
			return err
		}
		if err := call.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text("done"); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// options is a session in a fresh project, user directory and store,
// on the given model, with every layer on but the sub-agents:
// dax-coding, dax-skills and dax-memory.
func options(t *testing.T, model openresponses.Streamer) Options {
	t.Helper()
	base := t.TempDir()
	dir := filepath.Join(base, "project")
	o := Options{
		Model:    "echo",
		Streamer: model,
		Dir:      dir,
		Root:     filepath.Join(base, "sessions"),
		UserDir:  filepath.Join(base, "user"),
		// Never this machine's own trust file.
		MCPTrustFile: filepath.Join(base, "user", "mcp-trust.json"),
		AgentsMD:     true,
		Extensions: []extension.Extension{
			coding.New(0),
			skills.New(skills.Options{}),
			memory.New(filepath.Join(base, "user", "memory")),
		},
	}
	write(t, filepath.Join(o.Dir, "AGENTS.md"), "Run go test before saying done.\n")
	write(t, filepath.Join(o.UserDir, "skills", "greet", "SKILL.md"),
		"---\nname: greet\ndescription: How to greet the user.\nallowed-tools: Bash(echo:*)\n---\nSay hello.\n")
	return o
}

// confirmPolicy is dax's shipped policy: reads run, writes and
// commands ask.
func confirmPolicy(t *testing.T) *policy.Settings {
	t.Helper()
	return &policy.Settings{Builtin: true, Fallback: "ask"}
}

// withAgents lets o create peers, as --agents does, on the sub-agent
// model sub (empty: the main model's name, which
// the sub-agent default must name now: with none there are no peers).
func withAgents(o Options, sub string) Options {
	if sub == "" && o.SubagentModel == "" {
		sub = o.Model
	}
	return withPeerTools(o, sub)
}

// trustSkills replaces o's dax-skills with one that trusts the user's
// skills, as --trust-skills does.
func trustSkills(o Options) Options {
	o.Extensions = slices.Clone(o.Extensions)
	for i, e := range o.Extensions {
		if e.Name == skills.Name {
			o.Extensions[i] = skills.New(skills.Options{Trust: true})
		}
	}
	return o
}

// projected closes the session, which releases it in the store, and
// returns its JSONL projection.
func projected(t *testing.T, o Options, s *Session) []byte {
	t.Helper()
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	path, err := Project(context.Background(), o.Root, id, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// A session with dax-memory and no index scope records no tool taken
// away on its first request: memory_read, offered only while the
// conversation's last render dropped the block, is not in the
// configuration the recorder writes at the run's start, and not
// removed from the request either (agentkit#144).
func TestAMemorySessionsFirstRequestRemovesNoTool(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &echo.Adapter{})
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := promptOn(ctx, s, "hello", nil); err != nil {
		t.Fatal(err)
	}
	if data := projected(t, o, s); strings.Contains(string(data), "tools_removed") {
		t.Error("the record holds a tools_removed config entry")
	}
}

func TestTheKitAssemblesEveryLayer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &echo.Adapter{})
	mem, err := filestore.Open(filepath.Join(o.UserDir, "memory"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mem.Put(ctx, agentmemory.Entry{Scope: "user", Name: "style", Content: "Short answers."}); err != nil {
		t.Fatal(err)
	}

	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// The memory block is a group of parts, one per entry, so a write
	// is recorded as the entry that moved. The layers are counted by
	// the group each part belongs to.
	var ids, layers []string
	for _, p := range s.Kit.Parts() {
		ids = append(ids, p.ID)
		layer := p.ID
		if p.ID == agentkit.PartMemory || strings.HasPrefix(p.ID, "memory/") || strings.HasPrefix(p.ID, "memory:") {
			layer = agentkit.PartMemory
		}
		if len(layers) == 0 || layers[len(layers)-1] != layer {
			layers = append(layers, layer)
		}
	}
	// The usage paragraph is a part of its own after the block, outside
	// agentmemory's reserved IDs (agentkit v0.0.16).
	want := []string{agentkit.PartProduct, agentkit.PartSkills, agentkit.PartMemory, agentkit.PartMemoryUsage, agentsmd.PartID}
	if !slices.Equal(layers, want) {
		t.Errorf("layers = %v, want %v", layers, want)
	}
	for _, id := range []string{agentmemory.PartID("user", "style"), agentkit.PartMemoryUsage} {
		if !slices.Contains(ids, id) {
			t.Errorf("parts %v lack %s", ids, id)
		}
	}
	instr := s.ag.Config().Instructions
	// dax-coding's lines on bounded searches and checks after a change
	// reach the rendered prompt (#11).
	for _, sub := range []string{"You are dax", "greet", "Short answers.", "Run go test before saying done.", "never search from / or $HOME", "run the checks the project's instructions name"} {
		if !strings.Contains(instr, sub) {
			t.Errorf("instructions lack %q", sub)
		}
	}
	if strings.Contains(instr, "let sub-agents do") {
		t.Error("instructions guide to sub-agents the session does not offer")
	}
	var names []string
	for _, tl := range s.Tools() {
		names = append(names, tl.Name)
	}
	for _, n := range []string{"read", "write", "edit", "bash", "skill", "memory_save"} {
		if !slices.Contains(names, n) {
			t.Errorf("tools %v lack %s", names, n)
		}
	}

	end, err := promptOn(ctx, s, "go.mod", nil)
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason != agentturn.ReasonDone {
		t.Fatalf("run ended %s", end.Reason)
	}
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	n, failed, err := verifyAll(ctx, o.Root, id)
	if err != nil || len(failed) > 0 || n == 0 {
		t.Fatalf("verify: %d responses, failed %v, err %v", n, failed, err)
	}
}

func TestConfirmAsksAndRecordsTheHuman(t *testing.T) {
	t.Parallel()
	var approve func(*openresponses.FunctionCall, string) bool
	for _, allow := range []bool{true, false} {
		t.Run(map[bool]string{true: "approve", false: "deny"}[allow], func(t *testing.T) {
			ctx := context.Background()
			o := options(t, &forced{name: "bash"})
			o.Policy = confirmPolicy(t)
			var asked []string
			approve = func(c *openresponses.FunctionCall, reason string) bool {
				asked = append(asked, c.Name+": "+reason)
				return allow
			}
			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()

			end, err := promptOn(ctx, s, "echo confirmed", approve)
			if err != nil {
				t.Fatal(err)
			}
			if end.Reason != agentturn.ReasonDone {
				t.Fatalf("run ended %s", end.Reason)
			}
			if len(asked) != 1 || !strings.HasPrefix(asked[0], "bash: ") {
				t.Fatalf("asked %v, want one question about bash", asked)
			}
			var out string
			for _, it := range s.ag.State().Transcript {
				if o, ok := it.(*openresponses.FunctionCallOutput); ok {
					out = o.Output.Text
				}
			}
			if allow != strings.Contains(out, "confirmed") || allow == (out == deniedOutput) {
				t.Errorf("approve=%v, bash output %q", allow, out)
			}
			data := projected(t, o, s)
			if !strings.Contains(string(data), `"by":"human"`) {
				t.Errorf("session records no human decision")
			}
			if !strings.Contains(string(data), "agentpolicy") {
				t.Errorf("session records no policy verdict")
			}
		})
	}
}

func TestATrustedSkillGrantsItsToolsUntilTheNextMessage(t *testing.T) {
	t.Parallel()
	var approve func(*openresponses.FunctionCall, string) bool
	ctx := context.Background()
	model := &scripted{calls: [][2]string{
		{"skill", `{"name":"greet"}`},
		{"bash", `{"command":"echo hello"}`},
	}}
	o := options(t, model)
	o = trustSkills(o)
	o.Policy = confirmPolicy(t)
	var asked []string
	approve = func(c *openresponses.FunctionCall, _ string) bool {
		asked = append(asked, c.Arguments)
		return true
	}
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if _, err := promptOn(ctx, s, "greet me", approve); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 0 {
		t.Fatalf("asked about %v after the skill granted Bash(echo:*)", asked)
	}
	// The next message ends the grant, so bash without the skill read
	// first falls back to the policy's default and asks. (Under an
	// explicit ask rule on bash, agentkit v0.0.7 refuses with a reason
	// naming the skill instead; dax leaves bash to the default so that
	// a user's allow rule can override it.)
	model.calls = model.calls[1:]
	if _, err := promptOn(ctx, s, "again", approve); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0] != `{"command":"echo hello"}` {
		t.Fatalf("asked %v on the second message, want one question", asked)
	}
	// Reading the skill again grants again.
	model.calls = [][2]string{{"skill", `{"name":"greet"}`}, {"bash", `{"command":"echo again"}`}}
	if _, err := promptOn(ctx, s, "greet me again", approve); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 {
		t.Fatalf("asked %d time(s) in all, want the one from the second message", len(asked))
	}
}

func TestAFoldIsNotedWhileTheSessionRecordsIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &echo.Adapter{})
	o.Compact = 1
	var notes []string
	o.Log = func(format string, args ...any) { notes = append(notes, fmt.Sprintf(format, args...)) }
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, p := range []string{"one", "two", "three", "four"} {
		if _, err := promptOn(ctx, s, p, nil); err != nil {
			t.Fatal(err)
		}
	}
	folds, skipped := 0, 0
	for _, n := range notes {
		switch {
		case strings.HasPrefix(n, "[compacted:"):
			folds++
		case strings.HasPrefix(n, "[not compacted:"):
			skipped++
		}
	}
	data := projected(t, o, s)
	recorded := strings.Count(string(data), `"type":"compaction"`)
	failed := strings.Count(string(data), `"agentturn:compaction_failed"`)
	if folds+skipped == 0 || folds != recorded || skipped != failed {
		t.Errorf("%d fold(s) and %d given up noted, %d and %d recorded; want the same, at least one", folds, skipped, recorded, failed)
	}
}

// bloated is the echo model, but it answers every summary request with
// more text than it was asked to fold.
type bloated struct {
	echo.Adapter
	summaries int
}

func (m *bloated) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	n := len(req.Input)
	if msg, ok := req.Input[n-1].(*openresponses.Message); !ok || len(req.Tools) > 0 || msg.Text() != compact.DefaultSummaryPrompt {
		return m.Adapter.CreateStream(ctx, req, sink)
	}
	m.summaries++
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	out, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := out.Text(strings.Repeat("The user said something and the agent answered it. ", 4*compact.Estimate(req.Input)+10)); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return em.Complete()
}

func TestASummaryLargerThanItsPrefixIsGivenUpNotFailed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	model := &bloated{}
	o := options(t, model)
	o.Compact = 1
	var notes []string
	o.Log = func(format string, args ...any) { notes = append(notes, fmt.Sprintf(format, args...)) }
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, p := range []string{"one", "two"} {
		end, err := promptOn(ctx, s, p, nil)
		if err != nil {
			t.Fatal(err)
		}
		if end.Reason != agentturn.ReasonDone {
			t.Fatalf("run ended %s, want done with the transcript sent unfolded", end.Reason)
		}
	}
	var given []string
	for _, n := range notes {
		if strings.HasPrefix(n, "[not compacted:") {
			given = append(given, n)
		}
	}
	if len(given) == 0 || !strings.Contains(given[0], compact.ErrSummaryTooLarge.Error()) {
		t.Fatalf("notes %q, want a fold given up as too large", notes)
	}
	data := string(projected(t, o, s))
	if strings.Contains(data, `"type":"compaction"`) {
		t.Errorf("an oversized summary was applied")
	}
	if !strings.Contains(data, `"agentturn:compaction_failed"`) || !strings.Contains(data, `"attempts":2`) || !strings.Contains(data, `"output_types":["message"]`) {
		t.Errorf("the failed fold's record does not say what its two calls answered")
	}
}

func TestACallCutOffInFlightIsResumedAsAborted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	model := &scripted{calls: [][2]string{{"bash", `{"command":"sleep 30"}`}}}
	o := options(t, model)
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	s.ag.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		if _, ok := ev.(*agentturn.ToolDispatch); ok {
			go func() { time.Sleep(200 * time.Millisecond); s.ag.Abort() }()
		}
		return nil
	})
	end, err := promptOn(ctx, s, "sleep", nil)
	if err != nil {
		t.Fatal(err)
	}
	if end.Reason != agentturn.ReasonAborted {
		t.Fatalf("run ended %s, want aborted", end.Reason)
	}
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	model.calls = nil
	r, err := Resume(ctx, o, id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	pending := r.State().Pending
	if len(pending) != 1 || pending[0].Reason != agentturn.PendingAborted || pending[0].IdempotencyKey == "" {
		t.Fatalf("resumed pending = %+v, want one aborted bash call with its key", pending)
	}
	if _, err := promptOn(ctx, r, "what happened?", nil); err != nil {
		t.Fatal(err)
	}
	var out string
	for _, it := range r.ag.State().Transcript {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok && o.CallID == pending[0].Call.CallID {
			out = o.Output.Text
		}
	}
	if out != abortedOutput {
		t.Errorf("the model was told %q, want %q", out, abortedOutput)
	}
	data := projected(t, o, r)
	if !strings.Contains(string(data), `"verdict":"answer"`) {
		t.Errorf("the output for a call that may have run is not recorded as an answer")
	}
	n, failed, err := verifyAll(ctx, o.Root, id)
	if err != nil || len(failed) > 0 || n == 0 {
		t.Fatalf("verify: %d responses, failed %v, err %v", n, failed, err)
	}
}

// TestAnOldRedactionIsNotResumed resumes a session written as 0.12,
// once plain and once with a redaction's redacted_from in its header,
// a member 0.13 gives a meaning: the plain one continues and is raised,
// and the other is refused by Resume, since agentsession never raises
// it and so refuses every append, and is left as it was.
func TestAnOldRedactionIsNotResumed(t *testing.T) {
	t.Parallel()
	const earlier = "agentsession/0.12"
	for _, tc := range []struct {
		name  string
		extra map[string]json.RawMessage
		want  error
	}{
		{name: "plain"},
		{name: "redacted_from", extra: map[string]json.RawMessage{
			"redacted_from": json.RawMessage(`{"session":"original"}`),
		}, want: agentsession.ErrNoRaise},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			o := options(t, &echo.Adapter{})
			st, err := openStore(o.Root)
			if err != nil {
				t.Fatal(err)
			}
			created, err := st.Create(ctx, agentsession.Header{Format: earlier, CWD: o.Dir, Extra: tc.extra})
			if err != nil {
				t.Fatal(err)
			}
			id := created.ID()
			if err := st.Close(); err != nil {
				t.Fatal(err)
			}
			r, err := Resume(ctx, o, id)
			if tc.want != nil {
				if !errors.Is(err, tc.want) {
					t.Fatalf("Resume = %v, want %v", err, tc.want)
				}
				st, err := readOnly(o.Root)
				if err != nil {
					t.Fatal(err)
				}
				defer st.Close()
				sess, err := st.Open(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				if sess.Len() != 0 || sess.Header().Format != earlier {
					t.Errorf("after the refusal the session holds %d entries under %s", sess.Len(), sess.Header().Format)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := promptOn(ctx, r, "hi", nil); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(projected(t, o, r)), `"format":"`+agentsession.Format+`"`) {
				t.Errorf("the resumed session was not raised to %s", agentsession.Format)
			}
		})
	}
}

// summaries is the echo model, noting the reasoning setting of each
// summary request compaction sends.
type summaries struct {
	echo.Adapter
	reasoning []openresponses.ReasoningConfig
}

func (m *summaries) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if n := len(req.Input); n > 0 && len(req.Tools) == 0 {
		if msg, ok := req.Input[n-1].(*openresponses.Message); ok && msg.Text() == compact.DefaultSummaryPrompt {
			m.reasoning = append(m.reasoning, req.Reasoning)
		}
	}
	return m.Adapter.CreateStream(ctx, req, sink)
}

func TestASummaryIsAskedWithoutReasoning(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, think := range []bool{false, true} {
		model := &summaries{}
		o := options(t, model)
		o.Compact, o.Think = 1, think
		s, err := New(ctx, o)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{"one", "two", "three", "four"} {
			if _, err := promptOn(ctx, s, p, nil); err != nil {
				t.Fatal(err)
			}
		}
		s.Close()
		if len(model.reasoning) == 0 {
			t.Fatal("no summary was asked for")
		}
		for _, r := range model.reasoning {
			if r.Effort != openresponses.ReasoningEffortNone {
				t.Errorf("--think=%v: a summary was asked with reasoning %+v, want effort none", think, r)
			}
		}
	}
}

// thinker reasons before each answer and notes the reasoning each
// request carried, by the encrypted content naming its model.
type thinker struct{ sent [][]string }

func (m *thinker) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	var carried []string
	for _, it := range sentInput(req) {
		if r, ok := it.(*openresponses.ReasoningItem); ok {
			carried = append(carried, r.EncryptedContent)
		}
	}
	m.sent = append(m.sent, carried)
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	rw, err := em.Reasoning()
	if err != nil {
		return err
	}
	rw.EncryptedContent(req.Model)
	if err := rw.Close(); err != nil {
		return err
	}
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text("ok"); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

func TestAModelSwitchLeavesTheOldReasoningOutAndTheSecondResponseStillVerifies(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	model := &thinker{}
	o := options(t, model)
	o.Model, o.Think = "a", true
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := promptOn(ctx, s, "one", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.SetModel("b"); err != nil {
		t.Fatal(err)
	}
	if _, err := promptOn(ctx, s, "two", nil); err != nil {
		t.Fatal(err)
	}
	id := s.ID()
	s.Close()
	if got := model.sent[1]; len(got) != 0 {
		t.Errorf("model b was sent reasoning %q", got)
	}
	// agentsession v0.0.20 (#56): the recorder writes an omit rule for
	// the reasoning another model wrote, so the second response is
	// hashed over the request as sent and verifies.
	n, failed, err := verifyAll(ctx, o.Root, id)
	if err != nil || n != 2 || len(failed) != 0 {
		t.Fatalf("verify: %d response(s), failed %v, err %v; want both hashed", n, failed, err)
	}
	causes, err := Unhashed(ctx, o.Root, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(causes) != 0 {
		t.Fatalf("causes %+v, want none: the omitted reasoning no longer leaves the request unhashed", causes)
	}
}

// names records the model name each request carried, the peer's apart
// from the parent's.
type names struct {
	scripted
	mu            sync.Mutex
	parent, child []string
}

func (m *names) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	m.mu.Lock()
	if strings.Contains(req.Instructions, "You are a sub-agent of dax") {
		m.child = append(m.child, req.Model)
	} else {
		m.parent = append(m.parent, req.Model)
	}
	m.mu.Unlock()
	return m.scripted.CreateStream(ctx, req, sink)
}

func TestTheSubagentRunsItsOwnModel(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ sub, want string }{{"deepseek/flash", "deepseek/flash"}, {"", "deepseek/pro"}} {
		model := &names{scripted: scripted{calls: askPeer("what is here?")}}
		o := options(t, model)
		o.Model = "deepseek/pro"
		o = withAgents(o, tc.sub)
		s, err := New(context.Background(), o)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := promptOn(context.Background(), s, "look", nil); err != nil {
			t.Fatal(err)
		}
		s.Close()
		model.mu.Lock()
		if len(model.parent) == 0 || len(model.child) == 0 {
			t.Fatalf("parent %v, child %v: want both asked", model.parent, model.child)
		}
		for _, n := range model.parent {
			if n != "deepseek/pro" {
				t.Errorf("parent asked %q", n)
			}
		}
		for _, n := range model.child {
			if n != tc.want {
				t.Errorf("subagent %q: child asked %q, want %q", tc.sub, n, tc.want)
			}
		}
		model.mu.Unlock()
	}
}

// sessions records the session ID on each model call's context, the
// main run's and the peer's apart.
type sessions struct {
	scripted
	mu            sync.Mutex
	parent, child []string
}

func (m *sessions) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	m.mu.Lock()
	if strings.Contains(req.Instructions, "You are a sub-agent of dax") {
		m.child = append(m.child, session.SessionIDFromContext(ctx))
	} else {
		m.parent = append(m.parent, session.SessionIDFromContext(ctx))
	}
	m.mu.Unlock()
	return m.scripted.CreateStream(ctx, req, sink)
}

// Each model call carries the ID of the session it is recorded in, so
// a session header names the main run's or the peer's.
func TestEachModelCallCarriesItsSessionID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	model := &sessions{scripted: scripted{calls: askPeer("what is here?")}}
	o := withAgents(options(t, model), "")
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := promptOn(ctx, s, "look", nil); err != nil {
		t.Fatal(err)
	}
	sums, err := List(ctx, o.Root, o.Dir)
	if err != nil {
		t.Fatal(err)
	}
	var child string
	for _, sum := range sums {
		if sum.Header.ParentSession == s.ID() {
			child = sum.Header.ID
		}
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if len(model.parent) == 0 || len(model.child) == 0 || child == "" {
		t.Fatalf("parent calls %v, child calls %v, child session %q: want both", model.parent, model.child, child)
	}
	for _, id := range model.parent {
		if id != s.ID() {
			t.Errorf("main run's call carried %q, want %s", id, s.ID())
		}
	}
	for _, id := range model.child {
		if id != child {
			t.Errorf("the peer's call carried %q, want its own session %s", id, child)
		}
	}
}

func TestAChildSessionIsListedAndAJSONLSessionImports(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	model := &scripted{calls: askPeer("what is here?")}
	o := withAgents(options(t, model), "")
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := promptOn(ctx, s, "look", nil); err != nil {
		t.Fatal(err)
	}
	parent := s.ID()
	data := projected(t, o, s)

	sums, err := List(ctx, o.Root, o.Dir)
	if err != nil {
		t.Fatal(err)
	}
	var child string
	for _, sum := range sums {
		if sum.Header.ParentSession == parent {
			child = sum.Header.ID
		}
	}
	if len(sums) != 2 || child == "" {
		t.Fatalf("listed %d session(s), child %q; want the parent and its child", len(sums), child)
	}
	for _, id := range []string{parent, child} {
		if n, failed, err := verifyAll(ctx, o.Root, id); err != nil || len(failed) > 0 || n == 0 {
			t.Fatalf("verify %s: %d responses, failed %v, err %v", id, n, failed, err)
		}
	}

	// The projection of the parent imports into another store as its
	// record, and verifies there.
	file := filepath.Join(t.TempDir(), "old.jsonl")
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "store")
	id, err := Import(ctx, other, file)
	if err != nil || id != parent {
		t.Fatalf("import: %q, %v; want %s", id, err, parent)
	}
	if n, failed, err := verifyAll(ctx, other, id); err != nil || len(failed) > 0 || n == 0 {
		t.Fatalf("verify imported: %d responses, failed %v, err %v", n, failed, err)
	}
}

// With no skill directory a session still starts, and offers the
// skill tool over the learned directory alone, empty, so a skill the
// model writes (skill_manage) can be read in the session (#159).
func TestAbsentSkillDirectoriesListNoSkill(t *testing.T) {
	t.Parallel()
	o := options(t, &echo.Adapter{})
	if err := os.RemoveAll(filepath.Join(o.UserDir, "skills")); err != nil {
		t.Fatal(err)
	}
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatalf("New with no skill directory: %v", err)
	}
	defer s.Close()
	var names []string
	for _, tl := range s.Tools() {
		names = append(names, tl.Name)
	}
	if !slices.Contains(names, "skill") || !slices.Contains(names, "skill_manage") {
		t.Errorf("tools %v; want skill and skill_manage", names)
	}
	if c := s.Kit.Catalog(); c == nil || len(c.Names()) != 0 {
		t.Errorf("the catalogue lists %v, want nothing", c)
	}
}

func TestAHeldSessionIsReadWhileItIsWritten(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &echo.Adapter{})
	o.Sync = cas.SyncOnResponse
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, p := range []string{"one", "two"} {
		if _, err := promptOn(ctx, s, p, nil); err != nil {
			t.Fatal(err)
		}
	}
	// The session is still held by s: list, verify and project read it
	// without its lock.
	sums, err := List(ctx, o.Root, o.Dir)
	if err != nil || len(sums) != 1 || sums[0].Size == 0 {
		t.Fatalf("list: %+v, %v; want one session with its size", sums, err)
	}
	before, failed, err := verifyAll(ctx, o.Root, s.ID())
	if err != nil || len(failed) > 0 || before == 0 {
		t.Fatalf("verify: %d responses, failed %v, err %v", before, failed, err)
	}
	if _, err := Project(ctx, o.Root, s.ID(), t.TempDir()); err != nil {
		t.Fatalf("project: %v", err)
	}
	// Packing beside the writer moves the objects, and the session
	// still appends and verifies.
	if n, err := GC(ctx, o.Root, false, time.Hour); err != nil || n == 0 {
		t.Fatalf("pack: %d, %v", n, err)
	}
	if _, err := promptOn(ctx, s, "three", nil); err != nil {
		t.Fatal(err)
	}
	if n, failed, err := verifyAll(ctx, o.Root, s.ID()); err != nil || len(failed) > 0 || n <= before {
		t.Fatalf("verify after pack: %d responses, failed %v, err %v; want more than %d", n, failed, err, before)
	}
}

func TestACallHeldWhenTheSessionStoppedIsAskedAgain(t *testing.T) {
	t.Parallel()
	var approve func(*openresponses.FunctionCall, string) bool
	for _, allow := range []bool{true, false} {
		t.Run(map[bool]string{true: "approve", false: "deny"}[allow], func(t *testing.T) {
			ctx := context.Background()
			model := &scripted{calls: [][2]string{{"bash", `{"command":"echo ran"}`}}}
			o := options(t, model)
			o.Policy = confirmPolicy(t)
			s, err := New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			// The run stops on the question and the process with it,
			// before anyone answers.
			end, err := s.ag.Prompt(ctx, openresponses.UserText("run it"))
			if err != nil || end.Reason != agentturn.ReasonInputRequired {
				t.Fatalf("first run: %v, %v; want input_required", end, err)
			}
			id := s.ID()
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}

			var asked []string
			approve = func(c *openresponses.FunctionCall, reason string) bool {
				asked = append(asked, c.Name+": "+reason)
				return allow
			}
			model.calls = nil
			s, err = Resume(ctx, o, id)
			if err != nil {
				t.Fatal(err)
			}
			if p := s.State().Pending; len(p) != 1 || !held(p[0]) {
				t.Fatalf("resumed pending %+v, want the held bash call", p)
			}
			if end, err = promptOn(ctx, s, "and then?", approve); err != nil || end.Reason != agentturn.ReasonDone {
				t.Fatalf("resumed run: %v, %v", end, err)
			}
			if len(asked) != 1 || !strings.HasPrefix(asked[0], "bash: ") {
				t.Fatalf("asked %v, want the held bash call asked about again", asked)
			}
			var out string
			user := false
			for _, it := range s.ag.State().Transcript {
				switch v := it.(type) {
				case *openresponses.FunctionCallOutput:
					out = v.Output.Text
				case *openresponses.Message:
					user = user || v.Text() == "and then?"
				}
			}
			if allow != strings.Contains(out, "ran") || allow == (out == deniedOutput) || !user {
				t.Errorf("approve=%v: bash output %q, the message in the transcript %v", allow, out, user)
			}
			data := string(projected(t, o, s))
			if !strings.Contains(data, `"by":"human"`) {
				t.Errorf("the answer is not recorded as a person's")
			}
			if n, failed, err := verifyAll(ctx, o.Root, id); err != nil || len(failed) > 0 || n == 0 {
				t.Errorf("verify: %d responses, failed %v, err %v", n, failed, err)
			}
		})
	}
}

// delegating is scripted for the parent; the peer, known by its
// instructions, runs one bash call and answers.
type delegating struct{ scripted }

func (m *delegating) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if strings.Contains(req.Instructions, "You are a sub-agent of dax") {
		child := scripted{calls: [][2]string{{"bash", `{"command":"echo from the child"}`}}}
		return child.CreateStream(ctx, req, sink)
	}
	return m.scripted.CreateStream(ctx, req, sink)
}

// between holds the main agent, its message sent, until the peer has made
// its call, and the peer's answer until the main agent has read the output
// of its echo: the peer's run lies between the skill's read and that call,
// with no answer in yet.
type between struct {
	openresponses.Streamer
	peerRan, parentRan chan struct{}
	peer, parent       sync.Once
}

func (m *between) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	in := sentInput(req)
	if o, ok := in[len(in)-1].(*openresponses.FunctionCallOutput); ok {
		var wait chan struct{}
		switch {
		case strings.Contains(req.Instructions, "You are a sub-agent of dax"):
			m.peer.Do(func() { close(m.peerRan) })
			wait = m.parentRan
		case strings.Contains(o.Output.Text, "The answer follows when the task ends or waits."):
			wait = m.peerRan
		case strings.HasPrefix(o.Output.Text, "hello\n"):
			m.parent.Do(func() { close(m.parentRan) })
		}
		if wait != nil {
			select {
			case <-wait:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	return m.Streamer.CreateStream(ctx, req, sink)
}

// agentkit v0.0.4 revokes every skill grant at the first call it
// decides in another conversation. The peer records into a
// session of its own, but its calls are decided by its own hook, not
// the kit's engine, so a child run between a skill read and the call
// the skill allows leaves the grant standing. And the child inherits
// it: a call of its own the skill's tools cover runs unasked, as the
// main agent's does. The peer's answer is new input, which ends the
// grant, as any background result does.
func TestAChildInheritsAndLeavesTheParentsSkillGrant(t *testing.T) {
	t.Parallel()
	var approve func(*openresponses.FunctionCall, string) bool
	ctx := context.Background()
	calls := append([][2]string{{"skill", `{"name":"greet"}`}}, askPeer("what is here?")...)
	model := &delegating{scripted{calls: append(calls, [2]string{"bash", `{"command":"echo hello"}`})}}
	o := options(t, &between{Streamer: model, peerRan: make(chan struct{}), parentRan: make(chan struct{})})
	o = withAgents(trustSkills(o), "")
	o.Policy = confirmPolicy(t)
	var asked []string
	approve = func(c *openresponses.FunctionCall, _ string) bool {
		asked = append(asked, c.Name+" "+c.Arguments)
		return true
	}
	var notes []string
	o.Log = func(format string, args ...any) { notes = append(notes, fmt.Sprintf(format, args...)) }
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := promptOn(ctx, s, "greet me after looking around", approve); err != nil {
		t.Fatal(err)
	}
	// The child's bash call runs under the grant its parent holds, and
	// so does the parent's after it.
	if len(asked) != 0 {
		t.Fatalf("asked %v; want nothing, the grant of Bash(echo:*) covering the child's call and the parent's", asked)
	}
	sums, err := List(ctx, o.Root, o.Dir)
	if err != nil {
		t.Fatal(err)
	}
	ran := false
	for _, sum := range sums {
		if sum.Header.ParentSession != s.ID() {
			continue
		}
		path, err := Project(ctx, o.Root, sum.Header.ID, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		child, _ := os.ReadFile(path)
		ran = ran || strings.Contains(string(child), `from the child\n[exit 0]`)
	}
	if !ran {
		t.Fatal("the child's call did not run")
	}
	data := string(projected(t, o, s))
	before, _, answered := strings.Cut(data, `"openresponses-experimental.late"`)
	if !answered || strings.Contains(before, "revoked") || !strings.Contains(before, `"type":"link"`) {
		t.Errorf("want the child linked and no grant revoked before its answer (answered %v); notes %q", answered, notes)
	}
}

// localWorkspace is dir, created if need be, as a workspace.Local,
// closed with the test.
func localWorkspace(t *testing.T, dir string) *workspace.Local {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.NewLocal(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	return ws
}

// together makes all its calls in one response, then answers "done".
type together struct{ calls [][2]string }

func (m *together) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	answered := slices.ContainsFunc(req.Input, func(it openresponses.Item) bool {
		_, ok := it.(*openresponses.FunctionCallOutput)
		return ok
	})
	if !answered {
		for _, c := range m.calls {
			call, err := em.FunctionCall("", c[0])
			if err != nil {
				return err
			}
			if err := call.Arguments(c[1]); err != nil {
				return err
			}
			if err := call.Close(); err != nil {
				return err
			}
		}
		return em.Complete()
	}
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text("done"); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// A call beside one the policy refuses because it cannot evaluate it,
// here a line that cannot be read as bash, runs: the policy holds
// nothing beside a call nobody is asked about (agentpolicy v0.0.22), so
// the run ends done, the read run and the bash call refused with the
// parser's reason, and nothing waits.
func TestACallBesideARefusalRuns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &together{calls: [][2]string{{"read", `{"path":"AGENTS.md"}`}, {"bash", `{"command":"echo 'unterminated"}`}}})
	// dax's shipped policy, under which a bash command line is read
	// and one that cannot be is refused.
	o.Policy = confirmPolicy(t)
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	end, err := s.Prompt(ctx, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("run: %v, %v; want it done", end, err)
	}
	var read, refused bool
	for _, it := range s.ag.State().Transcript {
		o, ok := it.(*openresponses.FunctionCallOutput)
		if !ok {
			continue
		}
		read = read || strings.Contains(o.Output.Text, "Run go test before saying done.")
		refused = refused || strings.Contains(o.Output.Text, "could not be evaluated: the command cannot be read as bash, so it was not run; at line:column 1:6")
	}
	if !read || !refused {
		t.Errorf("the read ran %v, the bash call refused %v; want both", read, refused)
	}
	if p := s.ag.State().Pending; len(p) != 0 {
		t.Errorf("%d calls still pending", len(p))
	}
}

// heldAlone tells a run that stopped waiting on held calls alone, which
// releaseAlone resumes with no answers (a hold an older engine recorded
// beside a refusal), from one that waits on a person or ended.
func TestHeldAloneIsARunWaitingOnHeldCallsAlone(t *testing.T) {
	t.Parallel()
	call := func(id string) *openresponses.FunctionCall {
		return &openresponses.FunctionCall{CallID: id, Name: "read"}
	}
	deferred := func(id string) agentturn.PendingCall {
		return agentturn.PendingCall{Call: call(id), Reason: agentturn.PendingDeferred}
	}
	dispatched := deferred("c3")
	dispatched.Dispatched = true
	for _, tc := range []struct {
		name string
		end  *agentturn.RunEnd
		want bool
	}{
		{"nil", nil, false},
		{"done", &agentturn.RunEnd{Reason: agentturn.ReasonDone}, false},
		{"input required, nothing pending", &agentturn.RunEnd{Reason: agentturn.ReasonInputRequired}, false},
		{"held calls alone", &agentturn.RunEnd{Reason: agentturn.ReasonInputRequired, Pending: []agentturn.PendingCall{deferred("c1"), deferred("c2")}}, true},
		{"one was dispatched", &agentturn.RunEnd{Reason: agentturn.ReasonInputRequired, Pending: []agentturn.PendingCall{deferred("c1"), dispatched}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := heldAlone(tc.end); got != tc.want {
				t.Errorf("heldAlone = %v, want %v", got, tc.want)
			}
		})
	}
}

// After a restart, Drive asks only about the held call that waits on a
// person, with the policy's question, not about the read the policy
// held beside it, which the answer releases.
func TestAfterARestartOnlyTheAskedCallIsAsked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	model := &together{calls: [][2]string{{"read", `{"path":"AGENTS.md"}`}, {"bash", `{"command":"echo ran"}`}}}
	o := options(t, model)
	o.Policy = confirmPolicy(t)
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	end, err := s.ag.Prompt(ctx, openresponses.UserText("run it"))
	if err != nil || end.Reason != agentturn.ReasonInputRequired {
		t.Fatalf("first run: %v, %v; want input_required", end, err)
	}
	if n := len(s.Permissions(end)); n != 1 {
		t.Fatalf("the live run asks about %d calls, want the bash call alone", n)
	}
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Resume(ctx, o, id)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var asked []string
	approve := func(c *openresponses.FunctionCall, reason string) bool {
		asked = append(asked, c.Name+": "+reason)
		return true
	}
	if end, err = promptOn(ctx, s, "and then?", approve); err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("resumed run: %v, %v", end, err)
	}
	if len(asked) != 1 || !strings.HasPrefix(asked[0], "bash: ") || strings.Contains(asked[0], heldReason) {
		t.Fatalf("asked %q, want the bash call alone, with the policy's question", asked)
	}
	outs := 0
	for _, it := range s.ag.State().Transcript {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok && o.Output.Text != deniedOutput {
			outs++
		}
	}
	if outs != 2 {
		t.Errorf("%d calls ran, want the read and the bash call", outs)
	}
}

// An extension's Secrets (a peer's token_env) are taken out of the
// environment the session's tools and MCP servers get, whatever their
// names: REVIEWER_BEARER looks like no credential.
func TestAnExtensionsSecretsReachNoTool(t *testing.T) {
	t.Setenv("REVIEWER_BEARER", "s3cret-bearer")
	t.Setenv("DAX_PLAIN", "plain")
	o := Options{
		Model: "scripted", Streamer: &echo.Adapter{}, Dir: t.TempDir(), UserDir: t.TempDir(),
		Store:      agentsession.NewMemoryStore(),
		Extensions: []extension.Extension{{Name: "acme-peers", Secrets: []string{"REVIEWER_BEARER"}}},
	}
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	out, err := s.ws.Exec(context.Background(), workspace.Command{Args: []string{"sh", "-c", "echo bearer=[$REVIEWER_BEARER] plain=[$DAX_PLAIN]"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(out.Stdout)); got != "bearer=[] plain=[plain]" {
		t.Errorf("bash saw %q", got)
	}
	for _, kv := range s.env {
		if strings.HasPrefix(kv, "REVIEWER_BEARER=") {
			t.Errorf("an MCP server's environment carries %s", kv)
		}
	}
}
