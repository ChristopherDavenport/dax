package agent

// A question an MCP server asks in the middle of a call (MCP
// elicitation) is the model's to answer: under
// mcpclient.WithQuestionsAsResults (mcpOptions) the call completes with
// the server's questions, fenced as the server's words, as its result,
// and the model's next call of that tool answers them in
// mcpclient.ContinueArgument, a call like any other, decided by the
// policy and recorded. No person and no elicitor is asked. What this file
// adds is what no model may be asked to give: a credential, which dax
// declines before the model sees the question.

import (
	"context"
	"encoding/json"
	"strings"
	"unicode"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agenttool"
)

// refuseCredential is mcpclient.RefuseQuestions for the server called
// name: a form that asks for a credential is declined by dax, the
// refusal said to the person and, in the call's result, to the model.
func (s *Session) refuseCredential(name string) func(context.Context, agenttool.Elicitation) bool {
	return func(_ context.Context, q agenttool.Elicitation) bool {
		if !looksLikeCredential(q.Schema) {
			return false
		}
		s.opts.log("[the MCP server %s asks for what looks like a credential; refused]", view.CleanLine(name))
		return true
	}
}

// credentialWords are the words whose presence in a field's name, title
// or description make it one a server may not ask for.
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
