package claudecode

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/agentturn/compact"
	"github.com/ChristopherDavenport/openresponses"
)

// The tests run a stand-in for the claude CLI: this test binary, which
// TestMain turns into the CLI when fakeEnv is set. It speaks the
// stream-json lines the real CLI was recorded speaking, calls the
// bridge as an MCP client, and does what the user message tells it.

const fakeEnv = "FAKE_CLI_FOR_TEST"

func TestMain(m *testing.M) {
	if os.Getenv(fakeEnv) != "" {
		fakeCLI()
		return
	}
	os.Exit(m.Run())
}

// newModel is a model over the stand-in CLI, which is told the extra
// variables in env.
func newModel(t *testing.T, env ...string) (*Model, *[]string) {
	t.Helper()
	var mu sync.Mutex
	logs := &[]string{}
	dir := t.TempDir()
	sessions := filepath.Join(dir, "cli-sessions")
	m, err := New(Options{
		Command:     []string{os.Args[0]},
		Dir:         dir,
		SessionsDir: sessions,
		Environ: func() []string {
			return append(append(os.Environ(), fakeEnv+"=1", "FAKE_SESSIONS_DIR="+sessions), env...)
		},
		Logf: func(f string, a ...any) {
			mu.Lock()
			defer mu.Unlock()
			*logs = append(*logs, fmt.Sprintf(f, a...))
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return m, logs
}

var tools = openresponses.Tools{
	openresponses.NewFunctionTool("alpha", "first", json.RawMessage(`{"type":"object","properties":{"x":{"type":"string"}}}`)),
	openresponses.NewFunctionTool("beta", "second", json.RawMessage(`{"type":"object"}`)),
}

func request(input ...openresponses.Item) openresponses.Request {
	return openresponses.Request{Model: "sonnet", Instructions: "be a test", Tools: tools, Input: input}
}

// ask sends req and returns the response with the request's input
// extended by its output, as a loop would replay it.
func ask(t *testing.T, m *Model, req openresponses.Request) (*openresponses.Response, openresponses.Items) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := openresponses.CollectStream(ctx, m, req)
	if err != nil {
		t.Fatalf("CreateStream: %v", err)
	}
	return resp, append(slices.Clone(req.Input), resp.Output...)
}

func text(resp *openresponses.Response) string {
	var b strings.Builder
	for _, it := range resp.Output {
		if m, ok := it.(*openresponses.Message); ok {
			b.WriteString(m.Text())
		}
	}
	return b.String()
}

func types(items openresponses.Items) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.ItemType())
	}
	return out
}

func TestTextTurn(t *testing.T) {
	m, _ := newModel(t)
	resp, _ := ask(t, m, request(openresponses.UserText("say hello there")))
	if got := text(resp); got != "hello there" {
		t.Errorf("text = %q", got)
	}
	if got, want := types(resp.Output), []string{"claudecode.session", "message"}; !slices.Equal(got, want) {
		t.Errorf("output = %v, want %v", got, want)
	}
	if resp.Model != "fake-model-1" {
		t.Errorf("model = %q, want the one the CLI reported", resp.Model)
	}
	u := resp.Usage
	if u == nil || u.InputTokens != 10+20+30 || u.InputTokensDetails.CachedTokens != 30 || u.OutputTokens != 7 {
		t.Errorf("usage = %+v", u)
	}
	if w, _ := u.InputTokensDetails.CacheWriteTokensByTTL(); w["1h"] != 20 {
		t.Errorf("cache writes by TTL = %v", w)
	}
}

func TestToolCallHeldAndReleased(t *testing.T) {
	m, _ := newModel(t)
	resp, input := ask(t, m, request(openresponses.UserText("call alpha")))
	calls := resp.FunctionCalls()
	if len(calls) != 1 || calls[0].Name != "alpha" || calls[0].Arguments != `{"x":"1"}` {
		t.Fatalf("calls = %+v", calls)
	}
	if resp.Status != openresponses.ResponseStatusCompleted {
		t.Errorf("status = %s", resp.Status)
	}
	input = append(input, openresponses.NewFunctionCallOutput(calls[0].CallID, "result-A"))
	resp, _ = ask(t, m, request(input...))
	if got := text(resp); got != "got: result-A" {
		t.Errorf("text = %q", got)
	}
	if n := len(m.convs); n != 1 {
		t.Errorf("%d processes, want the one session continued", n)
	}
}

// The CLI sends the second of two parallel calls only when the first is
// answered, so both must come from the stream and the second's output
// is supplied before its call arrives.
func TestParallelCallsDeliveredSerially(t *testing.T) {
	m, _ := newModel(t)
	resp, input := ask(t, m, request(openresponses.UserText("call2")))
	calls := resp.FunctionCalls()
	if len(calls) != 2 || calls[0].Name != "alpha" || calls[1].Name != "beta" {
		t.Fatalf("calls = %+v", calls)
	}
	// The loop answers in its own order.
	input = append(input, openresponses.NewFunctionCallOutput(calls[1].CallID, "rb"), openresponses.NewFunctionCallOutput(calls[0].CallID, "ra"))
	resp, _ = ask(t, m, request(input...))
	if got := text(resp); got != "got: ra | rb" {
		t.Errorf("text = %q", got)
	}
}

func TestThinkingBecomesReasoning(t *testing.T) {
	m, _ := newModel(t)
	resp, _ := ask(t, m, request(openresponses.UserText("think")))
	var rs *openresponses.ReasoningItem
	for _, it := range resp.Output {
		if r, ok := it.(*openresponses.ReasoningItem); ok {
			rs = r
		}
	}
	if rs == nil || rs.EncryptedContent != "sig-part-1sig-part-2" {
		t.Fatalf("reasoning = %+v", rs)
	}
	if got := summaryText(rs); got != "Weighing it." {
		t.Errorf("summary = %q, want the thinking the CLI was asked to show", got)
	}
	if got, _ := rs.Extra[openresponses.MemberIssuer].(string); got != "anthropic" {
		t.Errorf("issuer = %q", got)
	}
	if resp.Usage.OutputTokensDetails.ReasoningTokens != 5 {
		t.Errorf("reasoning tokens = %d", resp.Usage.OutputTokensDetails.ReasoningTokens)
	}
}

func TestInterruptLeavesSessionUsable(t *testing.T) {
	m, _ := newModel(t)
	// Cancelled while the model writes: the fake streams until it is
	// interrupted.
	ctx, cancel := context.WithCancel(context.Background())
	var partial strings.Builder
	err := m.CreateStream(ctx, request(openresponses.UserText("stream")), openresponses.EventSinkFunc(func(ev openresponses.StreamEvent) error {
		if d, ok := ev.(*openresponses.OutputTextDeltaEvent); ok {
			partial.WriteString(d.Delta)
			cancel()
		}
		return nil
	}))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want canceled", err)
	}
	if partial.Len() == 0 {
		t.Fatal("no text before the cancel")
	}
	// The loop keeps the partial message and asks again.
	input := openresponses.Items{openresponses.UserText("stream"), openresponses.AssistantText(partial.String()), openresponses.UserText("say still here")}
	resp, _ := ask(t, m, request(input...))
	if got := text(resp); got != "still here" {
		t.Errorf("text = %q", got)
	}
	if n := len(m.convs); n != 1 {
		t.Errorf("%d processes, want the interrupted one reused", n)
	}
}

// logged reports whether a log line holds every one of parts.
func logged(logs *[]string, parts ...string) bool {
	return slices.ContainsFunc(*logs, func(l string) bool {
		for _, p := range parts {
			if !strings.Contains(l, p) {
				return false
			}
		}
		return true
	})
}

