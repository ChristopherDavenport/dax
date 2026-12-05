package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ChristopherDavenport/openresponses"
)

// settings is what a request asks of the CLI beside its input and its
// tools. A session keeps its history across a change of any of them:
// the model, the instructions and the effort are changed in the
// running process with a control request; the rest is fixed when a process
// starts (thinking among it), so the process is started again on the
// same CLI session
// (--resume), which keeps the provider's cache of the conversation
// where the change itself does not end it.
type settings struct {
	model  string
	effort string // the CLI's --effort; empty leaves its default
	// thinking is false for a request that asks for no reasoning.
	thinking bool
	// maxOutput is max_output_tokens; zero leaves the CLI's own.
	maxOutput int
	instr     string // the instructions' hash
	// schema is the JSON schema the answer must match (text.format);
	// empty for plain text.
	schema string
	// bridge says the request has tools, so the process needs the
	// bridge's MCP server in its config.
	bridge bool
}

// restarts reports whether going from s to next needs a new process.
func (s settings) restarts(next settings) bool {
	return s.maxOutput != next.maxOutput || s.schema != next.schema || s.thinking != next.thinking || (next.bridge && !s.bridge)
}

// structuredTool is the tool the CLI gives the model to answer a JSON
// schema with; its input is the answer.
const structuredTool = "StructuredOutput"

// settingsOf reads req's settings, and refuses a request that asks for
// what the CLI has no way to do: nothing a request says is dropped
// without a word.
func settingsOf(req openresponses.Request) (settings, error) {
	s := settings{model: req.Model, effort: effortFlag(req.Reasoning), instr: hash(req.Instructions), bridge: len(req.Tools) > 0}
	s.thinking = req.Reasoning.Effort != openresponses.ReasoningEffortNone
	if !s.thinking {
		s.effort = ""
	}
	refuse := func(param, why string) (settings, error) {
		return s, openresponses.InvalidRequest("claudecode_unsupported", "claudecode: "+param+" "+why+": the claude CLI makes the request and has no setting for it", param)
	}
	if req.MaxOutputTokens != nil {
		if *req.MaxOutputTokens <= 0 {
			return refuse("max_output_tokens", "must be positive")
		}
		s.maxOutput = *req.MaxOutputTokens
	}
	if f := req.Text.Format; f != nil {
		switch f.Type {
		case "", "text":
		case "json_schema":
			if len(bytes.TrimSpace(f.Schema)) == 0 {
				return refuse("text.format.schema", "is empty")
			}
			var compact bytes.Buffer
			if err := json.Compact(&compact, f.Schema); err != nil {
				return refuse("text.format.schema", "is not JSON")
			}
			s.schema = compact.String()
		case "json_object":
			s.schema = `{"type":"object"}`
		default:
			return refuse("text.format.type", fmt.Sprintf("%q is not supported", f.Type))
		}
	}
	if req.Text.Verbosity != "" {
		return refuse("text.verbosity", "is not supported")
	}
	switch {
	case req.ToolChoice.Function != nil, req.ToolChoice.Allowed != nil:
		return refuse("tool_choice", "cannot name tools")
	case req.ToolChoice.Mode != "" && req.ToolChoice.Mode != openresponses.ToolChoiceAuto:
		return refuse("tool_choice", fmt.Sprintf("%q is not supported, only auto", req.ToolChoice.Mode))
	}
	for _, t := range req.Tools {
		if _, ok := t.(*openresponses.FunctionTool); !ok {
			return refuse("tools", fmt.Sprintf("of type %q are not supported, only function tools", t.ToolType()))
		}
	}
	switch {
	case req.Temperature != nil:
		return refuse("temperature", "is not supported")
	case req.TopP != nil:
		return refuse("top_p", "is not supported")
	case req.PresencePenalty != nil:
		return refuse("presence_penalty", "is not supported")
	case req.FrequencyPenalty != nil:
		return refuse("frequency_penalty", "is not supported")
	case req.TopLogprobs != nil:
		return refuse("top_logprobs", "is not supported")
	case req.MaxToolCalls != nil:
		return refuse("max_tool_calls", "is not supported")
	case req.ParallelToolCalls != nil && !*req.ParallelToolCalls:
		return refuse("parallel_tool_calls", "cannot be turned off")
	case req.Background:
		return refuse("background", "is not supported")
	case req.PreviousResponseID != "":
		return refuse("previous_response_id", "is not supported; send the conversation as input")
	case req.Truncation != "" && req.Truncation != openresponses.TruncationDisabled:
		return refuse("truncation", fmt.Sprintf("%q is not supported", req.Truncation))
	case req.ServiceTier != "" && req.ServiceTier != openresponses.ServiceTierAuto && req.ServiceTier != openresponses.ServiceTierDefault:
		return refuse("service_tier", fmt.Sprintf("%q is not supported", req.ServiceTier))
	}
	for _, inc := range req.Include {
		if inc != openresponses.IncludeReasoningEncryptedContent {
			return refuse("include", fmt.Sprintf("%q is not supported", inc))
		}
	}
	for k := range req.Extra {
		return refuse(k, "is not a member this provider knows")
	}
	return s, nil
}

