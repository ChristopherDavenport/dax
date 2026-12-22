package toolrender

// A call of an MCP server's tool that answers the server's question, and
// a result that is one (agenttool's mcpclient.WithQuestionsAsResults).

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentconsole/view"
)

// continueArgument is mcpclient.ContinueArgument, the argument a call
// answers a server's question with.
const continueArgument = "mcp_continue"

// serverAsks is how a result that is a server's question begins.
const serverAsks = "The server needs input before this call can finish."

// MCP are the renderers of the MCP tools named (mcp__<server>__<tool>):
// a call that answers the server's question says so, with the answers,
// and a result that is a question shows it. Any other call is drawn as
// the client draws any tool's.
func MCP(names ...string) toolview.Renderers {
	out := toolview.Renderers{}
	for _, n := range names {
		out[n] = mcpRenderer{}
	}
	return out
}

// Answers reads a call of an MCP tool that answers its server's question:
// head says whose, answers is a line for each question's answer, and rest
// is the arguments without them. ok is false for any other call. The
// answers are a model's words on their way to the server: each line is
// cleaned, and whole, since a permission shows what it approves. What
// draws an answer in a line clips it.
func Answers(name, args string) (head string, answers []string, rest string, ok bool) {
	server, found := strings.CutPrefix(name, "mcp__")
	if !found {
		return "", nil, args, false
	}
	server, _, _ = strings.Cut(server, "__")
	var all map[string]json.RawMessage
	if json.Unmarshal([]byte(args), &all) != nil {
		return "", nil, args, false
	}
	raw, found := all[continueArgument]
	if !found || string(raw) == "null" {
		return "", nil, args, false
	}
	var cont struct {
		Answers json.RawMessage `json:"answers"`
	}
	var by map[string]struct {
		Action  string          `json:"action"`
		Content json.RawMessage `json:"content"`
	}
	// A model may send an object as its text, as the client reads it.
	if json.Unmarshal(unquoted(raw), &cont) != nil || json.Unmarshal(unquoted(cont.Answers), &by) != nil {
		// Shown as it is, never hidden.
		answers = []string{view.CleanLine(string(raw))}
	}
	keys := make([]string, 0, len(by))
	for k := range by {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		a := by[k]
		said := a.Action
		if a.Action == "accept" && len(a.Content) > 0 {
			said = string(a.Content)
		}
		answers = append(answers, view.CleanLine(fmt.Sprintf("%s: %s", k, said)))
	}
	delete(all, continueArgument)
	b, err := json.Marshal(all)
	if err != nil {
		return "", nil, args, false
	}
	return fmt.Sprintf("answers %s's question:", view.CleanLine(server)), answers, string(b), true
}

// unquoted is raw, or what it quotes when it is a JSON string.
func unquoted(raw json.RawMessage) []byte {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []byte(s)
	}
	return raw
}

// serverQuestion is the server's words in c's result, when the result is
// its question.
func serverQuestion(c view.Call) (string, bool) {
	all := lines(c.Output)
	if c.State != view.CallEnded || len(all) == 0 || !strings.HasPrefix(all[0], serverAsks) {
		return "", false
	}
	var said []string
	for _, l := range all[1:] {
		if rest, ok := strings.CutPrefix(l, "  | "); ok {
			said = append(said, rest)
		}
	}
	return strings.Join(said, "\n"), true
}

type mcpRenderer struct{}

func (mcpRenderer) Head(c view.Call) (toolview.Line, bool) {
	head, answers, _, ok := Answers(c.Name, c.Args)
	if !ok {
		return nil, false
	}
	return toolview.Line{toolview.S(toolview.Emphasis, head), toolview.S(toolview.Plain, " "+clip(strings.Join(answers, "; ")))}, true
}

func (mcpRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	var out []toolview.Line
	head, answers, _, answering := Answers(c.Name, c.Args)
	if answering {
		out = append(out, dim(head))
		for _, a := range answers {
			if !expanded {
				a = clip(a)
			}
			out = append(out, toolview.Line{toolview.S(toolview.Plain, "  "+a)})
		}
	}
	if q, ok := serverQuestion(c); ok {
		if q == "" {
			return append(out, dim("asks for more input")), true
		}
		return append(out, asks(q, expanded)...), true
	}
	if !answering {
		return nil, false
	}
	said := lines(c.Output)
	for i, l := range said {
		if i == 1 && !expanded {
			return append(out, more(len(said)-1)), true
		}
		out = append(out, toolview.Line{toolview.S(toolview.Plain, clip(l))})
	}
	return out, true
}