// A request whose history no session saw starts a session that resumes
// a file of that history; the session it diverged from stays.
func TestMismatchResumesAWrittenSession(t *testing.T) {
	m, logs := newModel(t)
	_, input := ask(t, m, request(openresponses.UserText("say one")))
	first := m.convs[0].sessionID
	// The same dax session, another history: an edit.
	edited := openresponses.Items{openresponses.UserText("an earlier question"), openresponses.AssistantText("an earlier answer"), openresponses.UserText("history")}
	resp, _ := ask(t, m, request(edited...))
	if got, want := text(resp), "user:text(an earlier question) > assistant:text(an earlier answer) chain=ok"; got != want {
		t.Errorf("the session file held\n %s\nwant\n %s", got, want)
	}
	if !logged(logs, "2 earlier items as file") || logged(logs, "as text") {
		t.Errorf("logs = %v", *logs)
	}
	if got := types(resp.Output); !slices.Contains(got, "claudecode.session") {
		t.Errorf("output = %v: the new session is not announced", got)
	}
	// The first session is still there for its own history.
	resp, _ = ask(t, m, request(append(input, openresponses.UserText("say two"))...))
	if text(resp) != "two" {
		t.Errorf("text = %q", text(resp))
	}
	if !slices.ContainsFunc(m.convs, func(c *conv) bool { return c.sessionID == first }) {
		t.Error("the first session was dropped")
	}
}

// A CLI that will not resume the written file is given the history as
// text.
func TestRefusedFileFallsBackToText(t *testing.T) {
	m, logs := newModel(t, "FAKE_REFUSE_FILE=1")
	edited := openresponses.Items{openresponses.UserText("an earlier question"), openresponses.AssistantText("an earlier answer"), openresponses.UserText("echo")}
	resp, _ := ask(t, m, request(edited...))
	got := text(resp)
	for _, want := range []string{"<earlier-conversation>", "an earlier question", "an earlier answer", "echo"} {
		if !strings.Contains(got, want) {
			t.Errorf("the session's first message lacks %q:\n%s", want, got)
		}
	}
	if !logged(logs, "did not take the history as file") || !logged(logs, "as text") {
		t.Errorf("logs = %v", *logs)
	}
	if n := len(m.convs); n != 1 {
		t.Errorf("%d processes, want only the one that answered", n)
	}
	if entries, _ := os.ReadDir(m.o.SessionsDir); len(entries) != 1 || entries[0].Name() != m.convs[0].sessionID+".jsonl" {
		t.Errorf("the session files are %v, want only the answering session's", entries)
	}
}

// reasoning is a reasoning item Claude issued.
func reasoning(sig string) *openresponses.ReasoningItem {
	r := &openresponses.ReasoningItem{Summary: openresponses.Contents{}, EncryptedContent: sig}
	r.SetIssuer("anthropic")
	return r
}

// pointer is the item a CLI session asked for model announced itself
// with.
func pointer(model string) openresponses.Item {
	return extension("session", map[string]any{"session_id": "s", "model": model + "-resolved", "requested_model": model})
}

// Histories of the shapes the loop makes, as the rows the CLI is handed.
func TestWrittenSession(t *testing.T) {
	call := func(id, name, args string) *openresponses.FunctionCall {
		return &openresponses.FunctionCall{CallID: id, Name: name, Arguments: args}
	}
	for _, tc := range []struct {
		name  string
		model string
		env   []string
		input openresponses.Items
		want  string
		logs  []string
	}{
		{
			name: "a tool loop",
			input: openresponses.Items{
				openresponses.UserText("q1"),
				openresponses.AssistantText("looking"), call("toolu_1", "alpha", `{"x":"1"}`), call("toolu_2", "beta", `{}`),
				openresponses.NewFunctionCallOutput("toolu_2", "rb"), openresponses.NewFunctionCallOutput("toolu_1", "ra"),
				openresponses.AssistantText("done"),
			},
			want: "user:text(q1) > assistant:text(looking),tool_use(mcp__dax__alpha toolu_1),tool_use(mcp__dax__beta toolu_2) > user:tool_result(toolu_2),tool_result(toolu_1) > assistant:text(done) chain=ok",
		},
		{
			// A fold: the summary, the person's own messages, then the
			// kept tail, which may open on a result whose call was
			// folded.
			name: "compacted",
			input: openresponses.Items{
				openresponses.UserText("Summary of the conversation so far: they looked at notes."),
				openresponses.UserText("q1"),
				openresponses.NewFunctionCallOutput("toolu_folded", "an old result"),
				openresponses.AssistantText("kept answer"),
			},
			want: "user:text(Summary of the conversation so far: they looked at notes.),text(q1),text([Result of an earlier tool call]\nan old result) > assistant:text(kept answer) chain=ok",
		},
		{
			// A fork or a head moved back while a call was unanswered.
			name: "ends on unanswered calls",
			input: openresponses.Items{
				openresponses.UserText("q1"),
				call("toolu_1", "alpha", `{}`),
			},
			want: "user:text(q1) > assistant:tool_use(mcp__dax__alpha toolu_1) > user:tool_result(toolu_1) chain=ok",
		},
		{
			name: "begun under another provider",
			input: openresponses.Items{
				openresponses.AssistantText("hello"),
				openresponses.UserText("q1"),
				reasoning("another-providers"),
				call("call.abc:1", "alpha", `not json`),
				openresponses.NewFunctionCallOutput("call.abc:1", "ra"),
			},
			want: "user:text([The conversation continues from an earlier point.]) > assistant:text(hello) > user:text(q1) > assistant:tool_use(mcp__dax__alpha call_abc_1) > user:tool_result(call_abc_1) chain=ok",
		},
		{
			name: "same model keeps its thinking",
			input: openresponses.Items{
				pointer("sonnet"), openresponses.UserText("q1"), reasoning("sig-1"), openresponses.AssistantText("a1"),
			},
			want: "user:text(q1) > assistant:thinking(sig-1),text(a1) chain=ok",
			logs: []string{"as file with thinking"},
		},
		{
			name:  "another model drops the thinking",
			model: "opus",
			input: openresponses.Items{
				pointer("sonnet"), openresponses.UserText("q1"), reasoning("sig-1"), openresponses.AssistantText("a1"),
			},
			want: "user:text(q1) > assistant:text(a1) chain=ok",
		},
		{
			name: "thinking the API refuses is left out",
			env:  []string{"FAKE_REFUSE_THINKING=1"},
			input: openresponses.Items{
				pointer("sonnet"), openresponses.UserText("q1"), reasoning("sig-1"), openresponses.AssistantText("a1"),
			},
			want: "user:text(q1) > assistant:text(a1) chain=ok",
			logs: []string{"did not take the history as file with thinking", "1 earlier items as file"[:0] + "as file"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, logs := newModel(t, tc.env...)
			req := request(append(tc.input, openresponses.UserText("history"))...)
			if tc.model != "" {
				req.Model = tc.model
			}
			resp, _ := ask(t, m, req)
			if got := text(resp); got != tc.want {
				t.Errorf("the session file held\n %s\nwant\n %s", got, tc.want)
			}
			for _, want := range tc.logs {
				if !logged(logs, want) {
					t.Errorf("no log of %q in %v", want, *logs)
				}
			}
			if logged(logs, "as text") {
				t.Errorf("fell back to text: %v", *logs)
			}
		})
	}
}

