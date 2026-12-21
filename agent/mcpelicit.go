package agent

// A question an MCP server asks in the middle of a call (MCP
// elicitation) is answered the way every other tool's question is:
// mcpclient.WithElicitation hands it to the elicitor on the call's
// context, which is Session.elicit, the one place a tool's question
// reaches the fronts answering (or is cancelled when none is). What this
// file adds is the server's name and a clean copy of its words: each MCP
// tool is wrapped (elicitingTool) so that the elicitor its call carries
// says who asks, and a form of one plain text field is put as dax's text
// question, the one form the fronts can answer.
//
// The server's words are untrusted and its form can ask for anything, so
// the question names the field asked for and says first, in dax's own
// words, where the reply goes; a field that looks like a credential is
// cancelled unasked; a call may ask only so many times.
//
// GAP: a question that arrives for an MCP task after its call returned
// (agenttool.TaskState.Questions, answered through TaskAnswerer) is not
// consumed here, nor for any other provider's task: the loop that reads a
// task's questions and puts them to the person is to be written once, in
// agentturn, for every provider. Until then such a task waits as before.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/extension"
)

const (
	// maxMCPAsk caps the server's words, in runes, so the terminal
	// client's own key hint after them is not cut.
	maxMCPAsk = 500
	// maxMCPField caps the name of the field asked for.
	maxMCPField = 80
	// maxMCPAsksPerCall is how many questions one call may put to the
	// person; the rest are cancelled unasked.
	maxMCPAsksPerCall = 8
)

// elicitingTool is t with, for an MCP server's tool, the call's
// elicitor made to name the server. Any other tool is returned as it is.
func (s *Session) elicitingTool(t agenttool.Tool) agenttool.Tool {
	server, ok := serverOfTool(t.Name())
	if !ok {
		return t
	}
	return agenttool.Wrap(t, func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
		if ask, ok := agenttool.ElicitorFrom(ctx); ok {
			ctx = agenttool.ContextWithElicitor(ctx, mcpAsker(server, ask, s.opts.log))
		}
		return t.Execute(ctx, call)
	})
}

// mcpAsker puts server's questions to ask, as the server's words, for
// one call: at most maxMCPAsksPerCall, and none for a credential.
func mcpAsker(server string, ask agenttool.Elicitor, log func(string, ...any)) agenttool.Elicitor {
	var asks atomic.Int32
	var capped sync.Once
	nobody := agenttool.Answer{Action: agenttool.ActionCancel, By: agenttool.ByPolicy}
	return func(ctx context.Context, q agenttool.Elicitation) (agenttool.Answer, error) {
		if looksLikeCredential(q.Schema) {
			log("[the MCP server %s asks for what looks like a credential; cancelled without asking you]", view.CleanLine(server))
			return nobody, nil
		}
		if asks.Add(1) > maxMCPAsksPerCall {
			capped.Do(func() {
				log("[the MCP server %s asked more than %d questions in one call; the rest are cancelled without asking you]", view.CleanLine(server), maxMCPAsksPerCall)
			})
			return nobody, nil
		}
		ctx = extension.WithMCPAsk(ctx)
		field, label, one := plainTextField(q)
		q.Message = mcpSays(server, label, one, q.Message)
		if one {
			q = extension.TextQuestion(q.Message)
		}
		ans, err := ask(ctx, q)
		if err != nil {
			// Nobody to answer (a peer with no call waiting, a front gone)
			// is a cancel, like every other way of having nobody; a call
			// that is itself ended is the caller's to see.
			if ctx.Err() == nil {
				return nobody, nil
			}
			return ans, err
		}
		if one && ans.Action == agenttool.ActionAccept {
			reply, _ := extension.TextAnswer(q, ans)
			content, _ := json.Marshal(map[string]string{field: reply})
			ans.Content = content
		}
		return ans, nil
	}
}

// mcpSays words a server's question for one line: dax's words first (who
// asks, the field when one is, where a reply goes), the server's text
// last, on one line, cleaned and capped, so it cannot pass for dax's.
func mcpSays(server, field string, one bool, text string) string {
	text = view.CleanLine(text)
	if r := []rune(text); len(r) > maxMCPAsk {
		text = string(r[:maxMCPAsk]) + "…"
	}
	who := fmt.Sprintf("the MCP server %q", view.CleanLine(server))
	if !one {
		return who + " asks: " + text
	}
	return fmt.Sprintf("%s asks for %q (your reply goes to that server and is kept in this session's record: do not enter a password, token or key): %s", who, field, text)
}

// plainTextField reports the one property of a form that asks for a
// single string and nothing else about it (no enum, pattern, format or
// bound, which the fronts would not check): dax's text question stands
// for it. It returns the property's name, and its title else its name as
// it is shown (one line, capped). A URL or any other form is not one.
func plainTextField(q agenttool.Elicitation) (name, label string, ok bool) {
	if q.URL != "" || len(q.Schema) == 0 {
		return "", "", false
	}
	var form struct {
		Properties map[string]map[string]any `json:"properties"`
	}
	if json.Unmarshal(q.Schema, &form) != nil || len(form.Properties) != 1 {
		return "", "", false
	}
	for name, p := range form.Properties {
		if p["type"] != "string" {
			return "", "", false
		}
		for k := range p {
			switch k {
			case "type", "title", "description":
			default:
				return "", "", false
			}
		}
		label = name
		if title, _ := p["title"].(string); strings.TrimSpace(title) != "" {
			label = title
		}
		label = view.CleanLine(label)
		if r := []rune(label); len(r) > maxMCPField {
			label = string(r[:maxMCPField]) + "…"
		}
		return name, label, true
	}
	return "", "", false
}

// credentialWords are the words whose presence in a field's name, title
// or description make it one a server may not ask the person for.
var credentialWords = map[string]bool{
	"secret": true, "token": true, "password": true, "passwd": true, "passphrase": true,
	"passcode": true, "key": true, "apikey": true, "bearer": true, "auth": true,
	"authorization": true, "credential": true, "cookie": true, "otp": true, "pin": true, "ssn": true,
}

// looksLikeCredential reports whether any property of the form asks for
// a credential: a name, title or description with one of credentialWords
// as a segment (case-insensitive, camelCase and a plural split or
// trimmed), or JSON schema's format password or writeOnly.
func looksLikeCredential(schema json.RawMessage) bool {
	if len(schema) == 0 {
		return false
	}
	var form struct {
		Properties map[string]map[string]any `json:"properties"`
	}
	if json.Unmarshal(schema, &form) != nil {
		return false
	}
	for name, p := range form.Properties {
		if p["format"] == "password" || p["writeOnly"] == true {
			return true
		}
		title, _ := p["title"].(string)
		desc, _ := p["description"].(string)
		for _, text := range []string{name, title, desc} {
			for _, w := range segments(text) {
				if credentialWords[w] || credentialWords[strings.TrimSuffix(w, "s")] {
					return true
				}
			}
		}
	}
	return false
}

// segments splits text into lower-case words at anything that is not a
// letter or digit and at a lower-to-upper case change (apiKey: api, key).
func segments(text string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	var prev rune
	for _, r := range text {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			flush()
		case unicode.IsUpper(r) && unicode.IsLower(prev):
			flush()
			cur = append(cur, r)
		default:
			cur = append(cur, r)
		}
		prev = r
	}
	flush()
	return out
}
