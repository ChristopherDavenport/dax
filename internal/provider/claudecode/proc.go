package claudecode

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// line is one line of the CLI's stream-json output, with the members
// this package reads. The format is Claude Code's own, documented
// through the Agent SDK's message types; unknown members are ignored.
type line struct {
	Type            string          `json:"type"`
	Subtype         string          `json:"subtype"`
	ParentToolUseID *string         `json:"parent_tool_use_id"`
	Event           *streamEvent    `json:"event"`
	SessionID       string          `json:"session_id"`
	UUID            string          `json:"uuid"`
	Model           string          `json:"model"`
	Version         string          `json:"claude_code_version"`
	APIKeySource    string          `json:"apiKeySource"`
	Tools           []string        `json:"tools"`
	MCPServers      []mcpStatus     `json:"mcp_servers"`
	MemoryPaths     json.RawMessage `json:"memory_paths"`
	IsError         bool            `json:"is_error"`
	Result          string          `json:"result"`
	APIErrorStatus  *int            `json:"api_error_status"`
	TerminalReason  string          `json:"terminal_reason"`
	QueuedTurns     int             `json:"queued_turn_count"`
	ModelUsage      map[string]struct {
		ContextWindow   int64 `json:"contextWindow"`
		MaxOutputTokens int64 `json:"maxOutputTokens"`
	} `json:"modelUsage"`
	APIError   string          `json:"api_error"`
	Structured json.RawMessage `json:"structured_output"`
	RateLimit  json.RawMessage `json:"rate_limit_info"`
	Compact    json.RawMessage `json:"compact_metadata"`
	Response   json.RawMessage `json:"response"`

	raw []byte
}

type mcpStatus struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

// streamEvent is a Messages API streaming event, which the CLI passes
// through under --include-partial-messages.
type streamEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message *struct {
		ID    string `json:"id"`
		Usage *usage `json:"usage"`
	} `json:"message"`
	ContentBlock *struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
		Text string `json:"text"`
	} `json:"content_block"`
	Delta *struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		PartialJSON string `json:"partial_json"`
		Thinking    string `json:"thinking"`
		Signature   string `json:"signature"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Usage *usage `json:"usage"`
}

// usage is the Messages API's token counts.
type usage struct {
	InputTokens         int `json:"input_tokens"`
	CacheCreationTokens int `json:"cache_creation_input_tokens"`
	CacheReadTokens     int `json:"cache_read_input_tokens"`
	OutputTokens        int `json:"output_tokens"`
	OutputDetails       *struct {
		ThinkingTokens int `json:"thinking_tokens"`
	} `json:"output_tokens_details"`
	CacheCreation *struct {
		Ephemeral5m int `json:"ephemeral_5m_input_tokens"`
		Ephemeral1h int `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
}

// proc is one running CLI.
type proc struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	lines chan *line
	// done is closed when the CLI's output ends; err is then why.
	done chan struct{}
	err  error
	// row is the uuid of the model's last message in the CLI's session
	// file, which the assistant lines carry.
	row atomic.Value

	wmu    sync.Mutex
	stderr *tail
	dir    string
}

// start runs the CLI in the provider's empty working directory, with
// the system prompt and the MCP config in files of the process's own:
// the prompt can be longer than one argument may be, and the config
// holds the bridge's token.
func start(o Options, id string, args []string, prompt string, mcpConfig []byte, env []string) (_ *proc, err error) {
	dir := filepath.Join(o.Dir, "run", id)
	defer func() {
		if err != nil {
			// A process that did not start leaves nothing.
			_ = os.RemoveAll(dir)
		}
	}()
	work := filepath.Join(o.Dir, "cwd")
	for _, d := range []string{dir, work} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	argv := append([]string{}, o.Command[1:]...)
	argv = append(argv,
		"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--include-partial-messages", "--tools", "", "--disable-slash-commands", "--setting-sources", "",
		"--strict-mcp-config",
	)
	// Whose files these are, so that the next start can remove them if
	// this process ends without closing (prune).
	if err := os.WriteFile(filepath.Join(dir, "pid"), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		return nil, err
	}
	promptFile := filepath.Join(dir, "system-prompt.txt")
	if err := os.WriteFile(promptFile, []byte(systemPrompt(o, prompt)), 0o600); err != nil {
		return nil, err
	}
	argv = append(argv, "--system-prompt-file", promptFile)
	if mcpConfig != nil {
		cfg := filepath.Join(dir, "mcp.json")
		if err := os.WriteFile(cfg, mcpConfig, 0o600); err != nil {
			return nil, err
		}
		argv = append(argv, "--mcp-config", cfg, "--allowedTools", "mcp__"+serverName)
	}
	argv = append(argv, args...)
	cmd := exec.Command(o.Command[0], argv...)
	cmd.Dir = work
	cmd.Env = append(childEnv(o), env...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	p := &proc{cmd: cmd, stdin: stdin, lines: make(chan *line, 4096), done: make(chan struct{}), stderr: &tail{max: 4096}, dir: dir}
	cmd.Stderr = p.stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("claudecode: start %s: %w", o.Command[0], err)
	}
	go p.read(stdout)
	return p, nil
}