// A fork continues the first session's history from the end of a turn
// in its middle: the fork's session is the first one cut there, and the
// first one goes on. A CLI that will not cut is handed the file.
func TestForkCutsTheSession(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  []string
		want func(first string) string
		log  string
	}{
		{"cut", nil, func(first string) string { return "cut of " + first + " at row-1" }, "as cut of"},
		{"refused", []string{"FAKE_REFUSE_CUT=1"}, func(string) string { return "user:text(say one) > assistant:text(one) chain=ok" }, "did not take the history as cut of"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, logs := newModel(t, tc.env...)
			_, input := ask(t, m, request(openresponses.UserText("say one")))
			_, input = ask(t, m, request(append(input, openresponses.UserText("say two"))...))
			first := m.convs[0].sessionID
			// input is [user, session, assistant, user, assistant];
			// the fork keeps the first exchange.
			fork := append(slices.Clone(input[:3]), openresponses.UserText("history"))
			resp, forked := ask(t, m, request(fork...))
			if got, want := text(resp), tc.want(first); got != want {
				t.Errorf("the fork's session began from\n %s\nwant\n %s", got, want)
			}
			if !logged(logs, tc.log) {
				t.Errorf("no log of %q in %v", tc.log, *logs)
			}
			if n := len(m.convs); n != 2 {
				t.Errorf("%d processes, want the first session and the fork's", n)
			}
			// Both go on.
			resp, _ = ask(t, m, request(append(input, openresponses.UserText("turns"))...))
			if got := text(resp); got != "turns: 3" {
				t.Errorf("the first session answered %q, want its third turn", got)
			}
			resp, _ = ask(t, m, request(append(forked, openresponses.UserText("say three"))...))
			if got := text(resp); got != "three" {
				t.Errorf("the fork answered %q", got)
			}
			if n := len(m.convs); n != 2 {
				t.Errorf("%d processes after both went on", n)
			}
		})
	}
}

// A session whose process is gone is cut from its state file.
func TestCutFromAStoredSession(t *testing.T) {
	m, _ := newModel(t)
	_, input := ask(t, m, request(openresponses.UserText("say one")))
	_, input = ask(t, m, request(append(input, openresponses.UserText("say two"))...))
	first := m.convs[0].sessionID
	m.convs[0].close()
	m.convs = nil
	resp, _ := ask(t, m, request(append(slices.Clone(input[:3]), openresponses.UserText("history"))...))
	if got, want := text(resp), "cut of "+first+" at row-1"; got != want {
		t.Errorf("began from %q, want %q", got, want)
	}
}

// A fold's summary request is answered by a session that is gone when
// it has answered, with its file.
func TestFoldSessionIsClosed(t *testing.T) {
	m, _ := newModel(t)
	// The session being folded waits on a call; the fold leaves it.
	held, input := ask(t, m, request(openresponses.UserText("call alpha")))
	if got := types(held.Output); !slices.Contains(got, "function_call") {
		t.Fatalf("output = %v, want a call", got)
	}
	live := m.convs[0]
	ctx, cancel := context.WithTimeout(compact.MarkFold(context.Background()), 30*time.Second)
	defer cancel()
	req := openresponses.Request{Model: "sonnet", Input: openresponses.Items{openresponses.UserText("q1"), openresponses.AssistantText("a1"), openresponses.UserText("history")}}
	resp, err := openresponses.CollectStream(ctx, m, req)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := text(resp), "user:text(q1) > assistant:text(a1) chain=ok"; got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
	if n := len(m.convs); n != 1 {
		t.Errorf("%d processes left after the fold, want the session's own", n)
	}
	if entries, _ := os.ReadDir(m.o.SessionsDir); len(entries) != 1 || entries[0].Name() != live.sessionID+".jsonl" {
		t.Errorf("the session files are %v, want only the live session's", entries)
	}
	// The fold came to nothing: the session takes its call's result.
	var call *openresponses.FunctionCall
	for _, it := range held.Output {
		if fc, ok := it.(*openresponses.FunctionCall); ok {
			call = fc
		}
	}
	ask(t, m, request(append(input, openresponses.NewFunctionCallOutput(call.CallID, "ra"))...))
	if len(m.convs) != 1 || m.convs[0] != live {
		t.Errorf("the live session did not take the result: %d sessions", len(m.convs))
	}
}

func TestExtraToolIsRefused(t *testing.T) {
	for _, tc := range []struct{ name, env, want string }{
		{"offered at start", "FAKE_EXTRA_TOOL=1", "offers the model tools that are not this session's: Bash"},
		{"sent with the request", "FAKE_SENT_EXTRA=1", "sent the model tools that are not this session's: advisor"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := newModel(t, tc.env)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_, err := openresponses.CollectStream(ctx, m, request(openresponses.UserText("say one")))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			// And nothing is answered after it.
			_, err = openresponses.CollectStream(ctx, m, request(openresponses.UserText("say two")))
			if err == nil || !strings.Contains(err.Error(), "not this session's") {
				t.Fatalf("the next request: err = %v, want it refused", err)
			}
		})
	}
}

func TestPrune(t *testing.T) {
	dir := t.TempDir()
	sessions := filepath.Join(dir, "cli-sessions")
	old := time.Now().Add(-8 * 24 * time.Hour)
	var stale, fresh []string
	for _, f := range []struct {
		path string
		old  bool
	}{
		{filepath.Join(sessions, "old.jsonl"), true}, {filepath.Join(sessions, "new.jsonl"), false},
		{filepath.Join(sessions, "memory", "keep.md"), true},
		{filepath.Join(dir, "state", "old.json"), true}, {filepath.Join(dir, "state", "new.json"), false},
		{filepath.Join(dir, "run", "old", "mcp.json"), true},
		// A process's files from a dax that is gone, whatever their
		// age, and from one that is here.
		{filepath.Join(dir, "run", "orphan", "mcp.json"), false},
		{filepath.Join(dir, "run", "live", "mcp.json"), false},
	} {
		if err := os.MkdirAll(filepath.Dir(f.path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f.path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if f.old {
			_ = os.Chtimes(f.path, old, old)
			_ = os.Chtimes(filepath.Dir(f.path), old, old)
			stale = append(stale, f.path)
		} else {
			fresh = append(fresh, f.path)
		}
	}
	// The sessions directory itself is new: it holds a new file.
	now := time.Now()
	_ = os.Chtimes(sessions, now, now)
	_ = os.Chtimes(filepath.Join(dir, "state"), now, now)
	_ = os.WriteFile(filepath.Join(dir, "run", "orphan", "pid"), []byte("2147483646"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "run", "live", "pid"), []byte(fmt.Sprint(os.Getppid())), 0o600)
	if _, err := New(Options{Command: []string{os.Args[0]}, Dir: dir, SessionsDir: sessions}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "run", "orphan")); err == nil {
		t.Error("the files of a process whose dax is gone were kept")
	}
	for _, p := range stale {
		_, err := os.Stat(p)
		if kept := strings.Contains(p, "memory"); (err == nil) != kept {
			t.Errorf("%s: stat = %v, kept should be %v", p, err, kept)
		}
	}
	for _, p := range fresh {
		if strings.Contains(p, "orphan") {
			continue
		}
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was removed: %v", p, err)
		}
	}
}

// A model with nothing in memory (dax restarted) resumes the CLI
// session the input continues.
func TestResumeAcrossModels(t *testing.T) {
	m, _ := newModel(t)
	_, input := ask(t, m, request(openresponses.UserText("say one")))
	id := m.convs[0].sessionID
	_ = m.Close()

	m2, err := New(m.o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m2.Close() })
	resp, _ := ask(t, m2, request(append(input, openresponses.UserText("turns"))...))
	// The fake counts the user messages its session has had, in a file
	// named for the session: 2 only if this is the same session.
	if got := text(resp); got != "turns: 2" {
		t.Errorf("text = %q, want the resumed session's count", got)
	}
	if m2.convs[0].sessionID != id {
		t.Errorf("session %s, want %s resumed", m2.convs[0].sessionID, id)
	}
	if got := types(resp.Output); slices.Contains(got, "claudecode.session") {
		t.Errorf("output = %v: a resumed session is not announced again", got)
	}
}

