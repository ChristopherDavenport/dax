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

func newModel(t *testing.T) (*Model, *[]string) {
	t.Helper()
	var mu sync.Mutex
	logs := &[]string{}
	m, err := New(Options{
		Command: []string{os.Args[0]},
		Dir:     t.TempDir(),
		Environ: func() []string { return append(os.Environ(), fakeEnv+"=1") },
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

// A request whose history the session never saw starts a new session
// that is given the history as text.
func TestMismatchRestartsWithHistoryAsText(t *testing.T) {
	m, logs := newModel(t)
	_, input := ask(t, m, request(openresponses.UserText("say one")))
	first := m.convs[0].sessionID
	// The same dax session, another history: an edit, a compaction.
	edited := openresponses.Items{openresponses.UserText("an earlier question"), openresponses.AssistantText("an earlier answer"), openresponses.UserText("echo")}
	resp, _ := ask(t, m, request(edited...))
	got := text(resp)
	for _, want := range []string{"<earlier-conversation>", "an earlier question", "an earlier answer", "echo"} {
		if !strings.Contains(got, want) {
			t.Errorf("the new session's first message lacks %q:\n%s", want, got)
		}
	}
	if !slices.ContainsFunc(*logs, func(l string) bool { return strings.Contains(l, "as text") }) {
		t.Errorf("no log of the restart: %v", *logs)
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
	want := []string{"PATH=/bin", "HOME=/h", "MCP_TOOL_TIMEOUT=86400000", "ENABLE_TOOL_SEARCH=false", "CLAUDE_CODE_DISABLE_ADVISOR_TOOL=1"}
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
	c := &conv{pending: map[string]bool{}, bridge: b, model: "sonnet"}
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
	sessionID := arg("--session-id")
	if r := arg("--resume"); r != "" {
		sessionID = r
		if _, err := os.Stat(sessionID + ".turns"); err != nil {
			fmt.Fprintln(os.Stderr, "No conversation found with session ID", sessionID)
			os.Exit(1)
		}
	}
	for _, want := range []string{"-p", "--strict-mcp-config", "--system-prompt-file", "--include-partial-messages"} {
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
		client := mcp.NewClient(&mcp.Implementation{Name: "fake-claude", Version: "0"}, nil)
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
			Subtype string `json:"subtype"`
		} `json:"request"`
		RequestID string `json:"request_id"`
		Message   struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
	}
	lines := make(chan in)
	go func() {
		sc := bufio.NewScanner(os.Stdin)
		sc.Buffer(make([]byte, 1<<20), 1<<24)
		for sc.Scan() {
			var l in
			if json.Unmarshal(sc.Bytes(), &l) == nil {
				lines <- l
			}
		}
		close(lines)
	}()

	msgN := 0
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
		emit(map[string]any{"type": "system", "subtype": "init", "session_id": sessionID, "model": "fake-model-1", "claude_code_version": "0.0.0-fake", "apiKeySource": "none", "tools": []string{"mcp__dax__alpha", "mcp__dax__beta"}, "mcp_servers": servers})
		emit(map[string]any{"type": "system", "subtype": "status", "status": "requesting"})
		idx = 0
		switch {
		case strings.HasPrefix(last, "say "):
			message("end_turn", func() {
				textBlock(strings.Fields(strings.TrimPrefix(last, "say "))[0], strings.TrimPrefix(strings.TrimPrefix(last, "say "), strings.Fields(strings.TrimPrefix(last, "say "))[0]))
			})
		case last == "echo":
			message("end_turn", func() { textBlock(said) })
		case last == "turns":
			message("end_turn", func() { textBlock(fmt.Sprint("turns: ", turns)) })
		case last == "think":
			message("end_turn", func() {
				event(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "thinking", "thinking": "", "signature": ""}})
				event(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "thinking_delta", "thinking": "", "estimated_tokens": 50}})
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