// systemPrompt is a request's instructions as the CLI is given them.
// The CLI adds an environment block of its own to the conversation,
// which names the provider's private directory as the working
// directory; the instructions say what that block is.
func systemPrompt(o Options, instructions string) string {
	if instructions == "" {
		return ""
	}
	return instructions + "\n\nA later \"# Environment\" block that names " + filepath.Join(o.Dir, "cwd") + " as the working directory describes the process that relays this conversation, not your session: your tools act where the instructions above and the tools themselves say."
}

// childEnv is the CLI's environment: this process's, less every
// variable that would move it off the user's own login (an API key, a
// base URL, the settings of a Claude Code session dax itself runs in)
// and less the session's other credentials.
func childEnv(o Options) []string {
	environ := os.Environ
	if o.Environ != nil {
		environ = o.Environ
	}
	drop := map[string]bool{}
	for _, name := range o.Scrub {
		drop[name] = true
	}
	var env []string
	for _, kv := range environ() {
		name, _, _ := strings.Cut(kv, "=")
		if drop[name] || strings.HasPrefix(name, "CLAUDE") || strings.HasPrefix(name, "ANTHROPIC_") {
			continue
		}
		env = append(env, kv)
	}
	// A held call waits for the user's approval and the tool's run, so
	// the CLI's own limit on a tool call must not be the shorter.
	env = append(env, "MCP_TOOL_TIMEOUT=86400000")
	// The model is to have the session's tools and no other. With no
	// built-in tools the CLI still adds two entries to each request: a
	// placeholder that keeps its deferred tool loading on, and the
	// advisor, a tool the provider runs. These take them out.
	env = append(env, "ENABLE_TOOL_SEARCH=false", "CLAUDE_CODE_DISABLE_ADVISOR_TOOL=1")
	// Compaction is the loop's: it folds the transcript it records, and
	// a fold of the CLI's own would leave the model a context the
	// record does not show.
	return append(env, "DISABLE_AUTO_COMPACT=1")
}

// noise is the output a response is never made from, dropped as it is
// read so that a call held for hours cannot fill the queue.
func noise(l *line) bool {
	switch l.Type {
	case "tool_progress", "assistant", "keep_alive":
		// assistant lines repeat what the stream events carried.
		return true
	case "system":
		return l.Subtype == "status" || l.Subtype == "thinking_tokens"
	}
	return false
}

func (p *proc) read(r io.Reader) {
	br := bufio.NewReaderSize(r, 1<<16)
	for {
		raw, err := br.ReadBytes('\n')
		if len(bytes.TrimSpace(raw)) > 0 {
			l := &line{}
			if json.Unmarshal(raw, l) != nil {
				l = nil
			} else if l.Type == "assistant" && l.UUID != "" && (l.ParentToolUseID == nil || *l.ParentToolUseID == "") {
				p.row.Store(l.UUID)
			}
			if l != nil && !noise(l) {
				l.raw = raw
				p.lines <- l
			}
		}
		if err != nil {
			break
		}
	}
	werr := p.cmd.Wait()
	msg := strings.TrimSpace(p.stderr.String())
	switch {
	case msg != "":
		p.err = fmt.Errorf("the claude CLI exited: %s", msg)
	case werr != nil:
		p.err = fmt.Errorf("the claude CLI exited: %w", werr)
	default:
		p.err = fmt.Errorf("the claude CLI exited")
	}
	close(p.done)
}

// write sends one line on the CLI's standard input.
func (p *proc) write(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	p.wmu.Lock()
	defer p.wmu.Unlock()
	_, err = p.stdin.Write(append(data, '\n'))
	return err
}

// say sends a user message.
func (p *proc) say(blocks []map[string]any) error {
	return p.write(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": blocks}})
}

// interrupt asks the CLI to stop the turn it is in. It answers with a
// control_response and ends the turn with a result.
func (p *proc) interrupt() error {
	return p.write(map[string]any{"type": "control_request", "request_id": "int-" + newUUID()[:8], "request": map[string]any{"subtype": "interrupt"}})
}

// stop ends the CLI: closing its input ends it cleanly, and it is
// killed if that takes too long.
func (p *proc) stop() {
	_ = p.stdin.Close()
	select {
	case <-p.done:
	case <-time.After(3 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.done
	}
}

// tail keeps the last max bytes written to it.
type tail struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, b...)
	if len(t.buf) > t.max {
		t.buf = t.buf[len(t.buf)-t.max:]
	}
	return len(b), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

// newUUID is a random version 4 UUID, the form --session-id takes.
func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