func TestProcessDeathIsAnErrorThenFresh(t *testing.T) {
	m, _ := newModel(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := openresponses.CollectStream(ctx, m, request(openresponses.UserText("die")))
	var oe *openresponses.Error
	if !errors.As(err, &oe) || !strings.Contains(oe.Message, "exited") {
		t.Fatalf("err = %v, want the CLI's exit as an openresponses error", err)
	}
	resp, _ := ask(t, m, request(openresponses.UserText("say back")))
	if text(resp) != "back" {
		t.Errorf("text = %q", text(resp))
	}
}

func TestChildEnvDropsWhatMovesTheLogin(t *testing.T) {
	env := childEnv(Options{
		Environ: func() []string {
			return []string{"PATH=/bin", "ANTHROPIC_API_KEY=k", "ANTHROPIC_BASE_URL=u", "CLAUDECODE=1", "CLAUDE_CODE_ENTRYPOINT=cli", "SECRET=s", "HOME=/h"}
		},
		Scrub: []string{"SECRET"},
	})
	want := []string{"PATH=/bin", "HOME=/h", "MCP_TOOL_TIMEOUT=86400000", "ENABLE_TOOL_SEARCH=false", "CLAUDE_CODE_DISABLE_ADVISOR_TOOL=1", "DISABLE_AUTO_COMPACT=1"}
	if !slices.Equal(env, want) {
		t.Errorf("env = %v, want %v", env, want)
	}
}

// The recorded stream of a real turn (thinking, a tool call, the
// answer) maps to two responses.
func TestRecordedStream(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "think-tool.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := newBridge()
	if err != nil {
		t.Fatal(err)
	}
	defer b.close()
	b.setTools(openresponses.Tools{openresponses.NewFunctionTool("hold", "", nil)})
	c := &conv{pending: map[string]bool{}, cuts: map[int]string{}, bridge: b, model: "sonnet"}
	var responses []*openresponses.Response
	var acc *openresponses.Accumulator
	var ts *turnState
	open := func() {
		acc = &openresponses.Accumulator{}
		a := acc
		ts = &turnState{c: c, logf: func(string, ...any) {}, em: openresponses.NewEmitter(openresponses.EventSinkFunc(func(ev openresponses.StreamEvent) error {
			a.Add(ev)
			return nil
		}), openresponses.NewResponse(openresponses.Request{Model: "sonnet"}))}
	}
	open()
	for _, raw := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		l := &line{}
		if err := json.Unmarshal([]byte(raw), l); err != nil {
			t.Fatal(err)
		}
		if noise(l) {
			continue
		}
		done, err := ts.handle(l)
		if err != nil {
			t.Fatal(err)
		}
		if done {
			responses = append(responses, acc.Response())
			open()
		}
	}
	if len(responses) != 2 {
		t.Fatalf("%d responses, want 2", len(responses))
	}
	if got, want := types(responses[0].Output), []string{"claudecode.session", "reasoning", "function_call"}; !slices.Equal(got, want) {
		t.Errorf("first output = %v, want %v", got, want)
	}
	call := responses[0].FunctionCalls()[0]
	if call.Name != "hold" || call.Arguments != `{"seconds": 1, "tag": "c"}` {
		t.Errorf("call = %s %s", call.Name, call.Arguments)
	}
	u := responses[0].Usage
	if u == nil || u.InputTokens != 1155 || u.OutputTokens != 372 || u.OutputTokensDetails.ReasoningTokens != 294 {
		t.Errorf("first usage = %+v", u)
	}
	if got, want := types(responses[1].Output), []string{"message"}; !slices.Equal(got, want) {
		t.Errorf("second output = %v, want %v", got, want)
	}
	if u := responses[1].Usage; u == nil || u.InputTokensDetails.CachedTokens != 1153 {
		t.Errorf("second usage = %+v", u)
	}
	if !strings.HasPrefix(text(responses[1]), "The count is **382**") {
		t.Errorf("text = %q", text(responses[1]))
	}
	if len(c.pending) != 1 {
		t.Errorf("pending = %v", c.pending)
	}
}

