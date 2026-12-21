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
// A question that arrives for an MCP task after its call returned
// (agenttool.TaskState.Questions, answered through TaskAnswerer) is not
// handled: dax has no consumer of a task's questions for any tool but
// its own peers', so such a task waits as it did before.

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/extension"
)

// mcpAskKey marks a question as an MCP server's, already worded with the
// server's name, so Session.elicit does not word it again.
type mcpAskKey struct{}

// maxMCPAsk caps the server's words, in runes.
const maxMCPAsk = 2000

// elicitingTool is t with, for an MCP server's tool, the call's
// elicitor made to name the server. Any other tool is returned as it is.
func elicitingTool(t agenttool.Tool) agenttool.Tool {
	server, ok := serverOfTool(t.Name())
	if !ok {
		return t
	}
	return agenttool.Wrap(t, func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
		if ask, ok := agenttool.ElicitorFrom(ctx); ok {
			ctx = agenttool.ContextWithElicitor(ctx, mcpAsker(server, ask))
		}
		return t.Execute(ctx, call)
	})
}

// mcpAsker puts server's questions to ask, as the server's words.
func mcpAsker(server string, ask agenttool.Elicitor) agenttool.Elicitor {
	return func(ctx context.Context, q agenttool.Elicitation) (agenttool.Answer, error) {
		ctx = context.WithValue(ctx, mcpAskKey{}, true)
		q.Message = mcpSays(server, q.Message)
		field, one := plainTextField(q)
		if one {
			q = extension.TextQuestion(q.Message)
		}
		ans, err := ask(ctx, q)
		if one && err == nil && ans.Action == agenttool.ActionAccept {
			reply, _ := extension.TextAnswer(q, ans)
			content, _ := json.Marshal(map[string]string{field: reply})
			ans.Content = content
		}
		return ans, err
	}
}

// mcpSays words a server's question: who asks first, the server's text
// last, cleaned and capped, so it cannot pass for dax's.
func mcpSays(server, text string) string {
	text = view.Clean(text)
	if r := []rune(text); len(r) > maxMCPAsk {
		text = string(r[:maxMCPAsk]) + "…"
	}
	return fmt.Sprintf("the MCP server %q asks: %s", view.CleanLine(server), text)
}

// plainTextField reports the one property of a form that asks for a
// single string and nothing else about it (no enum, pattern, format or
// bound, which the fronts would not check): dax's text question stands
// for it. A URL or any other form is not one.
func plainTextField(q agenttool.Elicitation) (string, bool) {
	if q.URL != "" || len(q.Schema) == 0 {
		return "", false
	}
	var form struct {
		Properties map[string]map[string]any `json:"properties"`
	}
	if json.Unmarshal(q.Schema, &form) != nil || len(form.Properties) != 1 {
		return "", false
	}
	for name, p := range form.Properties {
		if p["type"] != "string" {
			return "", false
		}
		for k := range p {
			switch k {
			case "type", "title", "description":
			default:
				return "", false
			}
		}
		return name, true
	}
	return "", false
}