// control sends a control request and waits for its answer. It is for
// a process that is not streaming a response: between turns, or held
// on the tools' results, when the CLI writes nothing else that matters.
func (p *proc) control(ctx context.Context, request map[string]any) error {
	_, err := p.ask(ctx, request)
	return err
}

// ask is control, with the answer's payload.
func (p *proc) ask(ctx context.Context, request map[string]any) (json.RawMessage, error) {
	id := newUUID()
	if err := p.write(map[string]any{"type": "control_request", "request_id": id, "request": request}); err != nil {
		return nil, err
	}
	timeout := time.After(20 * time.Second)
	for {
		select {
		case l := <-p.lines:
			if l.Type != "control_response" {
				continue
			}
			var r struct {
				Response struct {
					Subtype   string          `json:"subtype"`
					RequestID string          `json:"request_id"`
					Error     string          `json:"error"`
					Response  json.RawMessage `json:"response"`
				} `json:"response"`
			}
			if json.Unmarshal(l.raw, &r) != nil || r.Response.RequestID != id {
				continue
			}
			if r.Response.Subtype != "success" {
				return nil, fmt.Errorf("the claude CLI refused %v: %s", request["subtype"], r.Response.Error)
			}
			return r.Response.Response, nil
		case <-p.done:
			return nil, p.err
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timeout:
			return nil, fmt.Errorf("the claude CLI did not answer %v", request["subtype"])
		}
	}
}

// adopt makes c's process run with next: by control requests where the
// CLI takes them, and reports whether the process must be started
// again instead.
//
// The instructions change in the middle of a tool loop when a tool
// changes what they are made from (a memory the model saved), so they
// too are a control request: the process may be held on calls, and
// starting it again would lose them.
func (c *conv) adopt(ctx context.Context, next settings, prompt string) (restart bool, err error) {
	if c.set.restarts(next) {
		return true, nil
	}
	if c.set.model != next.model || c.set.instr != next.instr {
		request := map[string]any{"subtype": "set_model", "model": next.model}
		if c.set.instr != next.instr {
			if prompt == "" {
				return true, nil // the CLI takes no empty prompt this way
			}
			request["system_prompt"] = prompt
		}
		if err := c.p.control(ctx, request); err != nil {
			return true, nil
		}
		c.set.model, c.model = next.model, next.model
		c.set.instr, c.instr = next.instr, next.instr
	}
	if c.set.effort != next.effort && next.effort != "" {
		if err := c.p.control(ctx, map[string]any{"subtype": "apply_flag_settings", "settings": map[string]any{"effortLevel": next.effort}}); err != nil {
			return true, nil
		}
		c.set.effort, c.effort = next.effort, next.effort
	}
	return false, nil
}

// flags is s as the CLI's arguments and environment.
func (s settings) flags() (args, env []string) {
	if s.model != "" {
		args = append(args, "--model", s.model)
	}
	if s.effort != "" {
		args = append(args, "--effort", s.effort)
	}
	// The thinking's text, as the provider summarises it.
	args = append(args, "--thinking-display", "summarized")
	if !s.thinking {
		// The request then carries no thinking setting, which is what
		// the Anthropic adapter sends for no reasoning. Nothing the
		// CLI takes forbids thinking: its --thinking disabled only
		// hides the text, and the control request that sets a budget
		// of zero leaves the request as it was. The model may think
		// all the same.
		env = append(env, "CLAUDE_CODE_DISABLE_THINKING=1")
	}
	// A session records its system prompt and sends the record ever
	// after, even to a process started with another: off, so that a
	// request's instructions are the ones the model gets.
	args = append(args, "--system-prompt-snapshot", "off")
	if s.schema != "" {
		args = append(args, "--json-schema", s.schema)
	}
	if s.maxOutput > 0 {
		env = append(env, "CLAUDE_CODE_MAX_OUTPUT_TOKENS="+strconv.Itoa(s.maxOutput))
	}
	return args, env
}

// rateLimit is the CLI's rate_limit_info: where the login stands in
// the subscription's windows.
type rateLimit struct {
	Status         string `json:"status"` // allowed, allowed_warning, rejected
	ResetsAt       int64  `json:"resetsAt"`
	Type           string `json:"rateLimitType"` // five_hour, seven_day, seven_day_opus, seven_day_sonnet, overage
	OverageStatus  string `json:"overageStatus"`
	OverageReason  string `json:"overageDisabledReason"`
	IsUsingOverage bool   `json:"isUsingOverage"`
}