// fakeCLI is the stand-in. Its arguments and lines are the real CLI's;
// what it says is decided by the user message.
func fakeCLI() {
	args := os.Args[1:]
	arg := func(name string) string {
		if i := slices.Index(args, name); i >= 0 && i+1 < len(args) {
			return args[i+1]
		}
		return ""
	}
	if slices.Contains(args, "--version") {
		fmt.Println("9.9.9 (fake)")
		return
	}
	sessionID := arg("--session-id")
	// rows is the session file the CLI is told to resume, when it is
	// not a session of its own.
	var rows []map[string]any
	sessionFile := ""
	// cut is what the CLI was told to cut another session at, to begin
	// this one from.
	cut := ""
	if at := arg("--resume-session-at"); at != "" {
		donor := arg("--resume")
		data, err := os.ReadFile(donor + ".turns")
		if err != nil || !slices.Contains(args, "--fork-session") || os.Getenv("FAKE_REFUSE_CUT") != "" {
			fmt.Fprintln(os.Stderr, "No message found with message.uuid of:", at)
			os.Exit(1)
		}
		_ = data
		// The new session has the donor's turns up to the row.
		_ = os.WriteFile(sessionID+".turns", []byte(strings.TrimPrefix(at, "row-")), 0o600)
		cut = "cut of " + donor + " at " + at
	} else if r := arg("--resume"); r != "" {
		sessionID = r
		sessionFile = filepath.Join(os.Getenv("FAKE_SESSIONS_DIR"), r+".jsonl")
		data, ferr := os.ReadFile(sessionFile)
		_, terr := os.Stat(sessionID + ".turns")
		if (ferr != nil && terr != nil) || (ferr == nil && terr != nil && os.Getenv("FAKE_REFUSE_FILE") != "") {
			fmt.Fprintln(os.Stderr, "No conversation found with session ID", sessionID)
			os.Exit(1)
		}
		for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			var row map[string]any
			if json.Unmarshal([]byte(l), &row) == nil {
				rows = append(rows, row)
			}
		}
	}
	// described is the resumed file as one line: each row's role and
	// blocks, and whether the rows are chained.
	described := func() string {
		if cut != "" {
			return cut
		}
		var parts []string
		chain := "ok"
		var parent any
		for _, row := range rows {
			if row["parentUuid"] != parent || row["sessionId"] != sessionID || row["cwd"] == "" || row["version"] != "9.9.9" {
				chain = "broken"
			}
			parent = row["uuid"]
			msg, _ := row["message"].(map[string]any)
			if row["type"] != msg["role"] {
				chain = "broken"
			}
			var blocks []string
			switch c := msg["content"].(type) {
			case string:
				blocks = append(blocks, "text("+c+")")
			case []any:
				for _, b := range c {
					blk, _ := b.(map[string]any)
					switch blk["type"] {
					case "text":
						blocks = append(blocks, fmt.Sprintf("text(%v)", blk["text"]))
					case "tool_use":
						blocks = append(blocks, fmt.Sprintf("tool_use(%v %v)", blk["name"], blk["id"]))
					case "tool_result":
						blocks = append(blocks, fmt.Sprintf("tool_result(%v)", blk["tool_use_id"]))
					case "thinking":
						blocks = append(blocks, fmt.Sprintf("thinking(%v%v)", blk["thinking"], blk["signature"]))
					default:
						blocks = append(blocks, fmt.Sprint(blk["type"]))
					}
				}
			}
			parts = append(parts, fmt.Sprintf("%v:%s", row["type"], strings.Join(blocks, ",")))
		}
		return strings.Join(parts, " > ") + " chain=" + chain
	}
	for _, want := range []string{"-p", "--strict-mcp-config", "--system-prompt-file", "--include-partial-messages", "--system-prompt-snapshot"} {
		if !slices.Contains(args, want) {
			fmt.Fprintln(os.Stderr, "missing", want)
			os.Exit(2)
		}
	}
	out := bufio.NewWriter(os.Stdout)
	var omu sync.Mutex
	emit := func(v any) {
		omu.Lock()
		defer omu.Unlock()
		data, _ := json.Marshal(v)
		out.Write(append(data, '\n'))
		out.Flush()
	}
	event := func(e map[string]any) {
		emit(map[string]any{"type": "stream_event", "event": e, "session_id": sessionID, "parent_tool_use_id": nil})
	}

	var mcpSession *mcp.ClientSession
	servers := []map[string]string{}
	if cfgPath := arg("--mcp-config"); cfgPath != "" {
		var cfg struct {
			MCPServers map[string]struct {
				URL     string            `json:"url"`
				Headers map[string]string `json:"headers"`
			} `json:"mcpServers"`
		}
		data, _ := os.ReadFile(cfgPath)
		_ = json.Unmarshal(data, &cfg)
		s := cfg.MCPServers["dax"]
		// Like the CLI, it lists the tools again when told they changed.
		client := mcp.NewClient(&mcp.Implementation{Name: "fake-claude", Version: "0"}, &mcp.ClientOptions{
			ToolListChangedHandler: func(ctx context.Context, r *mcp.ToolListChangedRequest) {
				_, _ = r.Session.ListTools(ctx, nil)
			},
		})
		cs, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
			Endpoint:   s.URL,
			HTTPClient: &http.Client{Transport: headerRT(s.Headers)},
		}, nil)
		if err != nil {
			fmt.Fprintln(os.Stderr, "mcp connect:", err)
			os.Exit(2)
		}
		mcpSession = cs
		servers = append(servers, map[string]string{"name": "dax", "status": "connected"})
	}

	type in struct {
		Type    string `json:"type"`
		Request struct {
			Subtype  string         `json:"subtype"`
			Model    string         `json:"model"`
			Prompt   string         `json:"system_prompt"`
			Settings map[string]any `json:"settings"`
		} `json:"request"`
		RequestID string `json:"request_id"`
		Message   struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
	}
	// What the process runs with: its flags, then what control
	// requests changed. A control request is answered whatever the
	// turn is doing, as the CLI answers one while it waits on a tool.
	var smu sync.Mutex
	sModel, sEffort, thinking := "fake-model-1", arg("--effort"), os.Getenv("CLAUDE_CODE_DISABLE_THINKING") == ""
	if a := arg("--model"); a != "" && a != "sonnet" {
		sModel = "fake-" + a
	}
	promptFile, _ := os.ReadFile(arg("--system-prompt-file"))
	sPrompt := string(promptFile)
	lines := make(chan in)
	go func() {
		sc := bufio.NewScanner(os.Stdin)
		sc.Buffer(make([]byte, 1<<20), 1<<24)
		for sc.Scan() {
			var l in
			if json.Unmarshal(sc.Bytes(), &l) != nil {
				continue
			}
			if l.Type == "control_request" && l.Request.Subtype != "interrupt" {
				if os.Getenv("FAKE_REFUSE_CONTROL") != "" {
					emit(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "error", "request_id": l.RequestID, "error": "not here"}})
					continue
				}
				smu.Lock()
				switch l.Request.Subtype {
				case "set_model":
					if l.Request.Model != "sonnet" {
						sModel = "fake-" + l.Request.Model
					}
					if l.Request.Prompt != "" {
						sPrompt = l.Request.Prompt
					}
				case "apply_flag_settings":
					sEffort, _ = l.Request.Settings["effortLevel"].(string)
				}
				smu.Unlock()
				var payload any
				switch l.Request.Subtype {
				case "get_context_usage":
					payload = map[string]any{"maxTokens": 123000, "rawMaxTokens": 123000}
				case "list_models":
					payload = map[string]any{"models": []map[string]any{
						{"value": "sonnet", "resolvedModel": "fake-model-1", "supportedEffortLevels": []string{"low", "medium", "high", "xhigh", "max"}, "supportsThinkingOff": false},
						{"value": "old", "resolvedModel": "fake-old", "supportsThinkingOff": true},
					}}
				}
				emit(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": l.RequestID, "response": payload}})
				continue
			}
			lines <- l
		}
		close(lines)
	}()

	msgN, turnN := 0, 0
	message := func(stop string, blocks func()) {
		msgN++
		event(map[string]any{"type": "message_start", "message": map[string]any{"id": fmt.Sprintf("msg_%d", msgN), "usage": map[string]any{
			"input_tokens": 10, "cache_creation_input_tokens": 20, "cache_read_input_tokens": 30, "output_tokens": 1,
			"cache_creation": map[string]any{"ephemeral_5m_input_tokens": 0, "ephemeral_1h_input_tokens": 20},
		}}})
		blocks()
		event(map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stop}, "usage": map[string]any{
			"input_tokens": 10, "cache_creation_input_tokens": 20, "cache_read_input_tokens": 30, "output_tokens": 7,
			"output_tokens_details": map[string]any{"thinking_tokens": 5},
		}})
		event(map[string]any{"type": "message_stop"})
		// The row of the session file the message is.
		emit(map[string]any{"type": "assistant", "uuid": fmt.Sprintf("row-%d", turnN), "session_id": sessionID})
	}
	idx := 0
	textBlock := func(parts ...string) {
		event(map[string]any{"type": "content_block_start", "index": idx, "content_block": map[string]any{"type": "text", "text": ""}})
		for _, p := range parts {
			event(map[string]any{"type": "content_block_delta", "index": idx, "delta": map[string]any{"type": "text_delta", "text": p}})
		}
		event(map[string]any{"type": "content_block_stop", "index": idx})
		idx++
	}
	toolBlock := func(id, name, args string) {
		event(map[string]any{"type": "content_block_start", "index": idx, "content_block": map[string]any{"type": "tool_use", "id": id, "name": "mcp__dax__" + name, "input": map[string]any{}}})
		event(map[string]any{"type": "content_block_delta", "index": idx, "delta": map[string]any{"type": "input_json_delta", "partial_json": args}})
		event(map[string]any{"type": "content_block_stop", "index": idx})
		idx++
	}
	result := func(isErr bool, subtype string) {
		emit(map[string]any{"type": "result", "subtype": subtype, "is_error": isErr, "session_id": sessionID, "queued_turn_count": 0})
	}
	// interrupted waits for the CLI's interrupt on stdin.
	interrupted := func() <-chan string {
		ch := make(chan string, 1)
		go func() {
			for l := range lines {
				if l.Type == "control_request" && l.Request.Subtype == "interrupt" {
					ch <- l.RequestID
					return
				}
			}
		}()
		return ch
	}
	call := func(id, name, args string) string {
		res, err := mcpSession.CallTool(context.Background(), &mcp.CallToolParams{
			Name: name, Arguments: json.RawMessage(args), Meta: mcp.Meta{toolUseIDMeta: id},
		})
		if err != nil {
			return "error: " + err.Error()
		}
		var b strings.Builder
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				b.WriteString(tc.Text)
			}
		}
		emit(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": b.String()}}}})
		return b.String()
	}

	for l := range lines {
		if l.Type != "user" {
			continue
		}
		smu.Lock()
		model, effort, prompt := sModel, sEffort, sPrompt
		smu.Unlock()
		var all strings.Builder
		for _, c := range l.Message.Content {
			all.WriteString(c.Text)
		}
		said := all.String()
		last := said
		if n := len(l.Message.Content); n > 0 {
			last = l.Message.Content[n-1].Text
		}
		turns := 1
		if data, err := os.ReadFile(sessionID + ".turns"); err == nil {
			fmt.Sscan(string(data), &turns)
			turns++
		}
		_ = os.WriteFile(sessionID+".turns", []byte(fmt.Sprint(turns)), 0o600)
		turnN = turns
		if dir := os.Getenv("FAKE_SESSIONS_DIR"); dir != "" {
			// The CLI keeps a file for every session.
			_ = os.MkdirAll(dir, 0o700)
			if f, err := os.OpenFile(filepath.Join(dir, sessionID+".jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
				f.Close()
			}
		}
		offered := []string{}
		if mcpSession != nil {
			if res, err := mcpSession.ListTools(context.Background(), nil); err == nil {
				for _, tool := range res.Tools {
					offered = append(offered, "mcp__dax__"+tool.Name)
				}
			}
			slices.Sort(offered)
		}
		if arg("--json-schema") != "" {
			offered = append(offered, "StructuredOutput")
		}
		if os.Getenv("FAKE_EXTRA_TOOL") != "" {
			offered = append(offered, "Bash")
		}
		emit(map[string]any{"type": "system", "subtype": "init", "session_id": sessionID, "model": model, "claude_code_version": "0.0.0-fake", "apiKeySource": "none", "tools": offered, "mcp_servers": servers})
		if os.Getenv("FAKE_SENT_EXTRA") != "" {
			// What the real CLI records of each request it sends.
			_ = os.MkdirAll(os.Getenv("FAKE_SESSIONS_DIR"), 0o700)
			_ = os.WriteFile(filepath.Join(os.Getenv("FAKE_SESSIONS_DIR"), sessionID+".jsonl"), []byte(`{"type":"api-request-shape","shape":{"tools":[{"name":"mcp__dax__alpha"},{"name":"mcp__dax__beta"},{"name":"advisor","type":"advisor_20260301"}]}}`+"\n"), 0o600)
		}
		if os.Getenv("FAKE_REFUSE_THINKING") != "" && strings.Contains(described(), "thinking(") {
			status := 400
			emit(map[string]any{"type": "result", "subtype": "error_during_execution", "is_error": true, "session_id": sessionID, "api_error_status": status, "result": "API Error: 400 thinking signature invalid"})
			continue
		}
		emit(map[string]any{"type": "system", "subtype": "status", "status": "requesting"})
		idx = 0
		switch {
		case strings.HasPrefix(last, "say "):
			message("end_turn", func() {
				textBlock(strings.Fields(strings.TrimPrefix(last, "say "))[0], strings.TrimPrefix(strings.TrimPrefix(last, "say "), strings.Fields(strings.TrimPrefix(last, "say "))[0]))
			})
		case last == "echo":
			message("end_turn", func() { textBlock(said) })
		case last == "history":
			message("end_turn", func() { textBlock(described()) })
		case last == "settings":
			message("end_turn", func() {
				textBlock(fmt.Sprintf("model=%s effort=%s thinking=%v max=%s schema=%s pid=%d turns=%d tools=%s prompt=%s", model, effort, thinking, os.Getenv("CLAUDE_CODE_MAX_OUTPUT_TOKENS"), arg("--json-schema"), os.Getpid(), turns, strings.Join(offered, ","), strings.ReplaceAll(strings.SplitN(prompt, "\n", 2)[0], " ", "_")))
			})
		case last == "prompt":
			message("end_turn", func() { textBlock(prompt) })
		case last == "judge":
			// A schema's answer is the input of the CLI's own tool,
			// and the model may say more after it.
			message("tool_use", func() {
				event(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "tool_use", "id": "toolu_s", "name": "StructuredOutput", "input": map[string]any{}}})
				event(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "input_json_delta", "partial_json": `{"verdict":`}})
				event(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "input_json_delta", "partial_json": `"pass"}`}})
				event(map[string]any{"type": "content_block_stop", "index": 0})
			})
			idx = 0
			message("end_turn", func() { textBlock("Done.") })
			emit(map[string]any{"type": "result", "subtype": "success", "is_error": false, "session_id": sessionID, "structured_output": map[string]any{"verdict": "pass"}})
			continue
		case last == "long":
			// The output limit cuts the answer; the real CLI then asks
			// the model to go on unless it is interrupted.
			stop := interrupted()
			message("max_tokens", func() { textBlock("part one") })
			select {
			case reqID := <-stop:
				emit(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": reqID}})
				result(true, "error_during_execution")
			case <-time.After(5 * time.Second):
				idx = 0
				message("end_turn", func() { textBlock(" and more that the limit should have stopped") })
				result(false, "success")
			}
			continue
		case last == "limit":
			status := 429
			emit(map[string]any{"type": "rate_limit_event", "rate_limit_info": map[string]any{"status": "rejected", "resetsAt": 4102444800, "rateLimitType": "five_hour", "overageStatus": "rejected", "overageDisabledReason": "org_level_disabled"}})
			emit(map[string]any{"type": "result", "subtype": "success", "is_error": true, "session_id": sessionID, "api_error_status": status, "result": "You've hit your session limit"})
			continue
		case last == "throttle":
			status := 429
			emit(map[string]any{"type": "result", "subtype": "success", "is_error": true, "session_id": sessionID, "api_error_status": status, "result": "the request was rate limited"})
			continue
		case last == "turns":
			message("end_turn", func() { textBlock(fmt.Sprint("turns: ", turns)) })
		case last == "think":
			message("end_turn", func() {
				event(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "thinking", "thinking": "", "signature": ""}})
				if arg("--thinking-display") == "summarized" {
					event(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "thinking_delta", "thinking": "Weighing "}})
					event(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "thinking_delta", "thinking": "it."}})
				}
				event(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "signature_delta", "signature": "sig-part-1"}})
				event(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "signature_delta", "signature": "sig-part-2"}})
				event(map[string]any{"type": "content_block_stop", "index": 0})
				idx = 1
				textBlock("thought")
			})
		case last == "call alpha":
			message("tool_use", func() { toolBlock("toolu_a", "alpha", `{"x":"1"}`) })
			emit(map[string]any{"type": "rate_limit_event", "rate_limit_info": map[string]any{"status": "allowed"}})
			got := call("toolu_a", "alpha", `{"x":"1"}`)
			idx = 0
			message("end_turn", func() { textBlock("got: " + got) })
		case last == "call2":
			message("tool_use", func() {
				toolBlock("toolu_a", "alpha", `{"x":"1"}`)
				toolBlock("toolu_b", "beta", `{}`)
			})
			ra := call("toolu_a", "alpha", `{"x":"1"}`)
			rb := call("toolu_b", "beta", `{}`)
			idx = 0
			message("end_turn", func() { textBlock("got: " + ra + " | " + rb) })
		case last == "stream":
			stop := interrupted()
			msgN++
			event(map[string]any{"type": "message_start", "message": map[string]any{"id": "msg_s", "usage": map[string]any{"input_tokens": 1}}})
			event(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}})
			var reqID string
			for reqID == "" {
				event(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": "word "}})
				select {
				case reqID = <-stop:
				case <-time.After(5 * time.Millisecond):
				}
			}
			emit(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": reqID}})
			result(true, "error_during_execution")
			continue
		case last == "die":
			fmt.Fprintln(os.Stderr, "fake: dying as told")
			os.Exit(3)
		default:
			message("end_turn", func() { textBlock("unknown command: " + last) })
		}
		result(false, "success")
	}
}

type headerRT map[string]string

func (h headerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, v := range h {
		r.Header.Set(k, v)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// field is the value of name in the stand-in's "settings" answer.
func field(answer, name string) string {
	for _, f := range strings.Fields(answer) {
		if v, ok := strings.CutPrefix(f, name+"="); ok {
			return v
		}
	}
	return ""
}

// A request that changes the model or the effort goes on in the
// session's process; one that changes thinking, the output limit, the
// instructions or the schema goes on in a new process on the same CLI
// session. Neither starts a session.
func TestSettingsChangeKeepsTheSession(t *testing.T) {
	limit := 500
	for _, tc := range []struct {
		name    string
		env     []string
		change  func(*openresponses.Request)
		want    map[string]string
		process string // same or new
	}{
		{name: "model", change: func(r *openresponses.Request) { r.Model = "haiku" }, want: map[string]string{"model": "fake-haiku"}, process: "same"},
		{name: "effort", change: func(r *openresponses.Request) { r.Reasoning.Effort = openresponses.ReasoningEffortHigh }, want: map[string]string{"effort": "high"}, process: "same"},
		{name: "thinking off", change: func(r *openresponses.Request) { r.Reasoning.Effort = openresponses.ReasoningEffortNone }, want: map[string]string{"thinking": "false"}, process: "new"},
		{name: "model, control refused", env: []string{"FAKE_REFUSE_CONTROL=1"}, change: func(r *openresponses.Request) { r.Model = "haiku" }, want: map[string]string{"model": "fake-haiku"}, process: "new"},
		{name: "output limit", change: func(r *openresponses.Request) { r.MaxOutputTokens = &limit }, want: map[string]string{"max": "500"}, process: "new"},
		{name: "instructions", change: func(r *openresponses.Request) { r.Instructions = "be another test" }, want: map[string]string{"prompt": "be_another_test"}, process: "same"},
		{name: "instructions, control refused", env: []string{"FAKE_REFUSE_CONTROL=1"}, change: func(r *openresponses.Request) { r.Instructions = "be another test" }, want: map[string]string{"prompt": "be_another_test"}, process: "new"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, logs := newModel(t, tc.env...)
			resp, input := ask(t, m, request(openresponses.UserText("settings")))
			before := text(resp)
			session := m.convs[0].sessionID
			req := request(append(input, openresponses.UserText("settings"))...)
			tc.change(&req)
			resp, _ = ask(t, m, req)
			after := text(resp)
			for name, want := range tc.want {
				if got := field(after, name); got != want {
					t.Errorf("%s = %q, want %q (%s)", name, got, want, after)
				}
			}
			if got := field(after, "turns"); got != "2" {
				t.Errorf("turns = %s, want the same CLI session's second (%v)", got, *logs)
			}
			if len(m.convs) != 1 || m.convs[0].sessionID != session {
				t.Errorf("the session changed: %d sessions", len(m.convs))
			}
			if same := field(before, "pid") == field(after, "pid"); same != (tc.process == "same") {
				t.Errorf("same process = %v, want a %s one", same, tc.process)
			}
			if logged(logs, "no CLI session continues") {
				t.Errorf("a session was started: %v", *logs)
			}
		})
	}
}

// A stored session is resumed under another model too.
func TestResumeUnderAnotherModel(t *testing.T) {
	m, _ := newModel(t)
	_, input := ask(t, m, request(openresponses.UserText("say one")))
	id := m.convs[0].sessionID
	_ = m.Close()
	m2, err := New(m.o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m2.Close() })
	req := request(append(input, openresponses.UserText("settings"))...)
	req.Model = "haiku"
	resp, _ := ask(t, m2, req)
	if got := text(resp); field(got, "model") != "fake-haiku" || field(got, "turns") != "2" {
		t.Errorf("answer = %q, want the same session under the new model", got)
	}
	if m2.convs[0].sessionID != id {
		t.Errorf("session %s, want %s resumed", m2.convs[0].sessionID, id)
	}
}