// window names a rate limit's window in words.
func (r rateLimit) window() string {
	switch r.Type {
	case "five_hour":
		return "five-hour"
	case "seven_day":
		return "seven-day"
	case "seven_day_opus":
		return "seven-day Opus"
	case "seven_day_sonnet":
		return "seven-day Sonnet"
	case "overage", "seven_day_overage_included":
		return "extra usage"
	}
	return strings.ReplaceAll(r.Type, "_", " ")
}

// limitError is the error for a turn the subscription's limit refused
// (rejected) or its rate limit turned away (throttled). An exhausted
// window is insufficient_quota, which a loop does not retry and dax
// explains, with when the window resets; a throttled request is a 429
// a loop may retry, after the reset when the CLI says one.
func limitError(r *rateLimit, msg string, now time.Time) *openresponses.Error {
	if r == nil || r.Status != "rejected" {
		e := openresponses.TooManyRequests("rate_limit_exceeded", msg)
		if r != nil && r.ResetsAt > now.Unix() && r.ResetsAt-now.Unix() < 3600 {
			e = e.WithHeader("Retry-After", strconv.FormatInt(r.ResetsAt-now.Unix(), 10))
		}
		return e
	}
	text := "the Claude subscription's " + r.window() + " limit is used up"
	remedy := "Wait for the reset, or switch to a model with its own limit (/model)."
	if r.ResetsAt > 0 {
		at := time.Unix(r.ResetsAt, 0)
		when := at.Local().Format("15:04 on Mon 2 Jan")
		text += "; it resets at " + when
		remedy = "It resets at " + when + " (" + at.UTC().Format(time.RFC3339) + "). Wait for it, or switch to a model with its own limit (/model)."
	}
	if r.OverageStatus == "rejected" && r.OverageReason != "" {
		text += "; extra usage is off (" + strings.ReplaceAll(r.OverageReason, "_", " ") + ")"
	}
	e := openresponses.TooManyRequests(openresponses.CodeInsufficientQuota, text+". "+msg)
	e.StatusCode = 429
	if r.ResetsAt > now.Unix() {
		e = e.WithHeader("Retry-After", strconv.FormatInt(r.ResetsAt-now.Unix(), 10))
	}
	e.Extra = map[string]any{"metadata": map[string]any{"limit_source": "claude_subscription", "remedy_hint": remedy, "resets_at": r.ResetsAt, "rate_limit_type": r.Type}}
	return e
}

// Describe asks the CLI what it knows of model: the context window it
// serves the model at, the efforts it takes, whether its thinking can
// be turned off, and the name the alias resolves to. It starts a CLI
// process that makes no request of the model, once for a model and a
// CLI version; the answer is kept in models.json.
func (m *Model) Describe(ctx context.Context, model string) (ModelInfo, error) {
	m.mu.Lock()
	version := m.cliVersion()
	if info, ok := m.models[model]; ok && info.Asked == version {
		m.mu.Unlock()
		return info, nil
	}
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return ModelInfo{}, fmt.Errorf("claudecode: the model is closed")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	args := []string{"--no-session-persistence", "--system-prompt-snapshot", "off"}
	if model != "" {
		args = append(args, "--model", model)
	}
	p, err := start(m.o, newUUID(), args, "", nil, nil)
	if err != nil {
		return ModelInfo{}, err
	}
	defer func() {
		p.stop()
		_ = os.RemoveAll(p.dir)
	}()
	info := ModelInfo{Asked: version}
	raw, err := p.ask(ctx, map[string]any{"subtype": "get_context_usage", "detail": "summary"})
	if err != nil {
		return ModelInfo{}, err
	}
	var usage struct {
		Max int64 `json:"maxTokens"`
	}
	if json.Unmarshal(raw, &usage) != nil || usage.Max <= 0 {
		return ModelInfo{}, fmt.Errorf("claudecode: the claude CLI named no context window for %s", model)
	}
	info.ContextWindow = usage.Max
	// The models the CLI offers: the efforts each takes. One it does
	// not list (a full model name) keeps the window alone.
	if raw, err := p.ask(ctx, map[string]any{"subtype": "list_models"}); err == nil {
		var list struct {
			Models []struct {
				Value       string   `json:"value"`
				Resolved    string   `json:"resolvedModel"`
				Efforts     []string `json:"supportedEffortLevels"`
				ThinkingOff bool     `json:"supportsThinkingOff"`
			} `json:"models"`
		}
		if json.Unmarshal(raw, &list) == nil {
			for _, l := range list.Models {
				if l.Value == model || l.Resolved == model {
					info.Resolved, info.Efforts, info.ThinkingOff, info.Listed = l.Resolved, l.Efforts, l.ThinkingOff, true
					break
				}
			}
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if old, ok := m.models[model]; ok {
		info.MaxOutputTokens = old.MaxOutputTokens
		if info.Resolved == "" {
			info.Resolved = old.Resolved
		}
	}
	m.models[model] = info
	m.saveModels()
	return info, nil
}