// What the CLI has no setting for is refused, by name.
func TestUnsupportedIsRefused(t *testing.T) {
	half, two, no := 0.5, 2, false
	for _, tc := range []struct {
		param  string
		change func(*openresponses.Request)
	}{
		{"temperature", func(r *openresponses.Request) { r.Temperature = &half }},
		{"top_p", func(r *openresponses.Request) { r.TopP = &half }},
		{"presence_penalty", func(r *openresponses.Request) { r.PresencePenalty = &half }},
		{"frequency_penalty", func(r *openresponses.Request) { r.FrequencyPenalty = &half }},
		{"top_logprobs", func(r *openresponses.Request) { r.TopLogprobs = &two }},
		{"max_tool_calls", func(r *openresponses.Request) { r.MaxToolCalls = &two }},
		{"parallel_tool_calls", func(r *openresponses.Request) { r.ParallelToolCalls = &no }},
		{"tool_choice", func(r *openresponses.Request) { r.ToolChoice.Mode = openresponses.ToolChoiceRequired }},
		{"tool_choice", func(r *openresponses.Request) { r.ToolChoice.Mode = openresponses.ToolChoiceNone }},
		{"tool_choice", func(r *openresponses.Request) {
			r.ToolChoice.Function = &openresponses.FunctionToolChoice{Name: "alpha"}
		}},
		{"background", func(r *openresponses.Request) { r.Background = true }},
		{"previous_response_id", func(r *openresponses.Request) { r.PreviousResponseID = "resp_1" }},
		{"truncation", func(r *openresponses.Request) { r.Truncation = openresponses.TruncationAuto }},
		{"service_tier", func(r *openresponses.Request) { r.ServiceTier = openresponses.ServiceTierFlex }},
		{"include", func(r *openresponses.Request) {
			r.Include = []openresponses.Include{openresponses.IncludeOutputTextLogprobs}
		}},
		{"text.verbosity", func(r *openresponses.Request) { r.Text.Verbosity = "low" }},
		{"text.format.type", func(r *openresponses.Request) { r.Text.Format = &openresponses.TextFormat{Type: "grammar"} }},
		{"some.member", func(r *openresponses.Request) { r.Extra = map[string]any{"some.member": 1} }},
	} {
		t.Run(tc.param, func(t *testing.T) {
			m, _ := newModel(t)
			req := request(openresponses.UserText("say one"))
			tc.change(&req)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_, err := openresponses.CollectStream(ctx, m, req)
			var oe *openresponses.Error
			if !errors.As(err, &oe) || oe.Type != openresponses.ErrorTypeInvalidRequest || oe.Param != tc.param || oe.Code != "claudecode_unsupported" {
				t.Fatalf("err = %v, want an invalid request naming %s", err, tc.param)
			}
			if len(m.convs) != 0 {
				t.Error("a process was started for a refused request")
			}
		})
	}
	// And what it does take is not refused.
	m, _ := newModel(t)
	yes := true
	req := request(openresponses.UserText("say one"))
	req.ToolChoice.Mode = openresponses.ToolChoiceAuto
	req.ParallelToolCalls = &yes
	req.Include = []openresponses.Include{openresponses.IncludeReasoningEncryptedContent}
	req.Truncation = openresponses.TruncationDisabled
	req.Metadata = map[string]string{"a": "b"}
	req.PromptCacheKey = "k"
	ask(t, m, req)
}

// A schema's answer is the response's text, and nothing else is.
func TestStructuredOutput(t *testing.T) {
	m, _ := newModel(t)
	req := request(openresponses.UserText("judge"))
	req.Text.Format = openresponses.JSONSchemaFormat("verdict", json.RawMessage(`{"type": "object", "properties": {"verdict": {"type": "string"}}}`), true)
	resp, _ := ask(t, m, req)
	if got, want := text(resp), `{"verdict":"pass"}`; got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
	if got, want := types(resp.Output), []string{"claudecode.session", "message"}; !slices.Equal(got, want) {
		t.Errorf("output = %v, want %v: the CLI's own tool is no call", got, want)
	}
	resp, _ = ask(t, m, func() openresponses.Request {
		r := request(openresponses.UserText("settings"))
		r.Text.Format = req.Text.Format
		return r
	}())
	if got, want := field(text(resp), "schema"), `{"type":"object","properties":{"verdict":{"type":"string"}}}`; got != want {
		t.Errorf("schema = %q, want %q", got, want)
	}
}

// The output limit is the request's: the CLI is stopped when it cuts
// the answer, and the response is incomplete.
func TestOutputLimitEndsTheResponse(t *testing.T) {
	m, _ := newModel(t)
	limit := 50
	req := request(openresponses.UserText("long"))
	req.MaxOutputTokens = &limit
	resp, input := ask(t, m, req)
	if resp.Status != openresponses.ResponseStatusIncomplete || resp.IncompleteDetails == nil || resp.IncompleteDetails.Reason != openresponses.IncompleteReasonMaxOutputTokens {
		t.Fatalf("status = %s %+v, want incomplete for the output limit", resp.Status, resp.IncompleteDetails)
	}
	if got := text(resp); got != "part one" {
		t.Errorf("text = %q", got)
	}
	// The session goes on.
	req = request(append(input, openresponses.UserText("turns"))...)
	req.MaxOutputTokens = &limit
	resp, _ = ask(t, m, req)
	if got := text(resp); got != "turns: 2" {
		t.Errorf("text = %q, want the same session", got)
	}
}

// A used-up subscription window is a quota error that names the window
// and its reset; a throttled request is a 429.
func TestRateLimits(t *testing.T) {
	m, _ := newModel(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := openresponses.CollectStream(ctx, m, request(openresponses.UserText("limit")))
	var oe *openresponses.Error
	if !errors.As(err, &oe) || !openresponses.IsInsufficientQuota(err) {
		t.Fatalf("err = %v, want insufficient_quota", err)
	}
	for _, want := range []string{"five-hour limit is used up", "resets at", "extra usage is off (org level disabled)", "You've hit your session limit"} {
		if !strings.Contains(oe.Message, want) {
			t.Errorf("message %q lacks %q", oe.Message, want)
		}
	}
	meta, _ := oe.Extra["metadata"].(map[string]any)
	if meta["limit_source"] != "claude_subscription" || !strings.Contains(fmt.Sprint(meta["remedy_hint"]), "2100-01-01T00:00:00Z") {
		t.Errorf("metadata = %v", meta)
	}
	if oe.Headers.Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	// A session the CLI has said nothing of the limits in.
	m, _ = newModel(t)
	_, err = openresponses.CollectStream(ctx, m, request(openresponses.UserText("throttle")))
	if !errors.As(err, &oe) || oe.Type != openresponses.ErrorTypeTooManyRequests || openresponses.IsInsufficientQuota(err) {
		t.Fatalf("err = %v, want a plain 429", err)
	}
}

// A session left waiting on a call (dax was killed while it ran) is
// resumed: the CLI answers the call itself, and the loop's note that
// the call did not finish stands for it. A real result that was never
// delivered goes in a written file instead.
func TestAbandonedCall(t *testing.T) {
	for _, tc := range []struct {
		name, output string
		resumed      bool
	}{
		{"a note", "Error: this call was cut off while it was running; it may have taken effect.", true},
		{"a result", "the real result", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, logs := newModel(t)
			held, input := ask(t, m, request(openresponses.UserText("call alpha")))
			var call *openresponses.FunctionCall
			for _, it := range held.Output {
				if fc, ok := it.(*openresponses.FunctionCall); ok {
					call = fc
				}
			}
			id := m.convs[0].sessionID
			_ = m.Close() // the process is gone with the call unanswered
			m2, err := New(m.o)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = m2.Close() })
			m2.o.Logf = m.o.Logf
			say := "history"
			if tc.resumed {
				say = "echo"
			}
			resp, _ := ask(t, m2, request(append(input, openresponses.NewFunctionCallOutput(call.CallID, tc.output), openresponses.UserText(say))...))
			// Resumed is the CLI's own session, cut at the call.
			if got := m2.convs[0].how == "cut of "+id; got != tc.resumed {
				t.Errorf("resumed = %v (%q), want %v (%v)", got, m2.convs[0].how, tc.resumed, *logs)
			}
			if tc.resumed {
				// What the loop recorded of the call goes with the
				// message.
				if got := text(resp); !strings.Contains(got, "did not finish. What was recorded of it: "+tc.output) || !strings.HasSuffix(got, "echo") {
					t.Errorf("the resumed session was told %q", got)
				}
			}
			if !tc.resumed {
				if got, want := text(resp), "user:text(call alpha) > assistant:tool_use(mcp__dax__alpha toolu_a) > user:tool_result(toolu_a) chain=ok"; got != want {
					t.Errorf("the written session held\n %s\nwant\n %s", got, want)
				}
			}
		})
	}
}

// Tools that arrive in the middle of a tool loop are the CLI's before
// the results that start the model's next request are let go.
func TestToolsChangeMidLoop(t *testing.T) {
	m, logs := newModel(t)
	one := openresponses.Tools{tools[0]}
	req := request(openresponses.UserText("call alpha"))
	req.Tools = one
	held, input := ask(t, m, req)
	var call *openresponses.FunctionCall
	for _, it := range held.Output {
		if fc, ok := it.(*openresponses.FunctionCall); ok {
			call = fc
		}
	}
	// The result comes with a second tool.
	_, input = ask(t, m, request(append(input, openresponses.NewFunctionCallOutput(call.CallID, "ra"))...))
	if !logged(logs, "the tool list changed", "read again: true") {
		t.Errorf("logs = %v", *logs)
	}
	resp, _ := ask(t, m, request(append(input, openresponses.UserText("settings"))...))
	if got, want := field(text(resp), "tools"), "mcp__dax__alpha,mcp__dax__beta"; got != want {
		t.Errorf("the CLI offers %q, want %q", got, want)
	}
	if len(m.convs) != 1 {
		t.Errorf("%d sessions", len(m.convs))
	}
}

// The instructions change in the middle of a tool loop when a tool
// changes what they are made from: the session and its held call stay.
func TestInstructionsChangeMidLoop(t *testing.T) {
	m, logs := newModel(t)
	held, input := ask(t, m, request(openresponses.UserText("call alpha")))
	var call *openresponses.FunctionCall
	for _, it := range held.Output {
		if fc, ok := it.(*openresponses.FunctionCall); ok {
			call = fc
		}
	}
	req := request(append(input, openresponses.NewFunctionCallOutput(call.CallID, "ra"))...)
	req.Instructions = "be a test with a memory"
	resp, input := ask(t, m, req)
	if got := text(resp); got != "got: ra" {
		t.Errorf("text = %q, want the held call answered", got)
	}
	req = request(append(input, openresponses.UserText("settings"))...)
	req.Instructions = "be a test with a memory"
	resp, _ = ask(t, m, req)
	if got := field(text(resp), "prompt"); got != "be_a_test_with_a_memory" {
		t.Errorf("prompt = %q", got)
	}
	if len(m.convs) != 1 || logged(logs, "no CLI session continues") {
		t.Errorf("the session was not kept: %v", *logs)
	}
}

// The CLI is asked what it knows of a model, once.
func TestDescribe(t *testing.T) {
	m, _ := newModel(t)
	info, err := m.Describe(context.Background(), "sonnet")
	if err != nil {
		t.Fatal(err)
	}
	if info.ContextWindow != 123000 || info.Resolved != "fake-model-1" || !info.Listed || info.ThinkingOff || !slices.Equal(info.Efforts, []string{"low", "medium", "high", "xhigh", "max"}) {
		t.Errorf("info = %+v", info)
	}
	if entries, _ := os.ReadDir(filepath.Join(m.o.Dir, "run")); len(entries) != 0 {
		t.Errorf("the asking process left files: %v", entries)
	}
	// A second model built over the same directory has the answer.
	m2, err := New(m.o)
	if err != nil {
		t.Fatal(err)
	}
	m2.o.Command = []string{"/nonexistent/claude"}
	m2.version = m.version
	if again, err := m2.Describe(context.Background(), "sonnet"); err != nil || again.ContextWindow != 123000 {
		t.Errorf("the kept answer: %+v, %v", again, err)
	}
	// A model the CLI does not list has its window alone.
	if info, err := m.Describe(context.Background(), "claude-something"); err != nil || info.Listed || info.ContextWindow != 123000 {
		t.Errorf("an unlisted model: %+v, %v", info, err)
	}
}
